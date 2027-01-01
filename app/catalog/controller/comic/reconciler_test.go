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

package comic_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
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
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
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

func testNamespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func testRootFolder(ns, name, path string) *catalogv1alpha1.RootFolder {
	return &catalogv1alpha1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1alpha1.RootFolderSpec{Path: path, Kind: catalogv1alpha1.RootFolderKindComic},
	}
}

// fakeIssueRPC implements the issue-listing half of the reconciler's
// bus.Request, matching lookupIssues' contract (app/catalog/metadata/rpc.go):
// Kind: MediaKindIssue, Results [][]byte of JSON metadata.ComicIssue.
type fakeIssueRPC struct {
	issues []metadata.ComicIssue
	err    error
	calls  atomic.Int64

	mu      sync.Mutex
	lastIDs map[string]string
}

// requestedIDs is the IDs map of the last issue-listing request.
func (f *fakeIssueRPC) requestedIDs() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastIDs
}

func (f *fakeIssueRPC) Request(_ context.Context, _ string, in, out any) error {
	f.calls.Add(1)
	if req, ok := in.(schema.MetadataRequest); ok {
		f.mu.Lock()
		f.lastIDs = req.IDs
		f.mu.Unlock()
	}
	if f.err != nil {
		return f.err
	}
	resp, ok := out.(*schema.MetadataResponse)
	if !ok {
		return errors.New("unexpected out type")
	}
	resp.Kind = commonv1.MediaKindIssue
	for _, iss := range f.issues {
		b, err := json.Marshal(iss)
		if err != nil {
			return err
		}
		resp.Results = append(resp.Results, b)
	}
	return nil
}

// combinedBus satisfies the reconciler's narrowed bus interface (events.
// Publisher + Request) by pairing a real/fake Publisher with a swappable
// Request implementation, the same shape as series_test's combinedBus.
type combinedBus struct {
	events.Publisher
	requester interface {
		Request(ctx context.Context, subject string, in, out any) error
	}
}

func (c combinedBus) Request(ctx context.Context, subject string, in, out any) error {
	return c.requester.Request(ctx, subject, in, out)
}

// fakePublisher is a tiny local Publisher that always returns err (or nil),
// and counts calls so a test can assert the mangadex short-circuit never
// invokes it.
type fakePublisher struct {
	err   error
	calls atomic.Int64
}

func (f *fakePublisher) Publish(_ context.Context, _ string, _ *events.Envelope, _ ...events.PublishOption) (events.Receipt, error) {
	f.calls.Add(1)
	return events.Receipt{}, f.err
}

type reconcileCounter struct{ n atomic.Int64 }

func (c *reconcileCounter) inc()         { c.n.Add(1) }
func (c *reconcileCounter) count() int64 { return c.n.Load() }

// startManager runs a real comic.Reconciler on a real ctrl.Manager backed by
// the envtest apiserver as the remediation loop runs it (itemtest.Start),
// starts it, and waits for the cache to sync. Every scenario needing the
// auto-wired item path lives as a t.Run under one Test function that calls
// this once.
func startManager(t *testing.T, ctx context.Context, cfg *rest.Config, bus combinedBus) (client.Client, *reconcileCounter) {
	t.Helper()
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)

	counter := &reconcileCounter{}
	r := &comic.Reconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		Recorder:    mgr.GetEventRecorder("comic"), // matches run.go's registration line verbatim
		Bus:         bus,
		OnReconcile: counter.inc,
	}
	require.NoError(t, remediation.RegisterIndexes(ctx, mgr.GetFieldIndexer()))
	require.NoError(t, itemtest.Start(mgr, map[remediation.KeyKind]rollup.Item{remediation.KindComic: r}))

	go func() { _ = mgr.Start(ctx) }()
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))
	return mgr.GetClient(), counter
}

// startCacheOnly starts a real ctrl.Manager's cache (so syncIssues' field-
// indexed List works) WITHOUT starting the Comic's item path on it, so
// nothing auto-reconciles. Used by tests that call r.ReconcileItem()
// directly. The index is the one comic.RegisterIndexes registers for the
// remediation loop.
func startCacheOnly(t *testing.T, ctx context.Context, cfg *rest.Config) client.Client {
	t.Helper()
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)

	require.NoError(t, comic.RegisterIndexes(ctx, mgr.GetFieldIndexer()))

	go func() { _ = mgr.Start(ctx) }()
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))
	return mgr.GetClient()
}

func mustGetComic(t *testing.T, ctx context.Context, c client.Client, ns, name string) catalogv1alpha1.Comic {
	t.Helper()
	var got catalogv1alpha1.Comic
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &got))
	return got
}

