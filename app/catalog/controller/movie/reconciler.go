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

package movie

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
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/catalog/controller/itemstatus"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/naming"
	"github.com/mediactl/clustarr/pkg/naming/catalogctx"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

const (
	// movieByQualityProfileIndexKey indexes Movie by the QualityProfile it
	// is ranked against, so a watched QualityProfile can be mapped back to
	// every Movie whose cutoffMet depends on it.
	movieByQualityProfileIndexKey = ".spec.qualityProfileRef"
)

// QualityProfileIndex is the field index of Movies by
// spec.qualityProfileRef, registered by RegisterIndexes, for other readers
// of the cache: the graft planner wakes a profile's files through it.
const QualityProfileIndex = movieByQualityProfileIndexKey

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=movies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=movies/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=movies/finalizers,verbs=update
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=rootfolders,verbs=get;list;watch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=qualityprofiles,verbs=get;list;watch
// The Recorder is a k8s.io/client-go/tools/events.EventRecorder, handed in by
// mgr.GetEventRecorder, and it writes events.k8s.io/v1 -- so events.k8s.io is
// the group to grant and the core group is not. The marker and the recorder
// type move together or not at all: a mismatch is denied only on a real
// cluster, and no suite can see it, because envtest does not enforce RBAC.
// catalog's setupControllers records the occasion this repo learned it.
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconciler reconciles a Movie: metadata staleness (publishing a
// MetadataTask when the cache is missing or past its RefreshTTL),
// availability and path, and the file/download rollup from its MediaFiles
// (the remediation loop wakes it when one's rollup inputs move, loop spec
// §3.12) and its Downloads. It is the sole writer of status.phase,
// status.hasFile, status.fileRef, status.fileQuality,
// status.fileFormatScore, status.cutoffMet and status.activeDownloadRef
// (§3's single-writer rule); status.metadata belongs to the metadata
// gateway (Task C5, field manager k8s.ManagerCatalogMetadata) and this
// reconciler never builds a MovieStatusApplyConfiguration that calls
// WithMetadata.
//
// status.activeDownloadRef has had exactly one writer since gap-fix ruling
// R-5: this reconciler, under k8s.ManagerCatalog, deriving it level-style
// from the Movie's own non-terminal Downloads (rollup.ActiveDownload) on
// every reconcile. The grab worker used to write it too, under
// k8s.ManagerCatalogGrab; PatchStatus forces ownership, so the field
// migrated to whichever wrote last and the clear-by-omission below only
// worked while this reconciler happened to hold it. The grab worker no
// longer writes it, and the Download watch below is what makes a new
// Download reach the ref without one.
//
// It also reports what it observes: a Kubernetes Event on each phase edge
// and on the edge into each transient failure (Recorder), and the catalog
// domain events -- the item added, updated and deleted, and its file
// imported, replaced and deleted -- on the EVENTS stream (Bus), which the
// history sink turns into the item's history.
type Reconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder k8sevents.EventRecorder
	Bus      events.Publisher

	// OnReconcile is a test-only hook, called at the top of every ReconcileItem.
	// It is nil-checked so production callers never need to set it.
	OnReconcile func()
}

// RegisterIndexes registers the QualityProfile index the watches' map
// functions read. A Movie's MediaFiles are found through the remediation
// loop's one item index (mfindex.Item, loop spec §3.16), and its grabs are
// its own status.downloads (ADR-0019 §6.11), so it registers no Download
// index any more.
func RegisterIndexes(ctx context.Context, idx client.FieldIndexer) error {
	return idx.IndexField(ctx, &catalogv1alpha1.Movie{}, movieByQualityProfileIndexKey,
		func(o client.Object) []string {
			m, ok := o.(*catalogv1alpha1.Movie)
			if !ok || m.Spec.QualityProfileRef == "" {
				return nil
			}
			return []string{m.Spec.QualityProfileRef}
		})
}

// Watches is the Movie's item path on the remediation loop (loop spec
// §3.12; S2, S9, S10): every watch that wakes a Movie except its files',
// which the loop's file signature (S1') wakes it for -- its file's graft
// block included (loop spec §2.14: status.audio.graft reads the file's
// status.graft).
func (r *Reconciler) Watches() []rollup.Watch {
	return []rollup.Watch{
		{Object: &catalogv1alpha1.Movie{}, Map: rollup.Self, Predicates: []predicate.Predicate{moviePredicate()}},
		{Object: &catalogv1alpha1.QualityProfile{}, Map: r.mapQualityProfile, Predicates: []predicate.Predicate{k8s.GenerationChanged()}},
		{Object: &catalogv1alpha1.RootFolder{}, Map: r.mapRootFolder, Predicates: []predicate.Predicate{k8s.GenerationChanged()}},
	}
}

// mapRootFolder enqueues the RootFolder's movies that are not classified yet
// (Classify), so anime defaults set on a folder later still reach its films.
// It lists the namespace's movies per event, which stays cheap because
// RootFolders are few and change rarely: at startup it runs once per
// RootFolder, not per movie (CLAUDE.md's map-function gotcha).
func (r *Reconciler) mapRootFolder(ctx context.Context, o client.Object) []reconcile.Request {
	var list catalogv1alpha1.MovieList
	if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
		logging.FromContext(ctx).Warn("movie: list for a RootFolder change failed", "rootFolder", o.GetName(), "err", err)
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		m := &list.Items[i]
		if m.Spec.RootFolderRef == o.GetName() && m.Status.Classification == nil {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: m.Namespace, Name: m.Name}})
		}
	}
	return reqs
}

