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

package movie_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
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
	"github.com/mediactl/clustarr/app/catalog/controller/movie"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/itemtest"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/naming/catalogctx"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/test/librarytest"
)

func init() {
	ctrl.SetLogger(logging.LogrBridge(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))))
}

// newTestConfig starts a real envtest apiserver with the Clustarr CRDs
// installed and returns the rest.Config, per pkg/k8s/patch_envtest_test.go's
// newTestClient pattern -- adjusted to hand back the config too, since this
// suite also needs to start a real ctrl.Manager (a client alone cannot
// register field indices or serve watches).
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

// reconcileCounter counts Reconcile invocations across every object the
// manager's controller processes, so a test can assert on the delta around a
// specific operation without a data race.
type reconcileCounter struct {
	n atomic.Int64
}

func (c *reconcileCounter) inc() { c.n.Add(1) }

func (c *reconcileCounter) count() int64 { return c.n.Load() }

// startManager wires a real movie.Reconciler into a real ctrl.Manager backed
// by the envtest apiserver, as the remediation loop's item path runs it
// (itemtest.Start: the item's Watches and the loop's MediaFile wakes), starts
// it, and waits for the cache to sync. It returns the manager's own cached
// client (required for the MediaFile field-indexed List the reconciler makes
// -- remediation.RegisterIndexes registers mfindex on the manager's cache,
// which a bare client.New against the live apiserver does not serve), the
// reconciler, for the legs that reconcile it themselves (a grab entry's write
// wakes no item: the stages decide entries inside the pass that applies
// them), and a counter wired to OnReconcile.
//
// Every scenario that needs the real, auto-wired controller lives as a t.Run
// under one Test function, TestMovieReconcilerRealController, which calls
// this exactly once.
func startManager(t *testing.T, ctx context.Context, cfg *rest.Config, bus events.Publisher) (client.Client, *movie.Reconciler, *reconcileCounter) {
	t.Helper()
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)

	counter := &reconcileCounter{}
	r := &movie.Reconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		Recorder:    mgr.GetEventRecorder("movie"), // matches run.go's registration line verbatim
		Bus:         bus,
		OnReconcile: counter.inc,
	}
	require.NoError(t, remediation.RegisterIndexes(ctx, mgr.GetFieldIndexer()))
	require.NoError(t, itemtest.Start(mgr, map[remediation.KeyKind]rollup.Item{remediation.KindMovie: r}))

	go func() { _ = mgr.Start(ctx) }()
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))
	return mgr.GetClient(), r, counter
}

// startCacheOnly starts a real ctrl.Manager's cache (so the MediaFile field
// indices work) WITHOUT wiring a movie.Reconciler's watches to it, so
// nothing auto-reconciles. Tests that call r.ReconcileItem() directly for
// tight, synchronous control over the return
// value (RequeueAfter, a specific error) use this instead of startManager:
// mixing a manually invoked Reconcile with an auto-wired controller racing
// the SAME newly-created (finalizer-less) object is a genuine hazard -- both
// would call k8s.EnsureFinalizer's plain, optimistic-concurrency Update
// concurrently, and the loser gets a 409 conflict. The field indices come
// from remediation.RegisterIndexes, the loop's one registrar (mfindex and
// every item kind's indexes).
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

// waitForCachedMetadata polls the cached client until it observes
// status.metadata set, so a subsequent manual r.ReconcileItem call reads an
// object whose cache entry is at least as new as the write this test just
// made. Skipping this and reconciling immediately after a write is a known
// hazard: the cache is eventually consistent, so a Get can return a
// resourceVersion older than what the server already has, and this
// reconciler's finalizer-add (a plain, optimistic-concurrency Update) then
// fails with a 409 that has nothing to do with the behaviour under test.
// currentDocument is a metadata document as the gateway writes one today:
// at the kind's current schema version. A fixture without it is an
// outdated document, which the Movie asks to have refreshed once and is
// owed again for at the retry -- not what a test of anything else means.
func currentDocument() *catalogac.MovieMetadataApplyConfiguration {
	return catalogac.MovieMetadata().WithSchemaVersion(metadata.SchemaVersion(commonv1.MediaKindMovie))
}

func waitForCachedMetadata(t *testing.T, ctx context.Context, c client.Client, ns, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		var got catalogv1alpha1.Movie
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &got); err != nil {
			return false
		}
		return got.Status.Metadata != nil
	}, 5*time.Second, 10*time.Millisecond)
}

// waitForPhase polls the cached client until it observes a non-empty
// status.phase and returns the settled object. A manual r.ReconcileItem call, or
// the auto-wired controller's own async pass, writes through PatchStatus
// (server-side apply, direct to the API server); the cache-backed client
// used for follow-up assertions or further writes only reflects that write
// once its informer's watch stream catches up, so reading or writing
// immediately afterward risks the same stale-read hazard
// waitForCachedMetadata guards against, and (when a further plain Update
// follows, such as EnsureFinalizer on the next reconcile of a still
// in-flight object) can produce a spurious 409.
func waitForPhase(t *testing.T, ctx context.Context, c client.Client, ns, name string) catalogv1alpha1.Movie {
	t.Helper()
	var got catalogv1alpha1.Movie
	require.Eventually(t, func() bool {
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &got); err != nil {
			return false
		}
		return got.Status.Phase != ""
	}, 5*time.Second, 10*time.Millisecond)
	return got
}

func testNamespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func testRootFolder(ns, name, path string) *catalogv1alpha1.RootFolder {
	return &catalogv1alpha1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1alpha1.RootFolderSpec{Path: path, Kind: catalogv1alpha1.RootFolderKindMovie},
	}
}

func testQualityProfile(ns, name string, tierQualities ...string) *catalogv1alpha1.QualityProfile {
	return &catalogv1alpha1.QualityProfile{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: catalogv1alpha1.QualityProfileSpec{
			MediaKind: catalogv1alpha1.ProfileMediaKindVideo,
			Cutoff:    "cutoff",
			Tiers: []catalogv1alpha1.Tier{
				{Name: "cutoff", Qualities: tierQualities},
			},
		},
	}
}

// seedEntries applies entries as m's whole status.downloads, the way the
// grab and downloads stages' entries land (itemtest.SeedEntries, under
// k8s.ManagerGrab), and waits for the cached client to see each entry at its
// phase. No watch wakes the Movie on that write (ADR-0019: the stages decide
// entries inside the pass that applies them), so the caller reconciles it
// itself.
func seedEntries(t *testing.T, ctx context.Context, c client.Client, m *catalogv1alpha1.Movie, entries ...catalogv1alpha1.DownloadEntry) {
	t.Helper()
	require.NoError(t, itemtest.SeedEntries(ctx, c, m, entries...))
	require.Eventually(t, func() bool {
		var got catalogv1alpha1.Movie
		if err := c.Get(ctx, client.ObjectKeyFromObject(m), &got); err != nil {
			return false
		}
		for _, want := range entries {
			seen := false
			for _, have := range got.Status.Downloads {
				seen = seen || (have.ID == want.ID && have.Phase == want.Phase)
			}
			if !seen {
				return false
			}
		}
		return true
	}, 5*time.Second, 10*time.Millisecond, "the cache must see the seeded entries")
}

// reconcileUntil reconciles nn and reads it back into got until cond holds.
// One call is not enough: a ReconcileItem that read a cache older than the
// last write is refused by itemstatus.Apply's compare-and-swap and asks for
// a requeue, which here is the next poll.
func reconcileUntil(t *testing.T, ctx context.Context, c client.Client, r *movie.Reconciler, nn types.NamespacedName, got *catalogv1alpha1.Movie, cond func() bool, msgAndArgs ...any) {
	t.Helper()
	require.Eventually(t, func() bool {
		if _, err := r.ReconcileItem(ctx, nn); err != nil {
			return false
		}
		return c.Get(ctx, nn, got) == nil && cond()
	}, 5*time.Second, 20*time.Millisecond, msgAndArgs...)
}

// fakePublisher is a tiny local Publisher that always returns err, used to
// prove the QueueFull path without spinning up a DiscardNew membus stream.
type fakePublisher struct{ err error }

func (f fakePublisher) Publish(_ context.Context, _ string, _ *events.Envelope, _ ...events.PublishOption) (events.Receipt, error) {
	return events.Receipt{}, f.err
}

