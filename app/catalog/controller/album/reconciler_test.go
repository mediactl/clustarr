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

package album_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	k8sevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/album"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/catalog/controller/lookuphold"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/test/librarytest"
)

func init() {
	ctrl.SetLogger(logging.LogrBridge(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))))
}

func newTestConfig(t *testing.T) *rest.Config {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{"../../../../config/crd/bases"},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, env.Stop())
	})
	return cfg
}

func newBareTestClient(t *testing.T) client.Client {
	t.Helper()
	cfg := newTestConfig(t)
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	return c
}

// startCacheOnly starts a real ctrl.Manager's cache (so the MediaFile index
// syncTracks-adjacent code paths need works) WITHOUT wiring an
// album.Reconciler's watches to it. Mirrors artist_test.startCacheOnly. The
// indexes are the remediation loop's own (mfindex and every item kind's),
// registered as the loop registers them.
func startCacheOnly(t *testing.T, ctx context.Context, cfg *rest.Config) client.Client {
	t.Helper()
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)
	require.NoError(t, remediation.RegisterIndexes(ctx, mgr.GetFieldIndexer()))

	go func() { _ = mgr.Start(ctx) }()
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))
	return mgr.GetClient()
}

func testNamespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func testRootFolder(ns, name, path string) *catalogv1alpha1.RootFolder {
	return &catalogv1alpha1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1alpha1.RootFolderSpec{Path: path, Kind: catalogv1alpha1.RootFolderKindMusic},
	}
}

func testArtist(ns, name, mbid, rootFolder string) *catalogv1alpha1.Artist {
	return &catalogv1alpha1.Artist{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: catalogv1alpha1.ArtistSpec{
			MusicBrainzID: mbid, QualityProfileRef: "none", RootFolderRef: rootFolder,
		},
	}
}

type fakePublisher struct{ err error }

func (f fakePublisher) Publish(_ context.Context, _ string, _ *events.Envelope, _ ...events.PublishOption) (events.Receipt, error) {
	if f.err != nil {
		return events.Receipt{}, f.err
	}
	return events.Receipt{}, nil
}

// fakeAlbumLookupRPC implements the SINGLE-release-group lookup half of the
// reconciler's bus.Request (the existing rpc.catalog.metadata.lookup
// path Registry.Lookup(kind=album) already serves -- no new RPC verb, see
// this package's doc.go): Kind=MediaKindAlbum,
// IDs={mb-release-group: <ReleaseGroupID>}, Result a single JSON
// pkgmetadata.Album.
type fakeAlbumLookupRPC struct {
	album *pkgmetadata.Album
	err   error
	// gateway is an in-body failure the gateway answers with, busy its
	// limiter's refusal (schema.MetadataResponse.Busy).
	gateway string
	busy    bool
}

func (f fakeAlbumLookupRPC) Request(_ context.Context, _ string, _, out any) error {
	if f.err != nil {
		return f.err
	}
	resp, ok := out.(*schema.MetadataResponse)
	if !ok {
		panic("unexpected out type")
	}
	resp.Kind = commonv1.MediaKindAlbum
	if f.gateway != "" {
		resp.Error, resp.Busy = f.gateway, f.busy
		return nil
	}
	if f.album != nil {
		b, err := json.Marshal(f.album)
		if err != nil {
			return err
		}
		resp.Result = b
	}
	return nil
}

type combinedBus struct {
	events.Publisher
	requester interface {
		Request(ctx context.Context, subject string, in, out any) error
	}
}

func (c combinedBus) Request(ctx context.Context, subject string, in, out any) error {
	return c.requester.Request(ctx, subject, in, out)
}

func managedStatusFieldPaths(entries []metav1.ManagedFieldsEntry, manager string) map[string]any {
	for _, e := range entries {
		if e.Manager == manager && e.Subresource == "status" && e.FieldsV1 != nil {
			var m map[string]any
			if err := json.Unmarshal(e.FieldsV1.GetRawBytes(), &m); err == nil {
				return m
			}
		}
	}
	return nil
}

func statusFieldNames(fields map[string]any) map[string]bool {
	out := map[string]bool{}
	status, ok := fields["f:status"].(map[string]any)
	if !ok {
		return out
	}
	for k := range status {
		if k == "." {
			continue
		}
		out[k[2:]] = true // strip "f:"
	}
	return out
}