var _ rollup.Item = (*Reconciler)(nil)

// moviePredicate wakes this controller on a spec change (GenerationChanged),
// on the metadata gateway's own write (StatusFieldChanged scoped to
// status.metadata.refreshedAt) or on the grab worker's status.pendingGrab --
// and nothing else, so this controller's own Phase/Conditions/Available/Path/
// file-rollup patch, which touches none of those, does not loop it. This is
// the same self-loop-avoidance shape §10 and Step 8's envtest require.
//
// The DLQ projector's clustarr.io/dead-lettered annotation is the fourth
// arm: it changes neither generation nor status, so without
// k8s.DeadLetteredAnnotationChanged the DeadLettered condition would wait
// for some unrelated event to be folded in, and an operator removing the
// annotation would not clear it either.
//
// The pendingGrab arm is what makes Phase=Delayed reachable at all. The grab
// worker writes status.pendingGrab under k8s.ManagerCatalogGrab, which
// bumps no generation and touches no metadata, so without this arm the write
// would not even schedule a reconcile: the movie would sit at Wanted for the
// whole delay window and only move when a Download appeared. The extracted
// key is grabAt, which changes whenever the pending grab is set, rescheduled
// or cleared -- and metav1.Time is comparable, which StatusFieldChanged
// requires.
func moviePredicate() predicate.Predicate {
	return k8s.Or(
		k8s.GenerationChanged(),
		k8s.StatusFieldChanged(func(o client.Object) metav1.Time {
			mv, ok := o.(*catalogv1alpha1.Movie)
			if !ok || mv.Status.Metadata == nil {
				return metav1.Time{}
			}
			return mv.Status.Metadata.RefreshedAt
		}),
		k8s.StatusFieldChanged(func(o client.Object) metav1.Time {
			mv, ok := o.(*catalogv1alpha1.Movie)
			if !ok || mv.Status.PendingGrab == nil {
				return metav1.Time{}
			}
			return mv.Status.PendingGrab.GrabAt
		}),
		k8s.DeadLetteredAnnotationChanged(),
	)
}

// mapQualityProfile is the reverse direction from an edited QualityProfile
// to every Movie ranked against it. Without this watch an operator raising
// or lowering a profile's cutoff changed nothing observable: cutoffMet (and
// with it the spec-mandated CutoffMet condition, the Imported/CutoffUnmet
// phase and the item's place in the search rotation) was only recomputed
// when some unrelated event happened to wake the Movie.
//
// QualityProfile is CLUSTER-scoped while Movie is namespaced, so the List
// deliberately carries no client.InNamespace: one profile is shared by
// every namespace, and enqueueing only one of them would be arbitrary.
func (r *Reconciler) mapQualityProfile(ctx context.Context, o client.Object) []reconcile.Request {
	qp, ok := o.(*catalogv1alpha1.QualityProfile)
	if !ok {
		return nil
	}
	var movies catalogv1alpha1.MovieList
	if err := r.List(ctx, &movies, client.MatchingFields{movieByQualityProfileIndexKey: qp.Name}); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(movies.Items))
	for _, m := range movies.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: m.Namespace, Name: m.Name}})
	}
	return reqs
}

