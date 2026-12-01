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

package book

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/naming"
	"github.com/mediactl/clustarr/pkg/naming/catalogctx"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

const (
	// bookByQualityProfileIndexKey indexes Book by its OWN direct
	// spec.qualityProfileRef override only -- not the profile it effectively
	// resolves to via an owning Author (BookSpec.QualityProfileRef's own doc
	// comment: "overrides the Author's QualityProfile"). mapQualityProfile
	// reaches the Books inheriting a profile through their Author instead.
	bookByQualityProfileIndexKey = ".spec.qualityProfileRef"
)

// conditionQueueFull mirrors movie.MovieConditionQueueFull's name and
// semantics; book_types.go declares no BookConditionQueueFull constant of
// its own, so this is a local, package-scoped equivalent.
const conditionQueueFull = "QueueFull"

// metadataRPCTimeout bounds how long a single reconcile waits on the
// metadata-staleness publish before giving up -- there is no RPC call in
// this reconciler (unlike author's), but this constant mirrors
// author.bookSyncRPCBackoff's name/shape for the requeue used after a
// context resolution problem.
const rootFolderRequeueAfter = time.Minute

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=authors,verbs=get;list;watch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=rootfolders,verbs=get;list;watch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=qualityprofiles,verbs=get;list;watch
// The Recorder is a k8s.io/client-go/tools/events.EventRecorder, handed in by
// mgr.GetEventRecorder, and it writes events.k8s.io/v1 -- so events.k8s.io is
// the group to grant and the core group is not. See series/reconciler.go's
// identical marker and comment for the occasion this repo learned it.
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconciler reconciles a Book: metadata staleness (publishing a
// MetadataTask when the cache is missing or past its RefreshTTL), path
// (resolved through an owning Author when spec.authorRef is set, or directly
// from the Book's own spec.rootFolderRef when standalone), and the file/
// download rollup from its MediaFiles (the remediation loop wakes it when
// one's rollup inputs move, loop spec §3.12) and Downloads, its phase and
// cutoffReason through rollup.LeafPhase (2026-11-10 design D4). It is the
// sole writer of status.phase, status.cutoffReason, status.path,
// status.hasFile, status.fileRef, status.fileFormat, status.fileQuality,
// status.fileFormatScore, status.cutoffMet and status.activeDownloadRef;
// status.metadata belongs to the metadata gateway (field manager
// k8s.ManagerCatalogMetadata) and this reconciler never builds a
// BookStatusApplyConfiguration that calls WithMetadata. It records a
// Kubernetes Event on every phase edge and on the edge into each transient
// failure (rollup.Reporter, design D14).
//
// Books has no Create/Delete verb in this reconciler's own RBAC marker: a
// fanned-out Book is created by the author package's Reconciler, a
// standalone Book by a user or import list -- this reconciler only ever
// Gets and patches status on a Book that already exists.
type Reconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder k8sevents.EventRecorder
	Bus      events.Publisher

	// OnReconcile is a test-only hook, called at the top of every ReconcileItem.
	// It is nil-checked so production callers never need to set it.
	OnReconcile func()
}

// RegisterIndexes registers the field indexes ReconcileItem's Lists and the
// watches' map functions read. The remediation loop calls it once
// (remediation.RegisterIndexes, loop spec §3.16); a test that drives
// ReconcileItem against a bare cache calls it, and mfindex.Register for the
// MediaFiles, which the loop registers.
func RegisterIndexes(ctx context.Context, idx client.FieldIndexer) error {
	return idx.IndexField(ctx, &catalogv1alpha1.Book{}, bookByQualityProfileIndexKey,
		func(o client.Object) []string {
			bk, ok := o.(*catalogv1alpha1.Book)
			if !ok || bk.Spec.QualityProfileRef == nil || *bk.Spec.QualityProfileRef == "" {
				return nil
			}
			return []string{*bk.Spec.QualityProfileRef}
		})
}