// TestMovieReconcilerRealController is the one Test function that starts a
// real, auto-wired movie.Reconciler against a real envtest apiserver. Every
// subtest uses its own namespace and require.Eventually; only the grab-entry
// legs reconcile the Movie themselves (reconcileUntil), since an entry's
// write wakes no item, and both writers apply through itemstatus.Apply's
// compare-and-swap.
func TestMovieReconcilerRealController(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(ctx, events.Default()))

	c, r, counter := startManager(t, ctx, cfg, bus)
	require.NoError(t, c.Create(ctx, testNamespace("finalizer-ns")))
	require.NoError(t, c.Create(ctx, testNamespace("metadata-ns")))
	require.NoError(t, c.Create(ctx, testNamespace("avail-ns")))
	require.NoError(t, c.Create(ctx, testNamespace("selfloop-ns")))
	require.NoError(t, c.Create(ctx, testNamespace("delayed-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("avail-ns", "movies-root", "/data/media/movies")))
	require.NoError(t, c.Create(ctx, testRootFolder("selfloop-ns", "movies-root", "/data/media/movies")))
	require.NoError(t, c.Create(ctx, testRootFolder("delayed-ns", "movies-root", "/data/media/movies")))
	require.NoError(t, c.Create(ctx, testNamespace("outdated-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("outdated-ns", "movies-root", "/data/media/movies")))

	// A document the gateway wrote before it learned a field (a lower
	// status.metadata.schemaVersion) is refreshed once, at once, rather
	// than at the item's RefreshTTL -- weeks for a released film, which
	// left every upgraded library without the full Plex response -- and
	// the movie stays ready meanwhile instead of every item in the library
	// dropping to Pending together.
	t.Run("an outdated metadata document is refreshed once and the movie stays ready", func(t *testing.T) {
		mediaKey := events.MediaKey(string(commonv1.MediaKindMovie), "outdated-ns", "weekend")
		received := make(chan *events.Envelope, 4)
		// A subscription binds the durable the topology made, never one of
		// its own: the metadata consumer, kept to this movie's subject.
		weekend := events.WorkMetadataSubject(events.PriorityNormal, mediaKey)
		stop, err := bus.Subscribe(ctx, events.Subscription{
			Stream:  events.StreamWorkCatalog,
			Durable: events.ConsumerCatalogMetadata,
			Filters: metadataFilters(t),
		}, func(_ context.Context, m events.Message) error {
			if m.Subject() == weekend {
				received <- m.Envelope()
			}
			return nil
		})
		require.NoError(t, err)
		defer stop()

		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "weekend", Namespace: "outdated-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 79120, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata,
			catalogac.Movie(m.Name, m.Namespace).WithStatus(
				catalogac.MovieStatus().WithMetadata(
					currentDocument().WithTitle("Weekend").WithYear(2011).
						WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()).
						WithSchemaVersion(metadata.SchemaVersion(commonv1.MediaKindMovie)-1),
				),
			))
		require.NoError(t, err)

		// Drain the create-time task (published before the document
		// existed), then expect the one the outdated document asks for.
		deadline := time.After(10 * time.Second)
		var got catalogv1alpha1.Movie
		for published := false; !published; {
			select {
			case <-received:
				require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "outdated-ns", Name: "weekend"}, &got))
				published = got.Status.Metadata != nil && got.Status.Metadata.Title == "Weekend"
			case <-deadline:
				t.Fatal("an outdated document published no MetadataTask")
			}
		}
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "outdated-ns", Name: "weekend"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.MoviePhaseWanted
		}, 10*time.Second, 20*time.Millisecond, "an outdated but recent document keeps the movie ready")
		cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionMetadataReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionTrue, cond.Status)
	})

	// The grab worker's status.pendingGrab write must both WAKE this
	// controller and be folded into Phase. Neither was true before: Phase
	// took no pendingGrab input and reached Delayed only through an
	// already-created Download, and moviePredicate fired on generation and
	// status.metadata.refreshedAt only -- so a worker writing pendingGrab did
	// not even schedule a reconcile. Without both halves the entire
	// delay-profile feature is invisible: the movie sits at Wanted for the
	// whole delay window.
	t.Run("a worker's pendingGrab write wakes this controller and reaches Delayed", func(t *testing.T) {
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "inception", Namespace: "delayed-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 27205, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))

		// Drive it to a settled, metadata-ready steady state first: Phase
		// must be Wanted before the pendingGrab write, or the assertion
		// below could not tell Delayed apart from "never reconciled".
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata,
			catalogac.Movie(m.Name, m.Namespace).WithStatus(
				catalogac.MovieStatus().WithMetadata(
					currentDocument().WithTitle("Inception").WithYear(2010).
						WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()),
				),
			))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, types.NamespacedName{Namespace: "delayed-ns", Name: "inception"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.MoviePhaseWanted
		}, 10*time.Second, 20*time.Millisecond, "the movie must settle at Wanted before the delay is applied")

		// Exactly what app/catalog/worker/grab writes: pendingGrab, never
		// Phase, under the grab path's own field manager. It carries no
		// status.metadata, and does not have to: k8s.ManagerCatalogGrab
		// and k8s.ManagerCatalogMetadata own disjoint field sets, so
		// neither apply releases the other's.
		_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalogGrab,
			catalogac.Movie(m.Name, m.Namespace).WithStatus(
				catalogac.MovieStatus().WithPendingGrab(
					catalogac.PendingGrab().
						WithReleaseTitle("Inception.2010.1080p.BluRay.x264-GROUP").
						WithProtocol(commonv1.ProtocolTorrent).
						WithGrabAt(metav1.NewTime(time.Now().Add(45*time.Minute))),
				),
			))
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, types.NamespacedName{Namespace: "delayed-ns", Name: "inception"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.MoviePhaseDelayed
		}, 10*time.Second, 20*time.Millisecond,
			"the pendingGrab write must wake this controller and recompute Phase=Delayed")
	})

	// finalizer add does not early-return (§14): status.phase is already
	// Pending in the very first reconcile pass that adds the finalizer, not
	// only on a later watch event.
	t.Run("finalizer add does not early-return", func(t *testing.T) {
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "inception", Namespace: "finalizer-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 27205, QualityProfileRef: "missing-profile", RootFolderRef: "missing-root",
			},
		}
		require.NoError(t, c.Create(ctx, m))

		wantFinalizer, err := k8s.FinalizerFor(&catalogv1alpha1.Movie{}, k8s.MustNewScheme())
		require.NoError(t, err)
		require.Equal(t, "catalog.clustarr.io/movie", wantFinalizer)

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, types.NamespacedName{Namespace: "finalizer-ns", Name: "inception"}, &got); err != nil {
				return false
			}
			hasFinalizer := false
			for _, f := range got.Finalizers {
				if f == wantFinalizer {
					hasFinalizer = true
				}
			}
			return hasFinalizer && got.Status.Phase == catalogv1alpha1.MoviePhasePending
		}, 5*time.Second, 20*time.Millisecond,
			"finalizer and status.phase=Pending must both appear from the same reconcile pass")
	})

	// addOptionsApplied is set exactly once and stays true across repeated
	// reconciles (§Step 5).
	t.Run("addOptions applied exactly once", func(t *testing.T) {
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "metadata-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 949, QualityProfileRef: "none", RootFolderRef: "none",
				AddOptions: catalogv1alpha1.MovieAddOptions{Monitor: catalogv1alpha1.MovieMonitorMovieAndCollection},
			},
		}
		require.NoError(t, c.Create(ctx, m))

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, types.NamespacedName{Namespace: "metadata-ns", Name: "heat"}, &got); err != nil {
				return false
			}
			return got.Status.AddOptionsApplied
		}, 5*time.Second, 20*time.Millisecond)

		// A merge patch, not a Get-mutate-Update: see the identical comment
		// below in the MediaFile-watch subtest for why a plain Update here
		// risks a spurious 409 against the controller's own concurrent
		// status writes.
		var before catalogv1alpha1.Movie
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "metadata-ns", Name: "heat"}, &before))
		patch := client.MergeFrom(before.DeepCopy())
		before.Spec.Tags = []string{"bumped"}
		require.NoError(t, c.Patch(ctx, &before, patch))

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, types.NamespacedName{Namespace: "metadata-ns", Name: "heat"}, &got); err != nil {
				return false
			}
			return got.Generation == before.Generation && got.Status.ObservedGeneration == got.Generation
		}, 5*time.Second, 20*time.Millisecond)

		var got1, got2 catalogv1alpha1.Movie
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "metadata-ns", Name: "heat"}, &got1))
		time.Sleep(100 * time.Millisecond)
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "metadata-ns", Name: "heat"}, &got2))
		assert.True(t, got1.Status.AddOptionsApplied)
		assert.True(t, got2.Status.AddOptionsApplied)
		assert.Equal(t, got1.Status.Phase, got2.Status.Phase, "a settled object's phase must not keep flipping")
	})

	// A Movie with no cached metadata publishes a MetadataTask and reports
	// MetadataReady=False/Pending (§Step 6 happy path).
	t.Run("metadata missing publishes a MetadataTask and reports Pending", func(t *testing.T) {
		mediaKey := events.MediaKey(string(commonv1.MediaKindMovie), "metadata-ns", "the-matrix")
		wantSubject := events.WorkMetadataSubject(events.PriorityNormal, mediaKey)

		received := make(chan *events.Envelope, 4)
		// A subscription binds the durable the topology made, never one of
		// its own: the metadata consumer, kept to this movie's subject.
		stop, err := bus.Subscribe(ctx, events.Subscription{
			Stream:  events.StreamWorkCatalog,
			Durable: events.ConsumerCatalogMetadata,
			Filters: metadataFilters(t),
		}, func(_ context.Context, m events.Message) error {
			if m.Subject() == wantSubject {
				received <- m.Envelope()
			}
			return nil
		})
		require.NoError(t, err)
		defer stop()

		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "the-matrix", Namespace: "metadata-ns"},
			Spec:       catalogv1alpha1.MovieSpec{TmdbID: 603, QualityProfileRef: "none", RootFolderRef: "none"},
		}
		require.NoError(t, c.Create(ctx, m))

		var got catalogv1alpha1.Movie
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "metadata-ns", Name: "the-matrix"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.MoviePhasePending
		}, 5*time.Second, 20*time.Millisecond)

		cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionMetadataReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)

		var envelope *events.Envelope
		select {
		case envelope = <-received:
		case <-time.After(5 * time.Second):
			t.Fatalf("no MetadataTask published on %s within 5s", wantSubject)
		}

		var task schema.MetadataTask
		require.NoError(t, schema.Decode(envelope.Schema, envelope.Data, &task))
		// The v2 task's Msg-Id (ADR-0019): metadata/<uid>/<inputs hash>.
		assert.Equal(t, metadatainputs.MsgID(string(got.UID), task.Inputs), envelope.ID)
		assert.Equal(t, commonv1.MediaKindMovie, task.MediaRef.Kind)
		assert.Equal(t, "the-matrix", task.MediaRef.Name)

		// The envelope key and the subject's media key are different things
		// and must not be conflated. Every consumer recovers the namespace
		// with strings.Cut(env.Key, "/") -- app/catalog/metadata/worker.go,
		// the grab handler, the rss matcher and the search worker all do it,
		// and all of them events.Discard to the DLQ when the cut fails. A
		// media key is tokenised for the wire and has no slash left to cut
		// on, so publishing one as the envelope key dead-letters every task
		// on first delivery.
		ns, name, ok := strings.Cut(envelope.Key, "/")
		require.True(t, ok, "envelope key %q must be <namespace>/<name>", envelope.Key)
		assert.Equal(t, "metadata-ns", ns)
		assert.Equal(t, "the-matrix", name)
		assert.NotContains(t, mediaKey, "/", "a media key is a single subject token")
	})

	// A watched MediaFile rolls up HasFile/FileRef/FileQuality/CutoffMet and
	// drives Phase=Imported or CutoffUnmet (§Step 22).
	t.Run("MediaFile watch rolls up HasFile and reaches Imported or CutoffUnmet", func(t *testing.T) {
		// Modifier must be the real ModifierNone sentinel ("none"), not the Go
		// zero value (""): pkg/quality's canonical Bluray-1080p Definition sets
		// it explicitly, and Profile.Index compares the full (Source,
		// Resolution, Modifier) triple for a video quality.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}

		require.NoError(t, c.Create(ctx, testQualityProfile("avail-ns", "cutoff-met-at-1080p", "Bluray-1080p")))
		require.NoError(t, c.Create(ctx, testQualityProfile("avail-ns", "cutoff-is-4k-remux", "Remux-2160p")))

		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "heat-3", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 949, QualityProfileRef: "cutoff-met-at-1080p", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		metaAC := catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().WithTitle("Heat").WithYear(1995).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, metaAC)
		require.NoError(t, err)
		// Settle the create+metadata reconcile (finalizer added, base phase
		// computed, and -- since the QualityProfile fetch is unconditional --
		// its informer warmed) before introducing the MediaFile, so the
		// MediaFile-triggered reconcile is not racing the controller's own
		// still-in-flight first pass over a plain, optimistic-concurrency
		// Update (the finalizer add).
		waitForPhase(t, ctx, c, "avail-ns", "heat-3")

		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "heat-3-abc1234567", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat-3"},
				Path:     "/data/media/movies/Heat (1995)/Heat.mkv",
				Quality:  bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))

		var got catalogv1alpha1.Movie
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "heat-3"}, &got); err != nil {
				return false
			}
			return got.Status.HasFile
		}, 5*time.Second, 20*time.Millisecond)
		require.NotNil(t, got.Status.FileRef)
		assert.Equal(t, "heat-3-abc1234567", *got.Status.FileRef)
		assert.Equal(t, catalogv1alpha1.MoviePhaseImported, got.Status.Phase)

		// Spec §4.2's two file-derived conditions. Task C13 moved them here
		// from the MediaFile controller's rollup (which was releasing this
		// manager's other fields on every apply); asserting them on the
		// WATCH path is what proves deleting that rollup lost nothing.
		hasFileCond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionHasFile)
		require.NotNil(t, hasFileCond, "the MediaFile watch must raise the HasFile condition")
		assert.Equal(t, metav1.ConditionTrue, hasFileCond.Status)
		cutoffCond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet)
		require.NotNil(t, cutoffCond, "the MediaFile watch must raise the CutoffMet condition")
		assert.Equal(t, metav1.ConditionTrue, cutoffCond.Status)

		// A stricter profile (cutoff at 4k remux) reaches CutoffUnmet instead.
		// A merge patch, not a Get-mutate-Update, avoids a spurious 409: the
		// controller may still be actively patching this object's status
		// (SSA, its own separate field set) around the same moment, and a
		// plain Update's optimistic-concurrency precondition would reject a
		// spec-only change built from a resourceVersion the controller's own
		// write has since moved past.
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "heat-3"}, &got))
		patch := client.MergeFrom(got.DeepCopy())
		got.Spec.QualityProfileRef = "cutoff-is-4k-remux"
		require.NoError(t, c.Patch(ctx, &got, patch))

		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "heat-3"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.MoviePhaseCutoffUnmet
		}, 5*time.Second, 20*time.Millisecond)

		cutoffCond = k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet)
		require.NotNil(t, cutoffCond)
		assert.Equal(t, metav1.ConditionFalse, cutoffCond.Status, "a file below the cutoff must lower the CutoffMet condition")
		assert.Equal(t, "CutoffUnmet", cutoffCond.Reason)
		hasFileCond = k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionHasFile)
		require.NotNil(t, hasFileCond)
		assert.Equal(t, metav1.ConditionTrue, hasFileCond.Status, "the file is still there, only the profile changed")

		// Editing the PROFILE itself -- the realistic "operator lowers the
		// bar" action -- must reach this Movie on its own, with nothing
		// else touched and no MediaFile nudged. Only the QualityProfile
		// watch can deliver that; without it a cutoff edit changed nothing
		// observable until some unrelated event happened to wake the item.
		// Tiers are ordered best-first and CutoffMet is idx <= cutoffIndex,
		// so putting Bluray-1080p in the cutoff tier brings the existing
		// file back up to it.
		var qp catalogv1alpha1.QualityProfile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Name: "cutoff-is-4k-remux"}, &qp))
		qpPatch := client.MergeFrom(qp.DeepCopy())
		qp.Spec.Tiers = []catalogv1alpha1.Tier{{Name: "cutoff", Qualities: []string{"Bluray-1080p", "Remux-2160p"}}}
		qp.Spec.Cutoff = "cutoff"
		require.NoError(t, c.Patch(ctx, &qp, qpPatch))

		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "heat-3"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.MoviePhaseImported
		}, 5*time.Second, 20*time.Millisecond, "a QualityProfile edit alone must re-rank the movie")
		cutoffCond = k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet)
		require.NotNil(t, cutoffCond)
		assert.Equal(t, metav1.ConditionTrue, cutoffCond.Status)

		// Deleting the MediaFile must clear the rollup. This is the case
		// the deleted mediafile rollup structurally could not handle -- it
		// only ever ran while a file existed and hard-coded HasFile=true --
		// and it is the argument that made option 1 strictly better rather
		// than merely equivalent, so it is pinned here.
		var doomed catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "heat-3-abc1234567"}, &doomed))
		require.NoError(t, c.Delete(ctx, &doomed))

		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "heat-3"}, &got); err != nil {
				return false
			}
			return !got.Status.HasFile
		}, 5*time.Second, 20*time.Millisecond, "deleting the MediaFile must clear HasFile")
		assert.Nil(t, got.Status.FileRef, "a deleted MediaFile must release FileRef")
		assert.False(t, got.Status.CutoffMet)
		assert.NotEqual(t, catalogv1alpha1.MoviePhaseImported, got.Status.Phase)
		assert.NotEqual(t, catalogv1alpha1.MoviePhaseCutoffUnmet, got.Status.Phase)

		// The negative branches of both relocated conditions, which run on
		// every file-less reconcile and were previously unasserted.
		hasFileCond = k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionHasFile)
		require.NotNil(t, hasFileCond)
		assert.Equal(t, metav1.ConditionFalse, hasFileCond.Status)
		assert.Equal(t, k8s.ReasonPending, hasFileCond.Reason)
		cutoffCond = k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet)
		require.NotNil(t, cutoffCond)
		assert.Equal(t, metav1.ConditionFalse, cutoffCond.Status)
		assert.Equal(t, k8s.ReasonPending, cutoffCond.Reason, "with no file the cutoff was not evaluated either")
	})

	// A profile that cannot be resolved must not read as a genuine
	// "your file is below the cutoff": that is the answer that parks the
	// item in the search rotation looking like a legitimate upgrade
	// candidate. The condition carries the reason, and the phase reads
	// CutoffUnevaluated -- never CutoffUnmet, which the wanted sweep chases.
	t.Run("an unresolvable QualityProfile reports ProfileUnresolved, not CutoffUnmet", func(t *testing.T) {
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}

		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "tenet", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 577922, QualityProfileRef: "no-such-profile", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		metaAC := catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().WithTitle("Tenet").WithYear(2020).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, metaAC)
		require.NoError(t, err)
		waitForPhase(t, ctx, c, "avail-ns", "tenet")

		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "tenet-abc1234567", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "tenet"},
				Path:     "/data/media/movies/Tenet (2020)/Tenet.mkv",
				Quality:  bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))

		var got catalogv1alpha1.Movie
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "tenet"}, &got); err != nil {
				return false
			}
			return got.Status.HasFile
		}, 5*time.Second, 20*time.Millisecond)

		cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Equal(t, "ProfileUnresolved", cond.Reason,
			"a dangling qualityProfileRef must not masquerade as a file below the cutoff")
		assert.Contains(t, cond.Message, "no-such-profile")
		assert.Equal(t, catalogv1alpha1.MoviePhaseCutoffUnevaluated, got.Status.Phase,
			"the phase column must not read CutoffUnmet for a file never ranked against a cutoff")
	})

	// The owner's rule (CLAUDE.md, "Transcoding"): a transcoded file is final.
	// Both ways a file is transcoded are driven against a Movie already in
	// its steady state (CutoffUnmet, CutoffMet=False), since a test that
	// starts from a blank object cannot see a release or a missed wake-up:
	//
	//   - the probe finding the CLUSTARR_PROFILE tag (a library file an
	//     earlier install transcoded): a STATUS-only write on the MediaFile,
	//     which bumps no generation, so only the watch's transcoded arm can
	//     deliver it;
	//   - a transcode swap (spec.original false): a spec write.
	//
	// Each must reach Transcoded with CutoffMet=True/Transcoded, stay there
	// across later reconciles, and drop out of the wanted sweep.
	t.Run("a transcoded file reads Transcoded, never CutoffUnmet, and stays there", func(t *testing.T) {
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testQualityProfile("avail-ns", "t1-cutoff-4k", "Remux-2160p")))

		steady := func(t *testing.T, name, mfName string) {
			t.Helper()
			m := &catalogv1alpha1.Movie{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "avail-ns"},
				Spec: catalogv1alpha1.MovieSpec{
					TmdbID: 438631, QualityProfileRef: "t1-cutoff-4k", RootFolderRef: "movies-root",
					MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
				},
			}
			require.NoError(t, c.Create(ctx, m))
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata,
				catalogac.Movie(m.Name, m.Namespace).WithStatus(catalogac.MovieStatus().WithMetadata(
					currentDocument().WithTitle("Dune").WithYear(2021).
						WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()))))
			require.NoError(t, err)
			waitForPhase(t, ctx, c, "avail-ns", name)

			require.NoError(t, c.Create(ctx, &catalogv1alpha1.MediaFile{
				ObjectMeta: metav1.ObjectMeta{Name: mfName, Namespace: "avail-ns"},
				Spec: catalogv1alpha1.MediaFileSpec{
					MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: name},
					Path:     "/data/media/movies/Dune (2021)/" + name + ".mkv",
					Quality:  bluray,
				},
			}))
			var got catalogv1alpha1.Movie
			require.Eventually(t, func() bool {
				if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: name}, &got); err != nil {
					return false
				}
				return got.Status.Phase == catalogv1alpha1.MoviePhaseCutoffUnmet
			}, 5*time.Second, 20*time.Millisecond, "%s: a Bluray-1080p file under a 2160p cutoff starts CutoffUnmet", name)
			assert.False(t, got.Status.CutoffMet)
		}

		transcoded := func(t *testing.T, name string) catalogv1alpha1.Movie {
			t.Helper()
			var got catalogv1alpha1.Movie
			require.Eventually(t, func() bool {
				if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: name}, &got); err != nil {
					return false
				}
				return got.Status.Phase == catalogv1alpha1.MoviePhaseTranscoded
			}, 5*time.Second, 20*time.Millisecond, "%s: a transcoded file must read Transcoded", name)
			assert.True(t, got.Status.HasFile)
			assert.True(t, got.Status.CutoffMet, "a transcoded file is final, so it meets the cutoff")
			require.NotNil(t, got.Status.FileQuality)
			assert.Equal(t, "Bluray-1080p", got.Status.FileQuality.Name, "the release quality frozen at import is still reported")
			cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet)
			require.NotNil(t, cond)
			assert.Equal(t, metav1.ConditionTrue, cond.Status)
			assert.Equal(t, "Transcoded", cond.Reason)
			assert.Equal(t, []string{string(k8s.ManagerCatalog)}, statusFieldOwners(t, &got, "phase"),
				"the phase goes through the reconciler's one status declaration, under its own manager only")

			cands, err := wantedcron.ListCandidates(ctx, c, func(k commonv1.MediaKind) bool { return k == commonv1.MediaKindMovie },
				time.Now(), client.InNamespace("avail-ns"))
			require.NoError(t, err)
			for _, cand := range cands {
				if cand.Ref.Name == name {
					assert.Empty(t, cand.Reason, "%s: the wanted sweep must never pick a transcoded file", name)
				}
			}
			return got
		}

		// stays pokes the Movie with a spec edit, waits for the reconcile
		// that edit caused to land, and checks the phase did not move.
		stays := func(t *testing.T, name string) {
			t.Helper()
			var got catalogv1alpha1.Movie
			require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: name}, &got))
			patch := client.MergeFrom(got.DeepCopy())
			got.Spec.Tags = append(got.Spec.Tags, "poke")
			require.NoError(t, c.Patch(ctx, &got, patch))
			gen := got.Generation
			require.Eventually(t, func() bool {
				if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: name}, &got); err != nil {
					return false
				}
				return got.Status.ObservedGeneration >= gen
			}, 5*time.Second, 20*time.Millisecond, "%s: the poke must be reconciled", name)
			assert.Equal(t, catalogv1alpha1.MoviePhaseTranscoded, got.Status.Phase, "%s: Transcoded must hold across reconciles", name)
			assert.True(t, got.Status.CutoffMet)
		}

		// 1. The probe reads the tag: a status-only write, exactly as the
		// MediaFile reconciler makes it (its own manager, its one apply).
		steady(t, "dune", "dune-abc1234567")
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog,
			catalogac.MediaFile("dune-abc1234567", "avail-ns").WithStatus(catalogac.MediaFileStatus().
				WithProbeHash("probe-1").
				WithMediaInfo(commonv1.MediaInfo{
					Container: "mkv", VideoCodec: "hevc",
					TranscodeProfile: "hevc-main10@0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				})))
		require.NoError(t, err)
		transcoded(t, "dune")
		stays(t, "dune")

		// 2. A transcode swap: catalog takes spec.original over.
		steady(t, "dune-part-two", "dune-part-two-abc1234567")
		var mf catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "dune-part-two-abc1234567"}, &mf))
		mfPatch := client.MergeFrom(mf.DeepCopy())
		mf.Spec.Original = new(false)
		require.NoError(t, c.Patch(ctx, &mf, mfPatch, client.FieldOwner(string(k8s.ManagerImportWorker))))
		transcoded(t, "dune-part-two")
		stays(t, "dune-part-two")
	})

	t.Run("a transcode that ends before its chapters do reads Truncated and is searched for again", func(t *testing.T) {
		// Owner, 2026-11-25 ("Make this self-healing"): The Drama on talos
		// was a finished transcode of a release cut short, 28 of its
		// chapters' 106 minutes, and a transcode is final under every other
		// rule.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testQualityProfile("avail-ns", "whole-at-1080p", "Bluray-1080p")))
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "the-drama", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 1325734, QualityProfileRef: "whole-at-1080p", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata,
			catalogac.Movie(m.Name, m.Namespace).WithStatus(catalogac.MovieStatus().WithMetadata(
				currentDocument().WithTitle("The Drama").WithYear(2026).WithRuntimeMinutes(105).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()))))
		require.NoError(t, err)
		waitForPhase(t, ctx, c, "avail-ns", m.Name)
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "the-drama-abc1234567", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: m.Name},
				Path:     "/data/media/movies/The Drama (2026)/The Drama (2026).mp4",
				Quality:  bluray, Original: new(false),
			},
		}))
		probed := func(runtimeMillis, chaptersEnd int64) {
			t.Helper()
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog,
				catalogac.MediaFile("the-drama-abc1234567", "avail-ns").WithStatus(catalogac.MediaFileStatus().
					WithMediaInfo(commonv1.MediaInfo{
						Container: "mp4", VideoCodec: "hevc", RuntimeMillis: runtimeMillis,
						ChapterList: []commonv1.Chapter{{EndMillis: 699_693}, {StartMillis: 699_693, EndMillis: chaptersEnd}},
					})))
			require.NoError(t, err)
		}
		read := func(what string, ok func(catalogv1alpha1.Movie) bool) catalogv1alpha1.Movie {
			t.Helper()
			var got catalogv1alpha1.Movie
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: m.Name}, &got) == nil && ok(got)
			}, 5*time.Second, 20*time.Millisecond, what)
			return got
		}
		wanted := func() schema.SearchReason {
			t.Helper()
			cands, err := wantedcron.ListCandidates(ctx, c, func(k commonv1.MediaKind) bool { return k == commonv1.MediaKindMovie },
				time.Now(), client.InNamespace("avail-ns"))
			require.NoError(t, err)
			for _, cand := range cands {
				if cand.Ref.Name == m.Name {
					return cand.Reason
				}
			}
			return ""
		}

		probed(6_339_760, 6_339_760)
		read("a whole transcode is final", func(got catalogv1alpha1.Movie) bool { return got.Status.Phase == catalogv1alpha1.MoviePhaseTranscoded })
		assert.Empty(t, wanted(), "the wanted sweep never picks a whole transcode")

		probed(1_689_392, 6_339_760)
		got := read("a transcode cut short must read Truncated", func(got catalogv1alpha1.Movie) bool {
			cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet)
			return cond != nil && cond.Reason == rollup.ReasonTruncated
		})
		assert.False(t, got.Status.CutoffMet)
		assert.Equal(t, catalogv1alpha1.MoviePhaseCutoffUnmet, got.Status.Phase, "a transcode is not final when part of the film is missing")
		cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Contains(t, cond.Message, "1h17m30s before its chapters do and runs under the listed 105 minutes")
		assert.Equal(t, schema.SearchReasonCutoffUnmet, wanted(), "the wanted sweep looks for a release to replace it")

		// Toy Story 2 on talos: a whole file at its listed runtime under a
		// chapter list six minutes too long is no download cut short.
		probed(6_300_000, 6_700_000)
		read("a whole file under chapters that outrun it is final", func(got catalogv1alpha1.Movie) bool {
			return got.Status.Phase == catalogv1alpha1.MoviePhaseTranscoded && got.Status.CutoffMet
		})
		assert.Empty(t, wanted())
	})

	// Ruling R-5 under ADR-0019: this reconciler is the only writer of
	// status.activeDownloadRef, deriving it from the Movie's own non-terminal
	// grab entry (rollup.ActiveEntry). The entry lands the way the grab
	// stage's does -- status.downloads under k8s.ManagerGrab
	// (itemtest.SeedEntries) -- and NOTHING writes the ref, so the ref can
	// only come from the derivation. managedFields then proves the handover,
	// not just the value: a stray co-owner would leave every value assertion
	// passing (CLAUDE.md, "A double-claim is silent").
	t.Run("an owned grab entry sets and clears activeDownloadRef with no grab-stage write of it, and only catalog owns it", func(t *testing.T) {
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "arrival", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 329865, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		live := waitForPhase(t, ctx, c, "avail-ns", "arrival")
		require.Nil(t, live.Status.ActiveDownloadRef, "setup: no grab entry exists yet")
		nn := types.NamespacedName{Namespace: "avail-ns", Name: "arrival"}

		entry := itemtest.Entry("arrival-abc1234567", commonv1.DownloadPhasePending)
		seedEntries(t, ctx, c, &live, entry)

		var got catalogv1alpha1.Movie
		reconcileUntil(t, ctx, c, r, nn, &got, func() bool { return got.Status.ActiveDownloadRef != nil },
			"a new grab entry must reach the ref through the derivation alone")
		assert.Equal(t, entry.ID, *got.Status.ActiveDownloadRef)
		assert.Equal(t, []string{k8s.ManagerCatalog.String()}, statusFieldOwners(t, &got, "activeDownloadRef"),
			"status.activeDownloadRef must have exactly one owner, the Movie reconciler")

		entry.Phase = commonv1.DownloadPhaseAssigned
		seedEntries(t, ctx, c, &live, entry)
		reconcileUntil(t, ctx, c, r, nn, &got, func() bool { return got.Status.Phase == catalogv1alpha1.MoviePhaseDownloading })
		require.NotNil(t, got.Status.ActiveDownloadRef)
		assert.Equal(t, entry.ID, *got.Status.ActiveDownloadRef)

		entry.Phase = commonv1.DownloadPhaseImported
		seedEntries(t, ctx, c, &live, entry)
		reconcileUntil(t, ctx, c, r, nn, &got, func() bool { return got.Status.ActiveDownloadRef == nil },
			"an Imported entry must clear the ref")
		assert.Empty(t, statusFieldOwners(t, &got, "activeDownloadRef"), "a cleared ref leaves no owner behind")

		// The phase edges were reported as Events through the real recorder.
		require.Eventually(t, func() bool {
			return hasEvent(ctx, c, "avail-ns", "arrival", string(catalogv1alpha1.MoviePhaseDownloading))
		}, 5*time.Second, 50*time.Millisecond, "the Downloading edge must be reported as an Event on the Movie")
	})

	// Gap-fix R-12: the phase for EVERY DownloadPhase value, on a Movie in
	// its steady state (Wanted: metadata fresh, available, no file), and the
	// wanted sweep's own selection (wantedcron.ListCandidates, which both
	// halves of the sweep read) agreeing with it. Each phase is driven from
	// the opposite side -- a terminal phase first for a non-terminal one,
	// and the reverse -- so every step is an observable edge, not a state
	// the previous step already satisfied.
	t.Run("every DownloadPhase gives the phase the wanted sweep agrees with", func(t *testing.T) {
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "prisoners", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 146233, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata,
			catalogac.Movie(m.Name, m.Namespace).WithStatus(catalogac.MovieStatus().WithMetadata(
				currentDocument().WithTitle("Prisoners").WithYear(2013).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()))))
		require.NoError(t, err)

		// settled reconciles the Movie until it reads want (and holds the
		// ref or not), then asserts the sweep's reason for it.
		settled := func(t *testing.T, step string, want catalogv1alpha1.MoviePhase, dl string) {
			t.Helper()
			var got catalogv1alpha1.Movie
			reconcileUntil(t, ctx, c, r, types.NamespacedName{Namespace: "avail-ns", Name: "prisoners"}, &got, func() bool {
				hasRef := got.Status.ActiveDownloadRef != nil && *got.Status.ActiveDownloadRef == dl
				return got.Status.Phase == want && hasRef == (want == catalogv1alpha1.MoviePhaseDownloading)
			}, "%s: want phase %s", step, want)

			cands, err := wantedcron.ListCandidates(ctx, c, func(k commonv1.MediaKind) bool { return k == commonv1.MediaKindMovie },
				time.Now(), client.InNamespace("avail-ns"))
			require.NoError(t, err)
			wantReason := schema.SearchReason("")
			if want == catalogv1alpha1.MoviePhaseWanted {
				wantReason = schema.SearchReasonMissing
			}
			for _, cand := range cands {
				if cand.Ref.Name == "prisoners" {
					assert.Equal(t, wantReason, cand.Reason, "%s: the wanted sweep must agree with phase %s", step, want)
					return
				}
			}
			t.Fatalf("%s: the sweep did not list the movie", step)
		}
		settled(t, "steady state", catalogv1alpha1.MoviePhaseWanted, "")

		live := waitForPhase(t, ctx, c, "avail-ns", "prisoners")
		entry := itemtest.Entry("prisoners-abc1234567", commonv1.DownloadPhasePending)
		dl := entry.ID
		seedEntries(t, ctx, c, &live, entry)
		settled(t, "a grab entry just admitted (Pending)", catalogv1alpha1.MoviePhaseDownloading, dl)

		set := func(p commonv1.DownloadPhase) {
			entry.Phase = p
			seedEntries(t, ctx, c, &live, entry)
		}
		for _, p := range []commonv1.DownloadPhase{
			commonv1.DownloadPhasePending, commonv1.DownloadPhaseAssigned,
			commonv1.DownloadPhaseQueued, commonv1.DownloadPhaseDownloading,
			commonv1.DownloadPhasePaused, commonv1.DownloadPhaseCompleted,
			commonv1.DownloadPhaseSeeding,
		} {
			set(commonv1.DownloadPhaseFailed)
			settled(t, "reset", catalogv1alpha1.MoviePhaseWanted, "")
			set(p)
			settled(t, string(p), catalogv1alpha1.MoviePhaseDownloading, dl)
		}
		for _, p := range []commonv1.DownloadPhase{
			commonv1.DownloadPhaseImported, commonv1.DownloadPhaseFailed,
			commonv1.DownloadPhaseBlocklisted, commonv1.DownloadPhaseRemoving,
		} {
			set(commonv1.DownloadPhaseDownloading)
			settled(t, "reset", catalogv1alpha1.MoviePhaseDownloading, dl)
			set(p)
			settled(t, string(p), catalogv1alpha1.MoviePhaseWanted, "")
		}
	})

	// A grab entry that is terminal from the start must NOT become the ref.
	// (The stranger leg -- a Download owned by another Movie of the same
	// name -- is gone with the Download kind: an entry lives on its owner's
	// own status, so there is nothing of another UID to adopt.)
	t.Run("a grab entry already terminal never sets the ref", func(t *testing.T) {
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "sicario", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 273481, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		live := waitForPhase(t, ctx, c, "avail-ns", "sicario")
		nn := types.NamespacedName{Namespace: "avail-ns", Name: "sicario"}

		seedEntries(t, ctx, c, &live, itemtest.Entry("sicario-failed0001", commonv1.DownloadPhaseFailed))

		hasRef := func() bool {
			var got catalogv1alpha1.Movie
			if _, err := r.ReconcileItem(ctx, nn); err != nil {
				return false
			}
			if err := c.Get(ctx, nn, &got); err != nil {
				return false
			}
			return got.Status.ActiveDownloadRef != nil
		}
		require.Never(t, hasRef, time.Second, 50*time.Millisecond)
	})

	// The DLQ projector's annotation is folded into a DeadLettered
	// condition, on an object already in its steady state, and removing the
	// annotation removes the condition -- without releasing anything else
	// this manager owns.
	t.Run("the dead-lettered annotation folds into a DeadLettered condition and back out", func(t *testing.T) {
		before := waitForPhase(t, ctx, c, "avail-ns", "arrival")
		require.NotEmpty(t, before.Status.Phase)

		patch := client.MergeFrom(before.DeepCopy())
		if before.Annotations == nil {
			before.Annotations = map[string]string{}
		}
		before.Annotations[k8s.AnnotationDeadLettered] = "clustarr.work.catalog.search.high.x@2026-09-23T12:00:00Z"
		require.NoError(t, c.Patch(ctx, &before, patch))

		var got catalogv1alpha1.Movie
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "arrival"}, &got); err != nil {
				return false
			}
			return k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionDeadLettered)
		}, 5*time.Second, 20*time.Millisecond, "an annotation-only change must reach the reconcile and become a condition")
		assert.Equal(t, before.Status.Phase, got.Status.Phase, "folding the condition must not release the phase")
		assert.Equal(t, before.Status.ObservedGeneration, got.Status.ObservedGeneration)
		assert.True(t, got.Status.AddOptionsApplied)

		patch = client.MergeFrom(got.DeepCopy())
		delete(got.Annotations, k8s.AnnotationDeadLettered)
		require.NoError(t, c.Patch(ctx, &got, patch))
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "arrival"}, &got); err != nil {
				return false
			}
			return k8s.FindCondition(got.Status.Conditions, k8s.ConditionDeadLettered) == nil
		}, 5*time.Second, 20*time.Millisecond, "removing the annotation must remove the condition")
	})

	// This is the concrete proof that the Movie predicate (GenerationChanged
	// Or StatusFieldChanged on status.metadata.refreshedAt) wakes this
	// controller when the metadata gateway writes status.metadata, but this
	// controller's own status write (which never touches status.metadata)
	// does not loop it. It runs last and in its own namespace so the
	// reconcileCounter delta, taken from a snapshot immediately before its
	// own writes, is not confused by any other subtest's residual work --
	// every prior subtest above settles (via require.Eventually) before this
	// one starts, and nothing further changes on their objects afterward.
	t.Run("metadata refresh triggers reconcile but the controller's own write does not loop", func(t *testing.T) {
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "inception", Namespace: "selfloop-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 27205, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))

		// Wait for this object's own create-triggered reconcile to fully
		// settle (status.phase set) before taking the baseline snapshot,
		// rather than a blind "nothing incremented recently" check -- the
		// counter is shared across every object this controller has ever
		// touched, including the previous subtests' still-settling residue,
		// so a global quiet-period check is not a reliable signal that
		// *this* object's create pass is done.
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, types.NamespacedName{Namespace: "selfloop-ns", Name: "inception"}, &got); err != nil {
				return false
			}
			return got.Status.Phase != ""
		}, 5*time.Second, 20*time.Millisecond, "the initial create must reconcile to a settled phase")

		n := counter.count()

		metaAC := catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().WithTitle("Inception").WithYear(2010).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, metaAC)
		require.NoError(t, err)

		require.Eventually(t, func() bool { return counter.count() > n }, 5*time.Second, 20*time.Millisecond,
			"the gateway's metadata write must wake this controller")

		// Let the controller's own reaction to the metadata write settle: it
		// patches Phase/Conditions/AddOptionsApplied/Available/Path, never
		// status.metadata, so it must not pass the predicate a second time.
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, types.NamespacedName{Namespace: "selfloop-ns", Name: "inception"}, &got); err != nil {
				return false
			}
			return got.Status.Phase != ""
		}, 5*time.Second, 20*time.Millisecond)

		n2 := counter.count()
		assert.Equal(t, int64(1), n2-n, "the gateway write must cause exactly one reconcile, not a cascade")

		require.Never(t, func() bool {
			return counter.count() > n2
		}, 500*time.Millisecond, 20*time.Millisecond,
			"this controller's own status patch must not re-trigger itself")
	})

	t.Run("a file whose audio lacks the original language reads WrongLanguage and CutoffUnmet", func(t *testing.T) {
		// Anime dual-audio spec §5.3, the Movie twin of the Episode case.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testQualityProfile("avail-ns", "wl-at-1080p", "Bluray-1080p")))
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "spirited-away", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 129, QualityProfileRef: "wl-at-1080p", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(currentDocument().WithTitle("Spirited Away").WithYear(2001).
				WithOriginalLanguage("ja").WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()))))
		require.NoError(t, err)
		waitForPhase(t, ctx, c, "avail-ns", "spirited-away")
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "spirited-away-abc1234567", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "spirited-away"},
				Path:     "/data/media/movies/Spirited Away (2001)/Spirited Away.mkv",
				Quality:  bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))
		audio := func(lang string) {
			t.Helper()
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "avail-ns").WithStatus(
				catalogac.MediaFileStatus().WithMediaInfo(commonv1.MediaInfo{Audio: []commonv1.AudioStream{{Language: lang}}})))
			require.NoError(t, err)
		}
		read := func(what string, ok func(m catalogv1alpha1.Movie) bool) catalogv1alpha1.Movie {
			t.Helper()
			var got catalogv1alpha1.Movie
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "spirited-away"}, &got) == nil && ok(got)
			}, 5*time.Second, 20*time.Millisecond, what)
			return got
		}
		cond := func(m catalogv1alpha1.Movie, typ string) *metav1.Condition {
			return k8s.FindCondition(m.Status.Conditions, typ)
		}

		audio("kor")
		got := read("a Korean-only file of a Japanese film must read WrongLanguage", func(m catalogv1alpha1.Movie) bool {
			w := cond(m, catalogv1alpha1.MovieConditionWrongLanguage)
			return w != nil && w.Status == metav1.ConditionTrue
		})
		assert.False(t, got.Status.CutoffMet)
		assert.Equal(t, catalogv1alpha1.MoviePhaseCutoffUnmet, got.Status.Phase)
		require.NotNil(t, cond(got, catalogv1alpha1.MovieConditionCutoffMet))
		assert.Equal(t, "WrongLanguage", cond(got, catalogv1alpha1.MovieConditionCutoffMet).Reason)

		audio("jpn")
		got = read("a Japanese file must clear WrongLanguage", func(m catalogv1alpha1.Movie) bool {
			w := cond(m, catalogv1alpha1.MovieConditionWrongLanguage)
			return w != nil && w.Status == metav1.ConditionFalse
		})
		assert.True(t, got.Status.CutoffMet)

		audio("kor")
		var cur catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: mf.Name}, &cur))
		patch := client.MergeFrom(cur.DeepCopy())
		cur.Spec.Original = new(false)
		require.NoError(t, c.Patch(ctx, &cur, patch, client.FieldOwner(string(k8s.ManagerImportWorker))))
		got = read("a transcoded Korean file must read Transcoded", func(m catalogv1alpha1.Movie) bool {
			return m.Status.Phase == catalogv1alpha1.MoviePhaseTranscoded
		})
		assert.True(t, got.Status.CutoffMet, "a transcoded file is final")
		require.NotNil(t, cond(got, catalogv1alpha1.MovieConditionWrongLanguage))
		assert.Equal(t, metav1.ConditionTrue, cond(got, catalogv1alpha1.MovieConditionWrongLanguage).Status)
	})

	t.Run("the file's size, codec, HDR and audio languages are the Movie's, and a probe alone moves them", func(t *testing.T) {
		// The stateless ui design (2026-12-03): the library page sorts and
		// filters movies by these without reading their files.
		require.NoError(t, c.Create(ctx, testQualityProfile("avail-ns", "facts-at-1080p", "Bluray-1080p")))
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "paprika", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 4977, QualityProfileRef: "facts-at-1080p", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(currentDocument().WithTitle("Paprika").WithYear(2006).
				WithOriginalLanguage("ja").WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()))))
		require.NoError(t, err)
		waitForPhase(t, ctx, c, "avail-ns", "paprika")
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "paprika-abc1234567", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef:  commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "paprika"},
				Path:      "/data/media/movies/Paprika (2006)/Paprika.mkv",
				Quality:   commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone},
				SizeBytes: 7_340_032_000,
			},
		}
		require.NoError(t, c.Create(ctx, mf))
		probe := func(codec string, hdr commonv1.HdrFormat, langs ...string) {
			t.Helper()
			mi := commonv1.MediaInfo{VideoCodec: codec, Hdr: hdr}
			for _, l := range langs {
				mi.Audio = append(mi.Audio, commonv1.AudioStream{Language: l})
			}
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "avail-ns").WithStatus(
				catalogac.MediaFileStatus().WithMediaInfo(mi)))
			require.NoError(t, err)
		}
		facts := func(what string, ok func(m catalogv1alpha1.Movie) bool) catalogv1alpha1.Movie {
			t.Helper()
			var got catalogv1alpha1.Movie
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "paprika"}, &got) == nil && ok(got)
			}, 5*time.Second, 20*time.Millisecond, what)
			return got
		}

		got := facts("an unprobed file's size must be the Movie's", func(m catalogv1alpha1.Movie) bool { return m.Status.FileSizeBytes == 7_340_032_000 })
		assert.Empty(t, got.Status.FileVideoCodec, "no probe, no codec")

		probe("h264", commonv1.HdrFormatNone, "jpn", "eng", "jpn")
		got = facts("a probe's codec must be the Movie's", func(m catalogv1alpha1.Movie) bool { return m.Status.FileVideoCodec == "h264" })
		assert.Equal(t, commonv1.HdrFormatNone, got.Status.FileHdr)
		assert.Equal(t, []string{"ja", "en"}, got.Status.FileAudioLanguages, "each language once, in track order")

		// The same tracks: only the codec and HDR move, which no other input
		// of the Movie's status reads (remediation.FileSignature).
		probe("hevc", commonv1.HdrFormatHDR10, "jpn", "eng", "jpn")
		got = facts("a re-probe alone must move the codec and HDR", func(m catalogv1alpha1.Movie) bool {
			return m.Status.FileVideoCodec == "hevc" && m.Status.FileHdr == commonv1.HdrFormatHDR10
		})
		assert.Equal(t, []string{"ja", "en"}, got.Status.FileAudioLanguages)

		require.NoError(t, c.Delete(ctx, mf))
		got = facts("a Movie with no file must hold no facts", func(m catalogv1alpha1.Movie) bool { return !m.Status.HasFile })
		assert.Zero(t, got.Status.FileSizeBytes)
		assert.Empty(t, got.Status.FileVideoCodec)
		assert.Empty(t, got.Status.FileHdr)
		assert.Empty(t, got.Status.FileAudioLanguages)
	})

	t.Run("a dual-audio profile reports status.audio and never blocks the video for a missing dub", func(t *testing.T) {
		// Anime dual-audio spec §5.3: a Japanese-only file under [en, original]
		// with grafting on is missing English, and that is the graft's job.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		qp := testQualityProfile("avail-ns", "dual-at-1080p", "Bluray-1080p")
		qp.Spec.Audio = &catalogv1alpha1.AudioPolicy{Languages: []string{"en", "original"}, Graft: true}
		require.NoError(t, c.Create(ctx, qp))
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "perfect-blue", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 10494, QualityProfileRef: "dual-at-1080p", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
			},
		}
		require.NoError(t, c.Create(ctx, m))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(currentDocument().WithTitle("Perfect Blue").WithYear(1997).
				WithOriginalLanguage("ja").WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()))))
		require.NoError(t, err)
		waitForPhase(t, ctx, c, "avail-ns", "perfect-blue")
		ref := commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "perfect-blue"}
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "perfect-blue-dual123456", Namespace: "avail-ns"},
			Spec:       catalogv1alpha1.MediaFileSpec{MediaRef: ref, Path: "/data/media/x/perfect-blue.mkv", Quality: bluray},
		}
		require.NoError(t, c.Create(ctx, mf))
		audio := func(langs ...string) {
			t.Helper()
			var a []commonv1.AudioStream
			for _, l := range langs {
				a = append(a, commonv1.AudioStream{Language: l})
			}
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "avail-ns").WithStatus(
				catalogac.MediaFileStatus().WithMediaInfo(commonv1.MediaInfo{Audio: a})))
			require.NoError(t, err)
		}
		var got catalogv1alpha1.Movie
		read := func(what string, ok func() bool) {
			t.Helper()
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "perfect-blue"}, &got) == nil && ok()
			}, 5*time.Second, 20*time.Millisecond, what)
		}
		audio("jpn")
		read("status.audio never reported the missing dub", func() bool {
			return got.Status.Audio != nil && len(got.Status.Audio.Missing) == 1 && got.Status.Audio.Missing[0] == "en"
		})
		assert.Equal(t, []string{"en", "ja"}, got.Status.Audio.Wanted)
		assert.Equal(t, []string{"ja"}, got.Status.Audio.Present)
		assert.Equal(t, "searching", got.Status.Audio.Graft, "missing a dub, nothing under way: the donor search is due")
		assert.True(t, got.Status.CutoffMet, "a missing dub never blocks the video: grafting fills it")

		audio("eng", "jpn")
		read("a dual-audio file must empty status.audio.missing", func() bool {
			return got.Status.Audio != nil && len(got.Status.Audio.Missing) == 0 && len(got.Status.Audio.Present) == 2
		})
	})
}