// ReconcileItem is the Movie's item path on the remediation loop (loop spec
// §3.12); it keeps the §8.8 skeleton: get, split on deletion, ensure the
// finalizer WITHOUT an early return (the rest of this reconcile runs against
// the same in-memory object in the same pass), then reconcileNormal.
func (r *Reconciler) ReconcileItem(ctx context.Context, nn types.NamespacedName) (ctrl.Result, error) {
	ctx, span := tracing.Start(ctx, "movie.Reconcile")
	defer span.End()
	if r.OnReconcile != nil {
		r.OnReconcile()
	}
	var m catalogv1alpha1.Movie
	if err := itempass.Read(ctx, r.Client, nn, &m); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if k8s.IsDeleting(&m) {
		return r.reconcileDelete(ctx, &m)
	}
	name, err := k8s.FinalizerFor(&m, r.Scheme)
	if err != nil {
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	if _, err := k8s.EnsureFinalizer(ctx, r.Client, &m, name); err != nil {
		return ctrl.Result{}, err
	}
	return r.reconcileNormal(ctx, &m)
}

// reconcileDelete announces the deletion and removes the finalizer. There
// is nothing else owned outside Kubernetes at this phase: the mediaKey
// convention this task defines (namespace/name, no KV state of its own) has
// no clustarr-leases or clustarr-pending entries created by this controller
// to clean up, and adding speculative KV cleanup here would be untestable
// against a real bus without over-scoping this task.
//
// The deleted ItemEvent goes out before the finalizer comes off, so a
// failed removal re-announces with the same envelope id rather than losing
// the event; a Movie that never held the finalizer never reaches here.
func (r *Reconciler) reconcileDelete(ctx context.Context, m *catalogv1alpha1.Movie) (ctrl.Result, error) {
	// The grabs go first (ADR-0019 §6.8): while the downloads stage moves
	// every entry to Removing, the pass applies its contribution over the
	// stored status -- the complete declaration, so nothing is released --
	// and the Movie's own finalizer waits for FinalizerTransfers.
	if itempass.HasContribution(itempass.From(ctx)) {
		statusAC := catalogac.MovieStatus().WithObservedGeneration(m.Status.ObservedGeneration).
			WithAddOptionsApplied(m.Status.AddOptionsApplied)
		statusAC = reassertKnownStatus(statusAC, m)
		statusAC = statusAC.WithConditions(k8s.ConditionACs(m.Status.Conditions)...)
		// A deleting item keeps its ask for its document as it stands: an
		// apply that released it would move the version under the finalizer's
		// removal.
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(m.Status.MetadataDispatch)
		if conflicted, err := itemstatus.Apply(ctx, r.Client, m, catalogac.Movie(m.Name, m.Namespace).WithStatus(withEntries(ctx, statusAC, m))); err != nil || conflicted {
			return itemstatus.Requeue(conflicted), err
		}
	}
	if controllerutil.ContainsFinalizer(m, catalogv1alpha1.FinalizerTransfers) {
		return ctrl.Result{}, nil
	}
	name, err := k8s.FinalizerFor(m, r.Scheme)
	if err != nil {
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	if controllerutil.ContainsFinalizer(m, name) {
		r.publishItem(ctx, m, events.ActionDeleted, itempass.Now(ctx))
	}
	if _, err := k8s.RemoveFinalizer(ctx, r.Client, m, name); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// withEntries folds the grab entries, the download phase, the intent nonces
// and release N's legacy record into a catalog status apply: this pass's
// decisions when the item stages made them, else the stored values, on
// every apply site -- the complete declaration (ADR-0019 §7.0, Review
// Focus 4). It is called once per apply: the list setters append.
func withEntries(ctx context.Context, ac *catalogac.MovieStatusApplyConfiguration, m *catalogv1alpha1.Movie) *catalogac.MovieStatusApplyConfiguration {
	p := itempass.From(ctx)
	if es := itempass.Downloads(p, m.Status.Downloads); len(es) > 0 {
		ac = ac.WithDownloads(itempass.EntryACs(es)...)
	}
	if ph := itempass.Phase(p, m.Status.DownloadPhase); ph != "" {
		ac = ac.WithDownloadPhase(ph)
	}
	if n := itempass.NoncesAC(itempass.Nonces(p, m.Status.DownloadNonces)); n != nil {
		ac = ac.WithDownloadNonces(n)
	}
	return ac
}

// reconcileNormal implements spec §8.1's Want flow for Movie: addOptions
// recorded once, metadata staleness decided and a MetadataTask published
// when needed, availability/path/phase computed from whatever metadata is
// cached, and the MediaFile/Download rollup folded in.
func (r *Reconciler) reconcileNormal(ctx context.Context, m *catalogv1alpha1.Movie) (ctrl.Result, error) {
	now := itempass.Now(ctx)
	monitored := ptr.Deref(m.Spec.Monitored, true)
	conditions := append([]metav1.Condition(nil), m.Status.Conditions...)
	// Folded first, on the one slice every apply below declares -- the two
	// early returns included -- so the DLQ projector's annotation reaches
	// status.conditions on whichever path this reconcile takes, and no
	// partial apply can release the condition while the annotation stands.
	k8s.MarkDeadLettered(m, &conditions)

	// Announced before any apply, because the first apply records
	// addOptionsApplied (and observedGeneration) and so consumes the edge.
	if action := rollup.ItemAction(m.Generation, m.Status.ObservedGeneration, m.Status.AddOptionsApplied); action != "" {
		r.publishItem(ctx, m, action, now)
	}

	statusAC := catalogac.MovieStatus().WithObservedGeneration(m.Generation)
	// Collection fan-out (AddOptions.Monitor's only real effect) has no
	// owning task in this wave; there is nothing to actually apply yet, so
	// this only records that the decision point was reached. It is sent on
	// every reconcile, not just the first, deliberately: server-side apply
	// releases (clears) a field a manager stops sending -- proven by
	// pkg/k8s/patch_envtest_test.go's TestPatchStatusReleasesItsOwnFieldsOnly
	// -- so omitting WithAddOptionsApplied once it is already true would
	// flip it back to false on this manager's very next apply, not leave it
	// unchanged. Idempotence here means "no new decision is made", which a
	// constant true already expresses; it does not mean "stop asserting the
	// field".
	statusAC = statusAC.WithAddOptionsApplied(true)
	// status.classification is set once (Classify) and re-sent on every
	// apply after that, this manager's own leaf.
	classification := m.Status.Classification

	stale := m.Status.Metadata == nil
	// refreshIn is when this pass is owed again for the document's sake:
	// once its ttl has run out, or, while a refresh is asked for, once a
	// second ask is no longer a duplicate. Nothing else wakes a movie at
	// either moment, so one whose release dates were not yet known learned
	// them only at a manager start.
	refreshIn := metadata.RefreshRetry
	if !stale {
		stale, refreshIn = documentDue(m, now)
	}
	metaReady := !stale
	// A recent document the gateway wrote before it learned a field is
	// refreshed once, at once, and the item stays ready meanwhile: every
	// item in an upgraded library would otherwise drop to Pending together.
	outdated := !stale && m.Status.Metadata.SchemaVersion < metadata.SchemaVersion(commonv1.MediaKindMovie)

	var dispatch *catalogv1alpha1.MetadataDispatch
	if stale || outdated {
		// The ask is on record (status.metadataDispatch): the item asks
		// once, and until the retry has passed since, or its inputs move,
		// a pass publishes nothing and is owed again at the retry
		// (metadatainputs.PlanAsk). Asked on every pass, as it was until
		// 2026-11-28, no pass of an item awaiting its document wrote
		// nothing.
		in := metadatainputs.For(m)
		ask := metadatainputs.PlanAsk(m.Status.MetadataDispatch, metadatainputs.Hash(in), now)
		dispatch = m.Status.MetadataDispatch
		// What the pass's applies carry of the ask from here: the one on
		// record, until this pass makes its own (an early return keeps it).
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(dispatch)
		refreshIn = min(refreshIn, ask.In)
		if stale {
			refreshIn = ask.In
		}
		// The task carries what the refresh asks for -- the item and its
		// inputs, answered in clustarr-item-metadata (ADR-0019 §7.1) -- under
		// Msg-Id metadata/<uid>/<inputsHash>. Admitted by the dispatch
		// ledger (ruling R23): a refusal publishes nothing, records
		// nothing, and the item path requeues the pass after the wait.
		if seq := ask.Dispatch.Seq; ask.Publish && itempass.Admit(itempass.From(ctx), metadatainputs.Durable, seq) {
			subject, env, err := metadatainputs.Task(m, in, events.PriorityNormal, now)
			if err != nil {
				return ctrl.Result{}, err
			}
			_, pubErr := r.Bus.Publish(ctx, subject, env)
			if pubErr != nil {
				if errors.Is(pubErr, events.ErrQueueFull) {
					if rollup.Transitioned(m.Status.Conditions, catalogv1alpha1.MovieConditionQueueFull, metav1.ConditionTrue, "QueueFull") {
						r.warn(m, "QueueFull", "metadata work queue is full; retrying the refresh in a minute")
					}
					k8s.MarkTrue(m, &conditions, catalogv1alpha1.MovieConditionQueueFull, "QueueFull", "metadata work queue is full")
					statusAC = reassertKnownStatus(statusAC, m)
					statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
					if conflicted, err := itemstatus.Apply(ctx, r.Client, m, catalogac.Movie(m.Name, m.Namespace).WithStatus(withEntries(ctx, statusAC, m))); err != nil || conflicted {
						return itemstatus.Requeue(conflicted), err
					}
					return ctrl.Result{RequeueAfter: time.Minute}, nil
				}
				return ctrl.Result{}, pubErr
			}
			itempass.Published(itempass.From(ctx), metadatainputs.Durable, seq)
			k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionQueueFull, "Published", "metadata task published")
			dispatch = ask.Dispatch
		}
		if outdated {
			k8s.MarkTrue(m, &conditions, catalogv1alpha1.MovieConditionMetadataReady, "Upgrading",
				"metadata schema %d is older than %d; refreshing once", m.Status.Metadata.SchemaVersion, metadata.SchemaVersion(commonv1.MediaKindMovie))
		} else {
			k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionMetadataReady, "Refreshing", "metadata refresh requested")
		}
	} else {
		k8s.MarkTrue(m, &conditions, catalogv1alpha1.MovieConditionMetadataReady, k8s.ReasonReconciled, "metadata is fresh")
	}
	// The ask stands on every apply from here while the document is
	// awaited; a document that has landed leaves none to send, which
	// releases the block -- on an early return too.
	statusAC.MetadataDispatch = metadatainputs.DispatchAC(dispatch)

	var available bool
	var availableAt time.Time
	if m.Status.Metadata != nil {
		var rf catalogv1alpha1.RootFolder
		if err := r.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: m.Spec.RootFolderRef}, &rf); err != nil {
			if apierrors.IsNotFound(err) {
				if rollup.Transitioned(m.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, "RootFolderNotFound") {
					r.warn(m, "RootFolderNotFound", "rootFolder %q not found", m.Spec.RootFolderRef)
				}
				k8s.MarkFalse(m, &conditions, k8s.ConditionReady, "RootFolderNotFound", "rootFolder %q not found", m.Spec.RootFolderRef)
				statusAC = reassertKnownStatus(statusAC, m)
				statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
				if conflicted, perr := itemstatus.Apply(ctx, r.Client, m, catalogac.Movie(m.Name, m.Namespace).WithStatus(withEntries(ctx, statusAC, m))); perr != nil || conflicted {
					return itemstatus.Requeue(conflicted), perr
				}
				return ctrl.Result{RequeueAfter: time.Minute}, nil
			}
			return ctrl.Result{}, err
		}

		// The one-time anime classification (anime dual-audio spec §4, as
		// series.Classify): spec.qualityProfileRef by merge patch under a
		// manager of its own, then the pass is redone, since the status apply
		// below is a compare-and-swap on the resourceVersion the patch moved.
		// The next pass finds the profile applied, so Classify asks for no
		// patch and status.classification is recorded, which keeps it from
		// ever running for this Movie again.
		if c, patch := Classify(m, &rf); c != nil {
			if patch {
				body, err := json.Marshal(map[string]any{"spec": map[string]any{"qualityProfileRef": c.QualityProfileRef}})
				if err != nil {
					return ctrl.Result{}, err
				}
				if err := r.Patch(ctx, m.DeepCopy(), client.RawPatch(types.MergePatchType, body),
					client.FieldOwner(k8s.ManagerCatalogClassify)); err != nil {
					return ctrl.Result{}, err
				}
				r.normal(m, "Classified", "anime: quality profile %s", c.QualityProfileRef)
				return ctrl.Result{Requeue: true}, nil
			}
			c.AppliedAt = metav1.NewTime(now)
			classification = c
		}

		nctx := naming.Context{
			Kind:   commonv1.MediaKindMovie,
			Title:  m.Status.Metadata.Title,
			Year:   int(m.Status.Metadata.Year),
			TmdbID: strconv.FormatInt(m.Spec.TmdbID, 10),
			ImdbID: m.Status.Metadata.ExternalIDs["imdb"],
		}

		available, availableAt = Availability(m.Spec.MinimumAvailability, m.Status.Metadata, m.Spec.AvailabilityDelayDays, now)
		pth, err := Path(&rf, m.Spec.Folder, nctx)
		if err != nil {
			// The folder rule cannot render the title it knows -- one of only
			// dots, or nothing once sanitized (catalogctx.ItemFolder): the
			// steady state is kept and the problem reported on Ready, as a
			// missing RootFolder is, never an error that would back the item
			// off for good. The next metadata refresh or spec edit renders
			// it again; the fixed requeue stands in for the wake a
			// RootFolder's naming edit does not send.
			if rollup.Transitioned(m.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, catalogctx.ReasonFolderUnrenderable) {
				r.warn(m, catalogctx.ReasonFolderUnrenderable, "no folder under rootFolder %q: %v", m.Spec.RootFolderRef, err)
			}
			k8s.MarkFalse(m, &conditions, k8s.ConditionReady, catalogctx.ReasonFolderUnrenderable, "no folder under rootFolder %q: %v", m.Spec.RootFolderRef, err)
			statusAC = reassertKnownStatus(statusAC, m)
			statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
			if conflicted, perr := itemstatus.Apply(ctx, r.Client, m, catalogac.Movie(m.Name, m.Namespace).WithStatus(withEntries(ctx, statusAC, m))); perr != nil || conflicted {
				return itemstatus.Requeue(conflicted), perr
			}
			return ctrl.Result{RequeueAfter: time.Minute}, nil
		}
		statusAC = statusAC.WithAvailable(available).WithPath(pth)
		if !availableAt.IsZero() {
			statusAC = statusAC.WithAvailableAt(metav1.NewTime(availableAt))
		}
		// One mark, by what it is: marked True and then False, a movie not
		// yet available had its condition's transition time moved by every
		// pass, and so a status write from every pass (two movies on talos
		// wrote at each manager start, 2026-11-28).
		if available {
			k8s.MarkTrue(m, &conditions, catalogv1alpha1.MovieConditionAvailable, k8s.ReasonReconciled, "available=%t", available)
		} else {
			k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionAvailable, k8s.ReasonPending, "not yet available")
		}
	}

	var mfList catalogv1alpha1.MediaFileList
	if err := r.List(ctx, &mfList, client.InNamespace(m.Namespace), client.MatchingFields{mfindex.Item: mfindex.ItemKey(commonv1.MediaKindMovie, m.Name)}); err != nil {
		return ctrl.Result{}, err
	}
	mf := rollup.PickMediaFile(mfList.Items)

	profile, profileProblem, err := r.resolveProfile(ctx, m)
	if err != nil {
		return ctrl.Result{}, err
	}
	if profileProblem != "" {
		logging.FromContext(ctx).Warn("quality profile unresolved; cutoff not evaluated",
			"movie", m.Name, "namespace", m.Namespace,
			"qualityProfileRef", m.Spec.QualityProfileRef, "problem", profileProblem)
	}
	hasFile, fileRef, fileQuality, fileFormatScore, cutoffMet := FileState(mf, profile)
	// A transcoded file is final (CLAUDE.md, "Transcoding"): FileState
	// already counts it as meeting the cutoff, and Phase reads it as
	// Transcoded rather than Imported, CutoffUnmet or CutoffUnevaluated.
	transcoded := rollup.Transcoded(mf)
	// A file whose probed audio lacks the profile's language (anime
	// dual-audio spec §5.3) reads CutoffUnmet, so the wanted sweep looks for
	// a replacement -- unless it is transcoded, which stays final.
	originalTag := ""
	if m.Status.Metadata != nil {
		originalTag = m.Status.Metadata.OriginalLanguage
	}
	audio := rollup.ProbedAudioLanguages(mf)
	wrongLanguage := profile != nil && hasFile && decision.LacksLanguage(*profile, originalTag, audio)
	if wrongLanguage && !transcoded {
		cutoffMet = false
	}
	// A file missing a language a non-grafting audio policy wants, or one
	// taking complete audio first (Audio.CompleteFirst, owner 2026-11-02;
	// its graft stays the fallback), is replaced by a release carrying them
	// all, a transcoded one included (decision.ReplaceableAudio,
	// 2026-10-20): it reads CutoffUnmet, so the wanted sweep looks for one,
	// and it is not final until then.
	missingAudio := profile != nil && hasFile && decision.ReplaceableAudio(*profile, originalTag, audio)
	if missingAudio {
		cutoffMet = false
		transcoded = false
	}
	// A file outside the profile's bitrate range does not fit it, a
	// transcoded one included (quality.Profile.BitrateOutOfRange, owner
	// 2026-10-27): it reads CutoffUnmet, so the wanted sweep looks for a
	// release inside the range.
	offBitrate := ""
	if profile != nil && hasFile {
		offBitrate = profile.BitrateOutOfRange(mf.Spec.Quality, mf.BytesPerSecond())
	}
	if offBitrate != "" {
		cutoffMet = false
		transcoded = false
	}
	// A file whose video no GPU here decodes (H.264 10-bit, XviD) does not
	// meet the cutoff whatever its quality (rollup.UndecodableVideo, owner
	// 2026-11-03): the wanted sweep looks for a release that is not, as for
	// a file off the bitrate range.
	undecodable := ""
	if hasFile {
		undecodable = rollup.UndecodableVideo(mf)
	}
	if undecodable != "" {
		cutoffMet = false
		transcoded = false
	}
	// A file that ends before its own chapters do and runs under the
	// movie's listed runtime was cut short in its download
	// (rollup.CutShort, owner 2026-11-25): it does not meet the cutoff
	// whatever its quality, a transcode included, and the wanted sweep
	// looks for a release to replace it.
	var truncated time.Duration
	if hasFile && m.Status.Metadata != nil {
		truncated = rollup.CutShort(mf, m.Status.Metadata.RuntimeMinutes)
	}
	if truncated > 0 {
		cutoffMet = false
		transcoded = false
	}
	// A file of a last-resort tier (quality.Profile.LastResort; owner,
	// 2026-11-26: 720p "should also not meet the quality cutoff *even* when
	// transcoded") is never final: it reads CutoffUnmet, a transcode
	// included, and the wanted sweep keeps looking for a release of a
	// better tier.
	if profile != nil && hasFile && profile.LastResort(mf.Spec.Quality) {
		cutoffMet = false
		transcoded = false
	}
	if action, file := rollup.FileTransition(m.Status.FileRef, mf); action != "" {
		r.publishFile(ctx, m, action, file, mf, now)
	}

	dl, donorOpen := activeDownload(ctx, m)
	graft := rollup.ObserveGraft(m.Status.Audio, itempass.Donors(itempass.From(ctx)), mf, donorOpen)
	// The overlay only decides the phase. Whether the ref is set is
	// rollup.DownloadNonTerminal's call, made inside activeDownload, and the
	// two differ on purpose for Completed and Seeding: see its doc comment.
	overlayPhase, _ := DownloadOverlay(dl)

	phase := Phase(monitored, metaReady, available, hasFile, transcoded, cutoffMet, profile != nil, m.Status.PendingGrab != nil)
	if overlayPhase != "" {
		phase = overlayPhase
	}

	statusAC = statusAC.
		WithPhase(phase).
		WithHasFile(hasFile).
		WithFileFormatScore(fileFormatScore).
		WithCutoffMet(cutoffMet)
	if a := rollup.AudioStateFor(profile, originalTag, mf, graft); a != nil {
		statusAC = statusAC.WithAudio(rollup.AudioStateAC(a))
	}
	if classification != nil {
		statusAC = statusAC.WithClassification(classificationAC(classification))
	}
	if fileRef != nil {
		statusAC = statusAC.WithFileRef(*fileRef)
	}
	if fileQuality != nil {
		statusAC = statusAC.WithFileQuality(*fileQuality)
	}
	if hasFile {
		statusAC = withFileFacts(statusAC, fileFactsOf(mf, audio))
	}
	if dl != nil {
		statusAC = statusAC.WithActiveDownloadRef(dl.ID)
	}
	// With no non-terminal Download, WithActiveDownloadRef is deliberately
	// not called: omitting a field this manager owns releases it under SSA
	// (pkg/k8s.PatchStatus's doc; proven by
	// pkg/k8s/patch_envtest_test.go's TestPatchStatusReleasesItsOwnFieldsOnly),
	// and since R-5 this manager is the field's only owner, so the release
	// removes it.

	// HasFile and CutoffMet are two of the six conditions spec §4.2 lists
	// for Movie. Until task C13 their only writer anywhere was the MediaFile
	// controller's rollupToOwner, which applied them (and the file fields
	// above) under this reconciler's own k8s.ManagerCatalog and therefore
	// released path/available/availableAt/addOptionsApplied/
	// observedGeneration/activeDownloadRef on every apply. That rollup is
	// gone; the conditions move here, to the object's sole status writer,
	// alongside the file fields they describe. They are strictly more
	// complete here: the rollup only ran when a MediaFile existed, so it
	// could raise HasFile but never lower it, and it had no way to say
	// "no file yet" at all.
	if hasFile {
		k8s.MarkTrue(m, &conditions, catalogv1alpha1.MovieConditionHasFile, "HasFile", "backed by MediaFile %s", ptr.Deref(fileRef, ""))
	} else {
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionHasFile, k8s.ReasonPending, "no MediaFile backs this movie")
	}
	switch {
	case !hasFile:
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, k8s.ReasonPending, "no file to rank against the profile cutoff")
	case transcoded:
		// Ahead of the profile arms: a transcoded file is final, so it
		// meets the cutoff whether or not the profile resolves, and a
		// ProfileUnresolved here would only invite the upgrade the rule
		// forbids. The reason says why it is met.
		k8s.MarkTrue(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, rollup.ReasonTranscoded, "the file is transcoded, and a transcoded file is final")
	case profile == nil:
		if rollup.Transitioned(m.Status.Conditions, catalogv1alpha1.MovieConditionCutoffMet, metav1.ConditionFalse, "ProfileUnresolved") {
			r.warn(m, "ProfileUnresolved", "cutoff not evaluated: %s", profileProblem)
		}
		// The cutoff was NOT evaluated. Reporting the ordinary CutoffUnmet
		// here would be a lie with consequences: it reads as "this file is
		// below your cutoff, an upgrade is wanted", so a malformed or
		// missing profile silently parks the item in the search rotation
		// looking like a legitimate upgrade candidate. A distinct reason is
		// the right carrier rather than an Event, because this is a steady
		// state that persists on every reconcile until an operator fixes
		// the profile -- an Event would re-fire per item per reconcile --
		// and because the parse errors themselves are already reported
		// authoritatively on the QualityProfile object by the
		// qualityprofile controller. The item's job is only to stop
		// claiming a verdict it never reached.
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, "ProfileUnresolved", "cutoff not evaluated: %s", profileProblem)
	case wrongLanguage:
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, "WrongLanguage", "the file's audio lacks the profile's language")
	case missingAudio:
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, rollup.ReasonMissingAudio,
			"the file's audio %v lacks %v, which the profile wants in one release", audio, decision.MissingAudio(*profile, originalTag, audio))
	case offBitrate != "":
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, rollup.ReasonBitrateOutOfRange, "the file's %s", offBitrate)
	case undecodable != "":
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, rollup.ReasonUndecodableVideo, "the file's video is %s, which no GPU here decodes", undecodable)
	case truncated > 0:
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, rollup.ReasonTruncated,
			"the file ends %s before its chapters do and runs under the listed %d minutes: its download was cut short",
			truncated.Round(time.Second), m.Status.Metadata.RuntimeMinutes)
	case cutoffMet:
		k8s.MarkTrue(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, "CutoffMet", "file meets the profile cutoff")
	default:
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionCutoffMet, "CutoffUnmet", "file does not meet the profile cutoff")
	}

	if wrongLanguage {
		k8s.MarkTrue(m, &conditions, catalogv1alpha1.MovieConditionWrongLanguage, "WrongLanguage", "the file's audio %v lacks the profile's language", audio)
	} else {
		k8s.MarkFalse(m, &conditions, catalogv1alpha1.MovieConditionWrongLanguage, "LanguageOK", "no evidence the file's audio is wrong")
	}

	k8s.MarkReady(m, &conditions, metaReady && phase != catalogv1alpha1.MoviePhasePending, k8s.ReasonReconciled, "phase=%s", phase)
	statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)

	if conflicted, err := itemstatus.Apply(ctx, r.Client, m, catalogac.Movie(m.Name, m.Namespace).WithStatus(withEntries(ctx, statusAC, m))); err != nil || conflicted {
		return itemstatus.Requeue(conflicted), err
	}
	// After the apply, so a phase that never landed is never announced. The
	// first phase a Movie ever gets is not an edge worth an Event: the
	// ItemEvent above already said it was added.
	if m.Status.Phase != "" && m.Status.Phase != phase {
		r.normal(m, string(phase), "phase %s -> %s", m.Status.Phase, phase)
	}

	result := ctrl.Result{RequeueAfter: refreshIn}
	if m.Status.Metadata != nil && !available && !availableAt.IsZero() {
		if d := availableAt.Sub(now); d > 0 && d < refreshIn {
			result.RequeueAfter = d
		}
	}
	return result, nil
}

