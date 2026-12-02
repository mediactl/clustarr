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

package manager_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/dlindex"
	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// noIndexer takes the cache's field indexes and keeps none: the registry
// alone is what the test needs.
type noIndexer struct{}

func (noIndexer) IndexField(context.Context, client.Object, string, client.IndexerFunc) error {
	return nil
}

// TestInFlightKeysAreNamedByTheStart (the ADR-0025 batch, D2): a resumed
// start names every key with work in flight -- a MediaFile transcoding,
// fetching subtitles or grafting; an item downloading, searching or
// waiting for a transfer slot; a Movie searching; a Series searching a
// season -- and none that is settled. The library kinds' are read from the
// store (key reads and the leader's index rows, built by the real
// indexer from the extractors the manager registers); the custom
// resources' from the cache.
func TestInFlightKeysAreNamedByTheStart(t *testing.T) {
	ctx := t.Context()
	st := librarytest.Start(t).Store(t, nil)
	scheme := k8s.MustNewScheme()
	inner := fake.NewClientBuilder().WithScheme(scheme).Build()
	c := readwrite.NewClient(inner, st, false, k8s.DefaultFieldOwner)
	const ns = "media"
	now := metav1.NewTime(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC))
	inflight := catalogac.Dispatch().WithSeq(1).WithDispatchedAt(now)

	file := func(name string, status *catalogac.MediaFileStatusApplyConfiguration) {
		t.Helper()
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"},
				Path:     "/data/movies/Heat (1995)/" + name + ".mkv",
			},
		}))
		if status != nil {
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(name, ns).WithStatus(status))
			require.NoError(t, err)
		}
	}
	file("transcoding", catalogac.MediaFileStatus().WithTranscode(catalogac.TranscodeState().WithPhase(catalogv1alpha1.TranscodePhaseRunning)))
	file("transcoded", catalogac.MediaFileStatus().WithTranscode(catalogac.TranscodeState().WithPhase(catalogv1alpha1.TranscodePhaseSucceeded)))
	file("fetching", catalogac.MediaFileStatus().WithSubtitles(catalogac.SubtitlesStatus().WithPhase(catalogv1alpha1.SubtitlesPhaseSearching).WithCutoffMet(false)))
	file("wanting", catalogac.MediaFileStatus().WithSubtitles(catalogac.SubtitlesStatus().WithPhase(catalogv1alpha1.SubtitlesPhaseWanted).WithCutoffMet(false)))
	file("grafting", catalogac.MediaFileStatus().WithGraft(catalogac.GraftState().WithPhase(catalogv1alpha1.GraftPhaseRunning)))
	file("settled", nil)

	episode := func(name string, status *catalogac.EpisodeStatusApplyConfiguration) {
		t.Helper()
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: int32(len(name)), Monitored: ptr.To(true)},
		}))
		if status != nil {
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogGrab, catalogac.Episode(name, ns).WithStatus(status))
			require.NoError(t, err)
		}
	}
	episode("downloading", catalogac.EpisodeStatus().WithDownloadPhase(commonv1.DownloadPhaseDownloading))
	episode("imported", catalogac.EpisodeStatus().WithDownloadPhase(commonv1.DownloadPhaseImported))
	episode("searching", catalogac.EpisodeStatus().WithSearchDispatch(inflight))
	episode("idle", nil)

	require.NoError(t, c.Create(ctx, &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "slotless"},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "boc", Monitored: ptr.To(true)},
	}))
	// A grab waiting for a transfer slot on its client (dlindex.WaitsForSlot),
	// written as catalog-grab renders an entry (itempass.EntryAC).
	waiting := catalogv1alpha1.DownloadEntry{
		ID: "g1", UID: "u-g1", Client: "usenet", Phase: commonv1.DownloadPhasePending,
		Release:   catalogv1alpha1.DownloadRelease{Title: "Music Has the Right to Children", Protocol: commonv1.ProtocolUsenet},
		Source:    commonv1.DownloadSource{NZBURL: ptr.To("https://indexer.invalid/get/1")},
		GrabbedBy: commonv1.GrabSourceSearch, GrabbedAt: now,
		Dispatch: catalogv1alpha1.Dispatch{Seq: 1, DispatchedAt: now, Delivery: &catalogv1alpha1.DeliveryState{
			State: catalogv1alpha1.DeliveryWaiting, Reason: catalogv1alpha1.DeliveryReasonNoSlot,
		}},
	}
	require.True(t, dlindex.WaitsForSlot(&waiting), "setup: the entry waits for a slot")
	_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogGrab, catalogac.Album("slotless", ns).WithStatus(
		catalogac.AlbumStatus().WithDownloads(itempass.EntryAC(&waiting))))
	require.NoError(t, err)

	// The leader's indexer builds the index rows from the extractors the
	// manager registers on the library kinds.
	reg := &libindex.Registry{}
	schemas := st.Schemas()
	idx := libindex.Registering(noIndexer{}, scheme, func(gvk schema.GroupVersionKind) bool { return schemas.For(gvk) != nil }, reg)
	require.NoError(t, remediation.RegisterIndexes(ctx, idx))
	ix := &libindex.Indexer{Store: st, Scheme: scheme, Registry: reg, Poll: 50 * time.Millisecond}
	ixCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- ix.Start(ixCtx) }()
	t.Cleanup(func() { stop(); <-done })
	for _, kind := range []string{"Episode", "Album", "Book", "Audiobook", "Issue"} {
		select {
		case <-ix.Ready(catalogv1alpha1.GroupVersion.WithKind(kind)):
		case <-time.After(30 * time.Second):
			t.Fatalf("the %s indexes were never built", kind)
		}
	}

	// The custom resources, from the cache.
	movie := func(name string, d *catalogv1alpha1.Dispatch) client.Object {
		return &catalogv1alpha1.Movie{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Status: catalogv1alpha1.MovieStatus{SearchDispatch: d}}
	}
	cache := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		movie("searching-movie", &catalogv1alpha1.Dispatch{Seq: 2, AnsweredSeq: 1}),
		movie("answered-movie", &catalogv1alpha1.Dispatch{Seq: 2, AnsweredSeq: 2}),
		&catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "show"}, Status: catalogv1alpha1.SeriesStatus{
			SeasonSearch: &catalogv1alpha1.SeasonSearchState{Dispatch: &catalogv1alpha1.Dispatch{Seq: 1}},
		}},
	).Build()

	reader, ok := remediationmanager.StoreStart(&readwrite.Progress{DB: st.DB()}, st).(remediation.InflightReader)
	require.True(t, ok, "the store's start reader reads in-flight keys")
	keys, err := remediation.InflightKeys(ctx, reader, cache)
	require.NoError(t, err)
	key := func(kind remediation.KeyKind, name string) remediation.Key {
		return remediation.Key{Kind: kind, Namespace: ns, Name: name}
	}
	assert.ElementsMatch(t, []remediation.Key{
		key(remediation.KindMediaFile, "transcoding"), key(remediation.KindMediaFile, "fetching"), key(remediation.KindMediaFile, "grafting"),
		key(remediation.KindEpisode, "downloading"), key(remediation.KindEpisode, "searching"),
		key(remediation.KindAlbum, "slotless"),
		key(remediation.KindMovie, "searching-movie"), key(remediation.KindSeries, "show"),
	}, keys, "every in-flight key, and no settled one")
}
