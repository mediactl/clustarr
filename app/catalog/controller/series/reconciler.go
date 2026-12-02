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

package series

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8sevents "k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/folderscan"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/catalog/controller/itemstatus"
	"github.com/mediactl/clustarr/app/catalog/controller/lookuphold"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/episodeorder"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/remediation/childsync"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/naming"
	"github.com/mediactl/clustarr/pkg/naming/catalogctx"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// conditionQueueFull mirrors movie.MovieConditionQueueFull's name and
// semantics; series_types.go declares no SeriesConditionQueueFull constant
// of its own (unlike Series' Ready/MetadataReady/EpisodesSynced, which it
// does declare), so this is a local, package-scoped equivalent rather than
// an invented API constant.
const conditionQueueFull = "QueueFull"

// episodeBySeriesRefIndexKey indexes Episode by the Series that owns it
// (spec.seriesRef), so the reconciler can List a Series' own Episodes
// without scanning the whole namespace.
const episodeBySeriesRefIndexKey = ".spec.seriesRef"

// EpisodeBySeriesRefIndex is the field index of Episodes by spec.seriesRef,
// registered with the Series controller, for other readers of the cache.
const EpisodeBySeriesRefIndex = episodeBySeriesRefIndexKey

// RegisterIndexes registers EpisodeBySeriesRefIndex. The remediation loop
// registers it once (remediation.RegisterIndexes, since the Series became an
// item key, ADR-0019 A3.2); every reader in the manager -- the Series and
// Episode item paths, the loop's naming wakes, the segment planner -- reads
// this one index (loop spec §3.16, "Consolidated").
func RegisterIndexes(ctx context.Context, idx client.FieldIndexer) error {
	return idx.IndexField(ctx, &catalogv1alpha1.Episode{}, episodeBySeriesRefIndexKey, indexEpisodeBySeriesRef)
}

func indexEpisodeBySeriesRef(o client.Object) []string {
	ep, ok := o.(*catalogv1alpha1.Episode)
	if !ok {
		return nil
	}
	return []string{ep.Spec.SeriesRef}
}

// episodeSyncRPCBackoff is the RequeueAfter used when the episode-listing
// RPC fails, a concrete short backoff per §8.8 (RequeueAfter only, never a
// bare error-triggered exponential backoff for a known-transient
// dependency).
const episodeSyncRPCBackoff = 30 * time.Second

// EndedRecentWindow is how long after a series' most recent episode aired it
// is still treated as metadata.RefreshStateEndedRecent (a shorter refresh
// TTL) rather than metadata.RefreshStateEndedOld, once
// status.metadata.status reads "ended". This is a Clustarr-chosen default,
// not a value taken from Sonarr -- no verified source pins an exact cutoff
// here, mirroring movie.ReleasedRecentWindow's own disclaimer. Tune it in
// one place if it turns out wrong.
const EndedRecentWindow = 30 * 24 * time.Hour

// bus is the subset of events.Bus this reconciler actually calls: Publish
// for the metadata-staleness task and Request for the episode-listing RPC.
// Narrower than the full events.Requester (which also declares Serve, never
// called here) per the brief's Step 17 guidance ("less to fake and exactly
// what this reconciler uses") -- C12's registration line passes a real
// events.Bus value, which satisfies this interface structurally, so the
// narrowing is invisible to the wiring task.
type bus interface {
	events.Publisher
	Request(ctx context.Context, subject string, in, out any) error
}

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=series,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=series/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=series/finalizers,verbs=update
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=rootfolders,verbs=get;list;watch
// The Recorder is a k8s.io/client-go/tools/events.EventRecorder, handed in by
// mgr.GetEventRecorder, and it writes events.k8s.io/v1 -- so events.k8s.io is
// the group to grant and the core group is not. The marker and the recorder
// type move together or not at all: a mismatch is denied only on a real
// cluster, and no suite can see it, because envtest does not enforce RBAC.
// catalog's setupControllers records the occasion this repo learned it.
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconciler reconciles a Series: metadata staleness (publishing a
// MetadataTask when the cache is missing or past its RefreshTTL), path and
// phase, and the episode-listing RPC fan-out into owned Episode objects. It
// is the sole writer of status.phase, status.path, status.seasons,
// status.episodeCount and status.episodeFileCount; status.metadata belongs
// to the metadata gateway (Task C5, field manager
// k8s.ManagerCatalogMetadata) and this reconciler never builds a
// SeriesStatusApplyConfiguration that calls WithMetadata.
//
// The per-Episode provider fields this reconciler writes
// (title/overview/airDate/tvdbID/absoluteNumber/runtimeMinutes) are applied
// under the distinct k8s.ManagerCatalogSeries field manager, never
// k8s.ManagerCatalog (the Episode controller's own reconciler uses that
// one for Phase/Conditions/HasFile/etc). Two field manager NAMES, the same
// way app/grab/grab-engine split Download -- not the same name on
// disjoint fields by convention, which server-side apply does not actually
// keep disjoint (a same-manager apply that omits a field the manager
// previously sent releases it; see ManagerCatalogSeries's doc comment).
// All of these are EpisodeStatus fields, so this is a status-versus-status
// split within one subresource, not a spec-versus-status one like
// MediaFile's -- see this package's doc.go for the full reasoning.
type Reconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder k8sevents.EventRecorder
	Bus      bus

	// Folders reads a series' folder when its first episodes ask for a scan
	// of it (folderscan.Pass, smoke finding O8): the remediation loop's
	// /data executor in the manager. Nil asks for no scan.
	Folders folderscan.Folders

	// OnReconcile is a test-only hook, called at the top of every Reconcile.
	// It is nil-checked so production callers never need to set it.
	OnReconcile func()

	// episodeSync skips a fan-out whose inputs have not moved since the
	// last complete one (the containers' one memo, design D2; syncKey).
	episodeSync childsync.Memo
	// ChildSync keeps the fan-out memo beyond the process (childsync.Store,
	// the library store's); nil keeps it in the process alone.
	ChildSync childsync.Store

	// streaks counts each item's failed listing lookups in a row, so a
	// refresh that failed of a listing already synced keeps it until the
	// failure persists (rollup.KeptOverFailure).
	streaks lookuphold.Streaks[types.UID]
}

