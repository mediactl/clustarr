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

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/records"
)

// TestTheExecutorServesAPlanOnRecord runs the executor as run wires it
// (wire and serve), over an in-memory bus and a Secret reader of its own:
// a plan the manager wrote before it started is applied with the Secret's
// credentials, Plex is answered the block's lineup at the address it binds,
// the status record names the plan served, and it is ready only then; a
// withdrawn plan takes the device away. Falsify by any link: the plans not
// followed, the Secret not read, the tuner not started, no record written.
func TestTheExecutorServesAPlanOnRecord(t *testing.T) {
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lists/viewer/hunter2.m3u" {
			http.Error(w, "who are you", http.StatusForbidden)
			return
		}
		_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXTINF:-1 tvg-id=\"news.uk\" group-title=\"News\",News One\nhttp://%s/live/viewer/hunter2/1.ts\n", r.Host)
	}))
	t.Cleanup(panel.Close)

	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	const dev, uid = "c1u57a22", "0b0e7c6a-6d0e-4b58-9f0a-5a0c7c0f3d11"
	key := types.NamespacedName{Namespace: "media", Name: "news"}
	planner := &tunerconfig.Planner{W: records.NewWriter(bus.KV(events.BucketLiveTVPlans), tunerconfig.PlanSpec(), "manager-0", "v-test")}
	digest, _, err := planner.Publish(t.Context(), schema.Ref{Namespace: key.Namespace, Name: key.Name, UID: uid}, tunerconfig.Config{
		Key: key, Type: "M3U", PlaylistURLTemplate: panel.URL + "/lists/{username}/{password}.m3u", Every: time.Hour,
		Filters:  []filter.Rule{{Name: "news", Type: "groupTitle", Match: "News", Enabled: true}},
		Blocks:   []tunerconfig.BlockConfig{{Start: "1001", DeviceID: dev, FriendlyName: "news 1001+", Numbers: []string{"1001"}}},
		Channels: []tunerconfig.ChannelConfig{{Object: "news-one", Key: "t:news.uk", Number: "1001", Active: true}},
	}, tunerconfig.SecretRefs{Namespace: "media", Account: &tunerconfig.KeyRef{Name: "account", Version: "1"}})
	require.NoError(t, err)

	reads := 0
	secrets := func(_ context.Context, namespace, name string) (map[string][]byte, error) {
		reads++
		if namespace != "media" || name != "account" {
			return nil, tunerconfig.ErrSecretNotFound
		}
		return map[string][]byte{"username": []byte("viewer"), "password": []byte("hunter2")}, nil
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	bind := l.Addr().String()
	require.NoError(t, l.Close())

	tn, runner := wire(bus, secrets, nil, bind, "livetv-0")
	assert.False(t, ready(tn, runner), "an executor that has not started is not ready")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, tn, runner) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done, "an executor whose context ended reports no error")
	})

	require.Eventually(t, func() bool { return ready(tn, runner) }, 10*time.Second, 20*time.Millisecond, "the executor never read ready")
	assert.Positive(t, reads, "ready before the plan's Secret was read")
	lineup := func() (int, []map[string]string) {
		resp, err := http.Get("http://" + bind + "/hdhr/" + dev + "/lineup.json")
		if err != nil {
			return 0, nil
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		var entries []map[string]string
		_ = json.Unmarshal(b, &entries)
		return resp.StatusCode, entries
	}
	require.Eventually(t, func() bool {
		code, entries := lineup()
		return code == http.StatusOK && len(entries) == 1
	}, 30*time.Second, 50*time.Millisecond, "Plex was never answered the block's lineup")
	_, entries := lineup()
	assert.Equal(t, "1001", entries[0]["GuideNumber"])

	status := records.NewReader(bus.KV(events.BucketLiveTVStatus), livetvstatus.Spec())
	require.Eventually(t, func() bool {
		rec, ok, err := livetvstatus.Read(t.Context(), status, uid)
		return err == nil && ok && rec.Snapshot.Plan == digest && rec.Snapshot.PlaylistFetched && len(rec.Snapshot.Blocks) == 1
	}, 30*time.Second, 50*time.Millisecond, "the status record never named the plan served")

	require.NoError(t, planner.Withdraw(t.Context(), key))
	require.Eventually(t, func() bool {
		code, _ := lineup()
		return code == http.StatusNotFound
	}, 10*time.Second, 50*time.Millisecond, "a withdrawn plan's device is still served")
}

// TestTheVersionIsPrintedBeforeAnythingIsAsked: --version needs no bus and
// no cluster (the image check runs it).
func TestTheVersionIsPrintedBeforeAnythingIsAsked(t *testing.T) {
	assert.Equal(t, exitDrained, run([]string{"--version"}, func(string) string { return "" }))
	assert.Equal(t, exitMisconfigured, run(nil, func(string) string { return "" }), "no $NATS_URL")
	assert.Equal(t, exitMisconfigured, run([]string{"--no-such-flag"}, func(string) string { return "" }))
}

// TestTheExecutorExportsItsRuntime: the executor's resources are set from
// its heap and its CPU, so its registry carries the Go runtime's and the
// process's series -- which controller-runtime's registry holds only in a
// binary that runs a manager -- and registering them where they already are
// is no error. Falsify by serving the registry as it comes.
func TestTheExecutorExportsItsRuntime(t *testing.T) {
	r := prometheus.NewRegistry()
	require.NoError(t, registerRuntimeMetrics(r))
	require.NoError(t, registerRuntimeMetrics(r), "a registry that already carries them")
	families, err := r.Gather()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, f := range families {
		names[f.GetName()] = true
	}
	for _, want := range []string{"go_goroutines", "go_memstats_heap_inuse_bytes", "process_cpu_seconds_total", "process_resident_memory_bytes"} {
		assert.True(t, names[want], "the executor exports no %s", want)
	}
}
