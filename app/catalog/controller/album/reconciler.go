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

package album

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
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
	"github.com/mediactl/clustarr/app/catalog/controller/artist"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/catalog/controller/itemstatus"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/naming"
	"github.com/mediactl/clustarr/pkg/naming/catalogctx"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

// conditionQueueFull mirrors series.conditionQueueFull's name and semantics;
// album_types.go declares no AlbumConditionQueueFull constant of its own
// (unlike Album's Ready/MetadataReady/Invalid, which it does declare), so
// this is a local, package-scoped equivalent rather than an invented API
// constant.
const conditionQueueFull = "QueueFull"

// conditionTracksSynced is likewise a local, non-API condition type: album's
// own status.tracks has no dedicated CRD condition of its own (Invalid
// covers only the >200-tracks case), so this reconciler reports the
// track-listing RPC's own success/failure the same way series reports
// conditionQueueFull -- a real signal, just not one album_types.go names.
const conditionTracksSynced = "TracksSynced"

const (
	// albumByQualityProfileIndexKey indexes Album by its OWN
	// spec.qualityProfileRef override (nil/empty excluded); mapQualityProfile
	// reaches the Albums inheriting a profile through their Artist instead.
	albumByQualityProfileIndexKey = ".spec.qualityProfileRef"
)

// metadataSyncRPCTimeout bounds one track-listing RPC on a cache miss (loop
// spec §3.12): the loop's workers are shared by every file and item, so a
// slow gateway costs one worker 10 s, not 30.
const metadataSyncRPCTimeout = 10 * time.Second

// bus is the subset of events.Bus this reconciler actually calls: Publish
// for the metadata-staleness task and Request for the track-listing RPC.
// Mirrors series.bus/artist.bus's own narrowing rationale.
type bus interface {
	events.Publisher
	Request(ctx context.Context, subject string, in, out any) error
}

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=artists,verbs=get;list;watch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=rootfolders,verbs=get
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=qualityprofiles,verbs=get;list;watch
// The Recorder is a k8s.io/client-go/tools/events.EventRecorder, handed in by
// mgr.GetEventRecorder, and it writes events.k8s.io/v1 -- so events.k8s.io is
// the group to grant and the core group is not; see series/reconciler.go's
// identical marker for the occasion this repo learned it.
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconciler reconciles an Album: metadata staleness (publishing its own
// MetadataTask, exactly like Movie/Series/Artist -- Album is a first-class
// metadata target, not a fan-out child like Episode), path (via the owning
// Artist's own resolved path), the track-listing RPC sync, the
// file/download rollup from its MediaFiles (the remediation loop wakes it
// when one's rollup inputs move, loop spec §3.12) and Downloads, and its
// phase and cutoffReason through rollup.LeafPhase (2026-11-10 design D4,
// D6). It records a Kubernetes Event on every phase edge and on the edge
// into each transient failure (rollup.Reporter, design D14). See this
// package's doc.go for the full field-manager and track-listing
// rationale.
type Reconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder k8sevents.EventRecorder
	Bus      bus

	// Releases caches the track-listing RPC's result (loop spec §3.12). Nil
	// builds a private cache of DefaultReleaseCacheSize on first use.
	Releases     *ReleaseCache
	releasesOnce sync.Once

	// OnReconcile is a test-only hook, called at the top of every
	// ReconcileItem. It is nil-checked so production callers never need to
	// set it.
	OnReconcile func()
}

func (r *Reconciler) releaseCache() *ReleaseCache {
	r.releasesOnce.Do(func() {
		if r.Releases == nil {
			r.Releases = NewReleaseCache(DefaultReleaseCacheSize)
		}
	})
	return r.Releases
}

// RegisterIndexes registers the field indexes ReconcileItem's Lists and the
// watches' map functions read. The remediation loop calls it once
// (remediation.RegisterIndexes, loop spec §3.16); a test that drives
// ReconcileItem against a bare cache calls it, and mfindex.Register for the
// MediaFiles, which the loop registers.
func RegisterIndexes(ctx context.Context, idx client.FieldIndexer) error {
	return idx.IndexField(ctx, &catalogv1alpha1.Album{}, albumByQualityProfileIndexKey,
		func(o client.Object) []string {
			alb, ok := o.(*catalogv1alpha1.Album)
			if !ok || alb.Spec.QualityProfileRef == nil || *alb.Spec.QualityProfileRef == "" {
				return nil
			}
			return []string{*alb.Spec.QualityProfileRef}
		})
}

// Watches is the Album's item path on the remediation loop (loop spec §3.12;
// S5, S9, S10): every watch that wakes an Album except its files', which the
// loop's file signature (S1') wakes it for.
//
// The QualityProfile watch (mapQualityProfile) reaches every Album ranked
// against the edited profile: those that name it through their own
// spec.qualityProfileRef override, and those that inherit it from an Artist
// that names it. The Artist watch (mapArtist) covers the other way an
// inherited profile changes -- the Artist pointing spec.qualityProfileRef
// elsewhere -- along with every other Artist spec edit this reconciler reads
// (its metadata profile's releaseStatuses, which decide the release
// selection). Both second hops read an Artist's Albums through the (Album,
// spec.artistRef) index the artist controller registers
// (artist.AlbumByArtistRefIndex; registering it here too would be a hard
// "indexer conflict" at startup), without copies, since the loop's start
// waits on every item map function. Until 2026-11-17 both filtered a
// namespaced List of every Album in Go: with the Albums held as compressed
// rows that is a decode of each one per Artist and per profile (talos:
// 6,876 Albums, 157 Artists).
func (r *Reconciler) Watches() []rollup.Watch {
	return []rollup.Watch{
		{Object: &catalogv1alpha1.Album{}, Map: rollup.Self, Predicates: []predicate.Predicate{albumPredicate()}, SkipInitial: r.idleAtStart, IdleWake: r.idleWake},
		{Object: &catalogv1alpha1.QualityProfile{}, Map: r.mapQualityProfile, Predicates: []predicate.Predicate{k8s.GenerationChanged()}},
		{Object: &catalogv1alpha1.Artist{}, Map: r.mapArtist, Predicates: []predicate.Predicate{k8s.GenerationChanged()}},
	}
}