// statusFieldOwners returns the field managers whose status-subresource
// managedFields entry claims f:status.f:<field> on obj, sorted. This is the
// one place an over-claim is visible at all: pkg/k8s forces ownership, so a
// second writer never raises a conflict (CLAUDE.md, "A double-claim is
// silent").
func statusFieldOwners(t *testing.T, obj client.Object, field string) []string {
	t.Helper()
	var owners []string
	for _, e := range obj.GetManagedFields() {
		if e.FieldsV1 == nil {
			continue
		}
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(e.FieldsV1.GetRawBytes(), &fields))
		raw, ok := fields["f:status"]
		if !ok {
			continue
		}
		var status map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &status))
		if _, ok := status["f:"+field]; ok {
			owners = append(owners, e.Manager)
		}
	}
	sort.Strings(owners)
	return owners
}

// hasEvent reports whether an events.k8s.io/v1 Event with reason regards
// the named Movie -- what `kubectl describe movie` shows.
func hasEvent(ctx context.Context, c client.Client, ns, name, reason string) bool {
	var list eventsv1.EventList
	if err := c.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return false
	}
	for _, e := range list.Items {
		if e.Regarding.Kind == "Movie" && e.Regarding.Name == name && e.Reason == reason {
			return true
		}
	}
	return false
}

