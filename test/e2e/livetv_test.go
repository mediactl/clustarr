//go:build e2e

/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package e2e

// Scenario 19 (Live TV spec 2026-10-07, the direct-tuners design
// 2026-10-27): an IPTVProvider over the in-cluster iptv-stub becomes two
// blocks, each its own HDHomeRun surface and XEPG guide at its own path on
// the livetv Service; two viewers of one channel share one upstream, and
// with the provider's one tuner in use a second channel is refused. With
// spec.lineup (the custom guides design 2026-11-10, §5.2-§5.6) the lineup
// controller makes and numbers the channels by category, and each category
// is a device of its own serving its numbers and its guide in the XMLTV
// profile.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/iptv/hdhr"
)

// fixtureIPTVStubService is config/e2e/iptv-stub.yaml's Service.
const fixtureIPTVStubService = "iptv-stub"

type lineupEntry struct {
	GuideNumber, GuideName, URL string
}

// getBody GETs url, with Host set when host is not empty.
func getBody(ctx context.Context, t *testing.T, url, host string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)
	if host != "" {
		req.Host = host
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	require.NoError(t, err)
	return res.StatusCode, string(b)
}

func TestLiveTVLineupGuideAndASharedStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	requireFixtureService(ctx, t, fixtureIPTVStubService)
	name := uniqueName("livetv")
	one := int32(1)
	creds := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-credentials", Namespace: Namespace},
		Data:       map[string][]byte{"username": []byte("e2e"), "password": []byte("secret")},
	}
	require.NoError(t, k8sClient.Create(ctx, creds))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), creds) })
	p := &clustarrv1.IPTVProvider{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: Namespace},
		Spec: clustarrv1.IPTVProviderSpec{
			Server:         "http://iptv-stub." + Namespace + ".svc",
			CredentialsRef: corev1.LocalObjectReference{Name: creds.Name},
			DVR:            clustarrv1.DVRSpec{MaxChannels: &one}, // two channels, so two blocks
			Filters:        []clustarrv1.ChannelFilter{{Name: "e2e", Type: clustarrv1.FilterGroupTitle, Match: "E2E"}},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, p))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), p) })
	for i, key := range []string{"t:e2e.1", "t:e2e.2"} {
		ch := &clustarrv1.IPTVChannel{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("%s-%d", name, i), Namespace: Namespace},
			Spec:       clustarrv1.IPTVChannelSpec{ProviderRef: name, Key: key, Number: fmt.Sprintf("%d", 1001+i), Active: true},
		}
		require.NoError(t, k8sClient.Create(ctx, ch))
		cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), ch) })
	}
	var got clustarrv1.IPTVProvider
	waitFor(t, ctx, 5*time.Minute, "the provider is Ready with two active channels in two blocks", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), &got); err != nil {
			return false, err
		}
		return meta.IsStatusConditionTrue(got.Status.Conditions, clustarrv1.ConditionReady) &&
			got.Status.Lineup != nil && got.Status.Lineup.Active == 2 && len(got.Status.Blocks) == 2, nil
	})

	blocks := map[string]clustarrv1.BlockStatus{}
	for _, b := range got.Status.Blocks {
		blocks[b.Start] = b
	}
	require.Contains(t, blocks, "1001")
	require.Contains(t, blocks, "1002")
	assert.NotEqual(t, blocks["1001"].DeviceID, blocks["1002"].DeviceID, "a device ID per block")
	assert.Equal(t, "/hdhr/"+blocks["1001"].DeviceID, blocks["1001"].Path)
	assert.Equal(t, "http://"+got.Status.Address+blocks["1001"].Path, blocks["1001"].URI, "the URI Plex is given")
	require.NotNil(t, got.Status.Account)
	assert.Equal(t, "Active", got.Status.Account.Status)
	require.NotNil(t, got.Status.Tuners)
	assert.Equal(t, int32(1), got.Status.Tuners.Total, "the account's max_connections")

	base, stop := portForwardService(ctx, t, "livetv", 80)
	defer stop()
	prefix := base + "/livetv/" + Namespace + "/" + name

	// Each block's lineup at its device path, which Plex is given; and a
	// range of the whole lineup.
	code, body := getBody(ctx, t, base+blocks["1001"].Path+"/lineup.json", "")
	require.Equal(t, http.StatusOK, code, body)
	var lineup []lineupEntry
	require.NoError(t, json.Unmarshal([]byte(body), &lineup))
	require.Len(t, lineup, 1)
	assert.Equal(t, "1001", lineup[0].GuideNumber)
	code, body = getBody(ctx, t, prefix+"/lineup.json?from=1002", "")
	require.Equal(t, http.StatusOK, code, body)
	lineup = nil
	require.NoError(t, json.Unmarshal([]byte(body), &lineup))
	require.Len(t, lineup, 1)
	assert.Equal(t, "1002", lineup[0].GuideNumber)

	// Each block's guide holds its channels only; the provider's holds both.
	code, body = getBody(ctx, t, base+blocks["1002"].Path+"/xmltv.xml", "")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<channel id="1002">`)
	assert.NotContains(t, body, `<channel id="1001">`)
	code, body = getBody(ctx, t, prefix+"/xmltv.xml", "")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<channel id="1001">`)
	assert.Contains(t, body, `<channel id="1002">`)

	// Two viewers of 1001 hold one upstream, and the provider's one tuner.
	read, release := make(chan error, 2), make(chan struct{})
	var viewers sync.WaitGroup
	for range 2 {
		viewers.Add(1)
		go func() {
			defer viewers.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+blocks["1001"].Path+"/stream/1001", nil)
			if err != nil {
				read <- err
				return
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				read <- err
				return
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != http.StatusOK {
				read <- fmt.Errorf("stream: %s", res.Status)
				return
			}
			_, err = io.CopyN(io.Discard, res.Body, 1<<20)
			read <- err
			<-release
		}()
	}
	defer func() { close(release); viewers.Wait() }()
	for range 2 {
		require.NoError(t, <-read, "each viewer reads 1 MiB")
	}

	stub, stopStub := portForwardService(ctx, t, fixtureIPTVStubService, 80)
	defer stopStub()
	code, body = getBody(ctx, t, stub+"/stats", "")
	require.Equal(t, http.StatusOK, code)
	var stats struct {
		Connections map[string]int `json:"connections"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &stats))
	assert.Equal(t, 1, stats.Connections["1"], "two viewers, one upstream")

	// With the one tuner streaming, a tune of another channel takes it (as
	// PMS needs: it keeps reading a channel for minutes after its client
	// left it, and each such tune was "Could not tune" until 2026-10-21);
	// the channel it was taken from may not take it straight back, and that
	// tune is the 503 a real HDHomeRun answers with every tuner busy.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+blocks["1002"].Path+"/stream/1002", nil)
	require.NoError(t, err)
	second, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = second.Body.Close() }()
	require.Equal(t, http.StatusOK, second.StatusCode, "a tune of another channel takes the one tuner")
	_, err = io.CopyN(io.Discard, second.Body, 188)
	require.NoError(t, err, "the channel that took the tuner streams")
	code, _ = getBody(ctx, t, base+blocks["1001"].Path+"/stream/1001", "")
	assert.Equal(t, http.StatusServiceUnavailable, code, "the channel the tuner was just taken from does not take it back")
}

// TestLiveTVCategoryLineupIsADevicePerCategory: a provider with spec.lineup
// enabled over the stub's three channels, two categories by name -- News
// from 7000 takes "E2E 1", Sports from 8000 "E2E 2" and "E2E 3". The lineup
// controller creates and numbers the channels (base+1 on, by name), the
// provider publishes a block per category under the device named for it
// with status.categories and LineupApplied, and each device serves its
// category's numbers alone and its guide in the XMLTV profile: two
// display-names a channel, every programme title first and classed by its
// category.
func TestLiveTVCategoryLineupIsADevicePerCategory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	requireFixtureService(ctx, t, fixtureIPTVStubService)
	name := uniqueName("livetv-cat")
	creds := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-credentials", Namespace: Namespace},
		Data:       map[string][]byte{"username": []byte("e2e"), "password": []byte("secret")},
	}
	require.NoError(t, k8sClient.Create(ctx, creds))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), creds) })
	newsBase, sportsBase := int32(7000), int32(8000)
	p := &clustarrv1.IPTVProvider{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: Namespace},
		Spec: clustarrv1.IPTVProviderSpec{
			Server:         "http://iptv-stub." + Namespace + ".svc",
			CredentialsRef: corev1.LocalObjectReference{Name: creds.Name},
			Filters:        []clustarrv1.ChannelFilter{{Name: "e2e", Type: clustarrv1.FilterGroupTitle, Match: "E2E"}},
			Lineup: &clustarrv1.LineupSpec{Enabled: true, Categories: []clustarrv1.LineupCategory{
				{Name: "News", Base: &newsBase, Names: []string{"^E2E 1$"}},
				{Name: "Sports", Base: &sportsBase, Names: []string{"^E2E [23]$"}},
			}},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, p))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), p) })
	// The lineup controller makes the channels; they go with the provider.
	channelsOf := func(ctx context.Context) ([]clustarrv1.IPTVChannel, error) {
		var l clustarrv1.IPTVChannelList
		if err := k8sClient.List(ctx, &l, client.InNamespace(Namespace)); err != nil {
			return nil, err
		}
		return slices.DeleteFunc(l.Items, func(ch clustarrv1.IPTVChannel) bool { return ch.Spec.ProviderRef != name }), nil
	}
	cleanupUnlessFailed(t, func() {
		chans, _ := channelsOf(context.Background())
		for i := range chans {
			_ = k8sClient.Delete(context.Background(), &chans[i])
		}
	})

	newsID := hdhr.BlockDeviceID(Namespace, name, "cat/News")
	sportsID := hdhr.BlockDeviceID(Namespace, name, "cat/Sports")
	var got clustarrv1.IPTVProvider
	waitFor(t, ctx, 5*time.Minute, "the provider is Ready with the lineup applied as two category blocks", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), &got); err != nil {
			return false, err
		}
		return meta.IsStatusConditionTrue(got.Status.Conditions, clustarrv1.ConditionReady) &&
			meta.IsStatusConditionTrue(got.Status.Conditions, clustarrv1.ConditionLineupApplied) &&
			len(got.Status.Blocks) == 2 && got.Status.Blocks[0].GuideHash != "" && got.Status.Blocks[1].GuideHash != "", nil
	}, func() string {
		return fmt.Sprintf("blocks %+v, categories %+v, conditions %+v", got.Status.Blocks, got.Status.Categories, got.Status.Conditions)
	})

	// The channels as the lineup controller made them: by category from
	// base+1, by name within one.
	chans, err := channelsOf(ctx)
	require.NoError(t, err)
	placed := map[string]string{}
	for _, ch := range chans {
		require.NotNil(t, ch.Status.Lineup, "%s carries the plan", ch.Name)
		assert.True(t, ch.Spec.Active, "%s is active", ch.Name)
		placed[ch.Status.Lineup.Name] = ch.Spec.Number + " " + ch.Status.Lineup.Category
	}
	assert.Equal(t, map[string]string{"E2E 1": "7001 News", "E2E 2": "8001 Sports", "E2E 3": "8002 Sports"}, placed)

	type block struct{ Start, Category, DeviceID, First, Last string }
	var blocks []block
	for _, b := range got.Status.Blocks {
		blocks = append(blocks, block{b.Start, b.Category, b.DeviceID, b.First, b.Last})
	}
	assert.Equal(t, []block{{"7001", "News", newsID, "7001", "7001"}, {"8001", "Sports", sportsID, "8001", "8002"}}, blocks)
	var cats []string
	for _, c := range got.Status.Categories {
		cats = append(cats, fmt.Sprintf("%s %d %d %s", c.Name, c.Base, c.Channels, c.DeviceID))
	}
	assert.Equal(t, []string{"News 7000 1 " + newsID, "Sports 8000 2 " + sportsID}, cats)

	base, stop := portForwardService(ctx, t, "livetv", 80)
	defer stop()
	for _, w := range []struct {
		block    clustarrv1.BlockStatus
		category string
		numbers  []string
	}{
		{got.Status.Blocks[0], "News", []string{"7001"}},
		{got.Status.Blocks[1], "Sports", []string{"8001", "8002"}},
	} {
		code, body := getBody(ctx, t, base+w.block.Path+"/lineup.json", "")
		require.Equal(t, http.StatusOK, code, body)
		var lineup []lineupEntry
		require.NoError(t, json.Unmarshal([]byte(body), &lineup))
		var numbers []string
		for _, e := range lineup {
			numbers = append(numbers, e.GuideNumber)
		}
		assert.Equal(t, w.numbers, numbers, "the %s device lists its category's numbers alone", w.category)

		code, body = getBody(ctx, t, base+w.block.Path+"/xmltv.xml", "")
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, len(w.numbers), strings.Count(body, "<channel "), "the %s guide holds its category's channels alone", w.category)
		for _, n := range w.numbers {
			stub := "E2E " + map[string]string{"7001": "1", "8001": "2", "8002": "3"}[n]
			assert.Contains(t, body, `<channel id="`+n+`"><display-name>`+stub+`</display-name><display-name>`+n+" "+stub+`</display-name>`,
				"channel %s: its name, then its number and name", n)
			assert.Contains(t, body, `channel="`+n+`"><title>`+stub+" hour ", "channel %s's programmes are the stub's, title first", n)
		}
		assert.Contains(t, body, `<category lang="en">`+w.category+`</category>`, "the %s channels' programmes are classed by their category", w.category)
	}
}

// executorSlices are the livetv Service's EndpointSlices, apart: the ones
// Kubernetes derives from its selector, and any other (the retired leader's).
func executorSlices(ctx context.Context, t *testing.T) (derived, other []discoveryv1.EndpointSlice) {
	t.Helper()
	var all discoveryv1.EndpointSliceList
	require.NoError(t, k8sClient.List(ctx, &all, client.InNamespace(Namespace), client.MatchingLabels{discoveryv1.LabelServiceName: "livetv"}))
	for _, sl := range all.Items {
		if sl.Labels[discoveryv1.LabelManagedBy] == "endpointslice-controller.k8s.io" {
			derived = append(derived, sl)
		} else {
			other = append(other, sl)
		}
	}
	return derived, other
}

// executorRoutable reports whether the livetv Service has a ready endpoint
// of the executor's: whether a request of Plex's has anywhere to go.
func executorRoutable(ctx context.Context, t *testing.T) bool {
	t.Helper()
	derived, _ := executorSlices(ctx, t)
	for _, sl := range derived {
		for _, e := range sl.Endpoints {
			if e.Conditions.Ready != nil && *e.Conditions.Ready {
				return true
			}
		}
	}
	return false
}

// tryGet asks the executor for path as Plex would be routed to it: only
// while the Service has a ready endpoint, and through a port-forward of its
// own. reached is false when there is nowhere to route to, or the forward or
// the request failed (the pod is being replaced): no answer, which is not a
// wrong one.
func tryGet(ctx context.Context, t *testing.T, path string) (code int, body string, reached bool) {
	t.Helper()
	if !executorRoutable(ctx, t) {
		return 0, "", false
	}
	pfCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pfCtx, "kubectl", "--context", KubeContext, "-n", Namespace, "port-forward", "svc/livetv", ":80")
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	if err := cmd.Start(); err != nil {
		return 0, "", false
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	port := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if m := portForwardReadyRe.FindStringSubmatch(sc.Text()); m != nil {
				select {
				case port <- m[1]:
				default:
				}
			}
		}
		close(port)
	}()
	var local string
	select {
	case p, ok := <-port:
		if !ok {
			return 0, "", false
		}
		local = p
	case <-pfCtx.Done():
		return 0, "", false
	}
	req, err := http.NewRequestWithContext(pfCtx, http.MethodGet, "http://127.0.0.1:"+local+path, nil)
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", false
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	return res.StatusCode, string(b), true
}

func kubectlRun(ctx context.Context, t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(ctx, "kubectl", append([]string{"--context", KubeContext, "-n", Namespace}, args...)...).CombinedOutput()
	require.NoErrorf(t, err, "kubectl %v: %s", args, out)
	return string(out)
}

// TestLiveTVExecutorServesWhatPlexReadsAcrossItsRestart (ADR-0025 part 8, E1
// task 9): the tuner runs in the Live TV executor's pod, not the manager's.
//
//  1. A provider is served through the plan the manager writes and the
//     status the executor reports: the address and each block's URI are what
//     Plex and cluster-plex have always been given, and the manager says the
//     executor is reporting.
//  2. An executor that is replaced serves the lineup it served before within
//     ten seconds of being ready, from what the store holds, and the
//     provider's status never says it went away: a roll is shorter than the
//     grace.
//  3. A plan that changes while the executor is being replaced (the
//     architect's bar, 2026-12-02): throughout, no device status.blocks names
//     answers 404 or 503 to a request that has somewhere to go, and the new
//     device is published only once it answers.
//  4. The cutover's one step that only a live cluster runs (the runbook's
//     step 6): the retired leader's EndpointSlice, which says "ready" for a
//     dead address, does not count as the executor, and the runbook's
//     command removes it, leaving the Service the executor's endpoint alone.
func TestLiveTVExecutorServesWhatPlexReadsAcrossItsRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	requireFixtureService(ctx, t, fixtureIPTVStubService)
	name := uniqueName("livetv-exec")
	creds := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-credentials", Namespace: Namespace},
		Data:       map[string][]byte{"username": []byte("e2e"), "password": []byte("secret")},
	}
	require.NoError(t, k8sClient.Create(ctx, creds))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), creds) })
	p := &clustarrv1.IPTVProvider{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: Namespace},
		Spec: clustarrv1.IPTVProviderSpec{
			Server:         "http://iptv-stub." + Namespace + ".svc",
			CredentialsRef: corev1.LocalObjectReference{Name: creds.Name},
			Filters:        []clustarrv1.ChannelFilter{{Name: "e2e", Type: clustarrv1.FilterGroupTitle, Match: "E2E"}},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, p))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), p) })
	for i, key := range []string{"t:e2e.1", "t:e2e.2"} {
		ch := &clustarrv1.IPTVChannel{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("%s-%d", name, i), Namespace: Namespace},
			Spec:       clustarrv1.IPTVChannelSpec{ProviderRef: name, Key: key, Number: fmt.Sprintf("%d", 3001+i), Active: true},
		}
		require.NoError(t, k8sClient.Create(ctx, ch))
		cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), ch) })
	}
	var got clustarrv1.IPTVProvider
	reporting := func() *metav1.Condition {
		return meta.FindStatusCondition(got.Status.Conditions, clustarrv1.ConditionExecutorReporting)
	}
	servedWith := func(blocks int) func(context.Context) (bool, error) {
		return func(ctx context.Context) (bool, error) {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), &got); err != nil {
				return false, err
			}
			if !meta.IsStatusConditionTrue(got.Status.Conditions, clustarrv1.ConditionReady) ||
				!meta.IsStatusConditionTrue(got.Status.Conditions, clustarrv1.ConditionExecutorReporting) || len(got.Status.Blocks) != blocks {
				return false, nil
			}
			for _, b := range got.Status.Blocks {
				if b.LineupHash == "" || b.GuideHash == "" {
					return false, nil
				}
			}
			return true, nil
		}
	}
	say := func() string {
		return fmt.Sprintf("blocks %+v, conditions %+v", got.Status.Blocks, got.Status.Conditions)
	}

	// 1. Served, at the address and URIs Plex is given.
	waitFor(t, ctx, 5*time.Minute, "the provider is Ready, its block served, and the executor reporting", servedWith(1), say)
	block := got.Status.Blocks[0]
	assert.Equal(t, "livetv."+Namespace+".svc.cluster.local:80", got.Status.Address, "the address Plex is given is the livetv Service's, as before")
	assert.Equal(t, "http://"+got.Status.Address+"/hdhr/"+block.DeviceID, block.URI, "and each block's URI")
	code, before, reached := tryGet(ctx, t, block.Path+"/lineup.json")
	require.True(t, reached, "the executor is not reachable through its Service")
	require.Equal(t, http.StatusOK, code, before)
	var lineup []lineupEntry
	require.NoError(t, json.Unmarshal([]byte(before), &lineup))
	require.Len(t, lineup, 2)

	// The retired leader's slice, as a cluster that ran the old manager still
	// holds it: ready, for an address nothing answers at.
	yes := true
	port, proto, portName := int32(5004), corev1.ProtocolTCP, "http"
	stale := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: "livetv-leader-" + name, Labels: map[string]string{
			discoveryv1.LabelServiceName: "livetv", discoveryv1.LabelManagedBy: "manager.clustarr.io",
		}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.255.255.1"}, Conditions: discoveryv1.EndpointConditions{Ready: &yes}}},
		Ports:       []discoveryv1.EndpointPort{{Name: &portName, Port: &port, Protocol: &proto}},
	}
	require.NoError(t, k8sClient.Create(ctx, stale))
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), stale) })

	// 2. Replaced (Recreate: the old pod is gone before the new one starts);
	// rollout status returns once the new pod is ready.
	kubectlRolloutRestart(ctx, t, "livetv")
	ready := time.Now()
	// The channels, not the bytes: each URL in a lineup is built from the
	// Host the request dialled, and every request here has a port-forward of
	// its own.
	channelsOf := func(body string) string {
		var entries []lineupEntry
		if err := json.Unmarshal([]byte(body), &entries); err != nil {
			return "not a lineup: " + body
		}
		var out []string
		for _, e := range entries {
			out = append(out, e.GuideNumber+" "+e.GuideName)
		}
		return strings.Join(out, "; ")
	}
	var after string
	waitFor(t, ctx, 10*time.Second, "the replaced executor serves the lineup it served before, within ten seconds of being ready", func(context.Context) (bool, error) {
		code, body, reached := tryGet(ctx, t, block.Path+"/lineup.json")
		after = body
		return reached && code == http.StatusOK && channelsOf(body) == channelsOf(before), nil
	}, func() string {
		return fmt.Sprintf("%s after the rollout: %s", time.Since(ready).Round(time.Second), after)
	})
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(p), &got))
	c := reporting()
	require.NotNil(t, c)
	assert.Equal(t, metav1.ConditionTrue, c.Status, c.Message)
	assert.True(t, c.LastTransitionTime.Time.Before(ready.Add(-time.Second)), "ExecutorReporting flapped across a roll: last transition %s", c.LastTransitionTime)
	require.Len(t, got.Status.Blocks, 1)
	assert.Equal(t, block.LineupHash, got.Status.Blocks[0].LineupHash, "the same lineup, so Plex saves no channel map")

	// 3. The plan changes -- one channel a block, so a second device -- and
	// the executor is replaced in the same breath.
	one := int32(1)
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(p), &got))
	got.Spec.DVR.MaxChannels = &one
	require.NoError(t, k8sClient.Update(ctx, &got))
	kubectlRun(ctx, t, "rollout", "restart", "deployment/livetv")
	var wrong []string
	waitFor(t, ctx, 5*time.Minute, "two blocks are published and both answer, with no published device ever answering wrongly", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), &got); err != nil {
			return false, err
		}
		answering := 0
		for _, b := range got.Status.Blocks {
			code, body, reached := tryGet(ctx, t, b.Path+"/lineup.json")
			switch {
			case !reached:
				// Nowhere to route to while the pod is replaced: no answer,
				// which is not a wrong one. (That a device is published only
				// once a render of its plan serves it is the manager's rule,
				// pinned where the record can be read:
				// TestAPlannedBlockIsPublishedOnlyOnceItsPlanIsServed. From
				// here a device served and then cut off by the restart looks
				// the same as one never served.)
			case code == http.StatusOK:
				answering++
			default:
				wrong = append(wrong, fmt.Sprintf("device %s answered %d: %.120s", b.DeviceID, code, body))
			}
		}
		return len(got.Status.Blocks) == 2 && answering == 2, nil
	}, func() string { return say() + fmt.Sprintf("; wrong answers: %v", wrong) })
	assert.Empty(t, wrong, "a device the status named answered wrongly while the plan changed under a restart")
	kubectlRun(ctx, t, "rollout", "status", "deployment/livetv", "--timeout=3m")

	// 4. The retired leader's slice still says ready. With the executor
	// away past the grace, the manager says so all the same.
	_, other := executorSlices(ctx, t)
	require.Len(t, other, 1, "the stand-in for the retired leader's slice is gone before the runbook's step")
	kubectlRun(ctx, t, "scale", "deployment/livetv", "--replicas=0")
	t.Cleanup(func() {
		_, _ = exec.Command("kubectl", "--context", KubeContext, "-n", Namespace, "scale", "deployment/livetv", "--replicas=1").CombinedOutput()
	})
	waitFor(t, ctx, 5*time.Minute, "ExecutorReporting is False NoReadyEndpoints though the retired leader's slice says ready", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), &got); err != nil {
			return false, err
		}
		c := reporting()
		return c != nil && c.Status == metav1.ConditionFalse && c.Reason == clustarrv1.ReasonNoReadyEndpoints, nil
	}, say)
	assert.Len(t, got.Status.Blocks, 2, "what the executor last reported stands while it is away")
	kubectlRun(ctx, t, "scale", "deployment/livetv", "--replicas=1")
	kubectlRun(ctx, t, "rollout", "status", "deployment/livetv", "--timeout=3m")
	waitFor(t, ctx, 2*time.Minute, "the executor is back, reporting and serving both blocks", servedWith(2), say)

	// The runbook's step 6, as written there.
	kubectlRun(ctx, t, "delete", "endpointslices", "-l", "kubernetes.io/service-name=livetv,endpointslice.kubernetes.io/managed-by=manager.clustarr.io")
	derived, other := executorSlices(ctx, t)
	assert.Empty(t, other, "the runbook's command left a slice that is not the selector's")
	var addresses []string
	for _, sl := range derived {
		for _, e := range sl.Endpoints {
			addresses = append(addresses, e.Addresses...)
		}
	}
	var pods corev1.PodList
	require.NoError(t, k8sClient.List(ctx, &pods, client.InNamespace(Namespace), client.MatchingLabels{"app.kubernetes.io/component": "livetv"}))
	require.Len(t, pods.Items, 1)
	assert.Equal(t, []string{pods.Items[0].Status.PodIP}, addresses, "the Service routes to the executor's pod and nowhere else")
}