var _ rollup.Item = (*Reconciler)(nil)

// idleAtStart is the Album watch's SkipInitial (2026-11-10 design D14, the
// Episode's of 2026-10-28): an Album whose pass at a manager's start would
// change nothing -- unmonitored, or imported, with its metadata fresh and
// nothing in flight (rollup.LeafIdleAtStart) -- is left to its watches.
func (r *Reconciler) idleAtStart(ctx context.Context, o client.Object) bool {
	alb, ok := o.(*catalogv1alpha1.Album)
	if !ok {
		return false
	}
	monitored, err := itemread.Monitored(ctx, r.Client, alb)
	if err != nil {
		return false
	}
	return rollup.LeafIdleAtStart(IdleInputs(alb, monitored, itempass.Now(ctx)))
}

// idleWake is the Album watch's IdleWake: an Album left out of a manager's
// start is still woken when its document comes due (RefreshIn).
func (r *Reconciler) idleWake(ctx context.Context, o client.Object) time.Duration {
	alb, ok := o.(*catalogv1alpha1.Album)
	if !ok {
		return 0
	}
	return RefreshIn(alb, itempass.Now(ctx))
}

func (r *Reconciler) reporter() rollup.Reporter { return rollup.Reporter{Recorder: r.Recorder} }

// albumPredicate wakes this controller on a spec change (GenerationChanged,
// e.g. a user editing spec.monitored or pinning spec.releaseID), on the
// metadata gateway's own write (StatusFieldChanged scoped to
// status.metadata.refreshedAt), or on the grab path's status.pendingGrab --
// the same self-loop-avoidance shape as the Movie/Series/Book predicates.
func albumPredicate() predicate.Predicate {
	return k8s.Or(
		k8s.GenerationChanged(),
		// An annotation-only change bumps no generation.
		k8s.DeadLetteredAnnotationChanged(),
		k8s.StatusFieldChanged(func(o client.Object) metav1.Time {
			alb, ok := o.(*catalogv1alpha1.Album)
			if !ok || alb.Status.Metadata == nil {
				return metav1.Time{}
			}
			return alb.Status.Metadata.RefreshedAt
		}),
		// The grab path's status.pendingGrab write bumps no generation and
		// touches no metadata, so without this arm Phase=Delayed would not
		// appear until something else woke the Album. grabAt changes
		// whenever the pending grab is set, rescheduled or cleared.
		k8s.StatusFieldChanged(func(o client.Object) metav1.Time {
			alb, ok := o.(*catalogv1alpha1.Album)
			if !ok || alb.Status.PendingGrab == nil {
				return metav1.Time{}
			}
			return alb.Status.PendingGrab.GrabAt
		}),
	)
}

// activeDownload is the grab entry status.activeDownloadRef names (ruling
// R-5, ADR-0019 §6.11): the oldest non-terminal entry of the Album's own
// status.downloads -- this pass's, when a stage decided them.
func activeDownload(ctx context.Context, alb *catalogv1alpha1.Album) *catalogv1alpha1.DownloadEntry {
	return rollup.ActiveEntry(itempass.Downloads(itempass.From(ctx), alb.Status.Downloads), nil)
}

// mapQualityProfile is the reverse direction from an edited QualityProfile
// to every Album ranked against it: those naming it through their own
// spec.qualityProfileRef override (albumByQualityProfileIndexKey), and those
// without an override whose Artist names it -- AlbumSpec.QualityProfileRef
// "overrides the Artist's QualityProfile", so an Album with an override of
// its own is ranked against that, whatever its Artist names. QualityProfile
// is CLUSTER-scoped while Album and Artist are namespaced, so neither List
// carries client.InNamespace, the same shape as episode.mapQualityProfile's
// own first hop.
func (r *Reconciler) mapQualityProfile(ctx context.Context, o client.Object) []reconcile.Request {
	qp, ok := o.(*catalogv1alpha1.QualityProfile)
	if !ok {
		return nil
	}
	seen := map[types.NamespacedName]bool{}
	var reqs []reconcile.Request
	add := func(alb *catalogv1alpha1.Album) {
		key := types.NamespacedName{Namespace: alb.Namespace, Name: alb.Name}
		if !seen[key] {
			seen[key] = true
			reqs = append(reqs, reconcile.Request{NamespacedName: key})
		}
	}

	var overriding catalogv1alpha1.AlbumList
	if err := r.List(ctx, &overriding, client.MatchingFields{albumByQualityProfileIndexKey: qp.Name}, client.UnsafeDisableDeepCopy); err == nil {
		for i := range overriding.Items {
			add(&overriding.Items[i])
		}
	}

	var artists catalogv1alpha1.ArtistList
	if err := r.List(ctx, &artists, client.UnsafeDisableDeepCopy); err != nil {
		return reqs
	}
	for _, a := range artists.Items {
		if a.Spec.QualityProfileRef != qp.Name {
			continue
		}
		albums := r.albumsOf(ctx, &a)
		for i := range albums {
			if ptr.Deref(albums[i].Spec.QualityProfileRef, "") == "" {
				add(&albums[i])
			}
		}
	}
	return reqs
}