// newBareTestClient starts its own envtest apiserver and returns a plain
// (uncached) client, for scenarios whose Reconcile call never reaches a
// field-indexed List (only a manager's cache serves those -- see
// startManager's doc) and that must not be reconciled a second time by an
// auto-wired controller racing the test's own direct Reconcile call.
func newBareTestClient(t *testing.T) client.Client {
	t.Helper()
	cfg := newTestConfig(t)
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	return c
}

// TestMovieReconcilerQueueFull proves ErrQueueFull from Publish sets
// QueueFull=True and requeues after exactly one minute, without touching
// MetadataReady (§Step 6 queue full). It uses a bare, uncached client with
// no controller wired to it at all -- the QueueFull branch returns before
// reconcileNormal ever reaches the MediaFile field-indexed List, so no cache
// is needed, and running without one keeps this the only reconciler ever
// touching this object (no race with an auto-wired real-bus controller).
func TestMovieReconcilerQueueFull(t *testing.T) {
	ctx := context.Background()
	c := newBareTestClient(t)
	require.NoError(t, c.Create(ctx, testNamespace("queuefull-ns")))

	m := &catalogv1alpha1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat-2", Namespace: "queuefull-ns"},
		Spec:       catalogv1alpha1.MovieSpec{TmdbID: 950, QualityProfileRef: "none", RootFolderRef: "none"},
	}
	require.NoError(t, c.Create(ctx, m))

	r := &movie.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
		Bus: fakePublisher{err: events.ErrQueueFull},
	}
	res, err := r.ReconcileItem(ctx, types.NamespacedName{Namespace: "queuefull-ns", Name: "heat-2"})
	require.NoError(t, err)
	assert.Equal(t, time.Minute, res.RequeueAfter)

	var got catalogv1alpha1.Movie
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "queuefull-ns", Name: "heat-2"}, &got))
	cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionQueueFull)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)

	metaReady := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionMetadataReady)
	assert.Nil(t, metaReady, "MetadataReady must be left untouched when the publish never happened")
}