// resolveProfile fetches the QualityProfile this Movie is ranked against
// and reports, as a non-empty problem string, any reason it could not be
// resolved: no reference set, the reference does not resolve, or the
// profile exists but does not parse against the catalogue. Before task C13
// all three collapsed into a bare nil profile and a cutoffMet=false that
// was indistinguishable from a genuine "this file is below the cutoff" --
// see the CutoffMet condition's own comment for why that matters now.
//
// Only a non-NotFound API error is fatal; every other outcome degrades to
// (nil, problem, nil) so one bad profile cannot wedge the reconcile.
func (r *Reconciler) resolveProfile(ctx context.Context, m *catalogv1alpha1.Movie) (*quality.Profile, string, error) {
	if m.Spec.QualityProfileRef == "" {
		return nil, "spec.qualityProfileRef is empty", nil
	}
	var qp catalogv1alpha1.QualityProfile
	if err := r.Get(ctx, types.NamespacedName{Name: m.Spec.QualityProfileRef}, &qp); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Sprintf("qualityProfile %q not found", m.Spec.QualityProfileRef), nil
		}
		return nil, "", err
	}
	p, errs := quality.FromCRD(&qp, catalogue.LoadedCatalogue())
	if len(errs) > 0 {
		return nil, fmt.Sprintf("qualityProfile %q does not parse: %s", qp.Name, errors.Join(errs...)), nil
	}
	// The film's English dub, as the MAL-Dubs list knows it (pkg/dubs).
	p = decision.ForDub(p, dubs.From(ctx).Movie(m))
	return &p, "", nil
}

