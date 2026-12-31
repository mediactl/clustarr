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

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/s3blobs"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	llmstub "github.com/mediactl/clustarr/test/fixtures/llm/stub"
	plexstub "github.com/mediactl/clustarr/test/fixtures/plex/stub"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// The recommendation engine's phase 3 (ADR-0034; the engine design, section
// 8) against llm-stub's fixed reply to a packet (one title up two steps, one
// dropped, one the packet lacks): no reply moves a title past the limit, and a
// broken reply leaves the engine's order.
const (
	recPacketGroup   = 16
	recPacketWatched = 6
)

func TestRecommendPacketMovesNoTitlePastTheLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, "plex-stub")
	requireFixtureService(ctx, t, "llm-stub")

	plexURL, stopPlex := portForwardService(ctx, t, "plex-stub", 80)
	defer stopPlex()
	llmURL, stopLLM := portForwardService(ctx, t, "llm-stub", 80)
	defer stopLLM()
	natsBase, stopNATS := portForwardService(ctx, t, "nats", 4222)
	defer stopNATS()
	s3URL, stopS3 := portForwardService(ctx, t, "seaweedfs-s3", 8333)
	defer stopS3()
	t.Setenv(s3blobs.EnvEndpoint, s3URL)
	bus, nc, err := busconn.Connect(strings.Replace(natsBase, "http://", "nats://", 1), "e2e-recommend-packet")
	require.NoError(t, err)
	defer nc.Close()
	defer func() { _ = bus.Close() }()

	sweepRecommendLeftovers(ctx, t)
	sweepPersonalLeftovers(ctx, t)
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{}, nil)
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil)
	stubDo(ctx, t, http.MethodDelete, llmURL+"/_stub/requests", nil, nil)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = stubTry(c, http.MethodPut, plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil)
	})

	lists := bus.KV(events.BucketRecommendLists)
	forget := func() {
		for _, key := range []string{packet.Key(recOwnerAccount, "Movies"), list.Key(recOwnerAccount, "Movies")} {
			if err := lists.Delete(ctx, key); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
				require.NoError(t, err)
			}
		}
	}
	forget()
	// The library's model and the manager's record of having asked for it
	// (app/recommend/controller's key), so that it is asked for again.
	sum := sha256.Sum256([]byte("Movies"))
	sig := bus.KV(events.BucketRecommendSignals)
	if err := sig.Delete(ctx, "due.model."+hex.EncodeToString(sum[:8])); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
		require.NoError(t, err)
	}
	store := bus.ObjectStore(events.BucketRecommendModels)
	if err := store.Delete(ctx, train.ModelObject("Movies")); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
		require.NoError(t, err)
	}

	// ---- the library ----
	var ids []int64
	for i := range int64(recPacketGroup) {
		ids = append(ids, tmdbstub.FamilyFirst+i, tmdbstub.FamilyFirst+tmdbstub.FamilySize+i)
	}
	rf := newRootFolder(ctx, t, "e2e-rec-packet-rf", catalogv1alpha1.RootFolderKindMovie, "movies")
	root := rf.Spec.Path
	for _, id := range ids {
		title, year := tmdbstub.FamilyTitle(id), tmdbstub.FamilyYear(id)
		folder := fmt.Sprintf("%s (%d) {tmdb-%d}", title, year, id)
		file := fmt.Sprintf("%s.%d.1080p.BluRay.x264-GROUP.mkv", strings.ReplaceAll(title, " ", "."), year)
		plantMedia(t, hostPath(path.Join(root, folder, file)))
	}
	require.Empty(t, runScan(ctx, t, rf, catalogv1alpha1.ScanModeFull).Status.Unmatched)
	for _, mf := range waitForMediaFileCount(ctx, t, root, len(ids)) {
		m := requireMovie(ctx, t, mf.Spec.MediaRef.Name)
		cleanupUnlessFailed(t, func() { deleteMovieAndWait(t, &m) })
	}

	// ---- the owner, who played and rated six ----
	sharing := &catalogv1alpha1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-packet-sharing"), Namespace: Namespace}}
	require.NoError(t, k8sClient.Create(ctx, sharing))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), sharing) })
	var page plexpush.ActivityPage
	now := time.Now()
	for i, id := range ids[:recPacketWatched] {
		at := now.Add(-time.Duration(24*(recPacketWatched-i)) * time.Hour).Unix()
		ten := 10.0
		page.Views = append(page.Views, plexpush.ActivityView{
			ID: int64(i + 1), Account: recOwnerAccount, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie,
			Season: -1, Episode: -1, ViewedAt: at,
		})
		page.Settings = append(page.Settings, plexpush.ActivitySetting{
			Account: recOwnerAccount, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
			Rating: &ten, RatedAt: at, Duration: 6_000_000, ViewCount: 1, LastViewedAt: at, ChangedAt: at,
		})
	}
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", page, nil)

	waitFor(t, ctx, 12*time.Minute, "the library has a model", func(ctx context.Context) (bool, error) {
		_, body, err := store.Get(ctx, train.ModelObject("Movies"))
		if err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return true, body.Close()
	})

	pc := &catalogv1alpha1.PlexCollection{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-packet"), Namespace: Namespace},
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: "Movies", ItemType: catalogv1alpha1.PlexItemMovie, Title: "Recommended for the owner",
			Recommended: &catalogv1alpha1.PlexRecommended{Limit: 20, Rows: 3},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, pc))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), pc) })

	listOf := func(ctx context.Context) (list.Record, bool) {
		rec, ok, err := list.Read(ctx, lists, recOwnerAccount, "Movies")
		return rec, err == nil && ok && rec.Model != ""
	}
	picksOf := func(ctx context.Context) (recommend.Picks, bool) {
		var live catalogv1alpha1.PlexCollection
		if k8sClient.Get(ctx, client.ObjectKeyFromObject(pc), &live) != nil {
			return recommend.Picks{}, false
		}
		if _, err := bus.KV(events.BucketRecommend).Get(ctx, string(live.UID)); err != nil {
			return recommend.Picks{}, false
		}
		return readPicks(ctx, t, bus, string(live.UID)), true
	}
	// inOrder says the picks stand in the order of entries.
	inOrder := func(picks []recommend.Pick, ids []string) bool {
		last := -1
		for _, p := range picks {
			i := slices.Index(ids, recommend.TitleID(p.Kind, p.TmdbID))
			if i <= last {
				return false
			}
			last = i
		}
		return true
	}

	// ---- the fixed reply ----
	var picks recommend.Picks
	var rec list.Record
	var answer packet.Answer
	waitFor(t, ctx, 8*time.Minute, "the picks stand as the answer orders them", func(ctx context.Context) (bool, error) {
		a, ok, err := packet.Read(ctx, lists, recOwnerAccount, "Movies")
		if err != nil || !ok || a.Digest == "" {
			return false, nil //nolint:nilerr // keep polling
		}
		l, lok := listOf(ctx)
		p, pok := picksOf(ctx)
		answer, rec, picks = a, l, p
		return lok && pok && slices.ContainsFunc(p.Picks, func(pk recommend.Pick) bool { return pk.Source == "turn" }), nil
	})
	ordered, _ := packet.Apply(rec.Entries, answer.Titles, func(id string) string {
		kind, tmdb, ok := recommend.ParseTitleID(id)
		if !ok {
			return ""
		}
		e, err := bus.KV(events.BucketRecommendCatalog).Get(ctx, recommend.CatalogKey(kind, tmdb))
		if err != nil {
			return ""
		}
		var title recommend.Title
		require.NoError(t, json.Unmarshal(e.Value, &title))
		return title.Franchise
	})
	var want, engine []string
	for _, e := range ordered {
		want = append(want, e.ID)
	}
	for _, e := range rec.Entries {
		engine = append(engine, e.ID)
	}
	assert.True(t, inOrder(picks.Picks, want), "the picks are not in the answer's order")
	for _, p := range picks.Picks {
		assert.LessOrEqual(t, max(p.Moved, -p.Moved), packet.MaxMove, "%s moved past the limit", p.Title)
		assert.NotEqual(t, engine[1], recommend.TitleID(p.Kind, p.TmdbID), "the dropped title is on the shelf")
	}
	var asked []llmstub.Entry
	stubDo(ctx, t, http.MethodGet, llmURL+"/_stub/requests", nil, &asked)
	assert.True(t, slices.ContainsFunc(asked, func(e llmstub.Entry) bool { return e.SchemaName == packet.SchemaName && len(e.Tools) == 0 }))

	// ---- a broken reply ----
	// The collection now names a model the stub answers badly; the standing
	// answer goes, so that the thirty minutes do not hold the next ask.
	require.NoError(t, lists.Delete(ctx, packet.Key(recOwnerAccount, "Movies")))
	var live catalogv1alpha1.PlexCollection
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(pc), &live))
	patch := client.MergeFrom(live.DeepCopy())
	live.Spec.Recommended.Model = llmstub.BrokenModel
	require.NoError(t, k8sClient.Patch(ctx, &live, patch))
	waitFor(t, ctx, 8*time.Minute, "the broken model was asked and the engine's order stands", func(ctx context.Context) (bool, error) {
		a, ok, err := packet.Read(ctx, lists, recOwnerAccount, "Movies")
		if err != nil || !ok || a.Asked.IsZero() {
			return false, nil //nolint:nilerr // keep polling
		}
		require.Empty(t, a.Digest, "a broken reply is no answer")
		l, lok := listOf(ctx)
		p, pok := picksOf(ctx)
		if !lok || !pok || len(p.Picks) == 0 {
			return false, nil
		}
		var ids []string
		for _, e := range l.Entries {
			ids = append(ids, e.ID)
		}
		return !slices.ContainsFunc(p.Picks, func(pk recommend.Pick) bool { return pk.Source == "turn" }) && inOrder(p.Picks, ids), nil
	})
}