// Watches is the Series' item path on the remediation loop (ADR-0019 §6.1,
// A3.2; loop spec §3.12): the Series itself (a spec change, the metadata
// gateway's write, the DLQ annotation, a person's download intent), its
// Episodes by spec.seriesRef when one's file or phase moves (the rollup's
// inputs, never this reconciler's own provider-field writes, which would loop
// it), and a RootFolder's spec edit for the series it classifies. The
// controller named "series" is gone; the recorder keeps the name.
func (r *Reconciler) Watches() []rollup.Watch {
	return []rollup.Watch{
		{Object: &catalogv1alpha1.Series{}, Map: rollup.Self, Predicates: []predicate.Predicate{
			k8s.Or(seriesPredicate(), k8s.AnnotationsChanged(catalogv1alpha1.DownloadIntentAnnotations()...)),
		}},
		{Object: &catalogv1alpha1.Episode{}, Map: mapEpisodeToSeries, Predicates: []predicate.Predicate{episodeRollupChanged()}},
		// A RootFolder's spec edit -- defaults.anime set after deploy --
		// must reach the series it classifies; an ended series otherwise
		// waits days for its next metadata refresh.
		{Object: &catalogv1alpha1.RootFolder{}, Map: r.mapRootFolder, Predicates: []predicate.Predicate{k8s.GenerationChanged()}},
	}
}

var _ rollup.Item = (*Reconciler)(nil)

// mapEpisodeToSeries maps an Episode to the Series its spec.seriesRef names.
func mapEpisodeToSeries(_ context.Context, o client.Object) []reconcile.Request {
	ep, ok := o.(*catalogv1alpha1.Episode)
	if !ok || ep.Spec.SeriesRef == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: ep.Namespace, Name: ep.Spec.SeriesRef}}}
}

// mapRootFolder enqueues the RootFolder's series that are not classified
// yet (series.Classify), and those of every root folder whose anime
// defaults route an anime to it: one of them may be waiting for it to
// exist, or to become an anime root (AnimeRoute). It lists the namespace's
// series per event, which stays cheap because RootFolders are few and
// change rarely: at startup it runs once per RootFolder, not per series
// (CLAUDE.md's map-function gotcha).
func (r *Reconciler) mapRootFolder(ctx context.Context, o client.Object) []reconcile.Request {
	var list catalogv1alpha1.SeriesList
	if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
		logging.FromContext(ctx).Warn("series: list for a RootFolder change failed", "rootFolder", o.GetName(), "err", err)
		return nil
	}
	roots := map[string]bool{o.GetName(): true}
	var folders catalogv1alpha1.RootFolderList
	if err := r.List(ctx, &folders, client.InNamespace(o.GetNamespace())); err != nil {
		logging.FromContext(ctx).Warn("series: list of RootFolders for a RootFolder change failed", "rootFolder", o.GetName(), "err", err)
	}
	for i := range folders.Items {
		if a := folders.Items[i].Spec.Defaults.Anime; a != nil && a.RootFolderRef == o.GetName() {
			roots[folders.Items[i].Name] = true
		}
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		s := &list.Items[i]
		if roots[s.Spec.RootFolderRef] && s.Status.Classification == nil {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: s.Namespace, Name: s.Name}})
		}
	}
	return reqs
}

// episodeRollupKey is what of an Episode the rollup reads that the Episode
// controller writes: its file, and its phase for the missing and
// downloading counts.
type episodeRollupKey struct {
	hasFile bool
	phase   catalogv1alpha1.EpisodePhase
}

// episodeRollupChanged wakes the Series when an owned Episode's file or
// phase changes, and not on this reconciler's own writes to its Episodes
// (title, overview, air date), which would loop it.
func episodeRollupChanged() predicate.Predicate {
	return k8s.StatusFieldChanged(func(o client.Object) episodeRollupKey {
		ep, ok := o.(*catalogv1alpha1.Episode)
		if !ok {
			return episodeRollupKey{}
		}
		return episodeRollupKey{hasFile: ep.Status.HasFile, phase: ep.Status.Phase}
	})
}

// seriesPredicate wakes this controller on a spec change (GenerationChanged)
// or on the metadata gateway's own write (StatusFieldChanged scoped to
// status.metadata.refreshedAt) -- the same self-loop-avoidance shape as the
// Movie predicate.
func seriesPredicate() predicate.Predicate {
	return k8s.Or(
		k8s.GenerationChanged(),
		k8s.StatusFieldChanged(func(o client.Object) metav1.Time {
			s, ok := o.(*catalogv1alpha1.Series)
			if !ok || s.Status.Metadata == nil {
				return metav1.Time{}
			}
			return s.Status.Metadata.RefreshedAt
		}),
		// The DLQ projector's annotation changes neither generation nor
		// status; see the movie package's moviePredicate.
		k8s.DeadLetteredAnnotationChanged(),
	)
}