// TestComicReconcilerRealController is the one Test function that starts a
// real, auto-wired comic.Reconciler (startManager).
func TestComicReconcilerRealController(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	realBus := membus.New(nil)
	require.NoError(t, realBus.Ensure(ctx, events.Default()))

	requester := &fakeIssueRPC{}
	bus := combinedBus{Publisher: realBus, requester: requester}

	c, counter := startManager(t, ctx, cfg, bus)
	require.NoError(t, c.Create(ctx, testNamespace("comic-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("comic-ns", "comic-root", "/data/media/comics")))

	t.Run("finalizer add does not early-return, metadata publish", func(t *testing.T) {
		requester.issues, requester.err = nil, nil

		cm := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "batman", Namespace: "comic-ns"},
			Spec: catalogv1alpha1.ComicSpec{
				Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-1",
				QualityProfileRef: "none", RootFolderRef: "comic-root",
			},
		}
		require.NoError(t, c.Create(ctx, cm))

		wantFinalizer, err := k8s.FinalizerFor(&catalogv1alpha1.Comic{}, k8s.MustNewScheme())
		require.NoError(t, err)
		require.Equal(t, "catalog.clustarr.io/comic", wantFinalizer)

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Comic
			if err := c.Get(ctx, types.NamespacedName{Namespace: "comic-ns", Name: "batman"}, &got); err != nil {
				return false
			}
			hasFinalizer := false
			for _, f := range got.Finalizers {
				if f == wantFinalizer {
					hasFinalizer = true
				}
			}
			cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.ComicConditionMetadataReady)
			return hasFinalizer && cond != nil && cond.Status == metav1.ConditionFalse
		}, 5*time.Second, 20*time.Millisecond,
			"finalizer and MetadataReady=False must both appear from the same reconcile pass")
	})

	t.Run("issue fan-out: provider fields land, idempotent re-fanout, user edit survives", func(t *testing.T) {
		cover := time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC)
		requester.err = nil
		requester.issues = []metadata.ComicIssue{
			{IDs: metadata.ExternalIDs{metadata.KeyComicVine: "1001"}, Number: "1", Title: "Issue One", CoverDate: &cover},
			{IDs: metadata.ExternalIDs{metadata.KeyComicVine: "1002"}, Number: "2", Title: "Issue Two"},
		}

		cm := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "hellboy", Namespace: "comic-ns"},
			Spec: catalogv1alpha1.ComicSpec{
				Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-2",
				QualityProfileRef: "none", RootFolderRef: "comic-root",
			},
		}
		require.NoError(t, c.Create(ctx, cm))

		metaAC := catalogac.Comic(cm.Name, cm.Namespace).WithStatus(
			catalogac.ComicStatus().WithMetadata(
				currentDocument().WithTitle("Hellboy").WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
		require.NoError(t, err)

		var issues catalogv1alpha1.IssueList
		require.Eventually(t, func() bool {
			if err := c.List(ctx, &issues, client.InNamespace("comic-ns")); err != nil {
				return false
			}
			n := 0
			for _, iss := range issues.Items {
				if iss.Spec.ComicRef == "hellboy" {
					n++
				}
			}
			return n == 2
		}, 5*time.Second, 20*time.Millisecond, "expected 2 Issue objects fanned out from hellboy")

		iss1Key := types.NamespacedName{Namespace: "comic-ns", Name: "hellboy-001.0"}
		var iss1 catalogv1alpha1.Issue
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, iss1Key, &iss1); err != nil {
				return false
			}
			return iss1.Status.Title == "Issue One"
		}, 5*time.Second, 20*time.Millisecond)
		assert.Equal(t, "1001", iss1.Status.SourceID)
		require.NotNil(t, iss1.Status.Date)
		assert.True(t, iss1.Status.Date.Time.Equal(cover))
		ref := k8s.ControllerRef(&iss1)
		require.NotNil(t, ref)
		assert.Equal(t, "hellboy", ref.Name)
		require.NotNil(t, iss1.Spec.Monitored)
		assert.True(t, *iss1.Spec.Monitored)

		require.Eventually(t, func() bool {
			cond := k8s.FindCondition(mustGetComic(t, ctx, c, "comic-ns", "hellboy").Status.Conditions, catalogv1alpha1.ComicConditionIssuesSynced)
			return cond != nil && cond.Status == metav1.ConditionTrue
		}, 5*time.Second, 20*time.Millisecond)

		// The user edits one issue's spec.monitored out of band, then a spec
		// bump forces a second Comic reconcile.
		patch := client.MergeFrom(iss1.DeepCopy())
		falseVal := false
		iss1.Spec.Monitored = &falseVal
		require.NoError(t, c.Patch(ctx, &iss1, patch, client.FieldOwner(string(k8s.ManagerUI))))

		var cm2 catalogv1alpha1.Comic
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "comic-ns", Name: "hellboy"}, &cm2))
		specPatch := client.MergeFrom(cm2.DeepCopy())
		cm2.Spec.Tags = []string{"bumped"}
		require.NoError(t, c.Patch(ctx, &cm2, specPatch))

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Comic
			if err := c.Get(ctx, types.NamespacedName{Namespace: "comic-ns", Name: "hellboy"}, &got); err != nil {
				return false
			}
			return got.Generation == cm2.Generation && got.Status.ObservedGeneration == got.Generation
		}, 5*time.Second, 20*time.Millisecond)

		var issues2 catalogv1alpha1.IssueList
		require.NoError(t, c.List(ctx, &issues2, client.InNamespace("comic-ns")))
		n := 0
		for _, iss := range issues2.Items {
			if iss.Spec.ComicRef == "hellboy" {
				n++
			}
		}
		assert.Equal(t, 2, n, "re-fanout with the same provider data must not duplicate Issues")

		var gotIss1 catalogv1alpha1.Issue
		require.NoError(t, c.Get(ctx, iss1Key, &gotIss1))
		require.NotNil(t, gotIss1.Spec.Monitored)
		assert.False(t, *gotIss1.Spec.Monitored, "the reconciler must not clobber a user's spec.monitored edit on an existing issue")
	})

	t.Run("mangadex comic lists its issues by its mangadex id", func(t *testing.T) {
		// The auto-wired controller also reconciles this Comic, through the
		// shared requester: empty it, or it fans that fixture's issues into
		// this namespace too.
		requester.issues, requester.err = nil, nil
		// A dedicated cache-only client (not the live-manager client `c`,
		// which the real auto-wired controller also reconciles against
		// asynchronously): calling r.Reconcile manually right after Create
		// races that shared cache's own sync, and a fresh namespace keeps
		// the real controller off this object.
		mangaClient := startCacheOnly(t, ctx, cfg)
		require.NoError(t, mangaClient.Create(ctx, testNamespace("comic-mangadex-ns")))

		const uuid = "a1c7c817-4e59-43b7-9365-09675a149a6f"
		pub := &fakePublisher{}
		mdRequester := &fakeIssueRPC{issues: []metadata.ComicIssue{{Number: "1"}, {Number: "2"}}}
		r := &comic.Reconciler{
			Client: mangaClient, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: pub, requester: mdRequester},
		}

		cm := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "one-piece-manga", Namespace: "comic-mangadex-ns"},
			Spec: catalogv1alpha1.ComicSpec{
				Source: catalogv1alpha1.ComicSourceMangaDex, SourceID: uuid,
				QualityProfileRef: "none", RootFolderRef: "comic-root",
			},
		}
		require.NoError(t, mangaClient.Create(ctx, cm))
		require.Eventually(t, func() bool {
			return mangaClient.Get(ctx, types.NamespacedName{Namespace: "comic-mangadex-ns", Name: "one-piece-manga"}, &catalogv1alpha1.Comic{}) == nil
		}, 5*time.Second, 10*time.Millisecond, "setup: the cache never observed the created Comic")

		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "comic-mangadex-ns", Name: "one-piece-manga"}}
		_, err := r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		assert.Equal(t, map[string]string{"mangadex": uuid}, mdRequester.requestedIDs(),
			"a MangaDex comic's issue listing is keyed by its manga UUID, never filed under comicvine")
		// It asks for its document like any other, and the ask is on record:
		// by this pass, or by the controller's own if that came first (an
		// item asks once, so the second of the two publishes nothing).
		require.Eventually(t, func() bool {
			var asked catalogv1alpha1.Comic
			return mangaClient.Get(ctx, req.NamespacedName, &asked) == nil && asked.Status.MetadataDispatch != nil
		}, 5*time.Second, 10*time.Millisecond, "a MangaDex comic asked for no document")

		var got catalogv1alpha1.Comic
		require.Eventually(t, func() bool {
			return mangaClient.Get(ctx, req.NamespacedName, &got) == nil &&
				k8s.IsConditionTrue(got.Status.Conditions, catalogv1alpha1.ComicConditionIssuesSynced)
		}, 5*time.Second, 10*time.Millisecond, "IssuesSynced never went True")

		var issues catalogv1alpha1.IssueList
		require.Eventually(t, func() bool {
			if err := mangaClient.List(ctx, &issues, client.InNamespace("comic-mangadex-ns")); err != nil {
				return false
			}
			return len(issues.Items) == 2
		}, 5*time.Second, 10*time.Millisecond, "the MangaDex volumes never became Issues")
		for _, iss := range issues.Items {
			assert.Empty(t, iss.Status.SourceID, "a MangaDex volume has no id to file as the issue's")
		}
	})

	t.Run("lettered issue numbers fan out to one Issue each, and a re-fanout adds none", func(t *testing.T) {
		// The auto-wired controller also reconciles this Comic, through the
		// shared requester: empty it, or it fans that fixture's issues into
		// this namespace too.
		requester.issues, requester.err = nil, nil
		nameClient := startCacheOnly(t, ctx, cfg)
		const ns = "comic-names-ns"
		require.NoError(t, nameClient.Create(ctx, testNamespace(ns)))
		numbers := []string{"12", "12a", "12b", "12.HU"}
		var fetched []metadata.ComicIssue
		for i, n := range numbers {
			fetched = append(fetched, metadata.ComicIssue{IDs: metadata.ExternalIDs{metadata.KeyComicVine: strconv.Itoa(9000 + i)}, Number: n, Title: "Issue " + n})
		}
		r := &comic.Reconciler{
			Client: nameClient, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: &fakePublisher{}, requester: &fakeIssueRPC{issues: fetched}},
		}
		cm := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "saga", Namespace: ns},
			Spec: catalogv1alpha1.ComicSpec{
				Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-12",
				QualityProfileRef: "none", RootFolderRef: "comic-root",
			},
		}
		require.NoError(t, nameClient.Create(ctx, cm))
		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "saga"}}
		require.Eventually(t, func() bool { return nameClient.Get(ctx, req.NamespacedName, &catalogv1alpha1.Comic{}) == nil },
			5*time.Second, 10*time.Millisecond)

		want := map[string]string{}
		for _, n := range numbers {
			want[comic.IssueName("saga", n)] = n
		}
		require.Len(t, want, len(numbers), "the four numbers must have four names")
		listIssues := func() map[string]string {
			var list catalogv1alpha1.IssueList
			if err := nameClient.List(ctx, &list, client.InNamespace(ns)); err != nil {
				return nil
			}
			got := map[string]string{}
			for _, iss := range list.Items {
				got[iss.Name] = iss.Spec.Number
			}
			return got
		}

		_, err := r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(listIssues()) == len(numbers) }, 5*time.Second, 10*time.Millisecond,
			"12, 12a, 12b and 12.HU must each get an Issue")
		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		require.Never(t, func() bool { return len(listIssues()) != len(numbers) }, 500*time.Millisecond, 20*time.Millisecond,
			"a re-fanout must not add an Issue beside an existing one")
		assert.Equal(t, want, listIssues(), "each Issue carries the number its name was made from")
	})

	t.Run("an answer without a source id keeps the id an Issue already has", func(t *testing.T) {
		// The auto-wired controller also reconciles this Comic, through the
		// shared requester: empty it, or it fans that fixture's issues into
		// this namespace too.
		requester.issues, requester.err = nil, nil
		keepClient := startCacheOnly(t, ctx, cfg)
		require.NoError(t, keepClient.Create(ctx, testNamespace("comic-keepid-ns")))
		rq := &fakeIssueRPC{issues: []metadata.ComicIssue{
			{IDs: metadata.ExternalIDs{metadata.KeyComicVine: "7001"}, Number: "1", Title: "One"},
		}}
		r := &comic.Reconciler{
			Client: keepClient, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: &fakePublisher{}, requester: rq},
		}
		cm := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "saga", Namespace: "comic-keepid-ns"},
			Spec: catalogv1alpha1.ComicSpec{
				Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-77",
				QualityProfileRef: "none", RootFolderRef: "comic-root",
			},
		}
		require.NoError(t, keepClient.Create(ctx, cm))
		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "comic-keepid-ns", Name: "saga"}}
		require.Eventually(t, func() bool { return keepClient.Get(ctx, req.NamespacedName, &catalogv1alpha1.Comic{}) == nil },
			5*time.Second, 10*time.Millisecond)
		_, err := r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		issKey := types.NamespacedName{Namespace: "comic-keepid-ns", Name: comic.IssueName("saga", "1")}
		require.Eventually(t, func() bool {
			var iss catalogv1alpha1.Issue
			return keepClient.Get(ctx, issKey, &iss) == nil && iss.Status.SourceID == "7001"
		}, 5*time.Second, 10*time.Millisecond, "setup: the issue never got its ComicVine id")

		// Metron answers this time: its issues carry a metron id only.
		rq.issues = []metadata.ComicIssue{{IDs: metadata.ExternalIDs{"metron": "55"}, Number: "1", Title: "One"}}
		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		require.Never(t, func() bool {
			var iss catalogv1alpha1.Issue
			return keepClient.Get(ctx, issKey, &iss) == nil && iss.Status.SourceID != "7001"
		}, 500*time.Millisecond, 20*time.Millisecond, "an answer with no comicvine id must not clear or replace the known one")
	})

	t.Run("Owns(Issue) watch keeps IssueFileCount live on an owned Issue's HasFile flip", func(t *testing.T) {
		issAC := catalogac.Issue("hellboy-001.0", "comic-ns").WithStatus(
			catalogac.IssueStatus().WithHasFile(true),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, issAC)
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Comic
			if err := c.Get(ctx, types.NamespacedName{Namespace: "comic-ns", Name: "hellboy"}, &got); err != nil {
				return false
			}
			return got.Status.IssueFileCount == 1
		}, 5*time.Second, 20*time.Millisecond)
	})

	// The 2026-11-10 design's Comic status (D10, §4.1): the add options read
	// as applied once the first fan-out completed, the pull date is the next
	// store date among the Issues, and the ContainerRollup folds the Issues'
	// phases and cover dates, waking on an Issue's phase.
	t.Run("the first fan-out applies the add options; the rollup and the pull date follow the Issues", func(t *testing.T) {
		// The reconciler reads the wall clock, so the dates are placed
		// around it, to the second a metav1.Time keeps.
		base := time.Now().UTC().Truncate(time.Second)
		past := base.AddDate(0, 0, -40)
		pastCover := base.AddDate(0, 0, -10)
		soon := base.AddDate(0, 0, 14)
		soonCover := base.AddDate(0, 0, 60)
		requester.err = nil
		requester.issues = []metadata.ComicIssue{
			{IDs: metadata.ExternalIDs{metadata.KeyComicVine: "3001"}, Number: "1", StoreDate: &past, CoverDate: &pastCover},
			{IDs: metadata.ExternalIDs{metadata.KeyComicVine: "3002"}, Number: "2", StoreDate: &soon, CoverDate: &soonCover},
		}
		cm := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "pulllist", Namespace: "comic-ns"},
			Spec: catalogv1alpha1.ComicSpec{
				Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-30",
				QualityProfileRef: "none", RootFolderRef: "comic-root",
				AddOptions: catalogv1alpha1.ComicAddOptions{Monitor: catalogv1alpha1.ComicMonitorMissing},
			},
		}
		require.NoError(t, c.Create(ctx, cm))
		metaAC := catalogac.Comic(cm.Name, cm.Namespace).WithStatus(
			catalogac.ComicStatus().WithMetadata(
				currentDocument().WithTitle("Pull List").WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
		require.NoError(t, err)

		key := types.NamespacedName{Namespace: "comic-ns", Name: "pulllist"}
		var got catalogv1alpha1.Comic
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.AddOptionsApplied &&
				k8s.IsConditionTrue(got.Status.Conditions, catalogv1alpha1.ComicConditionIssuesSynced)
		}, 5*time.Second, 20*time.Millisecond, "the first complete fan-out never recorded addOptionsApplied")
		// The pass that made the Issues may not read them back from its cache
		// yet; the one their watch wakes does.
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.NextPullDate != nil &&
				got.Status.Phase == catalogv1alpha1.ContainerPhaseReady
		}, 5*time.Second, 20*time.Millisecond, "the issue in two weeks is the next pull")
		assert.True(t, got.Status.NextPullDate.Time.Equal(soon), "nextPullDate is the store date, not the cover date")
		assert.Equal(t, catalogv1alpha1.ContainerPhaseReady, got.Status.Phase)

		var iss1, iss2 catalogv1alpha1.Issue
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "comic-ns", Name: comic.IssueName("pulllist", "1")}, &iss1))
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "comic-ns", Name: comic.IssueName("pulllist", "2")}, &iss2))
		require.NotNil(t, iss1.Spec.Monitored)
		assert.True(t, *iss1.Spec.Monitored, "missing: the issue in the shops is wanted")
		require.NotNil(t, iss2.Spec.Monitored)
		assert.False(t, *iss2.Spec.Monitored, "missing: the issue to come is not")

		// The Issue reconciler is not running here; its phase write is
		// stood in for under its own manager, and wakes the Comic.
		_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.Issue(iss1.Name, iss1.Namespace).WithStatus(
			catalogac.IssueStatus().WithPhase(commonv1.LeafPhaseWanted)))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.MissingChildCount == 1
		}, 5*time.Second, 20*time.Millisecond, "the Issue's phase never reached the Comic's rollup")
		require.NotNil(t, got.Status.PreviousReleaseDate)
		assert.True(t, got.Status.PreviousReleaseDate.Time.Equal(pastCover), "the rollup's dates are the cover dates the Issues' phases read")
		assert.Nil(t, got.Status.NextReleaseDate, "the unmonitored issue counts toward no release date")
		assert.Zero(t, got.Status.DownloadingChildCount)
	})

	t.Run("metadata refresh triggers reconcile but the controller's own write does not loop", func(t *testing.T) {
		requester.issues, requester.err = nil, nil

		cm := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "selfloop-comic", Namespace: "comic-ns"},
			Spec: catalogv1alpha1.ComicSpec{
				Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-9",
				QualityProfileRef: "none", RootFolderRef: "comic-root",
			},
		}
		require.NoError(t, c.Create(ctx, cm))

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Comic
			if err := c.Get(ctx, types.NamespacedName{Namespace: "comic-ns", Name: "selfloop-comic"}, &got); err != nil {
				return false
			}
			cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.ComicConditionMetadataReady)
			return cond != nil
		}, 5*time.Second, 20*time.Millisecond, "the initial create must reconcile and set MetadataReady")

		n := counter.count()

		// The gateway's write as every document written before design D8
		// reads: a fresh refreshedAt and schemaVersion 0. Such a document is
		// refreshed once while the Comic stays ready -- MetadataReady=True,
		// reason Upgrading, as Movie and Series read it -- never a
		// Refreshing=False that would drop a whole upgraded library out of
		// Ready together.
		metaAC := catalogac.Comic(cm.Name, cm.Namespace).WithStatus(
			catalogac.ComicStatus().WithMetadata(
				catalogac.ComicMetadata().WithTitle("Self Loop Comic").WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
		require.NoError(t, err)

		require.Eventually(t, func() bool { return counter.count() > n }, 5*time.Second, 20*time.Millisecond,
			"the gateway's metadata write must wake this controller")

		var got catalogv1alpha1.Comic
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "comic-ns", Name: "selfloop-comic"}, &got); err != nil {
				return false
			}
			cond := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.ComicConditionMetadataReady)
			return cond != nil && cond.Status == metav1.ConditionTrue
		}, 5*time.Second, 20*time.Millisecond, "a fresh document of an older schema must keep MetadataReady=True while it is refreshed once")
		assert.Equal(t, "Upgrading", k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.ComicConditionMetadataReady).Reason,
			"the once-only schema refresh reads Upgrading, as Movie's and Series' do")

		n2 := counter.count()
		assert.Equal(t, int64(1), n2-n, "the gateway write must cause exactly one reconcile, not a cascade")

		require.Never(t, func() bool {
			return counter.count() > n2
		}, 500*time.Millisecond, 20*time.Millisecond,
			"this controller's own status patch must not re-trigger itself")
	})

	// DeadLettered: the DLQ projector's annotation on an object already in
	// steady state becomes the condition through the For() predicate's
	// annotation arm alone, releases none of its other status, and goes
	// away with the annotation.
	t.Run("the dead-lettered annotation folds into the DeadLettered condition", func(t *testing.T) {
		key := types.NamespacedName{Namespace: "comic-ns", Name: "hellboy"}
		var before catalogv1alpha1.Comic
		require.NoError(t, c.Get(ctx, key, &before))
		annotated := before.DeepCopy()
		if annotated.Annotations == nil {
			annotated.Annotations = map[string]string{}
		}
		annotated.Annotations[k8s.AnnotationDeadLettered] = "clustarr.work.metadata.normal.x@2026-09-23T10:00:00Z"
		require.NoError(t, c.Patch(ctx, annotated, client.MergeFrom(&before), client.FieldOwner(string(k8s.ManagerDLQProjector))))
		var got catalogv1alpha1.Comic
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionDeadLettered)
		}, 5*time.Second, 20*time.Millisecond, "the dead-lettered annotation never became the DeadLettered condition")
		assert.Equal(t, before.Status.Path, got.Status.Path, "folding DeadLettered released Path")
		assert.Equal(t, before.Status.IssueFileCount, got.Status.IssueFileCount, "folding DeadLettered released IssueFileCount")
		assert.True(t, k8s.IsConditionTrue(got.Status.Conditions, catalogv1alpha1.ComicConditionIssuesSynced), "folding DeadLettered released IssuesSynced")

		cleared := got.DeepCopy()
		delete(cleared.Annotations, k8s.AnnotationDeadLettered)
		require.NoError(t, c.Patch(ctx, cleared, client.MergeFrom(&got), client.FieldOwner(string(k8s.ManagerDLQProjector))))
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && k8s.FindCondition(got.Status.Conditions, k8s.ConditionDeadLettered) == nil
		}, 5*time.Second, 20*time.Millisecond, "removing the annotation never cleared the condition")
	})
}