// Watches is the Book's item path on the remediation loop (loop spec §3.12;
// S6, S9, S10): every watch that wakes a Book except its files', which the
// loop's file signature (S1') wakes it for. The Author watch fires on the
// owning Author's own metadata refresh (which changes the AuthorName this
// reconciler's Path depends on) and on its spec changes (the QualityProfile
// or RootFolder a Book without an override inherits). A standalone Book has
// no owning Author, so mapAuthor simply never enqueues one.
func (r *Reconciler) Watches() []rollup.Watch {
	return []rollup.Watch{
		{Object: &catalogv1alpha1.Book{}, Map: rollup.Self, Predicates: []predicate.Predicate{bookPredicate()}, SkipInitial: r.idleAtStart},
		{Object: &catalogv1alpha1.Author{}, Map: r.mapAuthor, Predicates: []predicate.Predicate{authorPredicate()}},
		{Object: &catalogv1alpha1.QualityProfile{}, Map: r.mapQualityProfile, Predicates: []predicate.Predicate{k8s.GenerationChanged()}},
	}
}

var _ rollup.Item = (*Reconciler)(nil)

// idleAtStart is the Book watch's SkipInitial (2026-11-10 design D14, the
// Episode's of 2026-10-28): a Book whose pass at a manager's start would
// change nothing -- unmonitored, or imported, with its metadata fresh and
// nothing in flight (rollup.LeafIdleAtStart) -- is left to its watches.
func (r *Reconciler) idleAtStart(ctx context.Context, o client.Object) bool {
	bk, ok := o.(*catalogv1alpha1.Book)
	if !ok {
		return false
	}
	monitored, err := itemread.Monitored(ctx, r.Client, bk)
	if err != nil {
		return false
	}
	return rollup.LeafIdleAtStart(IdleInputs(bk, monitored, itempass.Now(ctx)))
}

func (r *Reconciler) reporter() rollup.Reporter { return rollup.Reporter{Recorder: r.Recorder} }

// bookPredicate wakes this controller on a spec change (GenerationChanged),
// on the metadata gateway's own write (StatusFieldChanged scoped to
// status.metadata.refreshedAt) or on the grab worker's status.pendingGrab --
// mirroring movie.moviePredicate exactly.
func bookPredicate() predicate.Predicate {
	return k8s.Or(
		k8s.GenerationChanged(),
		// An annotation-only change bumps no generation.
		k8s.DeadLetteredAnnotationChanged(),
		k8s.StatusFieldChanged(func(o client.Object) metav1.Time {
			bk, ok := o.(*catalogv1alpha1.Book)
			if !ok || bk.Status.Metadata == nil {
				return metav1.Time{}
			}
			return bk.Status.Metadata.RefreshedAt
		}),
		k8s.StatusFieldChanged(func(o client.Object) metav1.Time {
			bk, ok := o.(*catalogv1alpha1.Book)
			if !ok || bk.Status.PendingGrab == nil {
				return metav1.Time{}
			}
			return bk.Status.PendingGrab.GrabAt
		}),
	)
}

// authorPredicate wakes the Author watch when the referenced Author's spec
// changes (GenerationChanged: a new qualityProfileRef or rootFolderRef,
// which a Book without its own override inherits) or its own
// status.metadata.refreshedAt does (a freshly-resolved AuthorName, which
// Path reads) -- the two things about an Author this reconciler reads.
func authorPredicate() predicate.Predicate {
	return k8s.Or(
		k8s.GenerationChanged(),
		k8s.StatusFieldChanged(func(o client.Object) metav1.Time {
			a, ok := o.(*catalogv1alpha1.Author)
			if !ok || a.Status.Metadata == nil {
				return metav1.Time{}
			}
			return a.Status.Metadata.RefreshedAt
		}),
	)
}

// activeDownload is the grab entry status.activeDownloadRef names (ruling
// R-5, ADR-0019 §6.11): the oldest non-terminal entry of the Book's own
// status.downloads -- this pass's, when a stage decided them.
func activeDownload(ctx context.Context, bk *catalogv1alpha1.Book) *catalogv1alpha1.DownloadEntry {
	return rollup.ActiveEntry(itempass.Downloads(itempass.From(ctx), bk.Status.Downloads), nil)
}