// ReconcileItem is the Series' item path on the remediation loop (ADR-0019
// A3.2); it keeps the §8.8 skeleton: get, split on deletion, ensure the
// finalizer WITHOUT an early return, then reconcileNormal.
func (r *Reconciler) ReconcileItem(ctx context.Context, nn types.NamespacedName) (ctrl.Result, error) {
	ctx, span := tracing.Start(ctx, "series.Reconcile")
	defer span.End()
	if r.OnReconcile != nil {
		r.OnReconcile()
	}
	var s catalogv1alpha1.Series
	if err := itempass.Read(ctx, r.Client, nn, &s); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if k8s.IsDeleting(&s) {
		return r.reconcileDelete(ctx, &s)
	}
	name, err := k8s.FinalizerFor(&s, r.Scheme)
	if err != nil {
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	if _, err := k8s.EnsureFinalizer(ctx, r.Client, &s, name); err != nil {
		return ctrl.Result{}, err
	}
	return r.reconcileNormal(ctx, &s)
}

// reconcileDelete announces the deletion and removes the finalizer. Owned
// Episodes are garbage collected by the apiserver via their controller
// reference; there is nothing else owned outside Kubernetes at this phase.
// The deleted ItemEvent goes out before the finalizer comes off, so a failed
// removal re-announces under the same envelope id rather than losing it.
func (r *Reconciler) reconcileDelete(ctx context.Context, s *catalogv1alpha1.Series) (ctrl.Result, error) {
	// The grabs go first (ADR-0019 §6.8): while the downloads stage moves
	// every entry to Removing, the pass applies its contribution over the
	// stored status -- the complete declaration, so nothing is released --
	// and the Series's own finalizer waits for FinalizerTransfers.
	if itempass.HasContribution(itempass.From(ctx)) {
		statusAC := reassertKnownStatus(catalogac.SeriesStatus().WithObservedGeneration(s.Status.ObservedGeneration).
			WithAddOptionsApplied(s.Status.AddOptionsApplied), s)
		statusAC = statusAC.WithConditions(k8s.ConditionACs(s.Status.Conditions)...)
		// A deleting item keeps its ask for its document as it stands: an
		// apply that released it would move the version under the finalizer's
		// removal.
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(s.Status.MetadataDispatch)
		if conflicted, err := itemstatus.Apply(ctx, r.Client, s, catalogac.Series(s.Name, s.Namespace).WithStatus(withEntries(ctx, statusAC, s))); err != nil || conflicted {
			return itemstatus.Requeue(conflicted), err
		}
	}
	if controllerutil.ContainsFinalizer(s, catalogv1alpha1.FinalizerTransfers) {
		return ctrl.Result{}, nil
	}
	name, err := k8s.FinalizerFor(s, r.Scheme)
	if err != nil {
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	if controllerutil.ContainsFinalizer(s, name) {
		r.publishItem(ctx, s, events.ActionDeleted, itempass.Now(ctx))
	}
	if _, err := k8s.RemoveFinalizer(ctx, r.Client, s, name); err != nil {
		return ctrl.Result{}, err
	}
	r.episodeSync.Forget(s.UID)
	return ctrl.Result{}, nil
}

// reconcileNormal mirrors the Movie reconciler's structure (metadata
// staleness decided and a MetadataTask published when needed, path computed
// once metadata is cached, addOptionsApplied recorded from the first
// complete fan-out on), then adds
// the episode-listing RPC fan-out as the last step, per §8.1's ordering: an
// RPC failure surfaces on EpisodesSynced/Phase but never blocks the rest of
// this same status patch from landing.
func (r *Reconciler) reconcileNormal(ctx context.Context, s *catalogv1alpha1.Series) (ctrl.Result, error) {
	now := itempass.Now(ctx)
	monitored := ptr.Deref(s.Spec.Monitored, true)
	conditions := append([]metav1.Condition(nil), s.Status.Conditions...)
	// Folded first, on the one slice every apply below declares (the two
	// early returns included); see the movie package's reconcileNormal.
	k8s.MarkDeadLettered(s, &conditions)

	// Announced before any apply, because the first apply records
	// observedGeneration and so consumes the edge (rollup.ItemAction, the
	// Comic's rule). Read off observedGeneration, never addOptionsApplied:
	// that flag stays false through every MetadataPending pass (below), and
	// would announce the Series added on each of them.
	if action := rollup.ItemAction(s.Generation, s.Status.ObservedGeneration, s.Status.ObservedGeneration != 0); action != "" {
		r.publishItem(ctx, s, action, now)
	}

	statusAC := catalogac.SeriesStatus().WithObservedGeneration(s.Generation)
	// status.classification is set once (series.Classify) and re-sent on
	// every apply after that, this manager's own leaf.
	classification := s.Status.Classification
	// The stored value until the fan-out below has run: the two early
	// returns (QueueFull, RootFolderNotFound) send it unchanged, and a pass
	// without metadata -- whose fan-out waits for the document -- flips
	// nothing, since the first fan-out reads it to apply addOptions.monitor
	// (DesiredEpisodes' `!addOptionsApplied` arm). Until 2026-11-10 every
	// pass sent true, so once the fan-out waited for the metadata the first
	// real fan-out ran with the flag already flipped and every new Series'
	// Episodes were created under spec.monitorNewItems instead -- the
	// specials monitored under unmonitorSpecials, everything under none.
	// Sent on every apply, because server-side apply releases a field a
	// manager stops sending (movie.Reconciler's note on the same flag).
	statusAC = statusAC.WithAddOptionsApplied(s.Status.AddOptionsApplied)

	stale := s.Status.Metadata == nil
	// refreshIn is when this pass is owed again for the document's sake:
	// once its ttl has run out, or, while a refresh is asked for, once a
	// second ask is no longer a duplicate. Nothing else wakes a series at
	// either moment.
	refreshIn := metadata.RefreshRetry
	if !stale {
		stale, refreshIn = documentDue(s, now)
	}
	metaReady := !stale
	// A recent document the gateway wrote before it learned a field is
	// refreshed once, at once, and the item stays ready meanwhile: every
	// item in an upgraded library would otherwise drop to Pending together.
	outdated := !stale && s.Status.Metadata.SchemaVersion < metadata.SchemaVersion(commonv1.MediaKindSeries)

	// The ask for the document, on record (status.metadataDispatch;
	// metadatainputs.PlanAsk): what this pass's status carries of it, and
	// how long until the pass is owed again for it.
	var dispatch *catalogv1alpha1.MetadataDispatch
	var askIn time.Duration
	if stale || outdated {
		// The task carries what the refresh asks for -- the item and its
		// inputs, answered in clustarr-item-metadata (ADR-0019 §7.1) -- under
		// Msg-Id metadata/<uid>/<inputsHash>.
		// The item asks once and records it: until the retry has passed
		// since, or its inputs move, a pass publishes nothing. Asked on
		// every pass, as it was until 2026-11-28, no pass of an item
		// awaiting its document wrote nothing. Admitted by the dispatch
		// ledger (ruling R23): a refusal publishes nothing, records
		// nothing, and the item path requeues the pass after the wait.
		in := metadatainputs.For(s)
		ask := metadatainputs.PlanAsk(s.Status.MetadataDispatch, metadatainputs.Hash(in), now)
		dispatch, askIn = s.Status.MetadataDispatch, ask.In
		// What the pass's applies carry of the ask from here: the one on
		// record, until this pass makes its own (an early return keeps it).
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(dispatch)
		// Owed again at the ask's retry while the document is awaited; an
		// outdated one is ready meanwhile and owed at the sooner of that
		// and its own wake.
		if refreshIn = min(refreshIn, askIn); stale {
			refreshIn = askIn
		}
		if seq := ask.Dispatch.Seq; ask.Publish && itempass.Admit(itempass.From(ctx), metadatainputs.Durable, seq) {
			subject, env, err := metadatainputs.Task(s, in, events.PriorityNormal, now)
			if err != nil {
				return ctrl.Result{}, err
			}
			_, pubErr := r.Bus.Publish(ctx, subject, env)
			if pubErr != nil {
				if errors.Is(pubErr, events.ErrQueueFull) {
					if rollup.Transitioned(s.Status.Conditions, conditionQueueFull, metav1.ConditionTrue, "QueueFull") {
						r.warn(s, "QueueFull", "metadata work queue is full; retrying the refresh in a minute")
					}
					k8s.MarkTrue(s, &conditions, conditionQueueFull, "QueueFull", "metadata work queue is full")
					statusAC = reassertKnownStatus(statusAC, s)
					statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
					if _, err := k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalog, catalogac.Series(s.Name, s.Namespace).WithStatus(withEntries(ctx, statusAC, s))); err != nil {
						return ctrl.Result{}, err
					}
					return ctrl.Result{RequeueAfter: time.Minute}, nil
				}
				return ctrl.Result{}, pubErr
			}
			itempass.Published(itempass.From(ctx), metadatainputs.Durable, seq)
			k8s.MarkFalse(s, &conditions, conditionQueueFull, "Published", "metadata task published")
			dispatch = ask.Dispatch
		}
		// The ask stands on every apply of this pass from here; a document
		// that has landed leaves none to send, which releases the block --
		// on an early return too.
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(dispatch)
		if outdated {
			k8s.MarkTrue(s, &conditions, catalogv1alpha1.SeriesConditionMetadataReady, "Upgrading",
				"metadata schema %d is older than %d; refreshing once", s.Status.Metadata.SchemaVersion, metadata.SchemaVersion(commonv1.MediaKindSeries))
		} else {
			k8s.MarkFalse(s, &conditions, catalogv1alpha1.SeriesConditionMetadataReady, "Refreshing", "metadata refresh requested")
		}
	} else {
		k8s.MarkTrue(s, &conditions, catalogv1alpha1.SeriesConditionMetadataReady, k8s.ReasonReconciled, "metadata is fresh")
	}

	// The series' RootFolder and folder, once its metadata is cached: what
	// the folder scan its first episodes ask for needs (folderscan.Pass).
	var (
		root   *catalogv1alpha1.RootFolder
		folder string
	)
	if s.Status.Metadata != nil {
		var rf catalogv1alpha1.RootFolder
		if err := r.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.Spec.RootFolderRef}, &rf); err != nil {
			if apierrors.IsNotFound(err) {
				if rollup.Transitioned(s.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, "RootFolderNotFound") {
					r.warn(s, "RootFolderNotFound", "rootFolder %q not found", s.Spec.RootFolderRef)
				}
				k8s.MarkFalse(s, &conditions, k8s.ConditionReady, "RootFolderNotFound", "rootFolder %q not found", s.Spec.RootFolderRef)
				statusAC = reassertKnownStatus(statusAC, s)
				statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
				if _, perr := k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalog, catalogac.Series(s.Name, s.Namespace).WithStatus(withEntries(ctx, statusAC, s))); perr != nil {
					return ctrl.Result{}, perr
				}
				return ctrl.Result{RequeueAfter: time.Minute}, nil
			}
			return ctrl.Result{}, err
		}

		// The one-time anime classification (anime dual-audio spec §4):
		// spec.seriesType and spec.qualityProfileRef by merge patch under a
		// manager of their own, then status.classification below, which
		// keeps Classify from ever running for this Series again. An anime
		// under a root folder whose anime defaults name an anime root takes
		// spec.rootFolderRef in the same patch (anime library design,
		// 2026-11-25, §2): it runs before the episode fan-out below, so the
		// series has no Episode and nothing was searched or imported under
		// the folder it leaves.
		if c, patch := Classify(s, &rf); c != nil {
			if patch {
				fields := map[string]any{"qualityProfileRef": c.QualityProfileRef, "seriesType": c.SeriesType}
				dest, err := r.animeDestination(ctx, s.Namespace, &rf)
				if err != nil {
					return ctrl.Result{}, err
				}
				route, rerr := AnimeRoute(&rf, dest)
				if rerr != nil {
					// Not classified, and held: recorded without the move it
					// would stay in TV Shows for good, and let through
					// unclassified it would be searched under this folder
					// and the wrong profile. Reported as a missing
					// RootFolder is; mapRootFolder wakes it when either
					// folder changes.
					ref := rf.Spec.Defaults.Anime.RootFolderRef
					if rollup.Transitioned(s.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, ReasonAnimeRootFolderNotFound) {
						r.warn(s, ReasonAnimeRootFolderNotFound, "an anime under rootFolder %q is moved to rootFolder %q, which is missing or is no anime root", s.Spec.RootFolderRef, ref)
					}
					k8s.MarkFalse(s, &conditions, k8s.ConditionReady, ReasonAnimeRootFolderNotFound, "an anime under rootFolder %q is moved to rootFolder %q, which is missing or is no anime root", s.Spec.RootFolderRef, ref)
					statusAC = reassertKnownStatus(statusAC, s)
					statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
					if _, perr := k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalog, catalogac.Series(s.Name, s.Namespace).WithStatus(withEntries(ctx, statusAC, s))); perr != nil {
						return ctrl.Result{}, perr
					}
					return ctrl.Result{RequeueAfter: time.Minute}, nil
				}
				if route != "" {
					fields["rootFolderRef"] = route
				}
				body, err := json.Marshal(map[string]any{"spec": fields})
				if err != nil {
					return ctrl.Result{}, err
				}
				if err := r.Patch(ctx, s.DeepCopy(), client.RawPatch(types.MergePatchType, body),
					client.FieldOwner(k8s.ManagerCatalogClassify)); err != nil {
					return ctrl.Result{}, err
				}
				if route != "" {
					r.normal(s, "Classified", "anime: quality profile %s, series type %s, root folder %s", c.QualityProfileRef, c.SeriesType, route)
					// The rest of this pass renders the folder it now has,
					// and records what every later pass under that folder
					// would (Classify): anime, by the folder it is under.
					rf = *dest
					c = &catalogv1alpha1.SeriesClassification{Anime: true}
				} else {
					r.normal(s, "Classified", "anime: quality profile %s, series type %s", c.QualityProfileRef, c.SeriesType)
				}
			}
			c.AppliedAt = metav1.NewTime(now)
			classification = c
		}

		nctx := naming.Context{
			Kind:        commonv1.MediaKindSeries,
			SeriesTitle: s.Status.Metadata.Title,
			SeriesYear:  int(s.Status.Metadata.Year),
			TvdbID:      strconv.FormatInt(s.Spec.TvdbID, 10),
		}
		pth, err := Path(&rf, s.Spec.Folder, nctx)
		if err != nil {
			// The folder rule cannot render the title it knows -- one of only
			// dots, or nothing once sanitized (catalogctx.ItemFolder): the
			// steady state is kept and the problem reported on Ready, as a
			// missing RootFolder is, never an error that would back the item
			// off for good. The next metadata refresh or spec edit renders
			// it again; the fixed requeue stands in for the wake a
			// RootFolder's naming edit does not send.
			if rollup.Transitioned(s.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, catalogctx.ReasonFolderUnrenderable) {
				r.warn(s, catalogctx.ReasonFolderUnrenderable, "no folder under rootFolder %q: %v", s.Spec.RootFolderRef, err)
			}
			k8s.MarkFalse(s, &conditions, k8s.ConditionReady, catalogctx.ReasonFolderUnrenderable, "no folder under rootFolder %q: %v", s.Spec.RootFolderRef, err)
			statusAC = reassertKnownStatus(statusAC, s)
			statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
			if _, perr := k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalog, catalogac.Series(s.Name, s.Namespace).WithStatus(withEntries(ctx, statusAC, s))); perr != nil {
				return ctrl.Result{}, perr
			}
			return ctrl.Result{RequeueAfter: time.Minute}, nil
		}
		statusAC = statusAC.WithPath(pth)
		root, folder = &rf, pth
	}

	// Episode-listing RPC fan-out (last step, per §8.1): a failure here
	// surfaces on EpisodesSynced/Phase without blocking the patch above.
	// The fan-out reads the object's PRE-reconcile status.addOptionsApplied
	// (DesiredEpisodes): the add-time monitor mode until one complete
	// fan-out has applied it.
	fan, syncErr := r.syncEpisodes(ctx, s, now)
	// Applied once (the Comic's rule): true from the first complete fan-out
	// on, and sent on every apply after that. A first pass whose fan-out
	// failed, or waits for the metadata, leaves it false, so the next one
	// still applies the add-time mode to the Episodes it has yet to create;
	// a pass the memo skips reads synced because a complete fan-out of this
	// process stands behind it, so the flip it sends is owed, a cache behind
	// the flip's apply or a conflicted apply included (syncKey).
	// No agent answered: EpisodesSynced stays as stored, whatever it
	// says, Ready and the rollups read it, and the pass asks again at its
	// retry (rollup.KeptOverFailure).
	kept := rollup.KeptOverFailure("Series", s.Status.Conditions, catalogv1alpha1.SeriesConditionEpisodesSynced, syncErr)
	synced := fan.synced
	if kept {
		synced = k8s.IsConditionTrue(s.Status.Conditions, catalogv1alpha1.SeriesConditionEpisodesSynced)
	}
	statusAC = statusAC.WithAddOptionsApplied(s.Status.AddOptionsApplied || fan.synced)
	switch {
	case kept:
	case syncErr != nil:
		reason := events.ClassifyRequestError(syncErr).Reason()
		if rollup.Transitioned(s.Status.Conditions, catalogv1alpha1.SeriesConditionEpisodesSynced, metav1.ConditionFalse, reason) {
			r.warn(s, "EpisodeSyncFailed", "episode listing RPC failed: %s", syncErr.Error())
		}
		k8s.MarkFalse(s, &conditions, catalogv1alpha1.SeriesConditionEpisodesSynced, reason, "episode listing RPC failed: %s", syncErr.Error())
	case !fan.synced:
		// No metadata yet: the fan-out waits for it (syncEpisodes), and the
		// gateway's write wakes this item (seriesPredicate's refreshedAt
		// arm), as the Artist's and Author's do.
		k8s.MarkFalse(s, &conditions, catalogv1alpha1.SeriesConditionEpisodesSynced, "MetadataPending", "episodes are listed once the series' metadata is cached")
	default:
		k8s.MarkTrue(s, &conditions, catalogv1alpha1.SeriesConditionEpisodesSynced, k8s.ReasonReconciled, "episodes synced")
	}
	if fan.created > 0 {
		r.normal(s, "EpisodesAdded", "created %d Episode(s)", fan.created)
	}

	// A changed season override sets its episodes' spec.monitored (Sonarr's
	// season toggle). It works from the Episodes this pass knows, the RPC
	// having failed or not, and a failure keeps the previous record so the
	// next pass retries it.
	episodes, cascadeErr := r.cascadeSeasons(ctx, s, fan.episodes)
	if cascadeErr != nil {
		r.warn(s, "SeasonMonitorFailed", "setting a season's episodes monitored failed: %s", cascadeErr.Error())
	}

	// The rollup is taken over the POST-fan-out Episodes: what this very
	// reconcile created and the air dates it just applied, not the list read
	// before the RPC. The pre-fan-out list was only right after a second
	// reconcile, and that one came only if a new Episode's Create happened to
	// wake this controller.
	roll := Rollup(episodes, now)
	statusAC = statusAC.WithSeasons(seasonACs(withApplied(roll.Seasons, s, cascadeErr == nil))...).
		WithEpisodeCount(roll.EpisodeCount).
		WithEpisodeFileCount(roll.EpisodeFileCount).
		WithMissingEpisodeCount(roll.MissingEpisodeCount).
		WithDownloadingEpisodeCount(roll.DownloadingEpisodeCount)
	if roll.NextAiring != nil {
		statusAC = statusAC.WithNextAiring(*roll.NextAiring)
	}
	if roll.PreviousAiring != nil {
		statusAC = statusAC.WithPreviousAiring(*roll.PreviousAiring)
	}

	// Sonarr's RefreshSeries, then RescanSeries (smoke finding O8): a scan
	// attributes an episode file only to an Episode that exists, so the files
	// of a series a scan (or Add New, or an import list) created before its
	// episodes were listed waited for the next scan. The pass that first
	// lists them owes the series' folder one scan, recorded in the
	// FolderScanned condition; a series whose status already held its
	// episodes owes none. Its episodes come whole from the fan-out, numbers
	// and all, so they are settled once listed (design D18).
	folderScan := folderscan.Pass(ctx, r.Client, r.Folders, folderscan.Request{
		Item: s, Root: root, Path: folder,
		HadChildren: len(s.Status.Seasons) > 0, HasChildren: len(episodes) > 0, Children: "episodes", ChildrenSettled: true,
		FieldManager: k8s.ManagerCatalog, Now: now,
	}, &conditions)
	if folderScan.Scan != "" {
		r.normal(s, "FolderScanRequested", "LibraryScan %s scans the series' folder for the files its first episodes awaited", folderScan.Scan)
	}

	phase := Phase(monitored, metaReady, rollup.Listed(synced, s.Status.Phase))
	statusAC = statusAC.WithPhase(phase)

	k8s.MarkReady(s, &conditions, metaReady && synced && phase != catalogv1alpha1.SeriesPhasePending, k8s.ReasonReconciled, "phase=%s", phase)
	statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
	if classification != nil {
		statusAC = statusAC.WithClassification(classificationAC(classification))
	}

	if conflicted, err := itemstatus.Apply(ctx, r.Client, s, catalogac.Series(s.Name, s.Namespace).WithStatus(withEntries(ctx, statusAC, s))); err != nil || conflicted {
		return itemstatus.Requeue(conflicted), err
	}
	if s.Status.Phase != "" && s.Status.Phase != phase {
		r.normal(s, string(phase), "phase %s -> %s", s.Status.Phase, phase)
	}

	if cascadeErr != nil {
		return ctrl.Result{}, cascadeErr
	}
	if syncErr != nil {
		return ctrl.Result{RequeueAfter: soonest(episodeSyncRPCBackoff, folderScan.Retry)}, nil
	}
	// The episodes' fan-out stands for a day: owed again then
	// (childsync.In).
	refreshIn = soonest(refreshIn, r.episodeSync.In(s.UID, now))
	// nextAiring moves when an episode airs, and nothing else wakes this
	// controller then (the Owns() watch fires on HasFile only), so come back
	// just after it.
	if roll.NextAiring != nil {
		return ctrl.Result{RequeueAfter: soonest(soonest(roll.NextAiring.Sub(now)+time.Second, folderScan.Retry), refreshIn)}, nil
	}
	return ctrl.Result{RequeueAfter: soonest(folderScan.Retry, refreshIn)}, nil
}