// reassertKnownStatus re-adds every field this manager owns besides
// ObservedGeneration/AddOptionsApplied/Conditions to statusAC, sourced from
// m's current (pre-reconcile) status. Used on the two early-return paths
// (QueueFull, RootFolderNotFound): both are transient failures -- a metadata
// publish hitting a full queue, or a RootFolder lookup that briefly 404s --
// and without this, PatchStatus's apply would omit every field it does not
// mention, releasing (zeroing) a healthy Movie's Phase/Available/
// AvailableAt/Path/HasFile/FileRef/FileQuality/FileFormatScore/CutoffMet/
// ActiveDownloadRef the next time either blip happens. This is the same
// apply-release mechanism as AddOptionsApplied's own fix above and the
// Series/Episode field-manager split, a third form of it in this
// reconciler: a healthy object sitting at Imported must not be reset to
// zero by a transient failure that never reaches the code recomputing those
// fields.
func reassertKnownStatus(statusAC *catalogac.MovieStatusApplyConfiguration, m *catalogv1alpha1.Movie) *catalogac.MovieStatusApplyConfiguration {
	if m.Status.Phase != "" {
		statusAC = statusAC.WithPhase(m.Status.Phase)
	}
	statusAC = statusAC.WithAvailable(m.Status.Available)
	if m.Status.AvailableAt != nil {
		statusAC = statusAC.WithAvailableAt(*m.Status.AvailableAt)
	}
	if m.Status.Path != "" {
		statusAC = statusAC.WithPath(m.Status.Path)
	}
	statusAC = statusAC.WithHasFile(m.Status.HasFile)
	if m.Status.FileRef != nil {
		statusAC = statusAC.WithFileRef(*m.Status.FileRef)
	}
	if m.Status.FileQuality != nil {
		statusAC = statusAC.WithFileQuality(*m.Status.FileQuality)
	}
	statusAC = statusAC.WithFileFormatScore(m.Status.FileFormatScore)
	statusAC = withFileFacts(statusAC, fileFacts{
		size: m.Status.FileSizeBytes, videoCodec: m.Status.FileVideoCodec, hdr: m.Status.FileHdr, audioLanguages: m.Status.FileAudioLanguages,
	})
	statusAC = statusAC.WithCutoffMet(m.Status.CutoffMet)
	if m.Status.ActiveDownloadRef != nil {
		statusAC = statusAC.WithActiveDownloadRef(*m.Status.ActiveDownloadRef)
	}
	if m.Status.Audio != nil {
		statusAC = statusAC.WithAudio(rollup.AudioStateAC(m.Status.Audio))
	}
	if m.Status.Classification != nil {
		statusAC = statusAC.WithClassification(classificationAC(m.Status.Classification))
	}
	return statusAC
}