func createSteadyArtist(t *testing.T, ctx context.Context, c client.Client, ns, name, mbid, rootFolder string) {
	t.Helper()
	a := testArtist(ns, name, mbid, rootFolder)
	require.NoError(t, c.Create(ctx, a))
	metaAC := catalogac.Artist(a.Name, a.Namespace).WithStatus(catalogac.ArtistStatus().
		WithMetadata(catalogac.ArtistMetadata().WithName(name).WithRefreshedAt(metav1.Now())).
		WithPath("/data/media/music/" + name))
	_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
	require.NoError(t, err)
	// Artist.status.path is catalog's own field, not the metadata
	// gateway's, but nothing in this test package runs the real
	// artist.Reconciler -- seed it directly under k8s.ManagerCatalog so
	// this fixture matches what a real reconcile would have produced.
	pathAC := catalogac.Artist(a.Name, a.Namespace).WithStatus(catalogac.ArtistStatus().WithPath("/data/media/music/" + name))
	_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, pathAC)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		var got catalogv1alpha1.Artist
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &got); err != nil {
			return false
		}
		return got.Status.Metadata != nil && got.Status.Path != ""
	}, 5*time.Second, 10*time.Millisecond)
}

func TestAlbumReconcilerQueueFull(t *testing.T) {
	ctx := context.Background()
	c := newBareTestClient(t)
	require.NoError(t, c.Create(ctx, testNamespace("album-queuefull-ns")))

	alb := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "ok-computer", Namespace: "album-queuefull-ns"},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "radiohead", ReleaseGroupID: "b1392450-e5a3-37d1-83d3-b8b08ca6c4d9"},
	}
	require.NoError(t, c.Create(ctx, alb))

	r := &album.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
		Bus: combinedBus{Publisher: fakePublisher{err: events.ErrQueueFull}, requester: fakeAlbumLookupRPC{}},
	}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "album-queuefull-ns", Name: "ok-computer"}}
	res, err := r.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)
	assert.Equal(t, time.Minute, res.RequeueAfter)

	var got catalogv1alpha1.Album
	require.NoError(t, c.Get(ctx, req.NamespacedName, &got))
	cond := k8s.FindCondition(got.Status.Conditions, "QueueFull")
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)
	metaReady := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.AlbumConditionMetadataReady)
	assert.Nil(t, metaReady, "MetadataReady must be left untouched when the publish never happened")
}

func TestAlbumReconcilerArtistNotFound(t *testing.T) {
	ctx := context.Background()
	c := newBareTestClient(t)
	require.NoError(t, c.Create(ctx, testNamespace("album-noartist-ns")))

	alb := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "ok-computer", Namespace: "album-noartist-ns"},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "does-not-exist", ReleaseGroupID: "rg-1"},
	}
	require.NoError(t, c.Create(ctx, alb))

	metaAC := catalogac.Album(alb.Name, alb.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
		currentDocument().WithTitle("OK Computer").WithRefreshedAt(metav1.Now())))
	_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
	require.NoError(t, err)

	r := &album.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
		Bus: combinedBus{Publisher: fakePublisher{}, requester: fakeAlbumLookupRPC{}},
	}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "album-noartist-ns", Name: "ok-computer"}}
	res, err := r.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)
	assert.Equal(t, time.Minute, res.RequeueAfter)

	var got catalogv1alpha1.Album
	require.NoError(t, c.Get(ctx, req.NamespacedName, &got))
	cond := k8s.FindCondition(got.Status.Conditions, k8s.ConditionReady)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, "ArtistNotFound", cond.Reason)
}

func TestAlbumReconcilerNeverClaimsStatusMetadata(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("album-managedfields-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("album-managedfields-ns", "music-root", "/data/media/music")))
	createSteadyArtist(t, ctx, c, "album-managedfields-ns", "radiohead", "a74b1b7f-71a5-4011-9441-d0b5e4122711", "music-root")

	alb := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "ok-computer", Namespace: "album-managedfields-ns"},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "radiohead", ReleaseGroupID: "b1392450-e5a3-37d1-83d3-b8b08ca6c4d9"},
	}
	require.NoError(t, c.Create(ctx, alb))

	metaAC := catalogac.Album(alb.Name, alb.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
		currentDocument().WithTitle("OK Computer").WithReleaseDate(metav1.NewTime(time.Date(1997, 6, 16, 0, 0, 0, 0, time.UTC))).WithRefreshedAt(metav1.Now())))
	_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		var got catalogv1alpha1.Album
		if err := c.Get(ctx, types.NamespacedName{Namespace: alb.Namespace, Name: alb.Name}, &got); err != nil {
			return false
		}
		return got.Status.Metadata != nil
	}, 5*time.Second, 10*time.Millisecond)

	r := &album.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
		Bus: combinedBus{Publisher: fakePublisher{}, requester: fakeAlbumLookupRPC{}},
	}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: alb.Namespace, Name: alb.Name}}
	_, err = r.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)

	var got catalogv1alpha1.Album
	require.Eventually(t, func() bool {
		if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
			return false
		}
		return k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionReady)
	}, 5*time.Second, 10*time.Millisecond)

	fields := managedStatusFieldPaths(got.ManagedFields, "catalog")
	require.NotNil(t, fields, "no catalog/status entry in managedFields")
	names := statusFieldNames(fields)
	assert.True(t, names["path"], "catalog should own status.path")
	assert.True(t, names["phase"], "catalog should own status.phase")
	assert.False(t, names["metadata"], "catalog must never claim status.metadata -- that belongs to catalog-metadata")

	metaFields := managedStatusFieldPaths(got.ManagedFields, "catalog-metadata")
	require.NotNil(t, metaFields, "no catalog-metadata/status entry in managedFields")
	metaNames := statusFieldNames(metaFields)
	assert.True(t, metaNames["metadata"])
	assert.False(t, metaNames["path"], "catalog-metadata must never claim status.path")

	assert.Equal(t, "/data/media/music/radiohead/OK Computer (1997)", got.Status.Path,
		"the album segment joins onto the Artist's own resolved path, not a re-rendered artist segment")
}