// soonest is the earlier of two requeue delays, zero meaning none.
func soonest(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	return min(a, b)
}

// seasonACs renders the per-season rollup. It is the one place a
// SeasonStatus becomes an apply configuration, shared by the happy path and
// reassertKnownStatus, so both declare the same leaves.
func seasonACs(seasons []catalogv1alpha1.SeasonStatus) []*catalogac.SeasonStatusApplyConfiguration {
	out := make([]*catalogac.SeasonStatusApplyConfiguration, 0, len(seasons))
	for _, ssn := range seasons {
		ac := catalogac.SeasonStatus().
			WithNumber(ssn.Number).WithMonitored(ssn.Monitored).
			WithEpisodeCount(ssn.EpisodeCount).WithEpisodeFileCount(ssn.EpisodeFileCount)
		if ssn.NextAiring != nil {
			ac = ac.WithNextAiring(*ssn.NextAiring)
		}
		if ssn.AppliedMonitored != nil {
			ac = ac.WithAppliedMonitored(*ssn.AppliedMonitored)
		}
		out = append(out, ac)
	}
	return out
}

// classificationAC renders status.classification, shared by the happy path
// and reassertKnownStatus so both declare the same leaves.
func classificationAC(c *catalogv1alpha1.SeriesClassification) *catalogac.SeriesClassificationApplyConfiguration {
	ac := catalogac.SeriesClassification().WithAnime(c.Anime).WithAppliedAt(c.AppliedAt)
	if c.QualityProfileRef != "" {
		ac = ac.WithQualityProfileRef(c.QualityProfileRef)
	}
	if c.SeriesType != "" {
		ac = ac.WithSeriesType(c.SeriesType)
	}
	return ac
}