// TestComicReconcilerQueueFull proves ErrQueueFull from Publish sets
// QueueFull=True and requeues after exactly one minute, mirrored from
// series.TestSeriesReconcilerQueueFull.
func TestComicReconcilerQueueFull(t *testing.T) {
	ctx := context.Background()
	c := newBareTestClient(t)
	require.NoError(t, c.Create(ctx, testNamespace("comic-queuefull-ns")))

	cm := &catalogv1alpha1.Comic{
		ObjectMeta: metav1.ObjectMeta{Name: "queuefull-comic", Namespace: "comic-queuefull-ns"},
		Spec: catalogv1alpha1.ComicSpec{
			Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-3",
			QualityProfileRef: "none", RootFolderRef: "none",
		},
	}
	require.NoError(t, c.Create(ctx, cm))

	r := &comic.Reconciler{
		Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
		Bus: combinedBus{Publisher: &fakePublisher{err: events.ErrQueueFull}, requester: &fakeIssueRPC{}},
	}
	res, err := r.ReconcileItem(ctx, types.NamespacedName{Namespace: "comic-queuefull-ns", Name: "queuefull-comic"})
	require.NoError(t, err)
	assert.Equal(t, time.Minute, res.RequeueAfter)

	var got catalogv1alpha1.Comic
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "comic-queuefull-ns", Name: "queuefull-comic"}, &got))
	cond := k8s.FindCondition(got.Status.Conditions, "QueueFull")
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)

	metaReady := k8s.FindCondition(got.Status.Conditions, catalogv1alpha1.ComicConditionMetadataReady)
	assert.Nil(t, metaReady, "MetadataReady must be left untouched when the publish never happened")
}