func TestAlbumReconcilerBuildsTracksFromTheExistingSingleLookupRPC(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("album-tracks-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("album-tracks-ns", "music-root", "/data/media/music")))
	createSteadyArtist(t, ctx, c, "album-tracks-ns", "radiohead", "a74b1b7f-71a5-4011-9441-d0b5e4122711", "music-root")

	alb := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "ok-computer", Namespace: "album-tracks-ns"},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "radiohead", ReleaseGroupID: "b1392450-e5a3-37d1-83d3-b8b08ca6c4d9"},
	}
	require.NoError(t, c.Create(ctx, alb))
	metaAC := catalogac.Album(alb.Name, alb.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
		currentDocument().WithTitle("OK Computer").WithRefreshedAt(metav1.Now())))
	_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		var got catalogv1alpha1.Album
		if err := c.Get(ctx, types.NamespacedName{Namespace: alb.Namespace, Name: alb.Name}, &got); err != nil {
			return false
		}
		return got.Status.Metadata != nil
	}, 5*time.Second, 10*time.Millisecond)

	fetched := &pkgmetadata.Album{
		IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBReleaseGroup: "b1392450-e5a3-37d1-83d3-b8b08ca6c4d9"},
		Releases: []pkgmetadata.AlbumRelease{{
			IDs:    pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRelease: "rel-1"},
			Status: "Official",
			Media: []pkgmetadata.Medium{{Position: 1, Tracks: []pkgmetadata.Track{
				{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRecording: "rec-1"}, Title: "Airbag", Position: 1},
				{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRecording: "rec-2"}, Title: "Paranoid Android", Position: 2},
			}}},
		}},
	}
	r := &album.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
		Bus: combinedBus{Publisher: fakePublisher{}, requester: fakeAlbumLookupRPC{album: fetched}},
	}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: alb.Namespace, Name: alb.Name}}
	_, err = r.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)

	var got catalogv1alpha1.Album
	require.Eventually(t, func() bool {
		if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
			return false
		}
		return len(got.Status.Tracks) > 0
	}, 5*time.Second, 10*time.Millisecond, "the track-listing RPC sync never landed status.tracks")

	require.Len(t, got.Status.Tracks, 2)
	assert.Equal(t, "rec-1", got.Status.Tracks[0].RecordingID)
	assert.Equal(t, "Airbag", got.Status.Tracks[0].Title)
	assert.EqualValues(t, 0, got.Status.TrackFileCount, "no track has an imported file yet")
	assert.False(t, k8s.IsConditionTrue(got.Status.Conditions, catalogv1alpha1.AlbumConditionInvalid))
	assert.True(t, k8s.IsConditionTrue(got.Status.Conditions, "TracksSynced"))
}

// countingLookupRPC is fakeAlbumLookupRPC that counts its calls and can
// be switched from failing to answering.
type countingLookupRPC struct {
	calls atomic.Int32
	album *pkgmetadata.Album
	err   error
}

func (f *countingLookupRPC) Request(ctx context.Context, subject string, in, out any) error {
	f.calls.Add(1)
	return fakeAlbumLookupRPC{album: f.album, err: f.err}.Request(ctx, subject, in, out)
}