// mapAuthor is a plain filtered List, NOT an indexed lookup: the author
// package's own Reconciler already registers an IndexField for
// (Book, spec.authorRef) (bookByAuthorRefIndexKey) to list its own owned
// Books, and a second IndexField call for the same (type, field) on one
// manager cache is a hard "indexer conflict" error at startup -- the exact
// tradeoff episode.mapQualityProfile documents and makes for the identical
// reason. Author edits are a cold path (operators edit an Author by hand,
// not a controller), so the O(books in namespace) scan here costs nothing
// that matters -- and it lists without copies, since the loop's start waits
// on every item map function.
func (r *Reconciler) mapAuthor(ctx context.Context, o client.Object) []reconcile.Request {
	a, ok := o.(*catalogv1alpha1.Author)
	if !ok {
		return nil
	}
	books := r.booksOf(ctx, a)
	reqs := make([]reconcile.Request, 0, len(books))
	for _, bk := range books {
		reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: bk.Namespace, Name: bk.Name}})
	}
	return reqs
}

// booksOf lists a's Books by filtering a namespaced List on spec.authorRef
// in Go -- see mapAuthor for why not through an index.
func (r *Reconciler) booksOf(ctx context.Context, a *catalogv1alpha1.Author) []catalogv1alpha1.Book {
	var books catalogv1alpha1.BookList
	if err := r.List(ctx, &books, client.InNamespace(a.Namespace), client.UnsafeDisableDeepCopy); err != nil {
		return nil
	}
	var out []catalogv1alpha1.Book
	for _, bk := range books.Items {
		if bk.Spec.AuthorRef != nil && *bk.Spec.AuthorRef == a.Name {
			out = append(out, bk)
		}
	}
	return out
}

// mapQualityProfile is the reverse direction from an edited QualityProfile
// to every Book ranked against it: those naming it through their own
// spec.qualityProfileRef override (bookByQualityProfileIndexKey), and those
// without an override whose Author names it (resolveProfile's own order: an
// override, else the Author's). QualityProfile is CLUSTER-scoped while Book
// and Author are namespaced, so neither List carries client.InNamespace,
// mirroring movie.mapQualityProfile.
func (r *Reconciler) mapQualityProfile(ctx context.Context, o client.Object) []reconcile.Request {
	qp, ok := o.(*catalogv1alpha1.QualityProfile)
	if !ok {
		return nil
	}
	seen := map[types.NamespacedName]bool{}
	var reqs []reconcile.Request
	add := func(bk catalogv1alpha1.Book) {
		key := types.NamespacedName{Namespace: bk.Namespace, Name: bk.Name}
		if !seen[key] {
			seen[key] = true
			reqs = append(reqs, reconcile.Request{NamespacedName: key})
		}
	}

	var overriding catalogv1alpha1.BookList
	if err := r.List(ctx, &overriding, client.MatchingFields{bookByQualityProfileIndexKey: qp.Name}, client.UnsafeDisableDeepCopy); err == nil {
		for _, bk := range overriding.Items {
			add(bk)
		}
	}

	var authors catalogv1alpha1.AuthorList
	if err := r.List(ctx, &authors, client.UnsafeDisableDeepCopy); err != nil {
		return reqs
	}
	for _, a := range authors.Items {
		if a.Spec.QualityProfileRef != qp.Name {
			continue
		}
		for _, bk := range r.booksOf(ctx, &a) {
			if ptr.Deref(bk.Spec.QualityProfileRef, "") == "" {
				add(bk)
			}
		}
	}
	return reqs
}