// TestComicReconcilerTransientFailuresPreserveSteadyState is the mandatory
// regression case (CLAUDE.md's "Gotchas found the hard way", the
// reassertKnownStatus entry): drives a Comic to a genuine steady state
// (fresh metadata, a resolved Path, a real issue fan-out with one issue
// carrying a file) FIRST, then triggers each transient failure and asserts
// Path/IssueFileCount survive. A blank-object test cannot observe a
// release -- this is why setup must reach steady state before either
// failure is triggered.
func TestComicReconcilerTransientFailuresPreserveSteadyState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("comic-transient-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("comic-transient-ns", "comic-root", "/data/media/comics")))

	driveToReady := func(t *testing.T, name, sourceID string) reconcile.Request {
		t.Helper()
		cm := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "comic-transient-ns"},
			Spec: catalogv1alpha1.ComicSpec{
				Source: catalogv1alpha1.ComicSourceComicVine, SourceID: sourceID,
				QualityProfileRef: "none", RootFolderRef: "comic-root",
			},
		}
		require.NoError(t, c.Create(ctx, cm))

		metaAC := catalogac.Comic(cm.Name, cm.Namespace).WithStatus(
			catalogac.ComicStatus().WithMetadata(
				currentDocument().WithTitle("Steady State").WithRefreshedAt(metav1.Now()),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, metaAC)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Comic
			if err := c.Get(ctx, types.NamespacedName{Namespace: "comic-transient-ns", Name: name}, &got); err != nil {
				return false
			}
			return got.Status.Metadata != nil
		}, 5*time.Second, 10*time.Millisecond)

		req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "comic-transient-ns", Name: name}}
		requester := &fakeIssueRPC{issues: []metadata.ComicIssue{
			{Number: "1", Title: "Issue One"},
			{Number: "2", Title: "Issue Two"},
		}}
		bus := combinedBus{Publisher: &fakePublisher{}, requester: requester}
		r := &comic.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: bus}
		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		iss1Key := types.NamespacedName{Namespace: "comic-transient-ns", Name: name + "-001.0"}
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Issue
			return c.Get(ctx, iss1Key, &got) == nil
		}, 5*time.Second, 10*time.Millisecond, "setup: issue fan-out never created issue 1")

		issAC := catalogac.Issue(name+"-001.0", "comic-transient-ns").WithStatus(
			catalogac.IssueStatus().WithHasFile(true),
		)
		_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, issAC)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Issue
			if err := c.Get(ctx, iss1Key, &got); err != nil {
				return false
			}
			return got.Status.HasFile
		}, 5*time.Second, 10*time.Millisecond)

		_, err = r.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)

		var got catalogv1alpha1.Comic
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
				return false
			}
			return got.Status.IssueFileCount == 1
		}, 5*time.Second, 10*time.Millisecond, "setup: comic never rolled up the issue's file")
		require.NotEmpty(t, got.Status.Path)
		// The written status.path is the folder the import places the
		// comic's issues in (catalogctx.IssueFilePath), rendered from the
		// object the apiserver holds: the reconciler's own naming context
		// and the import's agree (the F1 fix round, 2026-11-10).
		var rf catalogv1alpha1.RootFolder
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: got.Namespace, Name: got.Spec.RootFolderRef}, &rf))
		ic, ok := catalogctx.Issue(&got, &catalogv1alpha1.Issue{Spec: catalogv1alpha1.IssueSpec{Number: "1"}})
		require.True(t, ok)
		file, ferr := catalogctx.IssueFilePath(&rf, &got, ic, ".cbz")
		require.NoError(t, ferr)
		assert.Equal(t, got.Status.Path, filepath.Dir(file), "status.path is the folder the import places the issues in")
		return req
	}

	t.Run("QueueFull on a stale-metadata publish does not release the steady state", func(t *testing.T) {
		req := driveToReady(t, "queuefull-steady", "4050-101")

		var before catalogv1alpha1.Comic
		require.NoError(t, c.Get(ctx, req.NamespacedName, &before))

		oldRefresh := metav1.NewTime(time.Now().Add(-10 * 24 * time.Hour))
		staleAC := catalogac.Comic(before.Name, before.Namespace).WithStatus(
			catalogac.ComicStatus().WithMetadata(
				currentDocument().WithTitle("Steady State").WithRefreshedAt(oldRefresh),
			),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, staleAC)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Comic
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil || got.Status.Metadata == nil {
				return false
			}
			return got.Status.Metadata.RefreshedAt.Time.Before(time.Now().Add(-5 * 24 * time.Hour))
		}, 5*time.Second, 10*time.Millisecond)

		r2 := &comic.Reconciler{
			Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: &fakePublisher{err: events.ErrQueueFull}, requester: &fakeIssueRPC{}},
		}
		res, err := r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		assert.Equal(t, time.Minute, res.RequeueAfter)

		var after catalogv1alpha1.Comic
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &after); err != nil {
				return false
			}
			cond := k8s.FindCondition(after.Status.Conditions, "QueueFull")
			return cond != nil && cond.Status == metav1.ConditionTrue
		}, 5*time.Second, 10*time.Millisecond)

		assert.Equal(t, before.Status.Path, after.Status.Path, "QueueFull must not release Path")
		assert.Equal(t, before.Status.IssueFileCount, after.Status.IssueFileCount, "QueueFull must not release IssueFileCount")
	})

	t.Run("RootFolderNotFound does not release the steady state", func(t *testing.T) {
		req := driveToReady(t, "rootfolder-steady", "4050-102")

		var before catalogv1alpha1.Comic
		require.NoError(t, c.Get(ctx, req.NamespacedName, &before))

		var withMissingRoot catalogv1alpha1.Comic
		require.NoError(t, c.Get(ctx, req.NamespacedName, &withMissingRoot))
		withMissingRoot.Spec.RootFolderRef = "does-not-exist"
		require.NoError(t, c.Update(ctx, &withMissingRoot, client.FieldOwner(string(k8s.ManagerUI))))
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Comic
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
				return false
			}
			return got.Spec.RootFolderRef == "does-not-exist"
		}, 5*time.Second, 10*time.Millisecond)

		r2 := &comic.Reconciler{
			Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: &fakePublisher{}, requester: &fakeIssueRPC{}},
		}
		res, err := r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		assert.Equal(t, time.Minute, res.RequeueAfter)

		var after catalogv1alpha1.Comic
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &after); err != nil {
				return false
			}
			cond := k8s.FindCondition(after.Status.Conditions, k8s.ConditionReady)
			return cond != nil && cond.Reason == "RootFolderNotFound"
		}, 5*time.Second, 10*time.Millisecond)

		assert.Equal(t, before.Status.Path, after.Status.Path, "RootFolderNotFound must not release Path")
		assert.Equal(t, before.Status.IssueFileCount, after.Status.IssueFileCount, "RootFolderNotFound must not release IssueFileCount")
	})

	// Task F1 (2026-11-10 design §5.5): a title the shared rule cannot
	// render -- one of only dots, which the engine refuses as the root's
	// parent -- is a reported problem, Ready False reason FolderUnrenderable
	// with the steady state kept, never an error that would back the comic
	// off for good; the title corrected, the next pass renders the folder
	// again.
	t.Run("a title the rule cannot render reports FolderUnrenderable and keeps the steady state", func(t *testing.T) {
		req := driveToReady(t, "folder-steady", "4050-103")

		var before catalogv1alpha1.Comic
		require.NoError(t, c.Get(ctx, req.NamespacedName, &before))

		retitle := func(t *testing.T, title string) {
			t.Helper()
			ac := catalogac.Comic(before.Name, before.Namespace).WithStatus(
				catalogac.ComicStatus().WithMetadata(
					currentDocument().WithTitle(title).WithRefreshedAt(metav1.Now()),
				),
			)
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, ac)
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				var got catalogv1alpha1.Comic
				return c.Get(ctx, req.NamespacedName, &got) == nil && got.Status.Metadata != nil && got.Status.Metadata.Title == title
			}, 5*time.Second, 10*time.Millisecond)
		}
		retitle(t, "...")

		r2 := &comic.Reconciler{
			Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10),
			Bus: combinedBus{Publisher: &fakePublisher{}, requester: &fakeIssueRPC{}},
		}
		res, err := r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err, "an unrenderable folder is reported, never returned as an error")
		assert.Equal(t, time.Minute, res.RequeueAfter)

		var after catalogv1alpha1.Comic
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, req.NamespacedName, &after); err != nil {
				return false
			}
			cond := k8s.FindCondition(after.Status.Conditions, k8s.ConditionReady)
			return cond != nil && cond.Reason == catalogctx.ReasonFolderUnrenderable
		}, 5*time.Second, 10*time.Millisecond, "Ready never read FolderUnrenderable")
		cond := k8s.FindCondition(after.Status.Conditions, k8s.ConditionReady)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Contains(t, cond.Message, `"..."`, "the message names the component the rule refused")
		assert.Equal(t, before.Status.Path, after.Status.Path, "FolderUnrenderable keeps the path the comic had")
		assert.Equal(t, before.Status.IssueFileCount, after.Status.IssueFileCount, "FolderUnrenderable must not release IssueFileCount")

		retitle(t, "Steady State")
		_, err = r2.ReconcileItem(ctx, req.NamespacedName)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Comic
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
				return false
			}
			cond := k8s.FindCondition(got.Status.Conditions, k8s.ConditionReady)
			return cond != nil && cond.Reason != catalogctx.ReasonFolderUnrenderable && got.Status.Path == before.Status.Path
		}, 5*time.Second, 10*time.Millisecond, "Ready never recovered once the folder rendered again")
	})
}