// mapArtist wakes every Album of an Artist whose spec changed: an Album
// inherits its quality profile from the Artist when it has no override, and
// always takes its release selection's accepted statuses from the Artist's
// metadata profile.
func (r *Reconciler) mapArtist(ctx context.Context, o client.Object) []reconcile.Request {
	a, ok := o.(*catalogv1alpha1.Artist)
	if !ok {
		return nil
	}
	albums := r.albumsOf(ctx, a)
	reqs := make([]reconcile.Request, 0, len(albums))
	for i := range albums {
		reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: albums[i].Namespace, Name: albums[i].Name}})
	}
	return reqs
}

// albumsOf lists a's Albums through the artist controller's (Album,
// spec.artistRef) index, without copies -- see Watches.
func (r *Reconciler) albumsOf(ctx context.Context, a *catalogv1alpha1.Artist) []catalogv1alpha1.Album {
	var albums catalogv1alpha1.AlbumList
	if err := r.List(ctx, &albums, client.InNamespace(a.Namespace),
		client.MatchingFields{artist.AlbumByArtistRefIndex: a.Name}, client.UnsafeDisableDeepCopy); err != nil {
		return nil
	}
	return albums.Items
}

// ReconcileItem is the Album's item path on the remediation loop (loop spec
// §3.12); it keeps the §8.8 skeleton: get, split on deletion, ensure the
// finalizer WITHOUT an early return, then reconcileNormal.
func (r *Reconciler) ReconcileItem(ctx context.Context, nn types.NamespacedName) (ctrl.Result, error) {
	ctx, span := tracing.Start(ctx, "album.Reconcile")
	defer span.End()
	if r.OnReconcile != nil {
		r.OnReconcile()
	}
	var alb catalogv1alpha1.Album
	if err := itempass.Read(ctx, r.Client, nn, &alb); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if k8s.IsDeleting(&alb) {
		return r.reconcileDelete(ctx, &alb)
	}
	name, err := k8s.FinalizerFor(&alb, r.Scheme)
	if err != nil {
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	if _, err := k8s.EnsureFinalizer(ctx, r.Client, &alb, name); err != nil {
		return ctrl.Result{}, err
	}
	return r.reconcileNormal(ctx, &alb)
}

func (r *Reconciler) reconcileDelete(ctx context.Context, alb *catalogv1alpha1.Album) (ctrl.Result, error) {
	// The grabs go first (ADR-0019 §6.8): while the downloads stage moves
	// every entry to Removing, the pass applies its contribution over the
	// stored status -- the complete declaration, so nothing is released --
	// and the Album's own finalizer waits for FinalizerTransfers.
	if itempass.HasContribution(itempass.From(ctx)) {
		statusAC := reassertKnownStatus(catalogac.AlbumStatus().WithObservedGeneration(alb.Status.ObservedGeneration), alb)
		statusAC = statusAC.WithConditions(k8s.ConditionACs(alb.Status.Conditions)...)
		// A deleting item keeps its ask for its document as it stands: an
		// apply that released it would move the version under the finalizer's
		// removal.
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(alb.Status.MetadataDispatch)
		if conflicted, err := itemstatus.Apply(ctx, r.Client, alb, catalogac.Album(alb.Name, alb.Namespace).WithStatus(withEntries(ctx, statusAC, alb))); err != nil || conflicted {
			return itemstatus.Requeue(conflicted), err
		}
	}
	if controllerutil.ContainsFinalizer(alb, catalogv1alpha1.FinalizerTransfers) {
		return ctrl.Result{}, nil
	}
	name, err := k8s.FinalizerFor(alb, r.Scheme)
	if err != nil {
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	// The deleted event goes out before the finalizer comes off, so a failed
	// removal re-announces it under the same envelope id rather than losing
	// it; an object that never held the finalizer never reaches here.
	if controllerutil.ContainsFinalizer(alb, name) {
		r.publishItem(ctx, alb, events.ActionDeleted, itempass.Now(ctx))
	}
	if _, err := k8s.RemoveFinalizer(ctx, r.Client, alb, name); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// reconcileNormal: metadata staleness first (own MetadataTask, movie/series/
// artist shape), then the owning Artist and its RootFolder for path
// (series shape, one hop further), then the track-listing RPC sync and the
// file/download rollup (episode shape) last -- an RPC or lookup failure in
// either of those last two surfaces on a condition without blocking the
// rest of this same status patch, per §8.1's ordering.
func (r *Reconciler) reconcileNormal(ctx context.Context, alb *catalogv1alpha1.Album) (ctrl.Result, error) {
	now := itempass.Now(ctx)
	// The Album's own flag, and its Artist's once design W1.3 lands in
	// itemread.Monitored (D3).
	monitored, err := itemread.Monitored(ctx, r.Client, alb)
	if err != nil {
		return ctrl.Result{}, err
	}
	// Ready, MetadataReady, QueueFull, TracksSynced, Invalid and DeadLettered
	// are the Album's conditions; a condition the 2026-11-10 design (D4)
	// retired on the leaves is dropped from an Album still carrying one.
	conditions := rollup.DropRetiredLeafConditions(alb.Status.Conditions)
	// The DLQ projector's clustarr.io/dead-lettered annotation becomes the
	// DeadLettered condition here, on the one slice every status apply below
	// declares -- early returns included -- so no apply releases it.
	k8s.MarkDeadLettered(alb, &conditions)

	// Announced before any apply, because the first apply records
	// observedGeneration and so consumes the edge (rollup.ItemAction).
	if action := rollup.ItemAction(alb.Generation, alb.Status.ObservedGeneration, alb.Status.ObservedGeneration != 0); action != "" {
		r.publishItem(ctx, alb, action, now)
	}

	statusAC := catalogac.AlbumStatus().WithObservedGeneration(alb.Generation)

	// A stale document is refreshed and the Album reads Pending meanwhile; a
	// recent one the gateway wrote before it learned a field is refreshed
	// once, at once, and the Album stays ready meanwhile (MetadataStale).
	stale, outdated := MetadataStale(alb, now)
	metaReady := !stale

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
		in := metadatainputs.For(alb)
		ask := metadatainputs.PlanAsk(alb.Status.MetadataDispatch, metadatainputs.Hash(in), now)
		dispatch, askIn = alb.Status.MetadataDispatch, ask.In
		// What the pass's applies carry of the ask from here: the one on
		// record, until this pass makes its own (an early return keeps it).
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(dispatch)
		if seq := ask.Dispatch.Seq; ask.Publish && itempass.Admit(itempass.From(ctx), metadatainputs.Durable, seq) {
			subject, env, err := metadatainputs.Task(alb, in, events.PriorityNormal, now)
			if err != nil {
				return ctrl.Result{}, err
			}
			_, pubErr := r.Bus.Publish(ctx, subject, env)
			if pubErr != nil {
				if errors.Is(pubErr, events.ErrQueueFull) {
					r.reporter().WarnEdge(alb, alb.Status.Conditions, conditionQueueFull, metav1.ConditionTrue, "QueueFull", "metadata work queue is full; retrying the refresh in a minute")
					k8s.MarkTrue(alb, &conditions, conditionQueueFull, "QueueFull", "metadata work queue is full")
					statusAC = reassertKnownStatus(statusAC, alb)
					statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
					if conflicted, err := itemstatus.Apply(ctx, r.Client, alb, catalogac.Album(alb.Name, alb.Namespace).WithStatus(withEntries(ctx, statusAC, alb))); err != nil || conflicted {
						return itemstatus.Requeue(conflicted), err
					}
					return ctrl.Result{RequeueAfter: time.Minute}, nil
				}
				return ctrl.Result{}, pubErr
			}
			itempass.Published(itempass.From(ctx), metadatainputs.Durable, seq)
			k8s.MarkFalse(alb, &conditions, conditionQueueFull, "Published", "metadata task published")
			dispatch = ask.Dispatch
		}
		// The ask stands on every apply of this pass from here; a document
		// that has landed leaves none to send, which releases the block --
		// on an early return too.
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(dispatch)
		// An outdated document is still a fresh one: the condition stays
		// True while the once-only refresh is in flight (Movie's and Series'
		// "Upgrading"), as metaReady above already reads it, so the Album
		// never drops out of Ready for a schema bump.
		if outdated {
			k8s.MarkTrue(alb, &conditions, catalogv1alpha1.AlbumConditionMetadataReady, "Upgrading",
				"metadata schema %d is older than %d; refreshing once", alb.Status.Metadata.SchemaVersion, pkgmetadata.SchemaVersion(commonv1.MediaKindAlbum))
		} else {
			k8s.MarkFalse(alb, &conditions, catalogv1alpha1.AlbumConditionMetadataReady, "Refreshing", "metadata refresh requested")
		}
	} else {
		k8s.MarkTrue(alb, &conditions, catalogv1alpha1.AlbumConditionMetadataReady, k8s.ReasonReconciled, "metadata is fresh")
	}

	var artistObj catalogv1alpha1.Artist
	if err := r.Get(ctx, types.NamespacedName{Namespace: alb.Namespace, Name: alb.Spec.ArtistRef}, &artistObj); err != nil {
		if apierrors.IsNotFound(err) {
			r.reporter().WarnEdge(alb, alb.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, "ArtistNotFound", "artist %q not found", alb.Spec.ArtistRef)
			k8s.MarkFalse(alb, &conditions, k8s.ConditionReady, "ArtistNotFound", "artist %q not found", alb.Spec.ArtistRef)
			statusAC = reassertKnownStatus(statusAC, alb)
			statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
			if conflicted, perr := itemstatus.Apply(ctx, r.Client, alb, catalogac.Album(alb.Name, alb.Namespace).WithStatus(withEntries(ctx, statusAC, alb))); perr != nil || conflicted {
				return itemstatus.Requeue(conflicted), perr
			}
			return ctrl.Result{RequeueAfter: time.Minute}, nil
		}
		return ctrl.Result{}, err
	}

	if alb.Status.Metadata != nil && artistObj.Status.Metadata != nil && artistObj.Status.Path != "" {
		var rf catalogv1alpha1.RootFolder
		if err := r.Get(ctx, types.NamespacedName{Namespace: alb.Namespace, Name: artistObj.Spec.RootFolderRef}, &rf); err != nil {
			if apierrors.IsNotFound(err) {
				r.reporter().WarnEdge(alb, alb.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, "RootFolderNotFound", "rootFolder %q not found", artistObj.Spec.RootFolderRef)
				k8s.MarkFalse(alb, &conditions, k8s.ConditionReady, "RootFolderNotFound", "rootFolder %q not found", artistObj.Spec.RootFolderRef)
				statusAC = reassertKnownStatus(statusAC, alb)
				statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
				if conflicted, perr := itemstatus.Apply(ctx, r.Client, alb, catalogac.Album(alb.Name, alb.Namespace).WithStatus(withEntries(ctx, statusAC, alb))); perr != nil || conflicted {
					return itemstatus.Requeue(conflicted), perr
				}
				return ctrl.Result{RequeueAfter: time.Minute}, nil
			}
			return ctrl.Result{}, err
		}

		nctx := naming.Context{
			Kind:       commonv1.MediaKindAlbum,
			ArtistName: artistObj.Status.Metadata.Name,
			ArtistMbID: artistObj.Spec.MusicBrainzID,
			AlbumTitle: alb.Status.Metadata.Title,
			AlbumMbID:  alb.Spec.ReleaseGroupID,
			Year:       ReleaseYear(alb.Status.Metadata.ReleaseDate),
		}
		pth, err := Path(&rf, &artistObj, nctx)
		if err != nil {
			// The folder rule cannot render the title it knows (one of only
			// dots, or nothing once sanitized; catalogctx.AlbumFolder): the
			// steady state is kept and the problem reported on Ready, as a
			// missing RootFolder is, never an error that would back the item
			// off for good; the next metadata refresh or spec edit renders
			// it again.
			r.reporter().WarnEdge(alb, alb.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, catalogctx.ReasonFolderUnrenderable, "no folder under rootFolder %q: %v", artistObj.Spec.RootFolderRef, err)
			k8s.MarkFalse(alb, &conditions, k8s.ConditionReady, catalogctx.ReasonFolderUnrenderable, "no folder under rootFolder %q: %v", artistObj.Spec.RootFolderRef, err)
			statusAC = reassertKnownStatus(statusAC, alb)
			statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
			if conflicted, perr := itemstatus.Apply(ctx, r.Client, alb, catalogac.Album(alb.Name, alb.Namespace).WithStatus(withEntries(ctx, statusAC, alb))); perr != nil || conflicted {
				return itemstatus.Requeue(conflicted), perr
			}
			return ctrl.Result{RequeueAfter: time.Minute}, nil
		}
		statusAC = statusAC.WithPath(pth)
	}

	// Every MediaFile of this Album, whole-album and per-track alike: the
	// per-track ones (spec.mediaRef.track) decide which release has the
	// most files and fill status.tracks[].fileRef; all of them feed the
	// whole-album rollup below.
	var mfList catalogv1alpha1.MediaFileList
	if err := r.List(ctx, &mfList, client.InNamespace(alb.Namespace), client.MatchingFields{mfindex.Item: mfindex.ItemKey(commonv1.MediaKindAlbum, alb.Name)}); err != nil {
		return ctrl.Result{}, err
	}
	files := FilesByRecording(mfList.Items)

	// Track-listing RPC sync and release selection (per §8.1's ordering): a
	// failure surfaces on conditionTracksSynced without blocking the patch.
	ts := r.syncTracks(ctx, alb, artistObj.Spec.MusicBrainzID, artistObj.Spec.MetadataProfile, files)
	tracksSynced := false
	switch {
	case rollup.KeptOverFailure("Album", alb.Status.Conditions, conditionTracksSynced, ts.err):
		// No agent answered: TracksSynced stays as stored, Ready reads it,
		// and the pass asks again at its retry (ts.retryAt).
		tracksSynced = k8s.IsConditionTrue(alb.Status.Conditions, conditionTracksSynced)
	case ts.err != nil:
		reason := events.ClassifyRequestError(ts.err).Reason()
		r.reporter().WarnEdge(alb, alb.Status.Conditions, conditionTracksSynced, metav1.ConditionFalse, reason, "track listing RPC failed: %s", ts.err.Error())
		k8s.MarkFalse(alb, &conditions, conditionTracksSynced, reason, "track listing RPC failed: %s", ts.err.Error())
	case ts.selection == SelectionPinnedReleaseMissing:
		r.reporter().WarnEdge(alb, alb.Status.Conditions, conditionTracksSynced, metav1.ConditionFalse, string(ts.selection),
			"spec.releaseID %q is not a release of this group, and spec.anyReleaseOk is false", ptr.Deref(alb.Spec.ReleaseID, ""))
		k8s.MarkFalse(alb, &conditions, conditionTracksSynced, string(ts.selection),
			"spec.releaseID %q is not a release of this group, and spec.anyReleaseOk is false", ptr.Deref(alb.Spec.ReleaseID, ""))
	case ts.selection == SelectionNoAcceptedRelease:
		r.reporter().WarnEdge(alb, alb.Status.Conditions, conditionTracksSynced, metav1.ConditionFalse, string(ts.selection),
			"no release of this group has tracks and a status the artist's metadata profile accepts (releaseStatuses %v)",
			artistObj.Spec.MetadataProfile.ReleaseStatuses)
		k8s.MarkFalse(alb, &conditions, conditionTracksSynced, string(ts.selection),
			"no release of this group has tracks and a status the artist's metadata profile accepts (releaseStatuses %v)",
			artistObj.Spec.MetadataProfile.ReleaseStatuses)
	case ts.selected == "":
		tracksSynced = true
		k8s.MarkTrue(alb, &conditions, conditionTracksSynced, string(ts.selection), "the release group lists no releases yet")
	default:
		tracksSynced = true
		k8s.MarkTrue(alb, &conditions, conditionTracksSynced, string(ts.selection), "tracks taken from release %s", ts.selected)
	}
	if ts.truncated {
		r.reporter().WarnEdge(alb, alb.Status.Conditions, catalogv1alpha1.AlbumConditionInvalid, metav1.ConditionTrue, "TooManyTracks", "the selected release has more than %d tracks", maxTracks)
		k8s.MarkTrue(alb, &conditions, catalogv1alpha1.AlbumConditionInvalid, "TooManyTracks", "the selected release has more than %d tracks", maxTracks)
	} else {
		k8s.MarkFalse(alb, &conditions, catalogv1alpha1.AlbumConditionInvalid, k8s.ReasonReconciled, "track count within limits")
	}
	statusAC = statusAC.WithTracks(ts.tracks...)
	statusAC = statusAC.WithTrackFileCount(countTracksWithFile(ts.tracks))
	// The Tracks print column (design §4.3), "" while no release is selected.
	if summary := TrackSummary(ts.tracks); summary != "" {
		statusAC = statusAC.WithTrackSummary(summary)
	}
	if md := selectedReleaseAC(alb, ts.selected); md != nil {
		statusAC = statusAC.WithMetadata(md)
	}

	// File/download rollup (last step): phase, quality and cutoff from every
	// file of the album, its lowest quality deciding (FileState, Lidarr's
	// CutoffSpecification).
	profile, profileProblem, err := r.resolveProfile(ctx, alb, &artistObj)
	if err != nil {
		return ctrl.Result{}, err
	}
	if profileProblem != "" {
		logging.FromContext(ctx).Warn("quality profile unresolved; cutoff not evaluated",
			"album", alb.Name, "namespace", alb.Namespace, "artistRef", alb.Spec.ArtistRef, "problem", profileProblem)
	}
	hasFile, fileQuality, fileFormatScore, fileCutoffMet := FileState(mfList.Items, profile)
	// Announced before the apply that records the new track fileRefs, so a
	// failed apply re-announces the same edges under the same envelope ids
	// (rollup.MediaFileEvent) rather than losing them.
	for _, e := range TrackFileTransitions(alb.Status.Tracks, ts.tracks, mfList.Items) {
		r.publishFile(ctx, alb, e.Action, e.File, e.MediaFile, now)
	}

	dl := activeDownload(ctx, alb)
	overlayPhase, active := rollup.LeafOverlay(dl)

	// Lidarr's TracksWithoutFiles clause (design D6): a track of the
	// selected release without a file holds the album below its cutoff
	// whatever its files' quality, so it is searched again.
	in := PhaseInputs(alb, monitored, metaReady, hasFile, fileCutoffMet, profile != nil, TracksMissing(ts.tracks), now)
	phase, reason := rollup.LeafPhase(in)
	if overlayPhase != "" {
		phase = overlayPhase
	}
	cutoffMet := rollup.LeafCutoffMet(in)
	// On the edge into an unresolved profile, never while it persists: the
	// parse errors are reported authoritatively on the QualityProfile, and
	// the cutoffReason carries the steady state (Movie's rule).
	if reason == commonv1.CutoffReasonProfileUnresolved && alb.Status.CutoffReason != reason {
		r.reporter().Warn(alb, commonv1.CutoffReasonProfileUnresolved, "cutoff not evaluated: %s", profileProblem)
	}
	statusAC = statusAC.WithPhase(phase)
	statusAC = statusAC.WithCutoffReason(reason)
	statusAC = statusAC.WithHasFile(hasFile)
	statusAC = statusAC.WithCutoffMet(cutoffMet)
	statusAC = statusAC.WithFileFormatScore(fileFormatScore)
	if fileQuality != nil {
		statusAC = statusAC.WithFileQuality(*fileQuality)
	}
	if active {
		statusAC = statusAC.WithActiveDownloadRef(dl.ID)
	}
	// With no Download still working on this item, WithActiveDownloadRef is
	// deliberately not called: omitting a field this manager owns releases
	// it under SSA, and since R-5 this manager is its only owner, so the
	// release removes it.

	k8s.MarkReady(alb, &conditions, metaReady && tracksSynced, k8s.ReasonReconciled, "phase=%s", phase)
	statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)

	if conflicted, err := itemstatus.Apply(ctx, r.Client, alb, catalogac.Album(alb.Name, alb.Namespace).WithStatus(withEntries(ctx, statusAC, alb))); err != nil || conflicted {
		return itemstatus.Requeue(conflicted), err
	}
	// After the apply, so a phase that never landed is never announced.
	r.reporter().PhaseEdge(alb, string(alb.Status.Phase), string(phase))

	// Owed again when the document comes due (RefreshIn), and sooner for a
	// track listing that failed.
	// Owed again for the document's sake when it comes due, or, while a
	// refresh is asked for, at that ask's retry (an outdated document is
	// ready meanwhile: the sooner of the two).
	res := ctrl.Result{RequeueAfter: RefreshIn(alb, now)}
	if stale {
		res.RequeueAfter = askIn
	} else if outdated {
		res.RequeueAfter = min(res.RequeueAfter, askIn)
	}
	if ts.err != nil {
		res.RequeueAfter = min(res.RequeueAfter, max(ts.retryAt.Sub(now), time.Second))
	}
	// And on its release, when it turns Wanted (itemread.ReleaseIn).
	if in := itemread.ReleaseIn(alb, now); in > 0 {
		res.RequeueAfter = min(res.RequeueAfter, in)
	}
	return res, nil
}

// reassertKnownStatus re-adds every field this manager owns besides
// ObservedGeneration/Conditions to statusAC, sourced from alb's current
// (pre-reconcile) status. Used on the three early-return paths (QueueFull,
// ArtistNotFound, RootFolderNotFound): all three are transient failures,
// and without this, PatchStatus's apply would omit every field it does not
// mention, releasing (zeroing) a healthy Album's Tracks/Phase/Path/
// TrackFileCount/Quality/FormatScore/CutoffMet/ActiveDownloadRef and
// status.metadata.selectedReleaseID the next time any of them blips. Mirrors series.reassertKnownStatus, with one
// addition: Tracks is a list whose generated WithTracks APPENDS (CLAUDE.md's
// reassertKnownStatus exception, the same shape as MediaFileStatus's
// Conditions/Sidecars), so this seeds the AC's Tracks field exactly once
// here, from alb's existing status.tracks -- the happy path in
// reconcileNormal never calls both reassertKnownStatus and its own
// WithTracks on the same statusAC, so no apply ever calls WithTracks twice.
func reassertKnownStatus(statusAC *catalogac.AlbumStatusApplyConfiguration, alb *catalogv1alpha1.Album) *catalogac.AlbumStatusApplyConfiguration {
	if len(alb.Status.Tracks) > 0 {
		tracks := make([]*catalogac.TrackApplyConfiguration, 0, len(alb.Status.Tracks))
		for _, tr := range alb.Status.Tracks {
			tc := catalogac.Track().
				WithRecordingID(tr.RecordingID).
				WithMedium(tr.Medium).
				WithNumber(tr.Number).
				WithAbsoluteNumber(tr.AbsoluteNumber).
				WithTitle(tr.Title).
				WithDurationMs(tr.DurationMs)
			// explicit is claimed only when set: BuildTracks never sets it, and a
			// kept listing that claimed false where a synced one claims nothing
			// moved the catalog manager's fields -- a write on every kept pass.
			if tr.Explicit {
				tc = tc.WithExplicit(true)
			}
			if tr.FileRef != nil {
				tc = tc.WithFileRef(*tr.FileRef)
			}
			tracks = append(tracks, tc)
		}
		statusAC = statusAC.WithTracks(tracks...)
	}
	if alb.Status.Phase != "" {
		statusAC = statusAC.WithPhase(alb.Status.Phase)
	}
	if alb.Status.CutoffReason != "" {
		statusAC = statusAC.WithCutoffReason(alb.Status.CutoffReason)
	}
	if alb.Status.Path != "" {
		statusAC = statusAC.WithPath(alb.Status.Path)
	}
	statusAC = statusAC.WithHasFile(alb.Status.HasFile)
	statusAC = statusAC.WithTrackFileCount(alb.Status.TrackFileCount)
	if alb.Status.TrackSummary != "" {
		statusAC = statusAC.WithTrackSummary(alb.Status.TrackSummary)
	}
	if alb.Status.FileQuality != nil {
		statusAC = statusAC.WithFileQuality(*alb.Status.FileQuality)
	}
	statusAC = statusAC.WithFileFormatScore(alb.Status.FileFormatScore)
	statusAC = statusAC.WithCutoffMet(alb.Status.CutoffMet)
	if alb.Status.ActiveDownloadRef != nil {
		statusAC = statusAC.WithActiveDownloadRef(*alb.Status.ActiveDownloadRef)
	}
	if alb.Status.Metadata != nil {
		if md := selectedReleaseAC(alb, alb.Status.Metadata.SelectedReleaseID); md != nil {
			statusAC = statusAC.WithMetadata(md)
		}
	}
	return statusAC
}

// selectedReleaseAC is this reconciler's one leaf inside status.metadata:
// selectedReleaseID, "the release the tracks were taken from". Everything
// else in status.metadata is the metadata gateway's
// (k8s.ManagerCatalogMetadata); server-side apply tracks ownership per
// leaf, so the two managers share the struct without either releasing the
// other's fields. Only this reconciler can decide the value -- it is the
// one that selects the release, from the files it watches -- so it is the
// writer, under k8s.ManagerCatalog like the rest of its status.
//
// It is sent only once the gateway has written status.metadata (a non-zero
// refreshedAt): applying it to an Album without metadata would create a
// status.metadata holding nothing else, which every reader of
// "status.metadata != nil" -- this reconciler's own path step among them --
// would take for fetched metadata. Returning nil omits the leaf, which
// releases it: no selection is the right value then.
func selectedReleaseAC(alb *catalogv1alpha1.Album, releaseID string) *catalogac.AlbumMetadataApplyConfiguration {
	if releaseID == "" || alb.Status.Metadata == nil || alb.Status.Metadata.RefreshedAt.IsZero() {
		return nil
	}
	return catalogac.AlbumMetadata().WithSelectedReleaseID(releaseID)
}

// trackSync is syncTracks' result: the track list to declare, the release
// it came from ("" for none) and how that release was chosen.
type trackSync struct {
	tracks    []*catalogac.TrackApplyConfiguration
	truncated bool
	selected  string
	selection Selection
	err       error
	// retryAt is when a failed lookup (err) may be asked again.
	retryAt time.Time
}

// syncTracks fetches alb's release group via the metadata gateway's
// EXISTING single-entity lookup (rpc.catalog.metadata.lookup, kind=album,
// keyed by pkgmetadata.KeyMBReleaseGroup -- the same call
// Registry.Lookup(kind=album) serves for the gateway's own status.metadata
// fetch, which browses the group's releases with their media and
// recordings; no new RPC verb needed, unlike artist.Reconciler's
// syncAlbums), selects a release per SelectRelease, and flattens it via
// BuildTracks with files' per-track fileRefs.
//
// A failed fetch keeps what the Album already has -- its track list
// (fileRefs refreshed from files) and its selected release -- and reports
// the error: this is a transient failure, and declaring an empty list would
// release a healthy listing on every blip.
//
// The RPC runs only on a ReleaseCache miss: when the Album, its release
// group or its metadata (status.metadata.refreshedAt) changed since the
// last successful fetch (loop spec §3.12). A failed one holds the next back
// for a wait that grows with how long it has been failing
// (ReleaseCache.Failed); a pass inside the hold reports the same failure
// and returns retryAt for the reconcile's requeue.
func (r *Reconciler) syncTracks(ctx context.Context, alb *catalogv1alpha1.Album, artistMBID string, profile catalogv1alpha1.MusicMetadataProfile, files map[string]string) trackSync {
	previous := ""
	if alb.Status.Metadata != nil {
		previous = alb.Status.Metadata.SelectedReleaseID
	}
	kept := func(err error) trackSync {
		return trackSync{tracks: TracksFromStatus(alb.Status.Tracks, files), selected: previous, err: err}
	}

	cache := r.releaseCache()
	releases, cached := cache.Get(alb)
	if !cached {
		// A failed lookup holds the next one back (ReleaseCache.Failed):
		// every wake of the Album runs this pass, not only its requeue, so
		// the hold is kept here, where the gateway is asked.
		if hold, held := cache.Held(alb, itempass.Now(ctx)); held {
			ts := kept(hold.Err)
			ts.retryAt = hold.Until
			return ts
		}
		failed := func(err error) trackSync {
			// The hold's error is err with the count of this lookup's
			// failures in a row, which decides whether a synced listing is
			// kept (rollup.KeptOverFailure).
			hold := cache.Failed(alb, itempass.Now(ctx), err)
			ts := kept(hold.Err)
			ts.retryAt = hold.Until
			return ts
		}
		// The Artist's id lets a gateway with no listing of the group list
		// the artist's releases at once, every Album of its in one browse
		// (schema.MetadataRequest.ArtistMBID).
		req := schema.MetadataRequest{
			Kind:       commonv1.MediaKindAlbum,
			IDs:        map[string]string{pkgmetadata.KeyMBReleaseGroup: alb.Spec.ReleaseGroupID},
			ArtistMBID: artistMBID,
		}
		rpcCtx, cancel := context.WithTimeout(ctx, metadataSyncRPCTimeout)
		defer cancel()
		var resp schema.MetadataResponse
		// An idempotent lookup: every class retries on the reconciler's
		// requeue, and the condition names the class (ADR-0020 §4).
		if rpcErr := r.Bus.Request(rpcCtx, events.RPCMetadataLookup, req, &resp); rpcErr != nil {
			return failed(events.DescribeRequestError(events.RPCMetadataLookup, rpcErr))
		}
		if err := rollup.GatewayError(resp); err != nil {
			return failed(err)
		}
		var fetched pkgmetadata.Album
		if len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, &fetched); err != nil {
				return failed(fmt.Errorf("decode album: %w", err))
			}
		}
		releases = fetched.Releases
		cache.Put(alb, releases)
	}

	release, selection := SelectRelease(alb.Spec, profile, previous, releases, files)
	if release == nil {
		return trackSync{selection: selection}
	}
	built, truncated := BuildTracks(release, files)
	return trackSync{tracks: built, truncated: truncated, selected: release.IDs[pkgmetadata.KeyMBRelease], selection: selection}
}