// ReconcileItem is the Book's item path on the remediation loop (loop spec
// §3.12); it keeps the §8.8 skeleton: get, split on deletion, ensure the
// finalizer WITHOUT an early return, then reconcileNormal.
func (r *Reconciler) ReconcileItem(ctx context.Context, nn types.NamespacedName) (ctrl.Result, error) {
	ctx, span := tracing.Start(ctx, "book.Reconcile")
	defer span.End()
	if r.OnReconcile != nil {
		r.OnReconcile()
	}
	var bk catalogv1alpha1.Book
	if err := itempass.Read(ctx, r.Client, nn, &bk); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if k8s.IsDeleting(&bk) {
		return r.reconcileDelete(ctx, &bk)
	}
	name, err := k8s.FinalizerFor(&bk, r.Scheme)
	if err != nil {
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	if _, err := k8s.EnsureFinalizer(ctx, r.Client, &bk, name); err != nil {
		return ctrl.Result{}, err
	}
	return r.reconcileNormal(ctx, &bk)
}

func (r *Reconciler) reconcileDelete(ctx context.Context, bk *catalogv1alpha1.Book) (ctrl.Result, error) {
	// The grabs go first (ADR-0019 §6.8): while the downloads stage moves
	// every entry to Removing, the pass applies its contribution over the
	// stored status -- the complete declaration, so nothing is released --
	// and the Book's own finalizer waits for FinalizerTransfers.
	if itempass.HasContribution(itempass.From(ctx)) {
		statusAC := reassertKnownStatus(catalogac.BookStatus().WithObservedGeneration(bk.Status.ObservedGeneration), bk)
		statusAC = statusAC.WithConditions(k8s.ConditionACs(bk.Status.Conditions)...)
		// A deleting item keeps its ask for its document as it stands: an
		// apply that released it would move the version under the finalizer's
		// removal.
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(bk.Status.MetadataDispatch)
		if conflicted, err := itemstatus.Apply(ctx, r.Client, bk, catalogac.Book(bk.Name, bk.Namespace).WithStatus(withEntries(ctx, statusAC, bk))); err != nil || conflicted {
			return itemstatus.Requeue(conflicted), err
		}
	}
	if controllerutil.ContainsFinalizer(bk, catalogv1alpha1.FinalizerTransfers) {
		return ctrl.Result{}, nil
	}
	name, err := k8s.FinalizerFor(bk, r.Scheme)
	if err != nil {
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	// The deleted event goes out before the finalizer comes off, so a failed
	// removal re-announces it under the same envelope id rather than losing
	// it; an object that never held the finalizer never reaches here.
	if controllerutil.ContainsFinalizer(bk, name) {
		r.publishItem(ctx, bk, events.ActionDeleted, itempass.Now(ctx))
	}
	if _, err := k8s.RemoveFinalizer(ctx, r.Client, bk, name); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// reconcileNormal mirrors Movie's structure: metadata staleness decided and
// a MetadataTask published when needed, then root-folder/author context
// resolved and path computed, then the MediaFile/Download rollup folded in
// and the phase decided (PhaseInputs over rollup.LeafPhase).
//
// Path and the file rollup do NOT wait for status.metadata to be populated
// first: BuildFolder(MediaKindBook, ...) renders only "{Author Name}"
// (path.go's own doc comment -- there is no book-title segment in a Book's
// folder, "no separate book folder"), so nothing about this Book's own path
// needs its own metadata, only its resolved author name and root folder. The
// phase does wait, as Movie's: a Book without fresh metadata reads Pending
// (2026-11-10 design D4), since it cannot be searched until the gateway has
// named it.
func (r *Reconciler) reconcileNormal(ctx context.Context, bk *catalogv1alpha1.Book) (ctrl.Result, error) {
	now := itempass.Now(ctx)
	// The Book's own flag, and its Author's once design W1.3 lands in
	// itemread.Monitored (D3).
	monitored, err := itemread.Monitored(ctx, r.Client, bk)
	if err != nil {
		return ctrl.Result{}, err
	}
	// Ready, MetadataReady, QueueFull and DeadLettered are the Book's
	// conditions; the two retired on 2026-11-10 (design D4: HasFile and
	// CutoffMet, which status.hasFile and status.cutoffReason say) are
	// dropped from a Book still carrying them, since an apply that copied
	// them from the cache would keep them for good.
	conditions := rollup.DropRetiredLeafConditions(bk.Status.Conditions)
	// The DLQ projector's clustarr.io/dead-lettered annotation becomes the
	// DeadLettered condition here, on the one slice every status apply below
	// declares -- early returns included -- so no apply releases it.
	k8s.MarkDeadLettered(bk, &conditions)

	// Announced before any apply, because the first apply records
	// observedGeneration and so consumes the edge (rollup.ItemAction).
	if action := rollup.ItemAction(bk.Generation, bk.Status.ObservedGeneration, bk.Status.ObservedGeneration != 0); action != "" {
		r.publishItem(ctx, bk, action, now)
	}

	statusAC := catalogac.BookStatus().WithObservedGeneration(bk.Generation)

	// A stale document is refreshed and the Book reads Pending meanwhile; a
	// recent one the gateway wrote before it learned a field is refreshed
	// once, at once, and the Book stays ready meanwhile (MetadataStale).
	stale, outdated := MetadataStale(bk, now)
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
		in := metadatainputs.For(bk)
		ask := metadatainputs.PlanAsk(bk.Status.MetadataDispatch, metadatainputs.Hash(in), now)
		dispatch, askIn = bk.Status.MetadataDispatch, ask.In
		// What the pass's applies carry of the ask from here: the one on
		// record, until this pass makes its own (an early return keeps it).
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(dispatch)
		if seq := ask.Dispatch.Seq; ask.Publish && itempass.Admit(itempass.From(ctx), metadatainputs.Durable, seq) {
			subject, env, err := metadatainputs.Task(bk, in, events.PriorityNormal, now)
			if err != nil {
				return ctrl.Result{}, err
			}
			_, pubErr := r.Bus.Publish(ctx, subject, env)
			if pubErr != nil {
				if errors.Is(pubErr, events.ErrQueueFull) {
					r.reporter().WarnEdge(bk, bk.Status.Conditions, conditionQueueFull, metav1.ConditionTrue, "QueueFull", "metadata work queue is full; retrying the refresh in a minute")
					k8s.MarkTrue(bk, &conditions, conditionQueueFull, "QueueFull", "metadata work queue is full")
					statusAC = reassertKnownStatus(statusAC, bk)
					statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
					if conflicted, err := itemstatus.Apply(ctx, r.Client, bk, catalogac.Book(bk.Name, bk.Namespace).WithStatus(withEntries(ctx, statusAC, bk))); err != nil || conflicted {
						return itemstatus.Requeue(conflicted), err
					}
					return ctrl.Result{RequeueAfter: time.Minute}, nil
				}
				return ctrl.Result{}, pubErr
			}
			itempass.Published(itempass.From(ctx), metadatainputs.Durable, seq)
			k8s.MarkFalse(bk, &conditions, conditionQueueFull, "Published", "metadata task published")
			dispatch = ask.Dispatch
		}
		// The ask stands on every apply of this pass from here; a document
		// that has landed leaves none to send, which releases the block --
		// on an early return too.
		statusAC.MetadataDispatch = metadatainputs.DispatchAC(dispatch)
		// An outdated document is still a fresh one: the condition stays
		// True while the once-only refresh is in flight (Movie's and Series'
		// "Upgrading"), as metaReady above already reads it, so the Book
		// never drops out of Ready for a schema bump.
		if outdated {
			k8s.MarkTrue(bk, &conditions, catalogv1alpha1.BookConditionMetadataReady, "Upgrading",
				"metadata schema %d is older than %d; refreshing once", bk.Status.Metadata.SchemaVersion, pkgmetadata.SchemaVersion(commonv1.MediaKindBook))
		} else {
			k8s.MarkFalse(bk, &conditions, catalogv1alpha1.BookConditionMetadataReady, "Refreshing", "metadata refresh requested")
		}
	} else {
		k8s.MarkTrue(bk, &conditions, catalogv1alpha1.BookConditionMetadataReady, k8s.ReasonReconciled, "metadata is fresh")
	}

	author, rf, problem, err := r.resolveContext(ctx, bk)
	if err != nil {
		return ctrl.Result{}, err
	}
	if problem != "" {
		r.reporter().WarnEdge(bk, bk.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, "Unresolved", "%s", problem)
		k8s.MarkFalse(bk, &conditions, k8s.ConditionReady, "Unresolved", "%s", problem)
		statusAC = reassertKnownStatus(statusAC, bk)
		statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
		if conflicted, perr := itemstatus.Apply(ctx, r.Client, bk, catalogac.Book(bk.Name, bk.Namespace).WithStatus(withEntries(ctx, statusAC, bk))); perr != nil || conflicted {
			return itemstatus.Requeue(conflicted), perr
		}
		return ctrl.Result{RequeueAfter: rootFolderRequeueAfter}, nil
	}

	// The folder's naming context is the import's (catalogctx.Book: the
	// book's title and year, and its author's name when it has one) and
	// the folder rule is the import's (catalogctx.BookFolder, through
	// Path), so status.path is the folder the import places the file in,
	// byte for byte. Before the context is whole -- no document yet, or an
	// Author's name not yet fetched (ok false) -- Path renders from the
	// author's name alone, or from nothing, which is the root: the path is
	// resolved on the first pass and written again on the next, once the
	// metadata has landed (the key's wake on status.metadata).
	c, ok := catalogctx.Book(author, bk)
	if !ok {
		c = naming.Context{Kind: commonv1.MediaKindBook}
		if author != nil && author.Status.Metadata != nil {
			c.AuthorName = author.Status.Metadata.Name
		}
	}
	pth, err := Path(rf, author, c)
	if err != nil {
		// The folder rule cannot render the title it knows -- one of only
		// dots, or nothing once sanitized (catalogctx.BookFolder): the
		// steady state is kept and the problem reported on Ready, as an
		// unresolved Author or RootFolder is above, never an error that
		// would back the book off for good. The next metadata refresh or
		// spec edit renders it again; the fixed requeue stands in for the
		// wake a RootFolder's naming edit does not send.
		r.reporter().WarnEdge(bk, bk.Status.Conditions, k8s.ConditionReady, metav1.ConditionFalse, catalogctx.ReasonFolderUnrenderable, "no folder under rootFolder %q: %v", rf.Name, err)
		k8s.MarkFalse(bk, &conditions, k8s.ConditionReady, catalogctx.ReasonFolderUnrenderable, "no folder under rootFolder %q: %v", rf.Name, err)
		statusAC = reassertKnownStatus(statusAC, bk)
		statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)
		if conflicted, perr := itemstatus.Apply(ctx, r.Client, bk, catalogac.Book(bk.Name, bk.Namespace).WithStatus(withEntries(ctx, statusAC, bk))); perr != nil || conflicted {
			return itemstatus.Requeue(conflicted), perr
		}
		return ctrl.Result{RequeueAfter: rootFolderRequeueAfter}, nil
	}
	statusAC = statusAC.WithPath(pth)

	var mfList catalogv1alpha1.MediaFileList
	if err := r.List(ctx, &mfList, client.InNamespace(bk.Namespace), client.MatchingFields{mfindex.Item: mfindex.ItemKey(commonv1.MediaKindBook, bk.Name)}); err != nil {
		return ctrl.Result{}, err
	}
	mf := rollup.PickMediaFile(mfList.Items)

	profile, profileProblem, err := r.resolveProfile(ctx, bk, author)
	if err != nil {
		return ctrl.Result{}, err
	}
	if profileProblem != "" {
		logging.FromContext(ctx).Warn("quality profile unresolved; cutoff not evaluated",
			"book", bk.Name, "namespace", bk.Namespace, "problem", profileProblem)
	}
	hasFile, fileRef, fileQuality, fileFormatScore, fileFormat, fileCutoffMet := FileState(mf, profile)
	// Announced before the apply that records the new fileRef, so a failed
	// apply re-announces the same edge under the same envelope id
	// (rollup.MediaFileEvent) rather than losing it.
	if action, file := rollup.FileTransition(bk.Status.FileRef, mf); action != "" {
		r.publishFile(ctx, bk, action, file, mf, now)
	}

	dl := activeDownload(ctx, bk)
	overlayPhase, active := rollup.LeafOverlay(dl)

	in := PhaseInputs(bk, monitored, metaReady, hasFile, fileCutoffMet, profile != nil, now)
	phase, reason := rollup.LeafPhase(in)
	if overlayPhase != "" {
		phase = overlayPhase
	}
	cutoffMet := rollup.LeafCutoffMet(in)
	// On the edge into an unresolved profile, never while it persists: the
	// parse errors are reported authoritatively on the QualityProfile, and
	// the cutoffReason carries the steady state (Movie's rule).
	if reason == commonv1.CutoffReasonProfileUnresolved && bk.Status.CutoffReason != reason {
		r.reporter().Warn(bk, commonv1.CutoffReasonProfileUnresolved, "cutoff not evaluated: %s", profileProblem)
	}

	statusAC = statusAC.
		WithPhase(phase).
		WithCutoffReason(reason).
		WithHasFile(hasFile).
		WithCutoffMet(cutoffMet).
		WithFileFormatScore(fileFormatScore)
	if fileRef != nil {
		statusAC = statusAC.WithFileRef(*fileRef)
	}
	if fileQuality != nil {
		statusAC = statusAC.WithFileQuality(*fileQuality)
	}
	if fileFormat != "" {
		statusAC = statusAC.WithFileFormat(fileFormat)
	}
	if active {
		statusAC = statusAC.WithActiveDownloadRef(dl.ID)
	}
	// With no Download still working on this item, WithActiveDownloadRef is
	// deliberately not called: omitting a field this manager owns releases
	// it under SSA, and since R-5 this manager is its only owner, so the
	// release removes it.

	k8s.MarkReady(bk, &conditions, metaReady, k8s.ReasonReconciled, "phase=%s", phase)
	statusAC = statusAC.WithConditions(k8s.ConditionACs(conditions)...)

	if conflicted, err := itemstatus.Apply(ctx, r.Client, bk, catalogac.Book(bk.Name, bk.Namespace).WithStatus(withEntries(ctx, statusAC, bk))); err != nil || conflicted {
		return itemstatus.Requeue(conflicted), err
	}
	// After the apply, so a phase that never landed is never announced.
	r.reporter().PhaseEdge(bk, string(bk.Status.Phase), string(phase))
	// Owed again for the document's sake when it comes due, or, while a
	// refresh is asked for, at that ask's retry (an outdated document is
	// ready meanwhile: the sooner of the two). Nothing else wakes the item
	// at either moment.
	refreshIn := RefreshIn(bk, now)
	if stale {
		refreshIn = askIn
	} else if outdated {
		refreshIn = min(refreshIn, askIn)
	}
	// And on its release, when it turns Wanted (itemread.ReleaseIn).
	if in := itemread.ReleaseIn(bk, now); in > 0 {
		refreshIn = min(refreshIn, in)
	}
	return ctrl.Result{RequeueAfter: refreshIn}, nil
}

// resolveContext resolves the RootFolder a Book stores under, and the
// Author it belongs to when spec.authorRef is set. This is the one place
// this reconciler genuinely branches on which of book_types.go:159-161's two
// shapes bk is:
//
//   - Fanned out (spec.authorRef set): the owning Author is fetched; its own
//     spec.rootFolderRef is the default root folder, overridden by
//     bk.Spec.RootFolderRef when the user set one (BookSpec.RootFolderRef's
//     own doc comment: "overrides the Author's RootFolder").
//   - Standalone (spec.authorRef nil): author is nil, and
//     bk.Spec.RootFolderRef is required -- there is no Author to inherit
//     from, and BookSpec's own schema leaves it optional (a *string) only
//     because it is ALSO the override field for the fanned-out case, so this
//     function is what turns "unset" into a reported problem for a
//     standalone Book rather than a nil-pointer panic three lines later.
//
// Only a non-NotFound API error is fatal; every other outcome degrades to
// (author, nil, problem, nil) so a missing reference cannot wedge the
// reconcile, mirroring movie.resolveProfile's identical contract.
func (r *Reconciler) resolveContext(ctx context.Context, bk *catalogv1alpha1.Book) (author *catalogv1alpha1.Author, rootFolder *catalogv1alpha1.RootFolder, problem string, err error) {
	rootFolderRef := ""
	if bk.Spec.AuthorRef != nil {
		var a catalogv1alpha1.Author
		if getErr := r.Get(ctx, types.NamespacedName{Namespace: bk.Namespace, Name: *bk.Spec.AuthorRef}, &a); getErr != nil {
			if apierrors.IsNotFound(getErr) {
				return nil, nil, fmt.Sprintf("author %q not found", *bk.Spec.AuthorRef), nil
			}
			return nil, nil, "", getErr
		}
		author = &a
		rootFolderRef = a.Spec.RootFolderRef
	}
	if bk.Spec.RootFolderRef != nil && *bk.Spec.RootFolderRef != "" {
		rootFolderRef = *bk.Spec.RootFolderRef
	}
	if rootFolderRef == "" {
		return author, nil, "spec.rootFolderRef is required for a standalone book", nil
	}

	var rf catalogv1alpha1.RootFolder
	if getErr := r.Get(ctx, types.NamespacedName{Namespace: bk.Namespace, Name: rootFolderRef}, &rf); getErr != nil {
		if apierrors.IsNotFound(getErr) {
			return author, nil, fmt.Sprintf("rootFolder %q not found", rootFolderRef), nil
		}
		return author, nil, "", getErr
	}
	return author, &rf, "", nil
}

// resolveProfile fetches the QualityProfile bk is ranked against:
// bk.Spec.QualityProfileRef when set (BookSpec.QualityProfileRef's own doc
// comment: "overrides the Author's QualityProfile"), otherwise
// author.Spec.QualityProfileRef when bk has an owning Author, otherwise
// unresolved -- a standalone Book with no override has nothing to inherit
// from, exactly the same shape resolveContext's RootFolderRef inheritance
// takes. author is the value resolveContext already resolved for this same
// reconcile, threaded through rather than re-fetched.
//
// Mirrors movie.resolveProfile/audiobook.resolveProfile's contract: only a
// non-NotFound API error is fatal, every other outcome degrades to
// (nil, problem, nil) so an unresolved or malformed profile cannot wedge
// the reconcile -- cutoff is simply not evaluated (see the CutoffMet
// condition's ProfileUnresolved branch above), never guessed.
func (r *Reconciler) resolveProfile(ctx context.Context, bk *catalogv1alpha1.Book, author *catalogv1alpha1.Author) (*quality.Profile, string, error) {
	ref := ""
	switch {
	case bk.Spec.QualityProfileRef != nil && *bk.Spec.QualityProfileRef != "":
		ref = *bk.Spec.QualityProfileRef
	case author != nil:
		ref = author.Spec.QualityProfileRef
	}
	if ref == "" {
		return nil, "no qualityProfileRef resolved (standalone book with none set)", nil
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

// reassertKnownStatus re-adds every field this manager owns besides
// ObservedGeneration/Conditions to statusAC, sourced from bk's current
// (pre-reconcile) status. Used on the two early-return paths (QueueFull,
// resolveContext's problem path), for the identical reason
// movie.reassertKnownStatus exists: both are potentially transient (a full
// queue, a briefly-missing RootFolder or Author), and without this a
// healthy Book's Phase/Path/HasFile/FileRef/FileFormat/CutoffMet/
// ActiveDownloadRef would be released (zeroed) the next time either blip
// happens.
func reassertKnownStatus(statusAC *catalogac.BookStatusApplyConfiguration, bk *catalogv1alpha1.Book) *catalogac.BookStatusApplyConfiguration {
	if bk.Status.Phase != "" {
		statusAC = statusAC.WithPhase(bk.Status.Phase)
	}
	if bk.Status.CutoffReason != "" {
		statusAC = statusAC.WithCutoffReason(bk.Status.CutoffReason)
	}
	if bk.Status.Path != "" {
		statusAC = statusAC.WithPath(bk.Status.Path)
	}
	statusAC = statusAC.WithHasFile(bk.Status.HasFile)
	if bk.Status.FileRef != nil {
		statusAC = statusAC.WithFileRef(*bk.Status.FileRef)
	}
	if bk.Status.FileFormat != "" {
		statusAC = statusAC.WithFileFormat(bk.Status.FileFormat)
	}
	if bk.Status.FileQuality != nil {
		statusAC = statusAC.WithFileQuality(*bk.Status.FileQuality)
	}
	statusAC = statusAC.WithFileFormatScore(bk.Status.FileFormatScore)
	statusAC = statusAC.WithCutoffMet(bk.Status.CutoffMet)
	if bk.Status.ActiveDownloadRef != nil {
		statusAC = statusAC.WithActiveDownloadRef(*bk.Status.ActiveDownloadRef)
	}
	return statusAC
}

// withEntries folds the grab entries, the download phase, the intent nonces
// and release N's legacy record into a catalog status apply: this pass's
// decisions when the item stages made them, else the stored values, on
// every apply site -- the complete declaration (ADR-0019 §7.0, Review
// Focus 4). It is called once per apply: the list setters append.
func withEntries(ctx context.Context, ac *catalogac.BookStatusApplyConfiguration, o *catalogv1alpha1.Book) *catalogac.BookStatusApplyConfiguration {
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