// A failed track listing holds the Album's next lookup back: a pass the
// loop runs before the hold ends -- any wake, not only the requeue --
// reports the failure again without asking the gateway, and requeues for
// the hold's end. Fresh metadata lifts the hold (talos, 2026-11-15: every
// pass of 1,082 Albums asked again 30 s after a failure, and the gateway's
// MusicBrainz allowance went to answers no one waited for).
func TestAFailedTrackListingHoldsTheAlbumsNextLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	const ns, rg = "album-hold-ns", "22f0c3da-122b-475b-94f8-4123a0a9c4fa"
	require.NoError(t, c.Create(ctx, testNamespace(ns)))
	require.NoError(t, c.Create(ctx, testRootFolder(ns, "music-root", "/data/media/music")))
	createSteadyArtist(t, ctx, c, ns, "berner", "a74b1b7f-71a5-4011-9441-d0b5e4122711", "music-root")

	alb := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "border-wars", Namespace: ns},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "berner", ReleaseGroupID: rg},
	}
	require.NoError(t, c.Create(ctx, alb))
	key := types.NamespacedName{Namespace: ns, Name: alb.Name}
	refresh := func(at time.Time) {
		t.Helper()
		metaAC := catalogac.Album(alb.Name, alb.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
			currentDocument().WithTitle("Border Wars").WithRefreshedAt(metav1.NewTime(at))))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Album
			return c.Get(ctx, key, &got) == nil && got.Status.Metadata != nil &&
				got.Status.Metadata.RefreshedAt.Time.Equal(at)
		}, 5*time.Second, 10*time.Millisecond)
	}
	refresh(time.Now().Add(-time.Hour).Truncate(time.Second))

	rpc := &countingLookupRPC{err: errors.New("metadata gateway: rate: Wait(n=1) would exceed context deadline")}
	r := &album.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(100),
		Bus:      combinedBus{Publisher: fakePublisher{}, requester: rpc},
		Releases: album.NewReleaseCache(0),
	}
	tracksSynced := func() *metav1.Condition {
		var got catalogv1alpha1.Album
		if c.Get(ctx, key, &got) != nil {
			return nil
		}
		return k8s.FindCondition(got.Status.Conditions, "TracksSynced")
	}

	res, err := r.ReconcileItem(ctx, key)
	require.NoError(t, err)
	require.EqualValues(t, 1, rpc.calls.Load())
	assert.GreaterOrEqual(t, res.RequeueAfter, album.LookupRetryMin/2-time.Second)
	assert.LessOrEqual(t, res.RequeueAfter, album.LookupRetryMin)
	require.Eventually(t, func() bool {
		cond := tracksSynced()
		return cond != nil && cond.Status == metav1.ConditionFalse && cond.Reason == "RPCError"
	}, 5*time.Second, 10*time.Millisecond)
	failed := tracksSynced()

	res, err = r.ReconcileItem(ctx, key)
	require.NoError(t, err)
	assert.EqualValues(t, 1, rpc.calls.Load(), "a pass inside the hold does not ask the gateway")
	assert.Positive(t, res.RequeueAfter)
	assert.LessOrEqual(t, res.RequeueAfter, album.LookupRetryMin, "it requeues for the hold's end")
	held := tracksSynced()
	require.NotNil(t, held)
	assert.Equal(t, failed.Reason, held.Reason, "the failure is reported again")
	assert.Equal(t, failed.Message, held.Message)

	// The gateway's refresh caches the document the lookup is answered
	// from, so fresh metadata asks at once.
	rpc.err, rpc.album = nil, &pkgmetadata.Album{
		IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBReleaseGroup: rg},
		Releases: []pkgmetadata.AlbumRelease{{
			IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRelease: "7e867e68-9598-466b-8148-6e05422407f7"}, Status: "Official",
			Media: []pkgmetadata.Medium{{Position: 1, Tracks: []pkgmetadata.Track{
				{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRecording: "a22ed7aa-0765-4855-958e-bd84b493813e"}, Title: "Thank You", Position: 2, MediumNumber: 1},
			}}},
		}},
	}
	refresh(time.Now().Truncate(time.Second))
	res, err = r.ReconcileItem(ctx, key)
	require.NoError(t, err)
	assert.EqualValues(t, 2, rpc.calls.Load(), "fresh metadata is not held")
	ttl := pkgmetadata.RefreshTTL(commonv1.MediaKindAlbum, pkgmetadata.RefreshStateActive, time.Now())
	assert.Greater(t, res.RequeueAfter, ttl-time.Minute, "owed again only when its document comes due")
	assert.Less(t, res.RequeueAfter, ttl+ttl/16)
	require.Eventually(t, func() bool {
		cond := tracksSynced()
		return cond != nil && cond.Status == metav1.ConditionTrue
	}, 5*time.Second, 10*time.Millisecond)
}