// TestComicIssueFieldManagersStayDisjoint is the mandatory two-writer gate
// the task brief calls for explicitly: Comic's real ensureIssue applies the
// provider fields under k8s.ManagerCatalogFanout, a simulated Issue-
// reconciler write applies its own computed fields under
// k8s.ManagerCatalog, and managedFields is decoded directly (not
// inferred from the object's final values alone) to prove each manager owns
// exactly its own field set and neither write lost the other's data -- run
// against an Issue that ALREADY carries status from both managers before
// the assertions, per the brief's own wording ("prove it on
// metadata.managedFields, with an Issue that already has status from both
// managers"), and again after a second Comic reconcile, proving the split
// needs no ongoing re-assertion from either side. Modeled on
// series.TestSeriesEpisodeFieldManagersStayDisjoint.
func TestComicIssueFieldManagersStayDisjoint(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c := startCacheOnly(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("comic-fieldmanager-ns")))
	require.NoError(t, c.Create(ctx, testRootFolder("comic-fieldmanager-ns", "comic-root", "/data/media/comics")))

	// The provider's answer carries every field the fan-out writes
	// (ensureIssue; the 2026-11-10 design §4.7), so the ownership record
	// below is checked for the whole set, not the two fields the first cut
	// wrote.
	cover := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	store := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	requester := &fakeIssueRPC{issues: []metadata.ComicIssue{
		{
			IDs: metadata.ExternalIDs{metadata.KeyComicVine: "2001"}, Number: "1", Title: "Origins",
			CoverDate: &cover, StoreDate: &store, Description: "How it began.",
			Image:   &metadata.Image{URL: "https://comicvine.gamespot.com/a/uploads/origins.jpg"},
			Credits: []metadata.Credit{{Name: "Jane Writer", Role: "writer"}},
			// The tankobon volume a chapter is collected in (design D10).
			Volume: "1",
		},
	}}
	bus := combinedBus{Publisher: &fakePublisher{}, requester: requester}
	r := &comic.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: bus}

	cm := &catalogv1alpha1.Comic{
		ObjectMeta: metav1.ObjectMeta{Name: "field-manager-comic", Namespace: "comic-fieldmanager-ns"},
		Spec: catalogv1alpha1.ComicSpec{
			Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-55",
			QualityProfileRef: "none", RootFolderRef: "comic-root",
		},
	}
	require.NoError(t, c.Create(ctx, cm))

	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "comic-fieldmanager-ns", Name: "field-manager-comic"}}
	_, err := r.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)

	issKey := types.NamespacedName{Namespace: "comic-fieldmanager-ns", Name: "field-manager-comic-001.0"}
	var iss catalogv1alpha1.Issue
	// The cache is eventually consistent: c.Get right after r.Reconcile
	// (which wrote via k8s.PatchStatus, straight to the API server) can
	// observe a resourceVersion older than what the server already has,
	// until the informer's watch stream catches up. Poll rather than a
	// single Get.
	require.Eventually(t, func() bool {
		if err := c.Get(ctx, issKey, &iss); err != nil {
			return false
		}
		return iss.Status.Title == "Origins"
	}, 5*time.Second, 10*time.Millisecond, "Comic's real ensureIssue never landed status.title")

	// The fan-out's set (ensureIssue, design §4.7) and the Issue
	// reconciler's own (its phase since D4, where Mylar's state was; its
	// file rollup). Each manager owns exactly its own and claims none of
	// the other's.
	fanoutOwned := []string{"sourceID", "title", "date", "storeDate", "overview", "coverURL", "credits", "sourceIDs", "volume"}
	catalogOwned := []string{"phase", "hasFile"}

	// Comic's write landed under catalog-fanout, claiming exactly the
	// provider fields it set and nothing Issue-owned.
	fanoutFields := managedStatusFieldPaths(iss.ManagedFields, string(k8s.ManagerCatalogFanout))
	require.NotNil(t, fanoutFields, "no %s/status entry in managedFields: %+v", k8s.ManagerCatalogFanout, fieldManagerNames(iss.ManagedFields))
	fanoutStatusNames := statusFieldNames(fanoutFields)
	for _, f := range fanoutOwned {
		assert.True(t, fanoutStatusNames[f], "catalog-fanout should own status.%s", f)
	}
	for _, f := range catalogOwned {
		assert.False(t, fanoutStatusNames[f], "catalog-fanout must not claim status.%s", f)
	}
	assert.False(t, fanoutStatusNames["state"], "status.state is gone (D4, cold turkey); nothing writes it")

	// Simulate the Issue reconciler's own write: its computed fields, under
	// the distinct k8s.ManagerCatalog. This Issue now carries status from
	// BOTH managers, per the brief's own requirement, before any assertion
	// below runs.
	issAC := catalogac.Issue(iss.Name, iss.Namespace).WithStatus(
		catalogac.IssueStatus().
			WithPhase(catalogv1alpha1.IssuePhaseImported).
			WithHasFile(true),
	)
	_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, issAC)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		if err := c.Get(ctx, issKey, &iss); err != nil {
			return false
		}
		return iss.Status.Phase == catalogv1alpha1.IssuePhaseImported
	}, 5*time.Second, 10*time.Millisecond, "the simulated Issue write never landed status.phase")
	// Neither write lost the other's data.
	assert.Equal(t, "Origins", iss.Status.Title, "the Issue reconciler's simulated write must not clobber Comic's provider field")
	assert.Equal(t, "How it began.", iss.Status.Overview)
	assert.Equal(t, "https://comicvine.gamespot.com/a/uploads/origins.jpg", iss.Status.CoverURL)
	require.NotNil(t, iss.Status.Date)
	assert.True(t, iss.Status.Date.Time.Equal(cover))
	require.NotNil(t, iss.Status.StoreDate)
	assert.True(t, iss.Status.StoreDate.Time.Equal(store))
	assert.Equal(t, []catalogv1alpha1.Credit{{Name: "Jane Writer", Role: "writer"}}, iss.Status.Credits)
	assert.Equal(t, map[string]string{metadata.KeyComicVine: "2001"}, iss.Status.SourceIDs)
	assert.Equal(t, "1", iss.Status.Volume, "the chapter's volume reaches Issue status (design D10)")
	assert.Equal(t, catalogv1alpha1.IssuePhaseImported, iss.Status.Phase)
	assert.True(t, iss.Status.HasFile)

	// Volume is sent on every apply, the complete declaration: a provider
	// that names no volume for the issue any more (the chapter's listing
	// now says nothing of it) has it re-stated as "", still owned by
	// catalog-fanout -- which the managedFields assertions below tell from
	// a partial declaration's release, since the value alone reads "" either
	// way (CLAUDE.md: an under-declaration shows only in managedFields). A
	// fresh Reconciler, so its fan-out memo asks the listing again.
	requester.issues[0].Volume = ""
	again := &comic.Reconciler{Client: c, Scheme: k8s.MustNewScheme(), Recorder: k8sevents.NewFakeRecorder(10), Bus: bus}
	_, err = again.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		if err := c.Get(ctx, issKey, &iss); err != nil {
			return false
		}
		return iss.Status.Volume == ""
	}, 5*time.Second, 10*time.Millisecond, "the second fan-out never landed status.volume as empty")
	assert.Equal(t, "Origins", iss.Status.Title, "the rest of the fan-out's set stands")
	assert.Equal(t, catalogv1alpha1.IssuePhaseImported, iss.Status.Phase, "the Issue reconciler's own field stands")

	for _, want := range []string{string(k8s.ManagerCatalogFanout), string(k8s.ManagerCatalog)} {
		if !managesField(iss.ManagedFields, want, "status") {
			t.Errorf("no %q/status entry in managedFields: %+v", want, fieldManagerNames(iss.ManagedFields))
		}
	}
	fanoutFields = managedStatusFieldPaths(iss.ManagedFields, string(k8s.ManagerCatalogFanout))
	require.NotNil(t, fanoutFields)
	fanoutStatusNames = statusFieldNames(fanoutFields)
	for _, f := range fanoutOwned {
		assert.True(t, fanoutStatusNames[f], "catalog-fanout should still own status.%s after the Issue write", f)
	}
	for _, f := range catalogOwned {
		assert.False(t, fanoutStatusNames[f], "catalog-fanout must still not claim status.%s after the Issue write", f)
	}

	issueFields := managedStatusFieldPaths(iss.ManagedFields, string(k8s.ManagerCatalog))
	require.NotNil(t, issueFields, "no %s/status entry in managedFields: %+v", k8s.ManagerCatalog, fieldManagerNames(iss.ManagedFields))
	issueStatusNames := statusFieldNames(issueFields)
	for _, f := range catalogOwned {
		assert.True(t, issueStatusNames[f], "catalog should own status.%s", f)
	}
	for _, f := range fanoutOwned {
		assert.False(t, issueStatusNames[f], "catalog must not claim status.%s", f)
	}

	// A second Comic reconcile (re-fanout with the same provider data) must
	// not erase the Issue-owned fields the simulated write just set --
	// proving the split needs no ongoing re-assertion from either side.
	_, err = r.ReconcileItem(ctx, req.NamespacedName)
	require.NoError(t, err)

	require.NoError(t, c.Get(ctx, issKey, &iss))
	assert.Equal(t, "Origins", iss.Status.Title)
	assert.Equal(t, catalogv1alpha1.IssuePhaseImported, iss.Status.Phase, "Comic's second apply must not release Issue's phase")
	assert.True(t, iss.Status.HasFile, "Comic's second apply must not release Issue's hasFile")
}

// managedStatusFieldPaths decodes the (manager, "status") entry's FieldsV1
// -- server-side apply's per-field-path ownership record -- into its
// top-level field-path set. Modeled on the series/mediafile packages'
// identical helper.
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

// statusFieldNames returns the bare (un-prefixed, non-".") field names a
// managedStatusFieldPaths result's "f:status" sub-map claims.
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
		out[strings.TrimPrefix(k, "f:")] = true
	}
	return out
}

func managesField(entries []metav1.ManagedFieldsEntry, manager, subresource string) bool {
	for _, e := range entries {
		if e.Manager == manager && e.Subresource == subresource {
			return true
		}
	}
	return false
}

func fieldManagerNames(entries []metav1.ManagedFieldsEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Manager+"/"+e.Subresource)
	}
	return out
}
