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

package episode_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"sort"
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
	"github.com/mediactl/clustarr/app/catalog/controller/episode"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/itemtest"
	"github.com/mediactl/clustarr/pkg/events/schema"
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

func testSeries(ns, name, qualityProfileRef string) *catalogv1alpha1.Series {
	return &catalogv1alpha1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1alpha1.SeriesSpec{TvdbID: 1, QualityProfileRef: qualityProfileRef, RootFolderRef: "none"},
	}
}

// seriesEntry is a grab entry on a Series covering the given episodes of
// season 1 (ADR-0019 §6.1: an Episode's grabs are its Series' entries).
func seriesEntry(id string, phase commonv1.DownloadPhase, episodes ...int32) catalogv1alpha1.DownloadEntry {
	e := itemtest.Entry(id, phase)
	for _, n := range episodes {
		e.Episodes = append(e.Episodes, catalogv1alpha1.EpisodeNumber{Season: 1, Number: n})
	}
	return e
}

// seedEntries applies entries as the Series' whole status.downloads, the
// way the grab and downloads stages' entries land (itemtest.SeedEntries,
// under k8s.ManagerGrab), and waits for the cached client to see each entry
// at its phase. No item harness source wakes the covered Episodes on that
// write (the stages decide entries inside the pass that applies them), so
// the caller reconciles them itself.
func seedEntries(t *testing.T, ctx context.Context, c client.Client, series string, entries ...catalogv1alpha1.DownloadEntry) {
	t.Helper()
	s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "ep-ns", Name: series}}
	require.NoError(t, itemtest.SeedEntries(ctx, c, s, entries...))
	require.Eventually(t, func() bool {
		var got catalogv1alpha1.Series
		if err := c.Get(ctx, client.ObjectKeyFromObject(s), &got); err != nil {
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

// reconcileUntil reconciles the named Episode and reads it back into got
// until cond holds. One call is not enough: a ReconcileItem that read a
// cache older than the last write is refused by itemstatus.Apply's
// compare-and-swap and asks for a requeue, which here is the next poll.
func reconcileUntil(t *testing.T, ctx context.Context, c client.Client, r *episode.Reconciler, name string, got *catalogv1alpha1.Episode, cond func() bool, msgAndArgs ...any) {
	t.Helper()
	nn := types.NamespacedName{Namespace: "ep-ns", Name: name}
	require.Eventually(t, func() bool {
		if _, err := r.ReconcileItem(ctx, nn); err != nil {
			return false
		}
		return c.Get(ctx, nn, got) == nil && cond()
	}, 5*time.Second, 20*time.Millisecond, msgAndArgs...)
}

// startManager wires a real episode.Reconciler into a real ctrl.Manager
// backed by the envtest apiserver, as the remediation loop's item path runs
// it (itemtest.Start), starts it, and waits for the cache to sync. Every
// scenario needing the real, auto-wired controller lives as a t.Run under
// one Test function that calls this exactly once. It returns the reconciler
// too, for the legs that reconcile an Episode themselves.
func startManager(t *testing.T, ctx context.Context, cfg *rest.Config) (client.Client, *episode.Reconciler) {
	t.Helper()
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)

	r := &episode.Reconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Recorder: mgr.GetEventRecorder("episode"), // matches run.go's registration line verbatim
	}
	require.NoError(t, remediation.RegisterIndexes(ctx, mgr.GetFieldIndexer()))
	require.NoError(t, itemtest.Start(mgr, map[remediation.KeyKind]rollup.Item{remediation.KindEpisode: r}))

	go func() { _ = mgr.Start(ctx) }()
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))
	return mgr.GetClient(), r
}

func waitForPhase(t *testing.T, ctx context.Context, c client.Client, ns, name string) catalogv1alpha1.Episode {
	t.Helper()
	var got catalogv1alpha1.Episode
	require.Eventually(t, func() bool {
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &got); err != nil {
			return false
		}
		return got.Status.Phase != ""
	}, 5*time.Second, 10*time.Millisecond)
	return got
}