// ReasonAnimeRootFolderNotFound is Ready's reason while an anime waits for
// the anime root its root folder's anime defaults name (AnimeRoute).
const ReasonAnimeRootFolderNotFound = "AnimeRootFolderNotFound"

// animeDestination reads the root folder rf's anime defaults route an anime
// to: nil with no error when they name none, or one that does not exist.
func (r *Reconciler) animeDestination(ctx context.Context, namespace string, rf *catalogv1alpha1.RootFolder) (*catalogv1alpha1.RootFolder, error) {
	if rf.Spec.Defaults.Anime == nil || rf.Spec.Defaults.Anime.RootFolderRef == "" {
		return nil, nil
	}
	var dest catalogv1alpha1.RootFolder
	err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: rf.Spec.Defaults.Anime.RootFolderRef}, &dest)
	switch {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return &dest, nil
}

// reassertKnownStatus re-adds every field this manager owns besides
// ObservedGeneration/AddOptionsApplied/Conditions to statusAC, sourced from
// s's current (pre-reconcile) status. Used on the two early-return paths
// (QueueFull, RootFolderNotFound): both are transient failures -- a
// metadata publish hitting a full queue, or a RootFolder lookup that
// briefly 404s -- and without this, PatchStatus's apply would omit every
// field it does not mention, releasing (zeroing) a healthy Series'
// Path/Seasons/EpisodeCount/EpisodeFileCount/NextAiring/PreviousAiring/Phase
// the next time either
// blip happens. This is the same apply-release mechanism as movie's own
// reassertKnownStatus and the Series/Episode field-manager split, a third
// form of it in this wave: a healthy object sitting at Ready must not be
// reset to zero by a transient failure that never reaches the code
// recomputing those fields (the episode-listing fan-out and Rollup, below
// where this early return happens).
func reassertKnownStatus(statusAC *catalogac.SeriesStatusApplyConfiguration, s *catalogv1alpha1.Series) *catalogac.SeriesStatusApplyConfiguration {
	if s.Status.Phase != "" {
		statusAC = statusAC.WithPhase(s.Status.Phase)
	}
	if s.Status.Path != "" {
		statusAC = statusAC.WithPath(s.Status.Path)
	}
	statusAC = statusAC.WithSeasons(seasonACs(s.Status.Seasons)...)
	statusAC = statusAC.WithEpisodeCount(s.Status.EpisodeCount)
	statusAC = statusAC.WithEpisodeFileCount(s.Status.EpisodeFileCount)
	statusAC = statusAC.WithMissingEpisodeCount(s.Status.MissingEpisodeCount)
	statusAC = statusAC.WithDownloadingEpisodeCount(s.Status.DownloadingEpisodeCount)
	if s.Status.NextAiring != nil {
		statusAC = statusAC.WithNextAiring(*s.Status.NextAiring)
	}
	if s.Status.PreviousAiring != nil {
		statusAC = statusAC.WithPreviousAiring(*s.Status.PreviousAiring)
	}
	if s.Status.Classification != nil {
		statusAC = statusAC.WithClassification(classificationAC(s.Status.Classification))
	}
	return statusAC
}

