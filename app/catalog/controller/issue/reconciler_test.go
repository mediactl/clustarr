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

package issue_test

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/issue"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/itemtest"
	"github.com/mediactl/clustarr/pkg/k8s"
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

func testNamespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

type reconcileCounter struct{ n atomic.Int64 }

func (c *reconcileCounter) inc()         { c.n.Add(1) }
func (c *reconcileCounter) count() int64 { return c.n.Load() }

// startManager runs a real issue.Reconciler on a real ctrl.Manager backed by
// the envtest apiserver as the remediation loop runs it (itemtest.Start),
// starts it, and waits for the cache to sync. The Reconciler is returned so
// a scenario can drive a pass no watch wakes (its Comic's grab entries).
func startManager(t *testing.T, ctx context.Context, cfg *rest.Config) (client.Client, *issue.Reconciler, *reconcileCounter) {
	t.Helper()
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)

	counter := &reconcileCounter{}
	r := &issue.Reconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		Recorder:    mgr.GetEventRecorder("issue"), // matches run.go's registration line verbatim
		OnReconcile: counter.inc,
	}
	require.NoError(t, remediation.RegisterIndexes(ctx, mgr.GetFieldIndexer()))
	require.NoError(t, itemtest.Start(mgr, map[remediation.KeyKind]rollup.Item{remediation.KindIssue: r}))

	go func() { _ = mgr.Start(ctx) }()
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))
	return mgr.GetClient(), r, counter
}

// comicProfile is a cluster-scoped comic QualityProfile ranking CBZ over CBR,
// with its cutoff at the named tier.
func comicProfile(name, cutoff string) *catalogv1alpha1.QualityProfile {
	return &catalogv1alpha1.QualityProfile{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: catalogv1alpha1.QualityProfileSpec{
			MediaKind: catalogv1alpha1.ProfileMediaKindComic,
			Cutoff:    cutoff,
			Tiers: []catalogv1alpha1.Tier{
				{Name: "CBZ", Qualities: []string{"CBZ"}},
				{Name: "CBR", Qualities: []string{"CBR"}},
			},
		},
	}
}

func testComic(ns, name, profile string) *catalogv1alpha1.Comic {
	return &catalogv1alpha1.Comic{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: catalogv1alpha1.ComicSpec{
			Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-" + name,
			QualityProfileRef: profile, RootFolderRef: "comic-root",
		},
	}
}

func testMediaFile(ns, name, issueName string, quality commonv1.Quality) *catalogv1alpha1.MediaFile {
	return &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: catalogv1alpha1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindIssue, Name: issueName},
			Path:     "/data/media/comics/" + name + ".cbz",
			Quality:  quality,
		},
	}
}