// TestMovieReconcilerTransientFailuresPreserveSteadyState is the review's
// mandatory regression case: TestMovieReconcilerQueueFull and
// TestMovieReconcilerAvailabilityAndPath's RootFolder coverage both start
// from a freshly-created object with no prior status, so there is nothing
// for a buggy early return to release -- this drives a Movie to a genuine
// steady state (Imported, with a file, quality, path and availability)
// FIRST, then triggers each transient failure and asserts every one of
// those fields survives. Without the reassertKnownStatus fix, both early
// returns build a status apply containing only
// ObservedGeneration/AddOptionsApplied/Conditions and PatchStatus releases
// everything else this manager previously sent -- a healthy Movie reset to
// zero by a blip in a metadata-queue publish or a momentary RootFolder
// lookup failure, with its conditions left describing the phase it no
// longer has.
func TestMovieReconcilerTransientFailuresPreserveSteadyState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("transient-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("transient-ns", "movies-root", "/data/media/movies")))
	require.NoError(t, c.Create(ctx, testQualityProfile("transient-ns", "cutoff-met-at-1080p", "Bluray-1080p")))

	driveToImported := func(t *testing.T, name string, tmdbID int64) reconcile.Request {
		t.Helper()
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		yesterday := metav1.NewTime(time.Now().Add(-24 * time.Hour))

		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "transient-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: tmdbID, QualityProfileRef: "cutoff-met-at-1080p", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityReleased,
			},
		}
		require.NoError(t, c.Create(ctx, m))

		metaAC := catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().WithTitle("Steady State").WithYear(2020).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).
					WithDigitalRelease(yesterday).WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, metaAC)
		require.NoError(t, err)
		waitForCachedMetadata(t, ctx, c, "transient-ns", name)

		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "transient-ns", Name: name}}
		r := &movie.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: fakePublisher{}}
		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		waitForPhase(t, ctx, c, "transient-ns", name)

		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: name + "-abc1234567", Namespace: "transient-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: name},
				Path:     "/data/media/movies/Steady State (2020)/Steady State.mkv",
				Quality:  bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.MediaFile
			return c.Get(ctx, types.NamespacedName{Namespace: "transient-ns", Name: mf.Name}, &got) == nil
		}, 5*time.Second, 10*time.Millisecond)

		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		var got catalogv1alpha1.Movie
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.MoviePhaseImported
		}, 5*time.Second, 10*time.Millisecond, "setup: movie never reached Imported")
		require.True(t, got.Status.Available)
		require.NotNil(t, got.Status.FileRef)
		require.NotNil(t, got.Status.FileQuality)
		require.NotEmpty(t, got.Status.Path)
		return req
	}

	t.Run("QueueFull on a stale-metadata publish does not release the steady state", func(t *testing.T) {
		req := driveToImported(t, "queuefull-steady", 9001)

		var before catalogv1alpha1.Movie
		require.NoError(t, c.Get(ctx, req.NamespacedName, &before))

		// Force a fresh staleness decision on the next reconcile by backdating
		// status.metadata.refreshedAt well past the RefreshTTL, exactly as a
		// real metadata-gateway write would eventually require a new fetch.
		oldRefresh := metav1.NewTime(time.Now().Add(-10 * 24 * time.Hour))
		staleAC := catalogac.Movie(before.Name, before.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().WithTitle("Steady State").WithYear(2020).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).
					WithDigitalRelease(metav1.NewTime(time.Now().Add(-24 * time.Hour))).
					WithRefreshedAt(oldRefresh),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, staleAC)
		require.NoError(t, err)
		// A tolerant "is it old now" check, not exact equality: the apiserver
		// round-trips metav1.Time through RFC 3339 at one-second precision,
		// so the in-memory oldRefresh (full Go time.Time precision) never
		// exactly equals what a subsequent Get reads back.
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil || got.Status.Metadata == nil {
				return false
			}
			return got.Status.Metadata.RefreshedAt.Time.Before(time.Now().Add(-5 * 24 * time.Hour))
		}, 5*time.Second, 10*time.Millisecond)

		r2 := &movie.Reconciler{
			Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: fakePublisher{err: events.ErrQueueFull},
		}
		res, err := r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		assert.Equal(t, time.Minute, res.RequeueAfter)

		// Same cache-staleness reasoning as elsewhere: poll for the
		// QueueFull condition before reading the rest of the object, rather
		// than a single Get immediately after Reconcile's own PatchStatus.
		var after catalogv1alpha1.Movie
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &after); err != nil {
				return false
			}
			cond := k8s.FindCondition(after.Status.Conditions, catalogv1alpha1.MovieConditionQueueFull)
			return cond != nil && cond.Status == metav1.ConditionTrue
		}, 5*time.Second, 10*time.Millisecond)

		assert.Equal(t, catalogv1alpha1.MoviePhaseImported, after.Status.Phase, "QueueFull must not release Phase")
		assert.True(t, after.Status.Available, "QueueFull must not release Available")
		assert.Equal(t, before.Status.Path, after.Status.Path, "QueueFull must not release Path")
		assert.True(t, after.Status.HasFile, "QueueFull must not release HasFile")
		require.NotNil(t, after.Status.FileRef)
		assert.Equal(t, *before.Status.FileRef, *after.Status.FileRef, "QueueFull must not release FileRef")
		require.NotNil(t, after.Status.FileQuality)
		assert.Equal(t, *before.Status.FileQuality, *after.Status.FileQuality, "QueueFull must not release FileQuality")
		assert.Equal(t, before.Status.FileFormatScore, after.Status.FileFormatScore, "QueueFull must not release FileFormatScore")
		assert.Equal(t, before.Status.CutoffMet, after.Status.CutoffMet, "QueueFull must not release CutoffMet")
	})

	t.Run("RootFolderNotFound does not release the steady state", func(t *testing.T) {
		req := driveToImported(t, "rootfolder-steady", 9002)

		var before catalogv1alpha1.Movie
		require.NoError(t, c.Get(ctx, req.NamespacedName, &before))

		// A plain Update, not a merge patch: this main-resource write never
		// touches the status subresource (the CRD has one, so Update cannot
		// affect it even if it tried), and startCacheOnly has no auto-wired
		// controller racing this write, so there is no concurrent-writer
		// reason to prefer a patch here.
		var withMissingRoot catalogv1alpha1.Movie
		require.NoError(t, c.Get(ctx, req.NamespacedName, &withMissingRoot))
		withMissingRoot.Spec.RootFolderRef = "does-not-exist"
		require.NoError(t, c.Update(ctx, &withMissingRoot))
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
				return false
			}
			return got.Spec.RootFolderRef == "does-not-exist"
		}, 5*time.Second, 10*time.Millisecond)

		r2 := &movie.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: fakePublisher{}}
		res, err := r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		assert.Equal(t, time.Minute, res.RequeueAfter)

		// Same cache-staleness reasoning as elsewhere: poll for the
		// RootFolderNotFound reason before reading the rest of the object.
		var after catalogv1alpha1.Movie
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &after); err != nil {
				return false
			}
			cond := k8s.FindCondition(after.Status.Conditions, k8s.ConditionReady)
			return cond != nil && cond.Reason == "RootFolderNotFound"
		}, 5*time.Second, 10*time.Millisecond)
		cond := k8s.FindCondition(after.Status.Conditions, k8s.ConditionReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Equal(t, "RootFolderNotFound", cond.Reason)

		assert.Equal(t, catalogv1alpha1.MoviePhaseImported, after.Status.Phase, "RootFolderNotFound must not release Phase")
		assert.True(t, after.Status.Available, "RootFolderNotFound must not release Available")
		assert.Equal(t, before.Status.Path, after.Status.Path, "RootFolderNotFound must not release Path")
		assert.True(t, after.Status.HasFile, "RootFolderNotFound must not release HasFile")
		require.NotNil(t, after.Status.FileRef)
		assert.Equal(t, *before.Status.FileRef, *after.Status.FileRef, "RootFolderNotFound must not release FileRef")
		require.NotNil(t, after.Status.FileQuality)
		assert.Equal(t, *before.Status.FileQuality, *after.Status.FileQuality, "RootFolderNotFound must not release FileQuality")
		assert.Equal(t, before.Status.FileFormatScore, after.Status.FileFormatScore, "RootFolderNotFound must not release FileFormatScore")
		assert.Equal(t, before.Status.CutoffMet, after.Status.CutoffMet, "RootFolderNotFound must not release CutoffMet")
	})

	// Task F1 (2026-11-10 design §5.5): a folder the shared rule cannot
	// render is a reported problem, Ready False reason FolderUnrenderable
	// with the steady state kept, never an error that would back the movie
	// off for good. The trigger is a spec.folder naming the root's parent,
	// which path.Join had read as the parent itself (status.path
	// "/data/media") and catalogctx.ItemFolder refuses.
	t.Run("a folder the rule cannot render reports FolderUnrenderable and keeps the steady state", func(t *testing.T) {
		req := driveToImported(t, "folder-steady", 9003)

		var before catalogv1alpha1.Movie
		require.NoError(t, c.Get(ctx, req.NamespacedName, &before))

		setFolder := func(t *testing.T, folder *string) {
			t.Helper()
			require.Eventually(t, func() bool {
				var current catalogv1alpha1.Movie
				if err := c.Get(ctx, req.NamespacedName, &current); err != nil {
					return false
				}
				current.Spec.Folder = folder
				return c.Update(ctx, &current) == nil
			}, 5*time.Second, 10*time.Millisecond, "could not update spec.folder past a resourceVersion conflict")
			require.Eventually(t, func() bool {
				var got catalogv1alpha1.Movie
				if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
					return false
				}
				return (got.Spec.Folder == nil) == (folder == nil) && (folder == nil || *got.Spec.Folder == *folder)
			}, 5*time.Second, 10*time.Millisecond)
		}
		setFolder(t, new(".."))

		r2 := &movie.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: fakePublisher{}}
		res, err := r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err, "an unrenderable folder is reported, never returned as an error")
		assert.Equal(t, time.Minute, res.RequeueAfter)

		var after catalogv1alpha1.Movie
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &after); err != nil {
				return false
			}
			cond := k8s.FindCondition(after.Status.Conditions, k8s.ConditionReady)
			return cond != nil && cond.Reason == catalogctx.ReasonFolderUnrenderable
		}, 5*time.Second, 10*time.Millisecond, "Ready never read FolderUnrenderable")
		cond := k8s.FindCondition(after.Status.Conditions, k8s.ConditionReady)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Contains(t, cond.Message, `".."`, "the message names the component the rule refused")
		assert.Equal(t, catalogv1alpha1.MoviePhaseImported, after.Status.Phase, "FolderUnrenderable must not release Phase")
		assert.Equal(t, before.Status.Path, after.Status.Path, "FolderUnrenderable keeps the path the movie had, never the root's parent")
		assert.True(t, after.Status.HasFile, "FolderUnrenderable must not release HasFile")
		require.NotNil(t, after.Status.FileRef)
		assert.Equal(t, *before.Status.FileRef, *after.Status.FileRef, "FolderUnrenderable must not release FileRef")

		// The override cleared, the next pass renders the folder again.
		setFolder(t, nil)
		_, err = r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Movie
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
				return false
			}
			cond := k8s.FindCondition(got.Status.Conditions, k8s.ConditionReady)
			return cond != nil && cond.Reason != catalogctx.ReasonFolderUnrenderable && got.Status.Path == before.Status.Path
		}, 5*time.Second, 10*time.Millisecond, "Ready never recovered once the folder rendered again")
	})
}