// cascadeSeasons sets spec.monitored on every episode SeasonCascade names,
// as a merge patch of that one field under k8s.ManagerCatalogSeries (the
// manager this reconciler writes its Episodes with), and returns episodes
// with the new flags, for the rollup. On a failed patch it returns the
// episodes as far as it got and the error.
func (r *Reconciler) cascadeSeasons(
	ctx context.Context, s *catalogv1alpha1.Series, episodes []catalogv1alpha1.Episode,
) ([]catalogv1alpha1.Episode, error) {
	changes := SeasonCascade(s, episodes)
	if len(changes) == 0 {
		return episodes, nil
	}
	want := make(map[string]bool, len(changes))
	for _, ch := range changes {
		want[ch.Name] = ch.Monitored
	}
	out := make([]catalogv1alpha1.Episode, len(episodes))
	copy(out, episodes)
	set := 0
	for i := range out {
		v, ok := want[out[i].Name]
		if !ok {
			continue
		}
		patch := fmt.Appendf(nil, `{"spec":{"monitored":%t}}`, v)
		obj := &catalogv1alpha1.Episode{ObjectMeta: metav1.ObjectMeta{Namespace: s.Namespace, Name: out[i].Name}}
		if err := r.Patch(ctx, obj, client.RawPatch(types.MergePatchType, patch), client.FieldOwner(k8s.ManagerCatalogSeries)); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return out, fmt.Errorf("set episode %s monitored=%t: %w", out[i].Name, v, err)
		}
		out[i].Spec.Monitored = new(v)
		set++
	}
	logging.FromContext(ctx).Info("series: season override applied to its episodes",
		"series", s.Name, "namespace", s.Namespace, "episodes", set)
	r.normal(s, "SeasonMonitored", "set %d episode(s) per spec.seasons", set)
	return out, nil
}

// fanOut is what syncEpisodes reports: whether the fan-out completed, how
// many Episodes it created, and the Series' Episodes as they stand AFTER it.
type fanOut struct {
	synced   bool
	created  int
	episodes []catalogv1alpha1.Episode
}