// TestIssueReconcilerRealController is the one Test function that starts a
// real, auto-wired issue.Reconciler.
func TestIssueReconcilerRealController(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c, r, counter := startManager(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("issue-ns")))

	// Every Issue below belongs to a monitored Comic: since 2026-11-10
	// (design D3) an Issue whose Comic is absent or unmonitored reads
	// Unmonitored whatever its own flag says, so a fixture Issue of no Comic
	// never reaches Wanted. batman's profile has CBZ at its cutoff, so a CBZ
	// file meets it and the Issue reads Imported, not CutoffUnevaluated.
	// Only this reconciler runs here, so the Comics carry no status and
	// read monitored from their spec's default.
	require.NoError(t, c.Create(ctx, comicProfile("issue-comic-batman", "CBZ")))
	require.NoError(t, c.Create(ctx, testComic("issue-ns", "batman", "issue-comic-batman")))
	require.NoError(t, c.Create(ctx, testComic("issue-ns", "hellboy", "issue-comic-batman")))

	t.Run("finalizer add, HasFile from a watched MediaFile, phase Imported", func(t *testing.T) {
		iss := &catalogv1alpha1.Issue{
			ObjectMeta: metav1.ObjectMeta{Name: "batman-001.0", Namespace: "issue-ns"},
			Spec:       catalogv1alpha1.IssueSpec{ComicRef: "batman", Number: "1", CalculatedNumberCentis: 100},
		}
		require.NoError(t, c.Create(ctx, iss))

		wantFinalizer, err := k8s.FinalizerFor(&catalogv1alpha1.Issue{}, k8s.MustNewScheme())
		require.NoError(t, err)
		require.Equal(t, "catalog.clustarr.io/issue", wantFinalizer)

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Issue
			if err := c.Get(ctx, types.NamespacedName{Namespace: "issue-ns", Name: "batman-001.0"}, &got); err != nil {
				return false
			}
			hasFinalizer := false
			for _, f := range got.Finalizers {
				if f == wantFinalizer {
					hasFinalizer = true
				}
			}
			return hasFinalizer && got.Status.Phase == catalogv1alpha1.IssuePhaseWanted
		}, 5*time.Second, 20*time.Millisecond, "finalizer add and phase Wanted must both appear from the same reconcile pass")

		require.NoError(t, c.Create(ctx, testMediaFile("issue-ns", "batman-001-mf", "batman-001.0", commonv1.Quality{Name: "CBZ"})))

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Issue
			if err := c.Get(ctx, types.NamespacedName{Namespace: "issue-ns", Name: "batman-001.0"}, &got); err != nil {
				return false
			}
			return got.Status.HasFile && got.Status.Phase == catalogv1alpha1.IssuePhaseImported
		}, 5*time.Second, 20*time.Millisecond, "the MediaFile watch must flip HasFile and the phase")

		var got catalogv1alpha1.Issue
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "issue-ns", Name: "batman-001.0"}, &got))
		require.NotNil(t, got.Status.FileRef)
		assert.Equal(t, "batman-001-mf", *got.Status.FileRef)
		require.NotNil(t, got.Status.FileQuality)
		assert.Equal(t, "CBZ", got.Status.FileQuality.Name)
		assert.True(t, got.Status.HasFile, "status.hasFile says what the retired HasFile condition did (2026-11-10)")
	})

	t.Run("wakes on the Comic fan-out's own write of status.date, which bumps no generation", func(t *testing.T) {
		iss := &catalogv1alpha1.Issue{
			ObjectMeta: metav1.ObjectMeta{Name: "hellboy-002.0", Namespace: "issue-ns"},
			Spec:       catalogv1alpha1.IssueSpec{ComicRef: "hellboy", Number: "2", CalculatedNumberCentis: 200},
		}
		require.NoError(t, c.Create(ctx, iss))

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Issue
			if err := c.Get(ctx, types.NamespacedName{Namespace: "issue-ns", Name: "hellboy-002.0"}, &got); err != nil {
				return false
			}
			return got.Status.Phase != ""
		}, 5*time.Second, 20*time.Millisecond, "the initial create must reconcile to a settled state")

		n := counter.count()

		future := metav1.NewTime(time.Now().Add(48 * time.Hour))
		fanoutAC := catalogac.Issue(iss.Name, iss.Namespace).WithStatus(
			catalogac.IssueStatus().WithSourceID("9999").WithTitle("The Corpse").WithDate(future),
		)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogFanout, fanoutAC)
		require.NoError(t, err)

		require.Eventually(t, func() bool { return counter.count() > n }, 5*time.Second, 20*time.Millisecond,
			"the Comic fan-out's status.date write must wake this controller")

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Issue
			if err := c.Get(ctx, types.NamespacedName{Namespace: "issue-ns", Name: "hellboy-002.0"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.IssuePhaseUnavailable
		}, 5*time.Second, 20*time.Millisecond, "a future date must read Unavailable (the retired Released=False, 2026-11-10)")

		n2 := counter.count()
		assert.Equal(t, int64(1), n2-n, "the fan-out's write must cause exactly one reconcile, not a cascade")

		require.Never(t, func() bool {
			return counter.count() > n2
		}, 500*time.Millisecond, 20*time.Millisecond,
			"this controller's own status patch must not re-trigger itself")
	})

	// Gap-fix ruling R-5 (ADR-0019 §6.1): the Issue derives
	// status.activeDownloadRef from its Comic's grab entries that cover its
	// number -- the grab path records each one on the Comic's
	// status.downloads -- so nothing seeds the ref. State reads Snatched
	// exactly while such an entry is not terminal (Completed included,
	// R-12), and the ref goes with it. No watch wakes the Issue on its
	// Comic's entry write (the stages decide entries inside the pass that
	// applies them), so each step seeds the entries, waits for the cache to
	// see them, and reconciles the Issue itself.
	t.Run("a covering grab entry snatches the issue and the ref follows it to a terminal phase", func(t *testing.T) {
		// The Comic created above, whose status.downloads the steps seed.
		var batman catalogv1alpha1.Comic
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "issue-ns", Name: "batman"}, &batman))
		cm := &batman
		iss := &catalogv1alpha1.Issue{
			ObjectMeta: metav1.ObjectMeta{Name: "batman-003.0", Namespace: "issue-ns"},
			Spec:       catalogv1alpha1.IssueSpec{ComicRef: "batman", Number: "3", CalculatedNumberCentis: 300},
		}
		require.NoError(t, c.Create(ctx, iss))
		key := types.NamespacedName{Namespace: "issue-ns", Name: "batman-003.0"}
		var got catalogv1alpha1.Issue
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.Phase == catalogv1alpha1.IssuePhaseWanted
		}, 5*time.Second, 20*time.Millisecond, "setup: the Issue never settled at Wanted")

		entry := func(id string, phase commonv1.DownloadPhase) catalogv1alpha1.DownloadEntry {
			e := itemtest.Entry(id, phase)
			e.Issues = []string{"3"}
			return e
		}
		seed := func(entries ...catalogv1alpha1.DownloadEntry) {
			t.Helper()
			require.NoError(t, itemtest.SeedEntries(ctx, c, cm, entries...))
			require.Eventually(t, func() bool {
				var g catalogv1alpha1.Comic
				if c.Get(ctx, client.ObjectKeyFromObject(cm), &g) != nil || len(g.Status.Downloads) != len(entries) {
					return false
				}
				for i := range entries {
					if g.Status.Downloads[i].ID != entries[i].ID || g.Status.Downloads[i].Phase != entries[i].Phase {
						return false
					}
				}
				return true
			}, 5*time.Second, 20*time.Millisecond, "the cache never saw the seeded entries")
			_, err := r.ReconcileItem(ctx, key)
			require.NoError(t, err)
		}

		// An entry covering another issue of the Comic is not this one's.
		other := itemtest.Entry("batman-007-dl", commonv1.DownloadPhaseDownloading)
		other.Issues = []string{"7"}
		seed(other)
		require.Never(t, func() bool {
			var g catalogv1alpha1.Issue
			return c.Get(ctx, key, &g) == nil && (g.Status.ActiveDownloadRef != nil || g.Status.Phase != catalogv1alpha1.IssuePhaseWanted)
		}, 500*time.Millisecond, 20*time.Millisecond, "an entry covering another issue must never become this one's ref")

		seed(entry("batman-003-dl", commonv1.DownloadPhasePending))
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.Phase == catalogv1alpha1.IssuePhaseDownloading &&
				got.Status.ActiveDownloadRef != nil && *got.Status.ActiveDownloadRef == "batman-003-dl"
		}, 5*time.Second, 20*time.Millisecond, "a covering entry must snatch the issue and set its ref")

		// This reconciler is the field's only writer.
		var refOwners []string
		for _, e := range got.ManagedFields {
			if e.Subresource == "status" && e.FieldsV1 != nil && strings.Contains(e.FieldsV1.GetRawString(), `"f:activeDownloadRef"`) {
				refOwners = append(refOwners, e.Manager)
			}
		}
		assert.Equal(t, []string{string(k8s.ManagerCatalog)}, refOwners)

		// Downloading, then Completed: both still working on the issue.
		for _, phase := range []commonv1.DownloadPhase{commonv1.DownloadPhaseDownloading, commonv1.DownloadPhaseCompleted} {
			seed(entry("batman-003-dl", phase))
			require.Never(t, func() bool {
				var g catalogv1alpha1.Issue
				return c.Get(ctx, key, &g) == nil && (g.Status.Phase != catalogv1alpha1.IssuePhaseDownloading || g.Status.ActiveDownloadRef == nil)
			}, 500*time.Millisecond, 20*time.Millisecond, "a %s entry is still working on the issue", phase)
		}

		// Failed is terminal: the ref goes, and the issue is Wanted again.
		failed := entry("batman-003-dl", commonv1.DownloadPhaseFailed)
		seed(failed)
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.Phase != catalogv1alpha1.IssuePhaseDownloading
		}, 5*time.Second, 20*time.Millisecond)
		assert.Nil(t, got.Status.ActiveDownloadRef, "a terminal entry phase must clear the ref")
		assert.Equal(t, catalogv1alpha1.IssuePhaseWanted, got.Status.Phase, "no file and no active download: back to Wanted")

		// A grab on its way out stops counting the moment it is marked
		// Removing, before the engine lets go of its transfer.
		seed(failed, entry("batman-003-regrab-dl", commonv1.DownloadPhasePending))
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.ActiveDownloadRef != nil && *got.Status.ActiveDownloadRef == "batman-003-regrab-dl"
		}, 5*time.Second, 20*time.Millisecond)
		seed(failed, entry("batman-003-regrab-dl", commonv1.DownloadPhaseRemoving))
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.ActiveDownloadRef == nil && got.Status.Phase == catalogv1alpha1.IssuePhaseWanted
		}, 5*time.Second, 20*time.Millisecond, "a Removing entry must stop being the issue's ref")
	})

	// X15: the grab worker records a delayed grab in status.pendingGrab under
	// its own manager (app/catalog/worker/grab), a status-only write that bumps
	// no generation. The Issue must wake on it and read delayed, then read
	// wanted again once the grab consumes it -- and this reconciler, which
	// re-applies its own set on every pass, must never take the field.
	t.Run("a delayed grab reads delayed and goes back to wanted when consumed", func(t *testing.T) {
		iss := &catalogv1alpha1.Issue{
			ObjectMeta: metav1.ObjectMeta{Name: "batman-004.0", Namespace: "issue-ns"},
			Spec:       catalogv1alpha1.IssueSpec{ComicRef: "batman", Number: "4", CalculatedNumberCentis: 400},
		}
		require.NoError(t, c.Create(ctx, iss))
		key := types.NamespacedName{Namespace: "issue-ns", Name: "batman-004.0"}
		var got catalogv1alpha1.Issue
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.Phase == catalogv1alpha1.IssuePhaseWanted
		}, 5*time.Second, 20*time.Millisecond, "setup: the Issue never settled at Wanted")

		grabAt := metav1.NewTime(time.Now().Add(time.Hour).Truncate(time.Second))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogGrab, catalogac.Issue(iss.Name, iss.Namespace).WithStatus(
			catalogac.IssueStatus().WithPendingGrab(catalogac.PendingGrab().
				WithReleaseTitle("Batman.004.CBZ").WithProtocol(commonv1.ProtocolTorrent).WithGrabAt(grabAt))))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.Phase == catalogv1alpha1.IssuePhaseDelayed
		}, 5*time.Second, 20*time.Millisecond, "a recorded pendingGrab must read delayed")
		require.NotNil(t, got.Status.PendingGrab, "the reconciler's apply must not release the grab worker's field")
		assert.True(t, got.Status.PendingGrab.GrabAt.Equal(&grabAt))

		var owners []string
		for _, e := range got.ManagedFields {
			if e.Subresource == "status" && e.FieldsV1 != nil && strings.Contains(e.FieldsV1.GetRawString(), `"f:pendingGrab"`) {
				owners = append(owners, e.Manager)
			}
		}
		assert.Equal(t, []string{string(k8s.ManagerCatalogGrab)}, owners, "pendingGrab has one writer, the grab worker")

		// The grab consumes it: the worker's complete declaration without it.
		_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalogGrab, catalogac.Issue(iss.Name, iss.Namespace).WithStatus(catalogac.IssueStatus()))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.Phase == catalogv1alpha1.IssuePhaseWanted
		}, 5*time.Second, 20*time.Millisecond, "a consumed pendingGrab must read wanted again")
		assert.Nil(t, got.Status.PendingGrab)
	})

	// CutoffMet is decided against the owning Comic's profile, two objects
	// away, so both of those objects' edits must reach the Issue: an edit to
	// the QualityProfile itself (mapQualityProfile, profile -> Comic ->
	// Issue), and the Comic pointing at another profile (mapComic).
	t.Run("cutoffMet follows the Comic's profile, and edits to either reach the Issue", func(t *testing.T) {
		require.NoError(t, c.Create(ctx, comicProfile("issue-comic-cbz", "CBZ")))
		require.NoError(t, c.Create(ctx, comicProfile("issue-comic-cbz-strict", "CBZ")))
		require.NoError(t, c.Create(ctx, testComic("issue-ns", "saga", "issue-comic-cbz")))
		iss := &catalogv1alpha1.Issue{
			ObjectMeta: metav1.ObjectMeta{Name: "saga-001.0", Namespace: "issue-ns"},
			Spec:       catalogv1alpha1.IssueSpec{ComicRef: "saga", Number: "1", CalculatedNumberCentis: 100},
		}
		require.NoError(t, c.Create(ctx, iss))
		key := types.NamespacedName{Namespace: "issue-ns", Name: "saga-001.0"}
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Issue
			if err := c.Get(ctx, key, &got); err != nil {
				return false
			}
			return got.Status.CutoffReason == commonv1.CutoffReasonPending
		}, 5*time.Second, 20*time.Millisecond, "no file yet: cutoffReason Pending")

		require.NoError(t, c.Create(ctx, testMediaFile("issue-ns", "saga-001-mf", "saga-001.0", commonv1.Quality{Name: "CBR"})))
		var got catalogv1alpha1.Issue
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, key, &got); err != nil {
				return false
			}
			return got.Status.HasFile && got.Status.CutoffReason == commonv1.CutoffReasonCutoffUnmet
		}, 5*time.Second, 20*time.Millisecond, "a CBR file under a CBZ cutoff is below it")
		assert.False(t, got.Status.CutoffMet)

		// Lower the profile's cutoff to CBR: a QualityProfile edit, which
		// only mapQualityProfile's two hops can carry to this Issue.
		var qp catalogv1alpha1.QualityProfile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Name: "issue-comic-cbz"}, &qp))
		qp.Spec.Cutoff = "CBR"
		require.NoError(t, c.Update(ctx, &qp))
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, key, &got); err != nil {
				return false
			}
			return got.Status.CutoffMet
		}, 5*time.Second, 20*time.Millisecond, "the profile edit never reached the Issue")

		// Point the Comic at the strict profile: a Comic edit, carried by
		// mapComic.
		var cm catalogv1alpha1.Comic
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "issue-ns", Name: "saga"}, &cm))
		cm.Spec.QualityProfileRef = "issue-comic-cbz-strict"
		require.NoError(t, c.Update(ctx, &cm))
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, key, &got); err != nil {
				return false
			}
			return !got.Status.CutoffMet && got.Status.CutoffReason == commonv1.CutoffReasonCutoffUnmet
		}, 5*time.Second, 20*time.Millisecond, "the Comic's profile change never reached the Issue")

		// status.cutoffMet is this reconciler's leaf under catalog, and
		// no other manager claims it. It is false (and omitempty) right now,
		// so flip it back to met before looking at managedFields.
		qp = catalogv1alpha1.QualityProfile{}
		require.NoError(t, c.Get(ctx, types.NamespacedName{Name: "issue-comic-cbz-strict"}, &qp))
		qp.Spec.Cutoff = "CBR"
		require.NoError(t, c.Update(ctx, &qp))
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.CutoffMet
		}, 5*time.Second, 20*time.Millisecond)
		owned := map[string][]string{}
		for _, e := range got.ManagedFields {
			if e.Subresource == "status" && e.FieldsV1 != nil && strings.Contains(e.FieldsV1.GetRawString(), `"f:cutoffMet"`) {
				owned["cutoffMet"] = append(owned["cutoffMet"], e.Manager)
			}
		}
		assert.Equal(t, []string{string(k8s.ManagerCatalog)}, owned["cutoffMet"])
	})

	// DeadLettered: the DLQ projector's annotation on an object already in
	// steady state becomes the condition through the For() predicate's
	// annotation arm alone, releases none of its other status, and goes
	// away with the annotation.
	t.Run("the dead-lettered annotation folds into the DeadLettered condition", func(t *testing.T) {
		key := types.NamespacedName{Namespace: "issue-ns", Name: "saga-001.0"}
		var before catalogv1alpha1.Issue
		require.NoError(t, c.Get(ctx, key, &before))
		annotated := before.DeepCopy()
		if annotated.Annotations == nil {
			annotated.Annotations = map[string]string{}
		}
		annotated.Annotations[k8s.AnnotationDeadLettered] = "clustarr.work.metadata.normal.x@2026-09-23T10:00:00Z"
		require.NoError(t, c.Patch(ctx, annotated, client.MergeFrom(&before), client.FieldOwner(string(k8s.ManagerDLQProjector))))
		var got catalogv1alpha1.Issue
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionDeadLettered)
		}, 5*time.Second, 20*time.Millisecond, "the dead-lettered annotation never became the DeadLettered condition")
		assert.Equal(t, before.Status.CutoffMet, got.Status.CutoffMet, "folding DeadLettered released CutoffMet")
		assert.Equal(t, before.Status.FileRef, got.Status.FileRef, "folding DeadLettered released FileRef")
		assert.Equal(t, before.Status.Phase, got.Status.Phase, "folding DeadLettered released State")

		cleared := got.DeepCopy()
		delete(cleared.Annotations, k8s.AnnotationDeadLettered)
		require.NoError(t, c.Patch(ctx, cleared, client.MergeFrom(&got), client.FieldOwner(string(k8s.ManagerDLQProjector))))
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && k8s.FindCondition(got.Status.Conditions, k8s.ConditionDeadLettered) == nil
		}, 5*time.Second, 20*time.Millisecond, "removing the annotation never cleared the condition")
	})
}