func TestAlbumReconcilerTransientFailuresPreserveSteadyState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("album-transient-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("album-transient-ns", "music-root", "/data/media/music")))
	createSteadyArtist(t, ctx, c, "album-transient-ns", "radiohead", "a74b1b7f-71a5-4011-9441-d0b5e4122711", "music-root")

	driveToReady := func(t *testing.T, name string) reconcile.Request {
		t.Helper()
		alb := &catalogv1alpha1.Album{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "album-transient-ns"},
			Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "radiohead", ReleaseGroupID: "rg-" + name},
		}
		require.NoError(t, c.Create(ctx, alb))
		metaAC := catalogac.Album(alb.Name, alb.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
			currentDocument().WithTitle("Steady State").WithRefreshedAt(metav1.Now())))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Album
			if err := c.Get(ctx, types.NamespacedName{Namespace: "album-transient-ns", Name: name}, &got); err != nil {
				return false
			}
			return got.Status.Metadata != nil
		}, 5*time.Second, 10*time.Millisecond)

		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "album-transient-ns", Name: name}}
		r := &album.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: combinedBus{Publisher: fakePublisher{}, requester: fakeAlbumLookupRPC{}}}
		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		var got catalogv1alpha1.Album
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
				return false
			}
			return got.Status.Path != ""
		}, 5*time.Second, 10*time.Millisecond, "setup: album never resolved its path")
		require.True(t, k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionReady))
		return req
	}

	t.Run("QueueFull on a stale-metadata publish does not release the steady state", func(t *testing.T) {
		req := driveToReady(t, "queuefull-steady")

		var before catalogv1alpha1.Album
		require.NoError(t, c.Get(ctx, req.NamespacedName, &before))

		oldRefresh := metav1.NewTime(time.Now().Add(-10 * 24 * time.Hour))
		staleAC := catalogac.Album(before.Name, before.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
			currentDocument().WithTitle("Steady State").WithRefreshedAt(oldRefresh)))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, staleAC)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Album
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil || got.Status.Metadata == nil {
				return false
			}
			return got.Status.Metadata.RefreshedAt.Time.Before(time.Now().Add(-5 * 24 * time.Hour))
		}, 5*time.Second, 10*time.Millisecond)

		r2 := &album.Reconciler{
			Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: fakePublisher{err: events.ErrQueueFull}, requester: fakeAlbumLookupRPC{}},
		}
		res, err := r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		assert.Equal(t, time.Minute, res.RequeueAfter)

		var after catalogv1alpha1.Album
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &after); err != nil {
				return false
			}
			cond := k8s.FindCondition(after.Status.Conditions, "QueueFull")
			return cond != nil && cond.Status == metav1.ConditionTrue
		}, 5*time.Second, 10*time.Millisecond)

		assert.Equal(t, before.Status.Path, after.Status.Path, "QueueFull must not release Path")
		assert.Equal(t, before.Status.Phase, after.Status.Phase, "QueueFull must not release Phase")
	})

	t.Run("ArtistNotFound does not release the steady state", func(t *testing.T) {
		// AlbumSpec.ArtistRef is immutable (its own CEL rule), so this
		// scenario cannot reuse driveToReady's shared "radiohead" artist --
		// mutating spec.artistRef on an existing Album is rejected outright
		// by the apiserver. Give this sub-test its own throwaway Artist
		// instead, drive an Album against it, then delete the ARTIST (not
		// the Album, and not the immutable ref) to force the NotFound this
		// scenario needs. The Album carries no ownerReference to this
		// Artist (it was created directly by this test, not by the real
		// artist.Reconciler's fan-out), so deleting the Artist does not
		// cascade-delete it.
		createSteadyArtist(t, ctx, c, "album-transient-ns", "the-throwaway-artist", "mbid-throwaway", "music-root")
		alb := &catalogv1alpha1.Album{
			ObjectMeta: metav1.ObjectMeta{Name: "noartist-steady", Namespace: "album-transient-ns"},
			Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "the-throwaway-artist", ReleaseGroupID: "rg-noartist-steady"},
		}
		require.NoError(t, c.Create(ctx, alb))
		metaAC := catalogac.Album(alb.Name, alb.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
			currentDocument().WithTitle("Steady State").WithRefreshedAt(metav1.Now())))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Album
			if err := c.Get(ctx, types.NamespacedName{Namespace: "album-transient-ns", Name: "noartist-steady"}, &got); err != nil {
				return false
			}
			return got.Status.Metadata != nil
		}, 5*time.Second, 10*time.Millisecond)

		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "album-transient-ns", Name: "noartist-steady"}}
		r := &album.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: combinedBus{Publisher: fakePublisher{}, requester: fakeAlbumLookupRPC{}}}
		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		var before catalogv1alpha1.Album
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &before); err != nil {
				return false
			}
			return before.Status.Path != ""
		}, 5*time.Second, 10*time.Millisecond, "setup: album never resolved its path")
		require.True(t, k8s.IsConditionTrue(before.Status.Conditions, k8s.ConditionReady))

		var throwawayArtist catalogv1alpha1.Artist
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "album-transient-ns", Name: "the-throwaway-artist"}, &throwawayArtist))
		require.NoError(t, c.Delete(ctx, &throwawayArtist))
		require.Eventually(t, func() bool {
			return apierrors.IsNotFound(c.Get(ctx, types.NamespacedName{Namespace: "album-transient-ns", Name: "the-throwaway-artist"}, &catalogv1alpha1.Artist{}))
		}, 5*time.Second, 10*time.Millisecond)

		r2 := &album.Reconciler{
			Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: fakePublisher{}, requester: fakeAlbumLookupRPC{}},
		}
		res, err := r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		assert.Equal(t, time.Minute, res.RequeueAfter)

		var after catalogv1alpha1.Album
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &after); err != nil {
				return false
			}
			cond := k8s.FindCondition(after.Status.Conditions, k8s.ConditionReady)
			return cond != nil && cond.Reason == "ArtistNotFound"
		}, 5*time.Second, 10*time.Millisecond)

		assert.Equal(t, before.Status.Path, after.Status.Path, "ArtistNotFound must not release Path")
		assert.Equal(t, before.Status.Phase, after.Status.Phase, "ArtistNotFound must not release Phase")
	})
}