// syncEpisodes lists s's currently owned Episodes and, once the metadata is
// cached and the memo says a fan-out input moved since the last complete
// one, requests its episode list from the metadata gateway, ensures each
// desired Episode exists with its provider-sourced status fields, and
// returns the post-fan-out Episode list for Rollup: every Episode the List
// found, with the ones this pass ensured replaced by what it just wrote (a
// new Episode, or a fresh air date), so the rollup reflects this reconcile
// rather than the one before it. On any failure it still returns everything
// it knows -- the pre-fan-out list plus whatever it ensured before failing.
//
// A series without metadata lists no episodes (synced false, no error), as
// the Artist, Author and Comic do (design D2, §5.1): the fan-out is keyed
// on the metadata refresh, so a pass before it had nothing to key on and
// fetched the list on every wake (the creation, the finalizer, each
// Episode's own create), and the first fan-out's monitor rule
// (InitialEpisodeMonitored under future) reads the run status from the
// metadata at the one Create that sets spec.monitored. The gateway's write
// wakes the item (seriesPredicate's refreshedAt arm), so nothing waits on a
// timer.
func (r *Reconciler) syncEpisodes(ctx context.Context, s *catalogv1alpha1.Series, now time.Time) (fanOut, error) {
	var episodeList catalogv1alpha1.EpisodeList
	if err := r.List(ctx, &episodeList, client.InNamespace(s.Namespace), client.MatchingFields{episodeBySeriesRefIndexKey: s.Name}); err != nil {
		return fanOut{}, err
	}
	existing := make(map[string]catalogv1alpha1.Episode, len(episodeList.Items))
	existingNames := make(map[string]bool, len(episodeList.Items))
	for _, ep := range episodeList.Items {
		existing[ep.Name] = ep
		existingNames[ep.Name] = true
	}
	out := fanOut{}
	done := func() fanOut {
		out.episodes = make([]catalogv1alpha1.Episode, 0, len(existing))
		for _, ep := range existing {
			out.episodes = append(out.episodes, ep)
		}
		return out
	}

	key, hasMetadata := syncKey(s)
	if !hasMetadata {
		return done(), nil
	}
	// An audit pass fans out whatever the memo says: that read is the
	// audit (childsync.WithAudit; the ADR-0025 batch, C5).
	if !childsync.Audited(ctx) && !r.episodeSync.Due(r.ChildSync, s.UID, key, true, now) {
		// Nothing a fan-out reads has moved since the last complete one:
		// the Episodes the List found are what it would leave.
		out.synced = true
		return done(), nil
	}

	order := episodeorder.EffectiveEpisodeOrder(s.Spec.SeriesType, s.Spec.EpisodeOrder)
	req := schema.MetadataRequest{
		Kind: commonv1.MediaKindEpisode,
		IDs: map[string]string{
			"tvdb":  strconv.FormatInt(s.Spec.TvdbID, 10),
			"order": string(order),
		},
	}
	rpcCtx, cancel := context.WithTimeout(ctx, episodeSyncRPCBackoff)
	defer cancel()

	var resp schema.MetadataResponse
	// An idempotent lookup: every class retries on the reconciler's
	// requeue, and the condition names the class (ADR-0020 §4).
	if rpcErr := r.Bus.Request(rpcCtx, events.RPCMetadataLookup, req, &resp); rpcErr != nil {
		return done(), r.streaks.Failed(s.UID, events.DescribeRequestError(events.RPCMetadataLookup, rpcErr))
	}
	if err := rollup.GatewayError(resp); err != nil {
		return done(), r.streaks.Failed(s.UID, err)
	}
	r.streaks.Clear(s.UID)

	fetched := make([]metadata.Episode, 0, len(resp.Results))
	for _, raw := range resp.Results {
		var ep metadata.Episode
		if err := json.Unmarshal(raw, &ep); err != nil {
			return done(), fmt.Errorf("decode episode: %w", err)
		}
		fetched = append(fetched, ep)
	}

	desired := DesiredEpisodes(s, s.Status.AddOptionsApplied, existingNames, fetched, now)
	for _, d := range desired {
		ep, created, err := r.ensureEpisode(ctx, s, d)
		if err != nil {
			return done(), err
		}
		existing[d.Name] = ep
		if created {
			out.created++
		}
	}
	out.synced = true
	r.episodeSync.Synced(r.ChildSync, s.UID, key, true, now)
	return done(), nil
}