// TestMovieReconcilerAvailabilityAndPath covers: with fresh cached metadata
// and a resolvable RootFolder, status.available/path/phase are computed end
// to end and RequeueAfter tracks availableAt (§Step 7). It uses
// startCacheOnly (a real cache, no auto-wired controller) and calls
// r.ReconcileItem directly so the RequeueAfter
// return value can be asserted precisely, without a second, auto-wired
// reconciler racing these newly-created objects' first finalizer-add.
func TestMovieReconcilerAvailabilityAndPath(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(ctx, events.Default()))

	c := startCacheOnly(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("avail-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("avail-ns", "movies-root", "/data/media/movies")))

	r := &movie.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: bus}

	t.Run("available now", func(t *testing.T) {
		yesterday := metav1.NewTime(time.Now().Add(-24 * time.Hour))
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "inception", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 27205, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityReleased,
			},
		}
		require.NoError(t, c.Create(ctx, m))

		metaAC := catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().
					WithTitle("Inception").WithYear(2010).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).
					WithDigitalRelease(yesterday).
					WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, metaAC)
		require.NoError(t, err)
		waitForCachedMetadata(t, ctx, c, "avail-ns", "inception")

		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "avail-ns", Name: "inception"}}
		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		got := waitForPhase(t, ctx, c, "avail-ns", "inception")
		assert.True(t, got.Status.Available)
		assert.Equal(t, catalogv1alpha1.MoviePhaseWanted, got.Status.Phase)
		assert.Equal(t, "/data/media/movies/Inception (2010) [tmdbid-27205]", got.Status.Path)
		// The written status.path is the folder the import places the file
		// in (catalogctx.MovieFilePath), rendered from the object the
		// apiserver holds: the reconciler's own naming context and the
		// import's agree (the F1 fix round, 2026-11-10).
		var rf catalogv1alpha1.RootFolder
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: got.Namespace, Name: got.Spec.RootFolderRef}, &rf))
		mc, ok := catalogctx.Movie(&got)
		require.True(t, ok)
		file, ferr := catalogctx.MovieFilePath(&rf, &got, mc, ".mkv")
		require.NoError(t, ferr)
		assert.Equal(t, got.Status.Path, filepath.Dir(file), "status.path is the folder the import places the file in")
		cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionAvailable)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionTrue, cond.Status)
	})

	t.Run("available in the future requeues near availableAt", func(t *testing.T) {
		future := metav1.NewTime(time.Now().Add(72 * time.Hour))
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "dune-part-three", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 111, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityReleased,
			},
		}
		require.NoError(t, c.Create(ctx, m))

		metaAC := catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().
					WithTitle("Dune Part Three").WithYear(2027).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).
					WithDigitalRelease(future).
					WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, metaAC)
		require.NoError(t, err)
		waitForCachedMetadata(t, ctx, c, "avail-ns", "dune-part-three")

		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "avail-ns", Name: "dune-part-three"}}
		res, err := r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		got := waitForPhase(t, ctx, c, "avail-ns", "dune-part-three")
		assert.Equal(t, catalogv1alpha1.MoviePhaseUnavailable, got.Status.Phase)
		// The pass is owed at the sooner of its availability and its
		// document's refresh (a film with a release ahead refreshes daily,
		// up to a sixteenth of that late), which is the refresh here.
		assert.GreaterOrEqual(t, res.RequeueAfter, 24*time.Hour-10*time.Second)
		assert.Less(t, res.RequeueAfter, 24*time.Hour+24*time.Hour/16)
	})

	t.Run("available before its document is due requeues near availableAt", func(t *testing.T) {
		soon := metav1.NewTime(time.Now().Add(3 * time.Hour))
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "out-tonight", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 224, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityReleased,
			},
		}
		require.NoError(t, c.Create(ctx, m))

		metaAC := catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().
					WithTitle("Out Tonight").WithYear(2026).
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).
					WithDigitalRelease(soon).
					WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, metaAC)
		require.NoError(t, err)
		waitForCachedMetadata(t, ctx, c, "avail-ns", "out-tonight")

		res, err := r.ReconcileItem(ctx, types.NamespacedName{Namespace: "avail-ns", Name: "out-tonight"})
		require.NoError(t, err)
		assert.InDelta(t, 3*time.Hour.Seconds(), res.RequeueAfter.Seconds(), 10)
	})

	t.Run("never available requeues only for its document's refresh", func(t *testing.T) {
		m := &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "unknown-release", Namespace: "avail-ns"},
			Spec: catalogv1alpha1.MovieSpec{
				TmdbID: 222, QualityProfileRef: "none", RootFolderRef: "movies-root",
				MinimumAvailability: catalogv1alpha1.MinimumAvailabilityReleased,
			},
		}
		require.NoError(t, c.Create(ctx, m))

		metaAC := catalogac.Movie(m.Name, m.Namespace).WithStatus(
			catalogac.MovieStatus().WithMetadata(
				currentDocument().
					WithTitle("Unknown Release").
					WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).
					WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogWorker, metaAC)
		require.NoError(t, err)
		waitForCachedMetadata(t, ctx, c, "avail-ns", "unknown-release")

		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "avail-ns", Name: "unknown-release"}}
		res, err := r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		// A zero availableAt must never feed RequeueAfter: the pass is owed
		// when the document is due (a released film's week), which is how a
		// film with no dates learns them.
		assert.GreaterOrEqual(t, res.RequeueAfter, 7*24*time.Hour-10*time.Second)

		got := waitForPhase(t, ctx, c, "avail-ns", "unknown-release")
		assert.False(t, got.Status.Available)
		assert.Equal(t, catalogv1alpha1.MoviePhaseUnavailable, got.Status.Phase)

		// A second pass of a film not yet available writes nothing: its
		// Available condition was marked True and then False in each pass,
		// which moved the condition's transition time, and with it the
		// object, every time (found by the shadow start: two films on talos
		// wrote at every manager start, 2026-11-28).
		was := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.MovieConditionAvailable)
		require.NotNil(t, was)
		require.Equal(t, metav1.ConditionFalse, was.Status)
		time.Sleep(1100 * time.Millisecond) // a transition time is kept to the second
		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		// The cache follows a write a moment later: the object is watched
		// for one, not read once.
		assert.Never(t, func() bool {
			var again catalogv1alpha1.Movie
			if err := c.Get(ctx, req.NamespacedName, &again); err != nil {
				return false
			}
			now := k8s.FindCondition(again.Status.Conditions, catalogv1alpha1.MovieConditionAvailable)
			return again.ResourceVersion != got.ResourceVersion || now == nil || !now.LastTransitionTime.Equal(&was.LastTransitionTime)
		}, 3*time.Second, 50*time.Millisecond, "a pass of a film not yet available wrote its status again, its Available condition's transition time moved")
	})
}