// countTracksWithFile is status.trackFileCount's definition: the number of
// tracks whose FileRef is set, which BuildTracks and TracksFromStatus take
// from the MediaFiles addressing a single track (FilesByRecording).
func countTracksWithFile(tracks []*catalogac.TrackApplyConfiguration) int32 {
	var n int32
	for _, t := range tracks {
		if t.FileRef != nil {
			n++
		}
	}
	return n
}

// resolveProfile fetches the QualityProfile albums are ranked against:
// alb.Spec.QualityProfileRef when set, otherwise artistObj's own
// QualityProfileRef -- AlbumSpec.QualityProfileRef's own doc comment
// ("overrides the Artist's QualityProfile"). Mirrors
// episode.Reconciler.resolveProfile's degrade-rather-than-fail contract
// exactly: only a non-NotFound API error is fatal, every other outcome
// degrades to (nil, problem, nil) rather than failing the whole reconcile.
func (r *Reconciler) resolveProfile(ctx context.Context, alb *catalogv1alpha1.Album, artistObj *catalogv1alpha1.Artist) (*quality.Profile, string, error) {
	ref := ptr.Deref(alb.Spec.QualityProfileRef, "")
	if ref == "" {
		ref = artistObj.Spec.QualityProfileRef
	}
	if ref == "" {
		return nil, "no qualityProfileRef resolved (neither the album nor its artist set one)", nil
	}
	var qp catalogv1alpha1.QualityProfile
	if err := r.Get(ctx, types.NamespacedName{Name: ref}, &qp); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Sprintf("qualityProfile %q not found", ref), nil
		}
		return nil, "", err
	}
	p, errs := quality.FromCRD(&qp, catalogue.LoadedCatalogue())
	if len(errs) > 0 {
		return nil, fmt.Sprintf("qualityProfile %q does not parse: %s", qp.Name, errors.Join(errs...)), nil
	}
	return &p, "", nil
}

// withEntries folds the grab entries, the download phase, the intent nonces
// and release N's legacy record into a catalog status apply: this pass's
// decisions when the item stages made them, else the stored values, on
// every apply site -- the complete declaration (ADR-0019 §7.0, Review
// Focus 4). It is called once per apply: the list setters append.
func withEntries(ctx context.Context, ac *catalogac.AlbumStatusApplyConfiguration, o *catalogv1alpha1.Album) *catalogac.AlbumStatusApplyConfiguration {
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