// ensureEpisode gets or creates the Episode named d.Name, then patches its
// provider-sourced status fields under k8s.ManagerCatalogSeries.
// spec.monitored is only ever set on Create (d.Monitored != nil there per
// DesiredEpisodes's contract); an already-existing Episode's spec.monitored
// is never touched, since it belongs to the user after creation.
//
// Field-clearing policy on a refresh that comes back with less data than a
// previous one: Title/Overview/RuntimeMinutes/TvdbID are always sent, so a
// provider that genuinely drops a value clears it here too; AirDate/
// AbsoluteNumber are only sent when non-nil, deliberately leaving (and so
// releasing, under SSA) a previously-cached value once the provider stops
// reporting it. See the inline comments below for why the split follows
// metadata.Episode's own types, and
// TestSeriesEnsureEpisodeProviderFieldRefresh for the pinning test.
//
// It returns the Episode as this call leaves it -- the live object, or the
// one it created, with status.airDate set to what it just applied -- and
// whether it created it, for syncEpisodes' post-fan-out rollup.
func (r *Reconciler) ensureEpisode(ctx context.Context, s *catalogv1alpha1.Series, d DesiredEpisode) (catalogv1alpha1.Episode, bool, error) {
	var ep catalogv1alpha1.Episode
	key := types.NamespacedName{Namespace: s.Namespace, Name: d.Name}
	created := false
	err := r.Get(ctx, key, &ep)
	switch {
	case apierrors.IsNotFound(err):
		ep = catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: d.Name, Namespace: s.Namespace},
			Spec: catalogv1alpha1.EpisodeSpec{
				SeriesRef:     s.Name,
				SeasonNumber:  d.SeasonNumber,
				EpisodeNumber: d.EpisodeNumber,
			},
		}
		if d.Monitored != nil {
			ep.Spec.Monitored = d.Monitored
		}
		if err := k8s.SetControllerReference(s, &ep, r.Scheme); err != nil {
			return ep, false, err
		}
		switch err := r.Create(ctx, &ep); {
		case err == nil:
			created = true
		case !apierrors.IsAlreadyExists(err):
			return ep, false, err
		}
	case err != nil:
		return ep, false, err
	}

	// PlexID is kept when Plex could not be asked (d.PlexConsulted
	// false: Plex failed or no plex provider is configured), and released
	// -- omitted, never sent empty, which the field's pattern refuses --
	// when Plex answered without an id for the episode: a renumbered
	// episode's old id would otherwise stay claimed beside the episode
	// Plex now gives it to, and the provider answers neither.
	plexID := d.PlexID
	if plexID == "" && !d.PlexConsulted {
		plexID = ep.Status.PlexID
	}
	// An Episode already holding every field this apply sends is left
	// alone: the apply would change nothing (owner, 2026-10-28: a Series
	// pass patched each of its Episodes, 1,457 a pass for Pokémon).
	if !created && providerStatusMatches(&ep, d, plexID) {
		return ep, false, nil
	}

	// Title, Overview, RuntimeMinutes and TvdbID are sent unconditionally,
	// even when the fresh value is the Go zero value ("" / 0): these are
	// plain scalars in metadata.Episode, so there is no way to tell "the
	// provider has no synopsis/runtime/tvdb id for this episode" apart from
	// "the provider's value happens to be empty/zero" -- both look the same
	// once they reach DesiredEpisode. Deciding to always send them means a
	// provider that genuinely drops a previously-known value is reflected
	// faithfully on the very next refresh, the same as Title already was
	// before this decision was made explicit (see
	// TestSeriesEnsureEpisodeProviderFieldRefresh, which pins exactly this).
	statusAC := catalogac.EpisodeStatus().
		WithTitle(d.Title).
		WithOverview(d.Overview).
		WithRuntimeMinutes(d.RuntimeMinutes).
		WithTvdbID(d.TvdbID)
	if plexID != "" {
		statusAC = statusAC.WithPlexID(plexID)
	}
	// AirDate and AbsoluteNumber keep their nil-guard: unlike the fields
	// above, metadata.Episode represents these as pointers, so the provider
	// DOES distinguish "no air date/absolute number for this episode" (nil)
	// from a real value. Omitting the field here when the pointer is nil is
	// deliberate: server-side apply releases a field this manager
	// previously sent and now omits (pkg/k8s.PatchStatus's doc), which is
	// how a value this manager cached on an earlier refresh gets cleared
	// once the provider stops sending it -- the same documented convention
	// as movie.Reconciler's ActiveDownloadRef clearing on !active.
	if d.AirDate != nil {
		statusAC = statusAC.WithAirDate(metav1.NewTime(*d.AirDate))
	}
	if d.AbsoluteNumber != nil {
		statusAC = statusAC.WithAbsoluteNumber(*d.AbsoluteNumber)
	}
	if d.Still != "" {
		statusAC = statusAC.WithImages(catalogac.Image().WithType(catalogv1alpha1.ImageTypeScreenshot).WithURL(d.Still))
	}

	// k8s.ManagerCatalogSeries, not k8s.ManagerCatalog: this reconciler
	// writes an Episode it owns but does not itself compute the phase for,
	// and server-side apply replaces a manager's whole ownership set on
	// every apply -- two writers sharing one manager name on one object
	// would silently release each other's fields (confirmed empirically
	// against a real apiserver during this task's development; see
	// CLAUDE.md and k8s.ManagerCatalogSeries's own doc comment). A
	// distinct manager makes the split native: no re-assertion of the
	// Episode reconciler's own fields needed here, and if the two ever
	// genuinely claim the same field the apiserver reports a loud conflict
	// instead of losing data quietly.
	if _, err := k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalogSeries, catalogac.Episode(d.Name, s.Namespace).WithStatus(statusAC)); err != nil {
		return ep, created, err
	}
	// What this manager just declared is what the object now says: the
	// provider's air date, or none (the omission above released it).
	ep.Status.AirDate = nil
	if d.AirDate != nil {
		t := metav1.NewTime(*d.AirDate)
		ep.Status.AirDate = &t
	}
	return ep, created, nil
}

// documentDue reports whether s's metadata document, which it has, is due
// a refresh at now, and how long until this pass is owed again for the
// document's sake (movie's documentDue): due at the moment its wake lands,
// not at the bare ttl.
func documentDue(s *catalogv1alpha1.Series, now time.Time) (bool, time.Duration) {
	// The due moment is the series' own, whatever moment it is asked at:
	// its refresh state is read where it changes (metadata.DueAt), so the
	// wake a pass names does not move when the recent window closes.
	due := metadata.DueAt(commonv1.MediaKindSeries, s.Status.Metadata.RefreshedAt.Time, string(s.UID), func(at time.Time) (string, time.Time) {
		return seriesRefreshStateAt(s, at)
	})
	return metadata.DocumentDueAt(due, now)
}

// seriesRefreshStateAt derives the metadata.RefreshTTL state bucket from a
// Series' own cached metadata and rollup status, per
// pkg/metadata/refresh.go's bucket names: continuing/upcoming map to
// RefreshStateContinuing (pkg/metadata/refresh.go has no "upcoming" bucket
// of its own -- flagged in the brief as a gap this task does not own);
// ended maps to RefreshStateEndedRecent when status.previousAiring is
// within EndedRecentWindow, else RefreshStateEndedOld.
//
// status.previousAiring, not a field on SeriesMetadata itself, is used as
// the "how long ago did it end" signal: SeriesMetadata carries no
// last-aired/ended-at field, and PreviousAiring's own doc comment ("when the
// most recent episode aired") is exactly what "recently ended" needs.
//
// It returns the state at a moment and the moment it next changes by the
// clock alone (zero: never): an ended series is "recent" until
// EndedRecentWindow after its last episode aired.
func seriesRefreshStateAt(s *catalogv1alpha1.Series, at time.Time) (string, time.Time) {
	switch s.Status.Metadata.Status {
	case catalogv1alpha1.SeriesRunStatusEnded:
		if s.Status.PreviousAiring != nil && at.Sub(s.Status.PreviousAiring.Time) < EndedRecentWindow {
			return metadata.RefreshStateEndedRecent, s.Status.PreviousAiring.Add(EndedRecentWindow)
		}
		return metadata.RefreshStateEndedOld, time.Time{}
	default: // continuing, upcoming
		return metadata.RefreshStateContinuing, time.Time{}
	}
}

// withEntries folds the grab entries, the download phase, the intent nonces
// and release N's legacy record into a catalog status apply: this pass's
// decisions when the item stages made them, else the stored values, on
// every apply site -- the complete declaration (ADR-0019 §7.0, Review
// Focus 4). It is called once per apply: the list setters append.
func withEntries(ctx context.Context, ac *catalogac.SeriesStatusApplyConfiguration, o *catalogv1alpha1.Series) *catalogac.SeriesStatusApplyConfiguration {
	p := itempass.From(ctx)
	if es := itempass.Downloads(p, o.Status.Downloads); len(es) > 0 {
		ac = ac.WithDownloads(itempass.EntryACs(es)...)
	}
	if ph := itempass.Phase(p, o.Status.DownloadPhase); ph != "" {
		ac = ac.WithDownloadPhase(ph)
	}
	if n := itempass.NoncesAC(itempass.Nonces(p, o.Status.DownloadNonces)); n != nil {
		ac = ac.WithDownloadNonces(n)
	}
	return ac
}