// fieldsUnder walks a managedFields FieldsV1 document down path (each
// element without its "f:" prefix) and returns the leaf names below it.
func fieldsUnder(fields map[string]any, path ...string) map[string]bool {
	cur := fields
	for _, p := range path {
		next, ok := cur["f:"+p].(map[string]any)
		if !ok {
			return map[string]bool{}
		}
		cur = next
	}
	out := map[string]bool{}
	for k := range cur {
		if k != "." {
			out[strings.TrimPrefix(k, "f:")] = true
		}
	}
	return out
}

// TestAlbumReconcilerSelectsAReleaseAndAttributesTracks drives the release
// selection and per-track attribution end to end against a real apiserver,
// then acts on the Album in that steady state: the gateway re-applying its
// metadata, a transient RPC failure, and a profile no release passes.
func TestAlbumReconcilerSelectsAReleaseAndAttributesTracks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	const ns = "album-select-ns"
	require.NoError(t, c.Create(ctx, testNamespace(ns)))
	require.NoError(t, c.Create(ctx, testRootFolder(ns, "music-root", "/data/media/music")))
	createSteadyArtist(t, ctx, c, ns, "radiohead", "a74b1b7f-71a5-4011-9441-d0b5e4122711", "music-root")

	alb := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "ok-computer", Namespace: ns},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "radiohead", ReleaseGroupID: "b1392450-e5a3-37d1-83d3-b8b08ca6c4d9"},
	}
	require.NoError(t, c.Create(ctx, alb))
	gatewayApply := func(title string) {
		t.Helper()
		metaAC := catalogac.Album(alb.Name, alb.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
			currentDocument().WithTitle(title).WithRefreshedAt(metav1.Now())))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
		require.NoError(t, err)
	}
	gatewayApply("OK Computer")

	mf := &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "ok-computer-paranoid-android", Namespace: ns},
		Spec: catalogv1alpha1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindAlbum, Name: alb.Name, Track: "rec-2"},
			Path:     "/data/media/music/radiohead/OK Computer (1997)/02 - Paranoid Android.flac",
			Quality:  commonv1.Quality{Name: "FLAC"},
		},
	}
	require.NoError(t, c.Create(ctx, mf))
	key := types.NamespacedName{Namespace: ns, Name: alb.Name}
	require.Eventually(t, func() bool {
		var got catalogv1alpha1.Album
		var mfs catalogv1alpha1.MediaFileList
		return c.Get(ctx, key, &got) == nil && got.Status.Metadata != nil &&
			c.List(ctx, &mfs, client.InNamespace(ns)) == nil && len(mfs.Items) == 1
	}, 5*time.Second, 10*time.Millisecond, "setup: the cache never observed the Album and its MediaFile")

	track := func(rec, title string, pos int32) pkgmetadata.Track {
		return pkgmetadata.Track{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRecording: rec}, Title: title, Position: pos}
	}
	fetched := &pkgmetadata.Album{
		IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBReleaseGroup: alb.Spec.ReleaseGroupID},
		Releases: []pkgmetadata.AlbumRelease{
			{
				// More tracks, but a promo: the Artist's default profile
				// accepts official releases only.
				IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRelease: "promo"}, Status: "Promotion", TrackCount: 3,
				Media: []pkgmetadata.Medium{{Position: 1, Tracks: []pkgmetadata.Track{
					track("rec-1", "Airbag", 1), track("rec-2", "Paranoid Android", 2), track("rec-3", "Bonus", 3),
				}}},
			},
			{
				IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRelease: "official"}, Status: "Official", TrackCount: 2,
				Media: []pkgmetadata.Medium{{Position: 1, Tracks: []pkgmetadata.Track{
					track("rec-1", "Airbag", 1), track("rec-2", "Paranoid Android", 2),
				}}},
			},
		},
	}
	reconcileWith := func(rpc fakeAlbumLookupRPC) {
		t.Helper()
		r := &album.Reconciler{
			Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: fakePublisher{}, requester: rpc},
		}
		_, err := r.ReconcileItem(ctx, key)
		require.NoError(t, err)
	}

	reconcileWith(fakeAlbumLookupRPC{album: fetched})
	var got catalogv1alpha1.Album
	require.Eventually(t, func() bool {
		return c.Get(ctx, key, &got) == nil && got.Status.Metadata != nil && got.Status.Metadata.SelectedReleaseID != ""
	}, 5*time.Second, 10*time.Millisecond, "selectedReleaseID was never written")
	assert.Equal(t, "official", got.Status.Metadata.SelectedReleaseID)
	assert.Equal(t, "OK Computer", got.Status.Metadata.Title, "the gateway's leaves are untouched")
	require.Len(t, got.Status.Tracks, 2)
	assert.Nil(t, got.Status.Tracks[0].FileRef, "Airbag has no file")
	require.NotNil(t, got.Status.Tracks[1].FileRef)
	assert.Equal(t, mf.Name, *got.Status.Tracks[1].FileRef, "the MediaFile addressing recording rec-2 is that track's file")
	assert.EqualValues(t, 1, got.Status.TrackFileCount)
	cond := k8s.FindCondition(got.Status.Conditions, "TracksSynced")
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)
	assert.Equal(t, string(album.SelectionBest), cond.Reason)

	// Ownership, leaf by leaf: catalog owns selectedReleaseID and nothing
	// else under status.metadata; the gateway owns the rest and not it.
	mine := fieldsUnder(managedStatusFieldPaths(got.ManagedFields, "catalog"), "status", "metadata")
	assert.Equal(t, map[string]bool{"selectedReleaseID": true}, mine)
	theirs := fieldsUnder(managedStatusFieldPaths(got.ManagedFields, "catalog-metadata"), "status", "metadata")
	assert.True(t, theirs["title"])
	assert.False(t, theirs["selectedReleaseID"], "the gateway must not co-own selectedReleaseID")

	// The gateway re-applying its own complete set must not release it.
	gatewayApply("OK Computer (Remastered)")
	require.Eventually(t, func() bool {
		return c.Get(ctx, key, &got) == nil && got.Status.Metadata.Title == "OK Computer (Remastered)"
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, "official", got.Status.Metadata.SelectedReleaseID, "a gateway apply released selectedReleaseID")

	// An RPC failure in this steady state keeps the listing, the
	// attribution and the selection, whether it is kept or reported.
	reconcileWith(fakeAlbumLookupRPC{album: fetched}) // the new title's path
	var steady catalogv1alpha1.Album
	require.Eventually(t, func() bool {
		return c.Get(ctx, key, &steady) == nil && strings.HasSuffix(steady.Status.Path, "(Remastered)")
	}, 5*time.Second, 10*time.Millisecond)
	// One failed refresh of a synced listing is a hiccup and writes
	// nothing; the third in a row is a failure that persists, and is
	// reported (rollup.KeptOverFailure; the architect, 2026-12-02). One
	// reconciler counts them, each asked once the hold before it has ended.
	failing := &album.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
		Bus: combinedBus{Publisher: fakePublisher{}, requester: fakeAlbumLookupRPC{err: errors.New("nats: timeout")}},
	}
	blipAt := time.Now().UTC()
	for n := 1; n <= lookuphold.Persistent; n++ {
		p := &itempass.Pass{Now: blipAt.Add(time.Duration(n) * 2 * time.Hour)}
		_, err := failing.ReconcileItem(itempass.With(ctx, p), key)
		require.NoError(t, err)
		assert.Equal(t, n == lookuphold.Persistent, p.Wrote(), "failure %d in a row", n)
	}
	require.Eventually(t, func() bool {
		if c.Get(ctx, key, &got) != nil {
			return false
		}
		cond := k8s.FindCondition(got.Status.Conditions, "TracksSynced")
		return cond != nil && cond.Reason == "RPCError"
	}, 5*time.Second, 10*time.Millisecond)
	assert.Len(t, got.Status.Tracks, 2, "an RPC blip released status.tracks")
	assert.EqualValues(t, 1, got.Status.TrackFileCount, "an RPC blip released status.trackFileCount")
	assert.Equal(t, "official", got.Status.Metadata.SelectedReleaseID, "an RPC blip released selectedReleaseID")
	// Nothing else moves: only the conditions that report the failure.
	blip, kept := got.Status.DeepCopy(), steady.Status.DeepCopy()
	blip.Conditions, kept.Conditions = nil, nil
	assert.Equal(t, kept, blip, "an RPC blip moved the Album's status beyond the conditions that report it")

	// An agent outage across the Album's wake writes nothing at all: no
	// agent is no answer (set 15's start, where every Album the start
	// passed while the metadata agent pulled its image read NoAgent and
	// showed not-Ready). Synced again first, then asked with nothing to
	// answer.
	reconcileWith(fakeAlbumLookupRPC{album: fetched})
	require.Eventually(t, func() bool {
		return c.Get(ctx, key, &got) == nil && k8s.IsConditionTrue(got.Status.Conditions, "TracksSynced")
	}, 5*time.Second, 10*time.Millisecond)
	synced := got.DeepCopy()
	reconcileWith(fakeAlbumLookupRPC{err: fmt.Errorf("nats: %w", events.ErrNoResponders)})
	// The cache lags a write by milliseconds: a second without one is none.
	assert.Never(t, func() bool {
		return c.Get(ctx, key, &got) == nil && got.ResourceVersion != synced.ResourceVersion
	}, time.Second, 20*time.Millisecond, "a lookup no agent answered wrote the Album")
	assert.True(t, k8s.IsConditionTrue(got.Status.Conditions, "TracksSynced"))
	assert.True(t, k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionReady))

	// Nor is a lookup the gateway's own limiter turned away (A3: set 17's
	// kill start asked every listing at once, MusicBrainz's one request a
	// second turned most away, and each stored RPCError over synced albums).
	refusal := "metadata: the rate limiter cannot admit the call before the deadline: rate: Wait(n=1) would exceed context deadline"
	reconcileWith(fakeAlbumLookupRPC{gateway: refusal, busy: true})
	assert.Never(t, func() bool {
		return c.Get(ctx, key, &got) == nil && got.ResourceVersion != synced.ResourceVersion
	}, time.Second, 20*time.Millisecond, "a lookup the gateway's limiter turned away wrote the Album")
	assert.True(t, k8s.IsConditionTrue(got.Status.Conditions, "TracksSynced"))
	assert.True(t, k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionReady))

	// An early return (QueueFull on a stale-metadata publish) in the same
	// steady state reasserts the selection rather than releasing it.
	staleAC := catalogac.Album(alb.Name, alb.Namespace).WithStatus(catalogac.AlbumStatus().WithMetadata(
		currentDocument().WithTitle("OK Computer (Remastered)").WithRefreshedAt(metav1.NewTime(time.Now().Add(-30 * 24 * time.Hour)))))
	_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, staleAC)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return c.Get(ctx, key, &got) == nil && got.Status.Metadata.RefreshedAt.Time.Before(time.Now().Add(-24*time.Hour))
	}, 5*time.Second, 10*time.Millisecond)
	queueFull := &album.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
		Bus: combinedBus{Publisher: fakePublisher{err: events.ErrQueueFull}, requester: fakeAlbumLookupRPC{album: fetched}},
	}
	_, err = queueFull.ReconcileItem(ctx, key)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return c.Get(ctx, key, &got) == nil && k8s.IsConditionTrue(got.Status.Conditions, "QueueFull")
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, "official", got.Status.Metadata.SelectedReleaseID, "the QueueFull early return released selectedReleaseID")
	assert.Len(t, got.Status.Tracks, 2)
	gatewayApply("OK Computer (Remastered)")
	require.Eventually(t, func() bool {
		return c.Get(ctx, key, &got) == nil && got.Status.Metadata.RefreshedAt.After(time.Now().Add(-time.Hour))
	}, 5*time.Second, 10*time.Millisecond)

	// A release group none of whose releases the profile accepts selects
	// nothing, and says why.
	bootlegOnly := &pkgmetadata.Album{Releases: []pkgmetadata.AlbumRelease{{
		IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRelease: "boot"}, Status: "Bootleg", TrackCount: 1,
		Media: []pkgmetadata.Medium{{Position: 1, Tracks: []pkgmetadata.Track{track("rec-1", "Airbag", 1)}}},
	}}}
	reconcileWith(fakeAlbumLookupRPC{album: bootlegOnly})
	require.Eventually(t, func() bool {
		if c.Get(ctx, key, &got) != nil {
			return false
		}
		cond := k8s.FindCondition(got.Status.Conditions, "TracksSynced")
		return cond != nil && cond.Reason == string(album.SelectionNoAcceptedRelease)
	}, 5*time.Second, 10*time.Millisecond)
	assert.Empty(t, got.Status.Tracks)
	assert.Empty(t, got.Status.Metadata.SelectedReleaseID)
	assert.Equal(t, "OK Computer (Remastered)", got.Status.Metadata.Title)
	assert.False(t, k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionReady))

	// That answer stands through an absent agent and a busy one: no write
	// (set 16b's start turned 200 Albums' "no accepted release" into
	// NoAgent).
	answered := got.DeepCopy()
	for _, err := range []error{fmt.Errorf("nats: %w", events.ErrNoResponders), fmt.Errorf("nats: %w", events.ErrResponderBusy)} {
		reconcileWith(fakeAlbumLookupRPC{err: err})
		assert.Never(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.ResourceVersion != answered.ResourceVersion
		}, time.Second, 20*time.Millisecond, "a lookup no agent answered (%v) wrote over the Album's answer", err)
	}
	cond = k8s.FindCondition(got.Status.Conditions, "TracksSynced")
	require.NotNil(t, cond)
	assert.Equal(t, string(album.SelectionNoAcceptedRelease), cond.Reason)
}