// TestEpisodeReconcilerRealController is the one Test function that starts
// a real, auto-wired episode.Reconciler (see startManager's doc for why
// there can only be one per test binary).
func TestEpisodeReconcilerRealController(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := newTestConfig(t)
	c, r := startManager(t, ctx, cfg)
	require.NoError(t, c.Create(ctx, testNamespace("ep-ns")))

	t.Run("finalizer add does not early-return; Unaired then Wanted once the air date passes", func(t *testing.T) {
		ep := &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "the-expanse-s01e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "the-expanse", SeasonNumber: 1, EpisodeNumber: 1},
		}
		require.NoError(t, c.Create(ctx, ep))

		wantFinalizer, err := k8s.FinalizerFor(&catalogv1alpha1.Episode{}, k8s.MustNewScheme())
		require.NoError(t, err)
		require.Equal(t, "catalog.clustarr.io/episode", wantFinalizer)

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Episode
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-expanse-s01e01"}, &got); err != nil {
				return false
			}
			hasFinalizer := false
			for _, f := range got.Finalizers {
				if f == wantFinalizer {
					hasFinalizer = true
				}
			}
			return hasFinalizer && got.Status.Phase == catalogv1alpha1.EpisodePhaseUnaired
		}, 5*time.Second, 20*time.Millisecond,
			"finalizer and status.phase=Unaired must both appear from the same reconcile pass")

		got := waitForPhase(t, ctx, c, "ep-ns", "the-expanse-s01e01")
		assert.Equal(t, catalogv1alpha1.EpisodePhaseUnaired, got.Status.Phase, "an episode before its air date reads Unaired")

		// Simulate the Series reconciler's own write: provider fields set
		// under the distinct k8s.ManagerCatalogSeries (never
		// k8s.ManagerCatalog, which this reconciler uses for its own
		// computed fields -- see the package doc comment), including
		// AirDate in the past.
		yesterday := metav1.NewTime(time.Now().Add(-24 * time.Hour))
		provAC := catalogac.Episode("the-expanse-s01e01", "ep-ns").WithStatus(
			catalogac.EpisodeStatus().
				WithTitle("Dulcinea").WithOverview("The crew finds a ship.").
				WithTvdbID(123456).WithRuntimeMinutes(44).
				WithAirDate(yesterday),
		)
		_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalogSeries, provAC)
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Episode
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-expanse-s01e01"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.EpisodePhaseWanted
		}, 5*time.Second, 20*time.Millisecond)

		got = waitForPhase(t, ctx, c, "ep-ns", "the-expanse-s01e01")
		assert.NotEqual(t, catalogv1alpha1.EpisodePhaseUnaired, got.Status.Phase, "an aired episode leaves Unaired")

		// This reconciler's own repeated status patches must never clobber
		// the provider fields written under the same field manager --
		// the pass-through fix documented in reconciler.go.
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Episode
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-expanse-s01e01"}, &got); err != nil {
				return false
			}
			return got.Status.Title == "Dulcinea" && got.Status.Overview == "The crew finds a ship." &&
				got.Status.TvdbID == 123456 && got.Status.RuntimeMinutes == 44 &&
				got.Status.AirDate != nil && got.Status.Phase == catalogv1alpha1.EpisodePhaseWanted
		}, 2*time.Second, 20*time.Millisecond, "the episode reconciler's own patches must not clobber the Series-owned provider fields")
	})

	// The grab worker's status.pendingGrab write must both WAKE this
	// controller and be folded into Phase. Neither was true before: Phase
	// took no pendingGrab input, and episodePredicate fired on generation and
	// status.airDate only -- so a worker writing pendingGrab did not even
	// schedule a reconcile and the episode sat at Wanted for the whole delay
	// window.
	t.Run("a worker's pendingGrab write wakes this controller and reaches Delayed", func(t *testing.T) {
		ep := &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "delayed-s01e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "delayed-series", SeasonNumber: 1, EpisodeNumber: 1},
		}
		require.NoError(t, c.Create(ctx, ep))

		// Drive it to a settled Wanted first, or the assertion below could
		// not tell Delayed apart from "never reconciled".
		yesterday := metav1.NewTime(time.Now().Add(-24 * time.Hour))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogSeries,
			catalogac.Episode(ep.Name, ep.Namespace).WithStatus(catalogac.EpisodeStatus().WithAirDate(yesterday)))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Episode
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: ep.Name}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.EpisodePhaseWanted
		}, 10*time.Second, 20*time.Millisecond, "the episode must settle at Wanted before the delay is applied")

		// Exactly what app/catalog/worker/grab writes: pendingGrab only, under
		// the worker's own field manager, never Phase.
		_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalogGrab,
			catalogac.Episode(ep.Name, ep.Namespace).WithStatus(
				catalogac.EpisodeStatus().WithPendingGrab(
					catalogac.PendingGrab().
						WithReleaseTitle("Delayed.S01E01.1080p.WEB-DL-GROUP").
						WithProtocol(commonv1.ProtocolTorrent).
						WithGrabAt(metav1.NewTime(time.Now().Add(45*time.Minute))),
				),
			))
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			var got catalogv1alpha1.Episode
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: ep.Name}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.EpisodePhaseDelayed
		}, 10*time.Second, 20*time.Millisecond,
			"the pendingGrab write must wake this controller and recompute Phase=Delayed")

		// And the Series-owned provider field it never touched survives.
		var got catalogv1alpha1.Episode
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: ep.Name}, &got))
		assert.NotNil(t, got.Status.AirDate)
	})

	t.Run("MediaFile watch rolls up HasFile and reaches Imported or CutoffUnmet", func(t *testing.T) {
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}

		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "the-wire", "cutoff-met-at-1080p")))
		require.NoError(t, c.Create(ctx, testQualityProfile("ep-ns", "cutoff-met-at-1080p", "Bluray-1080p")))

		ep := &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "the-wire-s01e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "the-wire", SeasonNumber: 1, EpisodeNumber: 1},
		}
		require.NoError(t, c.Create(ctx, ep))
		waitForPhase(t, ctx, c, "ep-ns", "the-wire-s01e01")

		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "the-wire-s01e01-abc1234567", Namespace: "ep-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "the-wire-s01e01"},
				Path:     "/data/media/tv/The Wire/Season 01/The Wire - S01E01.mkv",
				Quality:  bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))

		var got catalogv1alpha1.Episode
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-wire-s01e01"}, &got); err != nil {
				return false
			}
			return got.Status.HasFile
		}, 5*time.Second, 20*time.Millisecond)
		require.NotNil(t, got.Status.FileRef)
		assert.Equal(t, "the-wire-s01e01-abc1234567", *got.Status.FileRef)
		assert.Equal(t, catalogv1alpha1.EpisodePhaseImported, got.Status.Phase)

		// Spec §4.2's two file-derived conditions. Task C13 moved them here
		// from the MediaFile controller's rollup (which was releasing this
		// manager's other fields on every apply); asserting them on the
		// WATCH path is what proves deleting that rollup lost nothing.
		assert.True(t, got.Status.HasFile, "the MediaFile watch must raise hasFile")
		assert.True(t, got.Status.CutoffMet, "the MediaFile watch must raise cutoffMet")
		assert.Equal(t, episode.CutoffReasonMet, got.Status.CutoffReason)

		// An operator raising the profile's cutoff is the realistic path to
		// CutoffUnmet, and it must reach this Episode on its own: the
		// QualityProfile is edited in place, nothing else is touched, and
		// in particular no MediaFile is nudged. This replaces a workaround
		// that used to bump the MediaFile's spec.path to force a
		// re-evaluation, because the Episode had no way to hear about a
		// profile edit at all -- which meant the "operator edits a cutoff"
		// path had no coverage whatsoever. The C13 follow-up added the
		// QualityProfile watch that makes this work.
		//
		// The Episode -> Series -> QualityProfile hop is still exercised,
		// twice: resolveProfile takes it to reach the profile at all (the
		// Imported assertion above depends on it), and mapQualityProfile
		// takes it in reverse, profile -> Series -> Episodes, to deliver
		// this very event.
		//
		// Tiers are ordered best-first and CutoffMet is idx <= cutoffIndex,
		// so putting Remux-2160p above Bluray-1080p and moving the cutoff
		// there leaves the existing Bluray file one tier short.
		var qp catalogv1alpha1.QualityProfile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Name: "cutoff-met-at-1080p"}, &qp))
		qpPatch := client.MergeFrom(qp.DeepCopy())
		qp.Spec.Tiers = []catalogv1alpha1.Tier{
			{Name: "uhd", Qualities: []string{"Remux-2160p"}},
			{Name: "hd", Qualities: []string{"Bluray-1080p"}},
		}
		qp.Spec.Cutoff = "uhd"
		require.NoError(t, c.Patch(ctx, &qp, qpPatch))

		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-wire-s01e01"}, &got); err != nil {
				return false
			}
			return got.Status.Phase == catalogv1alpha1.EpisodePhaseCutoffUnmet
		}, 5*time.Second, 20*time.Millisecond, "a QualityProfile edit alone must re-rank the episode")

		assert.False(t, got.Status.CutoffMet, "a file below the cutoff must lower cutoffMet")
		assert.Equal(t, episode.CutoffReasonUnmet, got.Status.CutoffReason)
		assert.True(t, got.Status.HasFile, "the file is still there, only the profile changed")

		// Deleting the MediaFile must clear the rollup. This is the case
		// the deleted mediafile rollup structurally could not handle -- it
		// only ever ran while a file existed and hard-coded HasFile=true --
		// and it is the argument that made option 1 strictly better rather
		// than merely equivalent, so it is pinned here.
		var doomed catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-wire-s01e01-abc1234567"}, &doomed))
		require.NoError(t, c.Delete(ctx, &doomed))

		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-wire-s01e01"}, &got); err != nil {
				return false
			}
			return !got.Status.HasFile
		}, 5*time.Second, 20*time.Millisecond, "deleting the MediaFile must clear HasFile")
		assert.Nil(t, got.Status.FileRef, "a deleted MediaFile must release FileRef")
		assert.False(t, got.Status.CutoffMet)
		assert.NotEqual(t, catalogv1alpha1.EpisodePhaseImported, got.Status.Phase)
		assert.NotEqual(t, catalogv1alpha1.EpisodePhaseCutoffUnmet, got.Status.Phase)

		// The negative branches of both relocated conditions, which run on
		// every file-less reconcile and were previously unasserted.
		assert.False(t, got.Status.HasFile)
		assert.False(t, got.Status.CutoffMet)
		assert.Equal(t, k8s.ReasonPending, got.Status.CutoffReason, "with no file the cutoff was not evaluated either")
		for _, c := range got.Status.Conditions {
			assert.NotContains(t, []string{"Aired", "HasFile", "CutoffMet", "WrongLanguage"}, c.Type, "a retired condition is written no more")
		}
	})

	// The owner's rule (CLAUDE.md, "Transcoding"), driven against Episodes
	// already in steady state (CutoffUnmet): see the movie package's
	// identical subtest. The probe's tag is a status-only MediaFile write
	// that only the watch's transcoded arm can deliver; the swap is a spec
	// write.
	t.Run("a transcoded file reads Transcoded, never CutoffUnmet, and stays there", func(t *testing.T) {
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testQualityProfile("ep-ns", "t1-ep-cutoff-4k", "Remux-2160p")))
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "t1-show", "t1-ep-cutoff-4k")))

		steady := func(t *testing.T, name, mfName string, number int32) {
			t.Helper()
			require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ep-ns"},
				Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "t1-show", SeasonNumber: 1, EpisodeNumber: number},
			}))
			waitForPhase(t, ctx, c, "ep-ns", name)
			require.NoError(t, c.Create(ctx, &catalogv1alpha1.MediaFile{
				ObjectMeta: metav1.ObjectMeta{Name: mfName, Namespace: "ep-ns"},
				Spec: catalogv1alpha1.MediaFileSpec{
					MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: name},
					Path:     "/data/media/tv/Show/Season 01/" + name + ".mkv",
					Quality:  bluray,
				},
			}))
			var got catalogv1alpha1.Episode
			require.Eventually(t, func() bool {
				if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: name}, &got); err != nil {
					return false
				}
				return got.Status.Phase == catalogv1alpha1.EpisodePhaseCutoffUnmet
			}, 5*time.Second, 20*time.Millisecond, "%s: a Bluray-1080p file under a 2160p cutoff starts CutoffUnmet", name)
		}

		transcoded := func(t *testing.T, name string) {
			t.Helper()
			var got catalogv1alpha1.Episode
			require.Eventually(t, func() bool {
				if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: name}, &got); err != nil {
					return false
				}
				return got.Status.Phase == catalogv1alpha1.EpisodePhaseTranscoded
			}, 5*time.Second, 20*time.Millisecond, "%s: a transcoded file must read Transcoded", name)
			assert.True(t, got.Status.HasFile, "a Transcoded episode has its file (the Series counts it)")
			assert.True(t, got.Status.CutoffMet, "a transcoded file is final, so it meets the cutoff")
			assert.Equal(t, rollup.ReasonTranscoded, got.Status.CutoffReason)

			cands, err := wantedcron.ListCandidates(ctx, c, func(k commonv1.MediaKind) bool { return k == commonv1.MediaKindEpisode },
				time.Now(), client.InNamespace("ep-ns"))
			require.NoError(t, err)
			for _, cand := range cands {
				if cand.Ref.Name == name {
					assert.Empty(t, cand.Reason, "%s: the wanted sweep must never pick a transcoded file", name)
				}
			}

			// A further reconcile, woken by the dead-letter annotation
			// (nothing about the file changes), must leave it Transcoded.
			patch := client.MergeFrom(got.DeepCopy())
			if got.Annotations == nil {
				got.Annotations = map[string]string{}
			}
			got.Annotations[k8s.AnnotationDeadLettered] = "clustarr.work.catalog.search.low.x@2026-09-23T12:00:00Z"
			require.NoError(t, c.Patch(ctx, &got, patch, client.FieldOwner(string(k8s.ManagerDLQProjector))))
			require.Eventually(t, func() bool {
				if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: name}, &got); err != nil {
					return false
				}
				return k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionDeadLettered)
			}, 5*time.Second, 20*time.Millisecond, "%s: the poke must be reconciled", name)
			assert.Equal(t, catalogv1alpha1.EpisodePhaseTranscoded, got.Status.Phase, "%s: Transcoded must hold across reconciles", name)
			assert.True(t, got.Status.CutoffMet)
		}

		steady(t, "t1-show-s01e01", "t1-show-s01e01-abc1234567", 1)
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog,
			catalogac.MediaFile("t1-show-s01e01-abc1234567", "ep-ns").WithStatus(catalogac.MediaFileStatus().
				WithProbeHash("probe-1").
				WithMediaInfo(commonv1.MediaInfo{
					Container: "mkv", VideoCodec: "hevc",
					TranscodeProfile: "hevc-main10@0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				})))
		require.NoError(t, err)
		transcoded(t, "t1-show-s01e01")

		steady(t, "t1-show-s01e02", "t1-show-s01e02-abc1234567", 2)
		var mf catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "t1-show-s01e02-abc1234567"}, &mf))
		mfPatch := client.MergeFrom(mf.DeepCopy())
		mf.Spec.Original = new(false)
		require.NoError(t, c.Patch(ctx, &mf, mfPatch, client.FieldOwner(string(k8s.ManagerImportWorker))))
		transcoded(t, "t1-show-s01e02")
	})

	// A file of a last-resort tier is never final (owner, 2026-11-26: 720p
	// "should also not meet the quality cutoff *even* when transcoded"): its
	// transcode reads CutoffUnmet and the wanted sweep picks it, where the
	// same file under the same tiers without the mark reads Transcoded.
	t.Run("a transcode of a last-resort tier reads CutoffUnmet and stays wanted", func(t *testing.T) {
		hdtv720 := commonv1.Quality{Name: "HDTV-720p", Resolution: 720, Source: commonv1.SourceTV, Modifier: commonv1.ModifierNone}
		profile := func(name string, lastResort bool) *catalogv1alpha1.QualityProfile {
			p := testQualityProfile("ep-ns", name, "Bluray-1080p")
			p.Spec.Tiers = append(p.Spec.Tiers, catalogv1alpha1.Tier{Name: "720p", Qualities: []string{"HDTV-720p"}, LastResort: lastResort})
			return p
		}
		require.NoError(t, c.Create(ctx, profile("lr-marked", true)))
		require.NoError(t, c.Create(ctx, profile("lr-plain", false)))
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "lr-show", "lr-marked")))
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "lr-plain-show", "lr-plain")))

		transcode := func(t *testing.T, series, name string) catalogv1alpha1.Episode {
			t.Helper()
			require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ep-ns"},
				Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: series, SeasonNumber: 1, EpisodeNumber: 1},
			}))
			waitForPhase(t, ctx, c, "ep-ns", name)
			require.NoError(t, c.Create(ctx, &catalogv1alpha1.MediaFile{
				ObjectMeta: metav1.ObjectMeta{Name: name + "-abc1234567", Namespace: "ep-ns"},
				Spec: catalogv1alpha1.MediaFileSpec{
					MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: name},
					Path:     "/data/media/tv/Show/Season 01/" + name + ".mp4",
					Quality:  hdtv720, Original: new(false),
				},
			}))
			var got catalogv1alpha1.Episode
			require.Eventually(t, func() bool {
				if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: name}, &got); err != nil {
					return false
				}
				return got.Status.HasFile && got.Status.CutoffReason != "" && got.Status.CutoffReason != k8s.ReasonPending
			}, 5*time.Second, 20*time.Millisecond, "%s: the file must be rolled up", name)
			return got
		}
		wanted := func(t *testing.T, name string) schema.SearchReason {
			t.Helper()
			cands, err := wantedcron.ListCandidates(ctx, c, func(k commonv1.MediaKind) bool { return k == commonv1.MediaKindEpisode },
				time.Now(), client.InNamespace("ep-ns"))
			require.NoError(t, err)
			for _, cand := range cands {
				if cand.Ref.Name == name {
					return cand.Reason
				}
			}
			return ""
		}

		got := transcode(t, "lr-show", "lr-show-s01e01")
		assert.Equal(t, catalogv1alpha1.EpisodePhaseCutoffUnmet, got.Status.Phase)
		assert.False(t, got.Status.CutoffMet)
		assert.Equal(t, episode.CutoffReasonUnmet, got.Status.CutoffReason)
		assert.NotEmpty(t, wanted(t, "lr-show-s01e01"), "the wanted sweep keeps looking for a better release")

		plain := transcode(t, "lr-plain-show", "lr-plain-show-s01e01")
		assert.Equal(t, catalogv1alpha1.EpisodePhaseTranscoded, plain.Status.Phase, "without the mark a transcode is final")
		assert.True(t, plain.Status.CutoffMet)
		assert.Empty(t, wanted(t, "lr-plain-show-s01e01"))
	})

	// A profile that cannot be resolved -- here a Series whose
	// qualityProfileRef dangles -- must not read as a genuine "your file is
	// below the cutoff". See the movie package's identical subtest.
	t.Run("an unresolvable QualityProfile reports ProfileUnresolved, not CutoffUnmet", func(t *testing.T) {
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "deadwood", "no-such-profile")))

		ep := &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "deadwood-s01e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "deadwood", SeasonNumber: 1, EpisodeNumber: 1},
		}
		require.NoError(t, c.Create(ctx, ep))
		waitForPhase(t, ctx, c, "ep-ns", "deadwood-s01e01")

		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "deadwood-s01e01-abc1234567", Namespace: "ep-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "deadwood-s01e01"},
				Path:     "/data/media/tv/Deadwood/Season 01/Deadwood - S01E01.mkv",
				Quality:  bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))

		var got catalogv1alpha1.Episode
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "deadwood-s01e01"}, &got); err != nil {
				return false
			}
			return got.Status.HasFile
		}, 5*time.Second, 20*time.Millisecond)

		assert.False(t, got.Status.CutoffMet)
		assert.Equal(t, episode.CutoffReasonProfileUnresolved, got.Status.CutoffReason,
			"a dangling qualityProfileRef must not masquerade as a file below the cutoff")
		assert.Equal(t, catalogv1alpha1.EpisodePhaseCutoffUnevaluated, got.Status.Phase,
			"the phase column must not read CutoffUnmet for a file never ranked against a cutoff")
	})

	// Ruling R-5 under ADR-0019, single-episode grab: the entry lands on the
	// Series the way the grab stage's does (status.downloads under
	// k8s.ManagerGrab, covering S01E02) and nothing writes the Episode's
	// ref, so the ref can only come from the derivation. managedFields
	// proves the handover: exactly one owner, the Episode reconciler.
	t.Run("a single-episode grab entry on the Series sets and clears the ref with no grab-stage write of it", func(t *testing.T) {
		ep := &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "the-wire-s01e02", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "the-wire", SeasonNumber: 1, EpisodeNumber: 2},
		}
		require.NoError(t, c.Create(ctx, ep))
		waitForPhase(t, ctx, c, "ep-ns", "the-wire-s01e02")

		entry := seriesEntry("the-wire-s01e02-abc1234567", commonv1.DownloadPhasePending, 2)
		seedEntries(t, ctx, c, "the-wire", entry)

		var got catalogv1alpha1.Episode
		reconcileUntil(t, ctx, c, r, "the-wire-s01e02", &got, func() bool { return got.Status.ActiveDownloadRef != nil },
			"a new covering entry must reach the ref through the derivation alone")
		assert.Equal(t, entry.ID, *got.Status.ActiveDownloadRef)
		assert.Equal(t, []string{k8s.ManagerCatalog.String()}, statusFieldOwners(t, &got, "activeDownloadRef"))

		entry.Phase = commonv1.DownloadPhaseAssigned
		seedEntries(t, ctx, c, "the-wire", entry)
		reconcileUntil(t, ctx, c, r, "the-wire-s01e02", &got, func() bool { return got.Status.Phase == catalogv1alpha1.EpisodePhaseDownloading })

		entry.Phase = commonv1.DownloadPhaseImported
		seedEntries(t, ctx, c, "the-wire", entry)
		reconcileUntil(t, ctx, c, r, "the-wire-s01e02", &got, func() bool { return got.Status.ActiveDownloadRef == nil },
			"an Imported entry must clear the ref")
	})

	// Anime dual-audio spec §6.1: an audio donor is no video grab. It moves
	// neither status.activeDownloadRef nor the phase (status.audio.graft
	// reads grabbed instead, rollup.TestAudioStateForGraftStates).
	t.Run("a donor entry leaves the ref and the phase alone", func(t *testing.T) {
		ep := &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "the-wire-s01e05", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "the-wire", SeasonNumber: 1, EpisodeNumber: 5},
		}
		require.NoError(t, c.Create(ctx, ep))
		live := waitForPhase(t, ctx, c, "ep-ns", "the-wire-s01e05")
		donor := seriesEntry("the-wire-s01e05-donor", commonv1.DownloadPhaseDownloading, 5)
		donor.Purpose = commonv1.DownloadPurposeAudioDonor
		donor.Release.Protocol = commonv1.ProtocolUsenet
		donor.Release.InfoHash = ""
		donor.Release.Title = "The.Wire.S01E05.DVDRip.DL"
		nzb := "http://indexer.example/donor.nzb"
		donor.Source = commonv1.DownloadSource{NZBURL: &nzb}
		seedEntries(t, ctx, c, "the-wire", donor)
		require.Never(t, func() bool {
			var got catalogv1alpha1.Episode
			nn := types.NamespacedName{Namespace: "ep-ns", Name: "the-wire-s01e05"}
			if _, err := r.ReconcileItem(ctx, nn); err != nil {
				return false
			}
			if err := c.Get(ctx, nn, &got); err != nil {
				return false
			}
			return got.Status.ActiveDownloadRef != nil || got.Status.Phase != live.Status.Phase
		}, 2*time.Second, 50*time.Millisecond, "a donor must not read as the episode's download")
	})

	// Gap-fix R-12: the phase for EVERY DownloadPhase value, on an Episode
	// in its steady state (aired, monitored, no file: Wanted), and the
	// wanted sweep's selection agreeing. See the movie package's identical
	// subtest for why each step is driven from the opposite side.
	t.Run("every DownloadPhase gives the phase the wanted sweep agrees with", func(t *testing.T) {
		const name = "the-wire-s01e03"
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "the-wire", SeasonNumber: 1, EpisodeNumber: 3},
		}))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogSeries, catalogac.Episode(name, "ep-ns").WithStatus(
			catalogac.EpisodeStatus().WithAirDate(metav1.NewTime(time.Now().Add(-48*time.Hour)))))
		require.NoError(t, err)

		settled := func(t *testing.T, step string, want catalogv1alpha1.EpisodePhase, dl string) {
			t.Helper()
			var got catalogv1alpha1.Episode
			reconcileUntil(t, ctx, c, r, name, &got, func() bool {
				hasRef := got.Status.ActiveDownloadRef != nil && *got.Status.ActiveDownloadRef == dl
				return got.Status.Phase == want && hasRef == (want == catalogv1alpha1.EpisodePhaseDownloading)
			}, "%s: want phase %s", step, want)

			cands, err := wantedcron.ListCandidates(ctx, c, func(k commonv1.MediaKind) bool { return k == commonv1.MediaKindEpisode },
				time.Now(), client.InNamespace("ep-ns"))
			require.NoError(t, err)
			wantReason := schema.SearchReason("")
			if want == catalogv1alpha1.EpisodePhaseWanted {
				wantReason = schema.SearchReasonMissing
			}
			for _, cand := range cands {
				if cand.Ref.Name == name {
					assert.Equal(t, wantReason, cand.Reason, "%s: the wanted sweep must agree with phase %s", step, want)
					return
				}
			}
			t.Fatalf("%s: the sweep did not list the episode", step)
		}
		settled(t, "steady state", catalogv1alpha1.EpisodePhaseWanted, "")

		waitForPhase(t, ctx, c, "ep-ns", name)
		entry := seriesEntry(name+"-abc1234567", commonv1.DownloadPhasePending, 3)
		dl := entry.ID
		seedEntries(t, ctx, c, "the-wire", entry)
		settled(t, "a grab entry just admitted (Pending)", catalogv1alpha1.EpisodePhaseDownloading, dl)

		set := func(p commonv1.DownloadPhase) {
			entry.Phase = p
			seedEntries(t, ctx, c, "the-wire", entry)
		}
		for _, p := range []commonv1.DownloadPhase{
			commonv1.DownloadPhasePending, commonv1.DownloadPhaseAssigned,
			commonv1.DownloadPhaseQueued, commonv1.DownloadPhaseDownloading,
			commonv1.DownloadPhasePaused, commonv1.DownloadPhaseCompleted,
			commonv1.DownloadPhaseSeeding,
		} {
			set(commonv1.DownloadPhaseFailed)
			settled(t, "reset", catalogv1alpha1.EpisodePhaseWanted, "")
			set(p)
			settled(t, string(p), catalogv1alpha1.EpisodePhaseDownloading, dl)
		}
		for _, p := range []commonv1.DownloadPhase{
			commonv1.DownloadPhaseImported, commonv1.DownloadPhaseFailed,
			commonv1.DownloadPhaseBlocklisted, commonv1.DownloadPhaseRemoving,
		} {
			set(commonv1.DownloadPhaseDownloading)
			settled(t, "reset", catalogv1alpha1.EpisodePhaseDownloading, dl)
			set(p)
			settled(t, string(p), catalogv1alpha1.EpisodePhaseWanted, "")
		}
	})

	// A multi-episode file ("S02E01E02") is ONE MediaFile naming its first
	// episode with every covered episode in spec.mediaRef.keys
	// (import's fileimport.EpisodeFileRef). Both Episodes, already in
	// their steady state, must take it as their file -- not only the first.
	t.Run("a multi-episode MediaFile backs every episode it covers", func(t *testing.T) {
		names := []string{"multi-show-s02e01", "multi-show-s02e02"}
		for i, n := range names {
			require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
				ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "ep-ns"},
				Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "multi-show", SeasonNumber: 2, EpisodeNumber: int32(i + 1)},
			}))
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogSeries, catalogac.Episode(n, "ep-ns").WithStatus(
				catalogac.EpisodeStatus().WithAirDate(metav1.NewTime(time.Now().Add(-72*time.Hour)))))
			require.NoError(t, err)
		}
		for _, n := range names {
			require.Eventually(t, func() bool {
				var got catalogv1alpha1.Episode
				return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: n}, &got) == nil &&
					got.Status.Phase == catalogv1alpha1.EpisodePhaseWanted
			}, 5*time.Second, 20*time.Millisecond, "setup: %s must reach its steady state, Wanted", n)
		}

		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "multi-show-s02e01e02-abc1234567", Namespace: "ep-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: names[0], Keys: names},
				Path:     "/data/media/tv/Multi Show/Season 02/Multi Show - S02E01-E02.mkv",
				Quality:  commonv1.Quality{Name: "WEBDL-1080p", Resolution: 1080, Source: commonv1.SourceWebDL, Modifier: commonv1.ModifierNone},
			},
		}
		require.NoError(t, c.Create(ctx, mf))

		for _, n := range names {
			var got catalogv1alpha1.Episode
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: n}, &got) == nil && got.Status.HasFile
			}, 5*time.Second, 20*time.Millisecond, "%s is covered by the file", n)
			require.NotNil(t, got.Status.FileRef)
			assert.Equal(t, mf.Name, *got.Status.FileRef)
			assert.NotEqual(t, catalogv1alpha1.EpisodePhaseWanted, got.Status.Phase, "%s has a file now", n)
		}
	})

	// A season pack is one entry on the Series listing the covered
	// Episodes' numbers in episodes[]. Every covered Episode gets the ref;
	// an Episode of the same Series outside the list does not.
	t.Run("a season pack on the Series sets the ref on exactly the episodes it covers", func(t *testing.T) {
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "pack-show", "none")))
		var series catalogv1alpha1.Series
		require.Eventually(t, func() bool {
			return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "pack-show"}, &series) == nil
		}, 5*time.Second, 10*time.Millisecond)

		for i, name := range []string{"pack-show-s01e01", "pack-show-s01e02", "pack-show-s01e03"} {
			require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ep-ns"},
				Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "pack-show", SeasonNumber: 1, EpisodeNumber: int32(i + 1)},
			}))
			waitForPhase(t, ctx, c, "ep-ns", name)
		}

		pack := seriesEntry("pack-show-s01-abc1234567", commonv1.DownloadPhasePending, 1, 2)
		seedEntries(t, ctx, c, "pack-show", pack)

		for _, name := range []string{"pack-show-s01e01", "pack-show-s01e02"} {
			var got catalogv1alpha1.Episode
			reconcileUntil(t, ctx, c, r, name, &got, func() bool {
				return got.Status.ActiveDownloadRef != nil && *got.Status.ActiveDownloadRef == pack.ID
			}, "%s is covered by the pack", name)
		}
		require.Never(t, func() bool {
			var got catalogv1alpha1.Episode
			nn := types.NamespacedName{Namespace: "ep-ns", Name: "pack-show-s01e03"}
			if _, err := r.ReconcileItem(ctx, nn); err != nil {
				return false
			}
			return c.Get(ctx, nn, &got) == nil && got.Status.ActiveDownloadRef != nil
		}, 500*time.Millisecond, 50*time.Millisecond, "an episode outside the pack's episodes is not covered")

		pack.Phase = commonv1.DownloadPhaseFailed
		seedEntries(t, ctx, c, "pack-show", pack)
		for _, name := range []string{"pack-show-s01e01", "pack-show-s01e02"} {
			var got catalogv1alpha1.Episode
			reconcileUntil(t, ctx, c, r, name, &got, func() bool { return got.Status.ActiveDownloadRef == nil },
				"a Failed pack clears %s", name)
		}
	})

	t.Run("the dead-lettered annotation folds into a DeadLettered condition and back out", func(t *testing.T) {
		before := waitForPhase(t, ctx, c, "ep-ns", "the-wire-s01e02")
		patch := client.MergeFrom(before.DeepCopy())
		if before.Annotations == nil {
			before.Annotations = map[string]string{}
		}
		before.Annotations[k8s.AnnotationDeadLettered] = "clustarr.work.catalog.search.high.x@2026-09-23T12:00:00Z"
		require.NoError(t, c.Patch(ctx, &before, patch, client.FieldOwner(string(k8s.ManagerDLQProjector))))

		var got catalogv1alpha1.Episode
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-wire-s01e02"}, &got); err != nil {
				return false
			}
			return k8s.IsConditionTrue(got.Status.Conditions, k8s.ConditionDeadLettered)
		}, 5*time.Second, 20*time.Millisecond)
		assert.Equal(t, before.Status.Phase, got.Status.Phase, "folding the condition must not release the phase")
		assert.Equal(t, before.Status.ObservedGeneration, got.Status.ObservedGeneration)

		patch = client.MergeFrom(got.DeepCopy())
		delete(got.Annotations, k8s.AnnotationDeadLettered)
		require.NoError(t, c.Patch(ctx, &got, patch, client.FieldOwner(string(k8s.ManagerDLQProjector))))
		require.Eventually(t, func() bool {
			if err := c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "the-wire-s01e02"}, &got); err != nil {
				return false
			}
			return k8s.FindCondition(got.Status.Conditions, k8s.ConditionDeadLettered) == nil
		}, 5*time.Second, 20*time.Millisecond)
	})

	t.Run("a file whose audio lacks the original language reads WrongLanguage and CutoffUnmet", func(t *testing.T) {
		// Anime dual-audio spec §5.3: Monster S01E01, a Japanese show, held
		// a file with Korean audio alone.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "monster", "wl-at-1080p")))
		require.NoError(t, c.Create(ctx, testQualityProfile("ep-ns", "wl-at-1080p", "Bluray-1080p")))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, catalogac.Series("monster", "ep-ns").WithStatus(
			catalogac.SeriesStatus().WithMetadata(catalogac.SeriesMetadata().WithTitle("Monster").WithOriginalLanguage("ja"))))
		require.NoError(t, err)
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "monster-s01e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "monster", SeasonNumber: 1, EpisodeNumber: 1},
		}))
		waitForPhase(t, ctx, c, "ep-ns", "monster-s01e01")
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "monster-s01e01-abc1234567", Namespace: "ep-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "monster-s01e01"},
				Path:     "/data/media/tv/Monster/Season 1/Monster - S01E01.mkv",
				Quality:  bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))
		audio := func(lang string) {
			t.Helper()
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "ep-ns").WithStatus(
				catalogac.MediaFileStatus().WithMediaInfo(commonv1.MediaInfo{Audio: []commonv1.AudioStream{{Language: lang}}})))
			require.NoError(t, err)
		}
		read := func(what string, ok func(e catalogv1alpha1.Episode) bool) catalogv1alpha1.Episode {
			t.Helper()
			var got catalogv1alpha1.Episode
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "monster-s01e01"}, &got) == nil && ok(got)
			}, 5*time.Second, 20*time.Millisecond, what)
			return got
		}
		audio("kor")
		got := read("a Korean-only file of a Japanese show must read WrongLanguage", func(e catalogv1alpha1.Episode) bool {
			return e.Status.WrongLanguage
		})
		assert.False(t, got.Status.CutoffMet)
		assert.Equal(t, catalogv1alpha1.EpisodePhaseCutoffUnmet, got.Status.Phase, "the wanted sweep must look for a replacement")
		assert.Equal(t, episode.CutoffReasonWrongLanguage, got.Status.CutoffReason)

		audio("jpn")
		got = read("a Japanese file must clear WrongLanguage", func(e catalogv1alpha1.Episode) bool {
			return !e.Status.WrongLanguage && e.Status.CutoffMet
		})
		assert.True(t, got.Status.CutoffMet)

		// A transcoded file stays final; the condition only reports.
		audio("kor")
		var cur catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: mf.Name}, &cur))
		patch := client.MergeFrom(cur.DeepCopy())
		cur.Spec.Original = new(false)
		require.NoError(t, c.Patch(ctx, &cur, patch, client.FieldOwner(string(k8s.ManagerImportWorker))))
		got = read("a transcoded Korean file must read Transcoded", func(e catalogv1alpha1.Episode) bool {
			return e.Status.Phase == catalogv1alpha1.EpisodePhaseTranscoded
		})
		assert.True(t, got.Status.CutoffMet, "a transcoded file is final")
		assert.True(t, got.Status.WrongLanguage, "the field still reports it")
	})

	t.Run("a file that is not the shape its series is kept in reads WrongAspectRatio and CutoffUnmet", func(t *testing.T) {
		// Owner, 2026-11-17: a series is widescreen unless it is set 4:3,
		// and a season one shape. Seinfeld S09 held 20 episodes of the
		// cropped 16:9 remaster and four in the original 4:3.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "seinfeld", "shape-at-1080p")))
		require.NoError(t, c.Create(ctx, testQualityProfile("ep-ns", "shape-at-1080p", "Bluray-1080p")))
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "seinfeld-s09e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "seinfeld", SeasonNumber: 9, EpisodeNumber: 1},
		}))
		waitForPhase(t, ctx, c, "ep-ns", "seinfeld-s09e01")
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "seinfeld-s09e01-abc1234567", Namespace: "ep-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "seinfeld-s09e01"},
				Path:     "/data/media/tv/Seinfeld/Season 9/Seinfeld - S09E01.mkv",
				Quality:  bluray,
				// A transcode, which is final under every other rule.
				Original: new(false),
			},
		}
		require.NoError(t, c.Create(ctx, mf))
		shape := func(milli int32) {
			t.Helper()
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "ep-ns").WithStatus(
				catalogac.MediaFileStatus().WithMediaInfo(commonv1.MediaInfo{Width: 1440, Height: 1080, DisplayAspectMilli: milli})))
			require.NoError(t, err)
		}
		want := func(a catalogv1alpha1.AspectRatio, seasons ...catalogv1alpha1.SeasonAspectRatio) {
			t.Helper()
			var sr catalogv1alpha1.Series
			require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "seinfeld"}, &sr))
			patch := client.MergeFrom(sr.DeepCopy())
			sr.Spec.AspectRatio, sr.Spec.SeasonAspectRatios = a, seasons
			require.NoError(t, c.Patch(ctx, &sr, patch))
		}
		read := func(what string, ok func(e catalogv1alpha1.Episode) bool) catalogv1alpha1.Episode {
			t.Helper()
			var got catalogv1alpha1.Episode
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "seinfeld-s09e01"}, &got) == nil && ok(got)
			}, 5*time.Second, 20*time.Millisecond, what)
			return got
		}
		var sr catalogv1alpha1.Series
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "seinfeld"}, &sr))
		assert.Equal(t, catalogv1alpha1.AspectRatioWidescreen, sr.Spec.AspectRatio, "a series is widescreen unless it is set otherwise")

		// Not probed for its shape yet: a transcode, final.
		read("a file whose shape is unknown is judged as ever", func(e catalogv1alpha1.Episode) bool {
			return e.Status.Phase == catalogv1alpha1.EpisodePhaseTranscoded
		})

		shape(1333)
		got := read("a 4:3 file of a widescreen series must read WrongAspectRatio", func(e catalogv1alpha1.Episode) bool {
			return e.Status.CutoffReason == rollup.ReasonWrongAspectRatio
		})
		assert.False(t, got.Status.CutoffMet)
		assert.Equal(t, catalogv1alpha1.EpisodePhaseCutoffUnmet, got.Status.Phase, "a transcode is not final in the wrong shape: the wanted sweep must look for another")

		want(catalogv1alpha1.AspectRatioFullscreen)
		got = read("the series set 4:3, the 4:3 file is final again", func(e catalogv1alpha1.Episode) bool {
			return e.Status.Phase == catalogv1alpha1.EpisodePhaseTranscoded
		})
		assert.Equal(t, rollup.ReasonTranscoded, got.Status.CutoffReason)

		want(catalogv1alpha1.AspectRatioFullscreen, catalogv1alpha1.SeasonAspectRatio{Number: 9, AspectRatio: catalogv1alpha1.AspectRatioWidescreen})
		read("the season's own shape is held before the series'", func(e catalogv1alpha1.Episode) bool {
			return e.Status.CutoffReason == rollup.ReasonWrongAspectRatio
		})

		shape(1778)
		read("a widescreen file in a widescreen season is final", func(e catalogv1alpha1.Episode) bool {
			return e.Status.Phase == catalogv1alpha1.EpisodePhaseTranscoded
		})

		// A series that crops (owner, 2026-11-17: "prefer the high quality
		// and crop ourselves during transcode"; a transcoded file of the
		// wrong shape is downloaded again): the 4:3 transcode still reads
		// WrongAspectRatio, since a transcode is never encoded twice, and
		// the setting alone wakes the episode.
		want(catalogv1alpha1.AspectRatioWidescreen)
		shape(1333)
		read("back to a 4:3 transcode in a widescreen series", func(e catalogv1alpha1.Episode) bool {
			return e.Status.CutoffReason == rollup.ReasonWrongAspectRatio
		})
		fix := func(f catalogv1alpha1.AspectRatioFix) {
			t.Helper()
			var sr catalogv1alpha1.Series
			require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "seinfeld"}, &sr))
			patch := client.MergeFrom(sr.DeepCopy())
			sr.Spec.AspectRatioFix = f
			require.NoError(t, c.Patch(ctx, &sr, patch))
		}
		fix(catalogv1alpha1.AspectRatioFixCrop)
		require.Eventually(t, func() bool {
			return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "seinfeld"}, &sr) == nil && sr.CropsToAspect()
		}, 5*time.Second, 20*time.Millisecond, "the cache reads the series set to crop")
		assert.Never(t, func() bool {
			var e catalogv1alpha1.Episode
			return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "seinfeld-s09e01"}, &e) == nil &&
				(e.Status.CutoffReason != rollup.ReasonWrongAspectRatio || e.Status.Phase != catalogv1alpha1.EpisodePhaseCutoffUnmet)
		}, 500*time.Millisecond, 20*time.Millisecond, "a wrong-shaped transcode is searched for anew under crop too")
	})

	t.Run("a transcode that ends before its chapters do reads Truncated and CutoffUnmet", func(t *testing.T) {
		// Owner, 2026-11-25 ("Make this self-healing"): a file cut short in
		// its download keeps its source's chapters through the transcode,
		// which is final under every other rule.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "fena", "whole-at-1080p")))
		require.NoError(t, c.Create(ctx, testQualityProfile("ep-ns", "whole-at-1080p", "Bluray-1080p")))
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "fena-s01e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "fena", SeasonNumber: 1, EpisodeNumber: 1},
		}))
		waitForPhase(t, ctx, c, "ep-ns", "fena-s01e01")
		// The episode's listed runtime is the Series reconciler's to write.
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogSeries,
			catalogac.Episode("fena-s01e01", "ep-ns").WithStatus(catalogac.EpisodeStatus().WithRuntimeMinutes(24)))
		require.NoError(t, err)
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "fena-s01e01-abc1234567", Namespace: "ep-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "fena-s01e01"},
				Path:     "/data/media/tv/Fena/Season 1/Fena - S01E01.mp4",
				Quality:  bluray, Original: new(false),
			},
		}
		require.NoError(t, c.Create(ctx, mf))
		probed := func(runtimeMillis, chaptersEnd int64) {
			t.Helper()
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "ep-ns").WithStatus(
				catalogac.MediaFileStatus().WithMediaInfo(commonv1.MediaInfo{
					VideoCodec: "hevc", Width: 1920, Height: 1080, DisplayAspectMilli: 1778, RuntimeMillis: runtimeMillis,
					ChapterList: []commonv1.Chapter{{EndMillis: 90_000}, {StartMillis: 90_000, EndMillis: chaptersEnd}},
				})))
			require.NoError(t, err)
		}
		read := func(what string, ok func(e catalogv1alpha1.Episode) bool) catalogv1alpha1.Episode {
			t.Helper()
			var got catalogv1alpha1.Episode
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "fena-s01e01"}, &got) == nil && ok(got)
			}, 5*time.Second, 20*time.Millisecond, what)
			return got
		}

		probed(1_435_000, 1_435_000)
		got := read("a whole transcode is final", func(e catalogv1alpha1.Episode) bool {
			return e.Status.Phase == catalogv1alpha1.EpisodePhaseTranscoded
		})
		assert.Equal(t, rollup.ReasonTranscoded, got.Status.CutoffReason)

		probed(1_005_000, 1_435_000)
		got = read("a transcode seven minutes short of its chapters must read Truncated", func(e catalogv1alpha1.Episode) bool {
			return e.Status.CutoffReason == rollup.ReasonTruncated
		})
		assert.False(t, got.Status.CutoffMet)
		assert.Equal(t, catalogv1alpha1.EpisodePhaseCutoffUnmet, got.Status.Phase, "the wanted sweep must look for a release to replace it")

		// A whole file at the listed runtime under a chapter list that
		// outruns it is no download cut short.
		probed(1_435_000, 1_800_000)
		read("a whole file under chapters that outrun it is final", func(e catalogv1alpha1.Episode) bool {
			return e.Status.Phase == catalogv1alpha1.EpisodePhaseTranscoded && e.Status.CutoffMet
		})
	})

	t.Run("a series that crops keeps a wrong-shaped file that is not yet a transcode", func(t *testing.T) {
		// The file is the best release in the other shape: its transcode
		// cuts it, so nothing is searched for. The same file under a
		// series that replaces reads WrongAspectRatio, and the setting
		// alone moves the episode between the two.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		sr := testSeries("ep-ns", "frasier", "crop-at-1080p")
		sr.Spec.AspectRatioFix = catalogv1alpha1.AspectRatioFixCrop
		require.NoError(t, c.Create(ctx, sr))
		require.NoError(t, c.Create(ctx, testQualityProfile("ep-ns", "crop-at-1080p", "Bluray-1080p")))
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "frasier-s01e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "frasier", SeasonNumber: 1, EpisodeNumber: 1},
		}))
		waitForPhase(t, ctx, c, "ep-ns", "frasier-s01e01")
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "frasier-s01e01-abc1234567", Namespace: "ep-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "frasier-s01e01"},
				Path:     "/data/media/tv/Frasier/Season 1/Frasier - S01E01.mkv",
				Quality:  bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "ep-ns").WithStatus(
			catalogac.MediaFileStatus().WithMediaInfo(commonv1.MediaInfo{Width: 1440, Height: 1080, DisplayAspectMilli: 1333})))
		require.NoError(t, err)
		read := func(what string, ok func(e catalogv1alpha1.Episode) bool) catalogv1alpha1.Episode {
			t.Helper()
			var got catalogv1alpha1.Episode
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "frasier-s01e01"}, &got) == nil && ok(got)
			}, 5*time.Second, 20*time.Millisecond, what)
			return got
		}
		fix := func(f catalogv1alpha1.AspectRatioFix) {
			t.Helper()
			var sr catalogv1alpha1.Series
			require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "frasier"}, &sr))
			patch := client.MergeFrom(sr.DeepCopy())
			sr.Spec.AspectRatioFix = f
			require.NoError(t, c.Patch(ctx, &sr, patch))
		}
		got := read("the episode holds its file", func(e catalogv1alpha1.Episode) bool {
			return e.Status.Phase == catalogv1alpha1.EpisodePhaseImported
		})
		assert.NotEqual(t, rollup.ReasonWrongAspectRatio, got.Status.CutoffReason, "a 4:3 original of a series that crops waits for its transcode")
		assert.True(t, got.Status.CutoffMet, "the file is at the cutoff: nothing is searched for")

		fix(catalogv1alpha1.AspectRatioFixReplace)
		got = read("set to replace, the same file is searched for again", func(e catalogv1alpha1.Episode) bool {
			return e.Status.CutoffReason == rollup.ReasonWrongAspectRatio
		})
		assert.False(t, got.Status.CutoffMet)

		fix(catalogv1alpha1.AspectRatioFixCrop)
		read("set to crop again, it is kept", func(e catalogv1alpha1.Episode) bool {
			return e.Status.CutoffMet && e.Status.CutoffReason != rollup.ReasonWrongAspectRatio
		})
	})

	t.Run("a dual-audio profile reports status.audio and never blocks the video for a missing dub", func(t *testing.T) {
		// Anime dual-audio spec §5.3: a Japanese-only file under [en, original]
		// with grafting on is missing English, and that is the graft's job.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "monster2", "dual-at-1080p")))
		qp := testQualityProfile("ep-ns", "dual-at-1080p", "Bluray-1080p")
		qp.Spec.Audio = &catalogv1alpha1.AudioPolicy{Languages: []string{"en", "original"}, Graft: true}
		require.NoError(t, c.Create(ctx, qp))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, catalogac.Series("monster2", "ep-ns").WithStatus(
			catalogac.SeriesStatus().WithMetadata(catalogac.SeriesMetadata().WithTitle("Monster").WithOriginalLanguage("ja"))))
		require.NoError(t, err)
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "monster-s01e02", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "monster2", SeasonNumber: 1, EpisodeNumber: 2},
		}))
		waitForPhase(t, ctx, c, "ep-ns", "monster-s01e02")
		ref := commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "monster-s01e02"}
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "monster-s01e02-dual123456", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.MediaFileSpec{MediaRef: ref, Path: "/data/media/x/monster-s01e02.mkv", Quality: bluray},
		}
		require.NoError(t, c.Create(ctx, mf))
		audio := func(langs ...string) {
			t.Helper()
			var a []commonv1.AudioStream
			for _, l := range langs {
				a = append(a, commonv1.AudioStream{Language: l})
			}
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "ep-ns").WithStatus(
				catalogac.MediaFileStatus().WithMediaInfo(commonv1.MediaInfo{Audio: a})))
			require.NoError(t, err)
		}
		var got catalogv1alpha1.Episode
		read := func(what string, ok func() bool) {
			t.Helper()
			require.Eventually(t, func() bool {
				return c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "monster-s01e02"}, &got) == nil && ok()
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

		// A MULTi release with twenty dubs must not freeze the status: the
		// probe allows 64 audio tracks (the phase 2 review).
		audio("eng", "jpn", "fra", "deu", "spa", "ita", "por", "rus", "kor", "zho", "ara", "hin", "tha", "vie", "ind", "msa", "pol", "tur", "nld", "swe")
		read("a twenty-language file must land in status.audio.present", func() bool {
			return got.Status.Audio != nil && len(got.Status.Audio.Present) == 20
		})
	})

	t.Run("a series' profile change reaches its episodes", func(t *testing.T) {
		// The phase 2 review: anime classification patches the Series'
		// profile, and only a monitored change used to wake its episodes.
		bluray := commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080, Source: commonv1.SourceBluray, Modifier: commonv1.ModifierNone}
		require.NoError(t, c.Create(ctx, testSeries("ep-ns", "naruto", "plain-at-1080p")))
		require.NoError(t, c.Create(ctx, testQualityProfile("ep-ns", "plain-at-1080p", "Bluray-1080p")))
		qp := testQualityProfile("ep-ns", "dual2-at-1080p", "Bluray-1080p")
		qp.Spec.Audio = &catalogv1alpha1.AudioPolicy{Languages: []string{"en", "original"}, Graft: true}
		require.NoError(t, c.Create(ctx, qp))
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, catalogac.Series("naruto", "ep-ns").WithStatus(
			catalogac.SeriesStatus().WithMetadata(catalogac.SeriesMetadata().WithTitle("Naruto").WithOriginalLanguage("ja"))))
		require.NoError(t, err)
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: "naruto-s01e01", Namespace: "ep-ns"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "naruto", SeasonNumber: 1, EpisodeNumber: 1},
		}))
		waitForPhase(t, ctx, c, "ep-ns", "naruto-s01e01")
		mf := &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Name: "naruto-s01e01-abc1234567", Namespace: "ep-ns"},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "naruto-s01e01"},
				Path:     "/data/media/tv/Naruto/Season 1/Naruto - S01E01.mkv", Quality: bluray,
			},
		}
		require.NoError(t, c.Create(ctx, mf))
		_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(mf.Name, "ep-ns").WithStatus(
			catalogac.MediaFileStatus().WithMediaInfo(commonv1.MediaInfo{Audio: []commonv1.AudioStream{{Language: "jpn"}}})))
		require.NoError(t, err)
		key := types.NamespacedName{Namespace: "ep-ns", Name: "naruto-s01e01"}
		var got catalogv1alpha1.Episode
		require.Eventually(t, func() bool { return c.Get(ctx, key, &got) == nil && got.Status.HasFile }, 5*time.Second, 20*time.Millisecond)
		require.Nil(t, got.Status.Audio, "no audio policy yet")

		var s catalogv1alpha1.Series
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "ep-ns", Name: "naruto"}, &s))
		require.NoError(t, c.Patch(ctx, &s, client.RawPatch(types.MergePatchType, []byte(`{"spec":{"qualityProfileRef":"dual2-at-1080p"}}`))))
		require.Eventually(t, func() bool {
			return c.Get(ctx, key, &got) == nil && got.Status.Audio != nil && len(got.Status.Audio.Missing) == 1
		}, 5*time.Second, 20*time.Millisecond, "the profile change never reached the episode")
	})
}

// statusFieldOwners returns the field managers whose managedFields entry
// claims f:status.f:<field>, sorted -- the one place an over-claim shows
// (CLAUDE.md, "A double-claim is silent").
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