// classificationAC renders a recorded classification for the status apply.
func classificationAC(c *catalogv1alpha1.MovieClassification) *catalogac.MovieClassificationApplyConfiguration {
	ac := catalogac.MovieClassification().WithAnime(c.Anime).WithAppliedAt(c.AppliedAt)
	if c.QualityProfileRef != "" {
		ac = ac.WithQualityProfileRef(c.QualityProfileRef)
	}
	return ac
}

// documentDue reports whether m's metadata document, which it has, is due
// a refresh at now, and how long until this pass is owed again for the
// document's sake: until it comes due, or, once it has, until a second ask
// is no longer a duplicate. It is due at the moment its wake lands
// (metadata.RefreshDue), not at the bare ttl: a pass inside the spread
// reads the document as the pass before it did.
func documentDue(m *catalogv1alpha1.Movie, now time.Time) (bool, time.Duration) {
	// The due moment is the film's own, whatever moment it is asked at:
	// its refresh state is read where it changes (metadata.DueAt), so the
	// wake a pass names does not move when the recent window closes.
	due := metadata.DueAt(commonv1.MediaKindMovie, m.Status.Metadata.RefreshedAt.Time, string(m.UID), func(at time.Time) (string, time.Time) {
		return movieRefreshStateAt(m.Status.Metadata, at)
	})
	return metadata.DocumentDueAt(due, now)
}