// recordingPublisher records every subject and envelope id it is asked to
// publish, in order.
type recordingPublisher struct {
	mu       sync.Mutex
	subjects []string
	ids      []string
}

func (p *recordingPublisher) Publish(_ context.Context, subject string, e *events.Envelope, _ ...events.PublishOption) (events.Receipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subjects = append(p.subjects, subject)
	p.ids = append(p.ids, e.ID)
	return events.Receipt{}, nil
}

// catalogSubjects returns the recorded clustarr.evt.catalog.* subjects with
// the trailing uid token cut off, in order, so a test can compare them
// without knowing the Movie's UID -- one per distinct envelope id, which is
// what the EVENTS stream keeps: a reconcile reading a cache that has not yet
// seen its own last apply re-observes the same edge and republishes the
// same id, and the stream's duplicate window drops the copy.
func (p *recordingPublisher) catalogSubjects() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	seen := map[string]bool{}
	for i, s := range p.subjects {
		if !strings.HasPrefix(s, "clustarr.evt.catalog.") || seen[p.ids[i]] {
			continue
		}
		seen[p.ids[i]] = true
		out = append(out, s[:strings.LastIndex(s, ".")])
	}
	return out
}

// TestMovieReconcilerPublishesCatalogEvents drives one Movie through its
// whole life by direct Reconcile calls and asserts the catalog domain events
// it publishes, in order: added on the first reconcile, the file imported,
// updated on a spec edit, the file replaced by a newer one, the file
// deleted, and the Movie deleted. Each is published under one envelope id
// however many times the reconcile runs between edges, because the id is a
// function of the edge, not of the reconcile that saw it.
func TestMovieReconcilerPublishesCatalogEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	const ns = "events-ns"
	require.NoError(t, c.Create(ctx, testNamespace(ns)))
	require.NoError(t, c.Create(ctx, testRootFolder(ns, "movies-root", "/data/media/movies")))
	require.NoError(t, c.Create(ctx, testQualityProfile(ns, "events-1080p", "Bluray-1080p")))

	pub := &recordingPublisher{}
	rec := k8sevents.NewFakeRecorder(64)
	r := &movie.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: rec, Bus: pub}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "heat"}}

	m := &catalogv1alpha1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: ns},
		Spec: catalogv1alpha1.MovieSpec{
			TmdbID: 949, QualityProfileRef: "events-1080p", RootFolderRef: "movies-root",
			MinimumAvailability: catalogv1alpha1.MinimumAvailabilityTBA,
		},
	}
	require.NoError(t, c.Create(ctx, m))
	_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, catalogac.Movie(m.Name, ns).WithStatus(
		catalogac.MovieStatus().WithMetadata(currentDocument().WithTitle("Heat").WithYear(1995).
			WithStatus(catalogv1alpha1.MovieReleaseStatusReleased).WithRefreshedAt(metav1.Now()))))
	require.NoError(t, err)
	waitForCachedMetadata(t, ctx, c, ns, "heat")

	reconcileUntil := func(what string, cond func(catalogv1alpha1.Movie) bool) {
		t.Helper()
		require.Eventually(t, func() bool {
			if _, err := r.ReconcileItem(ctx, req.NamespacedName); err != nil {
				return false
			}
			var got catalogv1alpha1.Movie
			return c.Get(ctx, req.NamespacedName, &got) == nil && cond(got)
		}, 10*time.Second, 50*time.Millisecond, what)
	}

	reconcileUntil("first reconcile", func(got catalogv1alpha1.Movie) bool { return got.Status.AddOptionsApplied })
	// A second pass over the same state announces nothing new.
	_, err = r.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)
	assert.Equal(t, []string{"clustarr.evt.catalog.movie.added"}, pub.catalogSubjects())

	bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
	first := &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "heat-first00001", Namespace: ns},
		Spec: catalogv1alpha1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"},
			Path:     "/data/media/movies/Heat (1995)/Heat.mkv", Quality: bluray,
		},
	}
	require.NoError(t, c.Create(ctx, first))
	reconcileUntil("the first file", func(got catalogv1alpha1.Movie) bool {
		return got.Status.FileRef != nil && *got.Status.FileRef == first.Name
	})

	var live catalogv1alpha1.Movie
	require.NoError(t, c.Get(ctx, req.NamespacedName, &live))
	patch := client.MergeFrom(live.DeepCopy())
	live.Spec.Tags = []string{"edited"}
	require.NoError(t, c.Patch(ctx, &live, patch))
	reconcileUntil("the spec edit", func(got catalogv1alpha1.Movie) bool {
		return got.Generation > 1 && got.Status.ObservedGeneration == got.Generation
	})

	// PickMediaFile takes the newest of the files flagged Original (both
	// are: spec.original defaults to true); creation timestamps have
	// one-second resolution, so wait one out.
	time.Sleep(1100 * time.Millisecond)
	second := first.DeepCopy()
	second.ObjectMeta = metav1.ObjectMeta{Name: "heat-second0001", Namespace: ns}
	second.Spec.Path = "/data/media/movies/Heat (1995)/Heat.2160p.mkv"
	require.NoError(t, c.Create(ctx, second))
	reconcileUntil("the replacement", func(got catalogv1alpha1.Movie) bool {
		return got.Status.FileRef != nil && *got.Status.FileRef == second.Name
	})

	require.NoError(t, c.Delete(ctx, first))
	require.NoError(t, c.Delete(ctx, second))
	reconcileUntil("the file removal", func(got catalogv1alpha1.Movie) bool { return got.Status.FileRef == nil })

	require.NoError(t, c.Delete(ctx, &catalogv1alpha1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: ns}}))
	require.Eventually(t, func() bool {
		var got catalogv1alpha1.Movie
		return c.Get(ctx, req.NamespacedName, &got) == nil && k8s.IsDeleting(&got)
	}, 5*time.Second, 20*time.Millisecond)
	_, err = r.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)

	assert.Equal(t, []string{
		"clustarr.evt.catalog.movie.added",
		"clustarr.evt.catalog.mediafile.imported",
		"clustarr.evt.catalog.movie.updated",
		"clustarr.evt.catalog.mediafile.replaced",
		"clustarr.evt.catalog.mediafile.deleted",
		"clustarr.evt.catalog.movie.deleted",
	}, pub.catalogSubjects())

	// The recorder saw the phase edges, Wanted -> Imported and back.
	var notes []string
	for len(rec.Events) > 0 {
		notes = append(notes, <-rec.Events)
	}
	assert.Contains(t, notes, "Normal Imported phase Wanted -> Imported")
	assert.Contains(t, notes, "Normal Wanted phase Imported -> Wanted")
}

// metadataFilters are the topology's metadata consumer's filters, which a
// subscription binding it names.
func metadataFilters(t *testing.T) []string {
	t.Helper()
	spec, ok := events.Default().Consumer(events.ConsumerCatalogMetadata)
	require.True(t, ok, "the topology has no %s consumer", events.ConsumerCatalogMetadata)
	return spec.Filters
}