// movieRefreshStateAt derives the metadata.RefreshTTL state bucket from a
// Movie's own cached metadata, per pkg/metadata/refresh.go's bucket names
// (not docs/research/quality.md's unrelated 90-day Sonarr "Recent"
// episode-monitor window): the film's refresh state at a moment, and the
// moment it next changes by the clock alone (zero: never): a released film
// is "recent" until ReleasedRecentWindow after its latest release date.
func movieRefreshStateAt(meta *catalogv1alpha1.MovieMetadata, at time.Time) (string, time.Time) {
	switch meta.Status {
	case catalogv1alpha1.MovieReleaseStatusTBA, catalogv1alpha1.MovieReleaseStatusAnnounced:
		return metadata.RefreshStateAnnounced, time.Time{}
	case catalogv1alpha1.MovieReleaseStatusInCinemas:
		return metadata.RefreshStateInCinemas, time.Time{}
	default: // released
		latest := latestReleaseDate(meta)
		if !latest.IsZero() && at.Sub(latest) < ReleasedRecentWindow {
			return metadata.RefreshStateReleasedRecent, latest.Add(ReleasedRecentWindow)
		}
		return metadata.RefreshStateReleasedOld, time.Time{}
	}
}

func latestReleaseDate(meta *catalogv1alpha1.MovieMetadata) time.Time {
	var latest time.Time
	if meta.DigitalRelease != nil && meta.DigitalRelease.After(latest) {
		latest = meta.DigitalRelease.Time
	}
	if meta.PhysicalRelease != nil && meta.PhysicalRelease.After(latest) {
		latest = meta.PhysicalRelease.Time
	}
	return latest
}
