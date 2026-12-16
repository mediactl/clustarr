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

// Package collection keeps each ImportList's spec.collection (the
// recommendations design, 2026-12-16, §12): a normal PlexCollection of the
// list's movies and series that are in the library, in each Plex section
// that holds any of them. It runs after every sync -- a sync writes the
// list's status, which wakes it -- and reads what the sync remembered the
// list naming (importliststate.LoadItems).
package collection

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	plexcollection "github.com/mediactl/clustarr/pkg/plex/collection"
)

// LabelList is the UID of the ImportList a collection is kept for.
const LabelList = "importlist.clustarr.io/uid"

// resync is how often a list's collections are kept without a sync, so a
// title that reached Plex after its sync joins them.
const resync = 6 * time.Hour

// maxPrefix bounds the list's name in a collection's object name.
const maxPrefix = 200

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=importlists,verbs=get;list;watch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexcollections,verbs=get;list;watch;create;patch;delete

// Reconciler keeps every ImportList's collections.
type Reconciler struct {
	// Client reads ImportLists, Movies and Series and applies, lists and
	// deletes PlexCollections.
	Client client.Client
	// Items is clustarr-importlist, where a sync remembers what the list
	// names.
	Items events.KV
	// Placer finds the Plex section of each title; nil when the manager has
	// no Plex server, which keeps no collection.
	Placer *plexcollection.Placer
}

// SetupWithManager registers the reconciler. Every ImportList change wakes
// it, its status included: that is how a finished sync does.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("importlist-collection").
		For(&catalogv1.ImportList{}).
		WithOptions(controller.Options{RecoverPanic: new(true), ReconciliationTimeout: 5 * time.Minute}).
		Complete(r)
}

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (res ctrl.Result, err error) {
	ctx, span := tracing.Start(logging.Subsystem(ctx, "import.collection"), "importlist.collection.Reconcile")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	var il catalogv1.ImportList
	if err := r.Client.Get(ctx, req.NamespacedName, &il); err != nil {
		// A deleted list's collections go with it: each names it as owner.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	set := plexcollection.Set{
		Client: r.Client, Namespace: il.Namespace, Manager: k8s.ManagerImportCollection,
		Labels: map[string]string{clustarrv1.LabelOrigin: clustarrv1.OriginImportList, LabelList: string(il.UID)},
	}
	spec := il.Spec.Collection
	if spec == nil || !il.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, set.Keep(ctx, nil)
	}
	if r.Placer == nil {
		logging.FromContext(ctx).WarnContext(ctx, "importlist: spec.collection needs the manager's Plex server (--plex-server-url); keeping none",
			"importList", req.String())
		return ctrl.Result{}, nil
	}
	group, err := r.group(ctx, &il)
	if err != nil {
		return ctrl.Result{}, err
	}
	var want []*catalogac.PlexCollectionApplyConfiguration
	for _, at := range group.Shelves() {
		want = append(want, collectionOf(&il, at, group.Members(at)))
	}
	if err := set.Keep(ctx, want); err != nil {
		return ctrl.Result{}, fmt.Errorf("importlist %s: %w", req, err)
	}
	return ctrl.Result{RequeueAfter: resync}, nil
}

// group is the list's remembered movies and series that are in the
// library, by the section Plex holds each in.
func (r *Reconciler) group(ctx context.Context, il *catalogv1.ImportList) (*plexcollection.Group, error) {
	var group plexcollection.Group
	for _, kind := range il.Spec.Kinds {
		var newObj func() client.Object
		switch commonv1.MediaKind(kind) {
		case commonv1.MediaKindMovie:
			newObj = func() client.Object { return &catalogv1.Movie{} }
		case commonv1.MediaKindSeries:
			newObj = func() client.Object { return &catalogv1.Series{} }
		default:
			continue
		}
		items, _, err := importliststate.LoadItems(ctx, r.Items, il.Namespace, il.Name, kind)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if it.ObjectName == "" {
				continue
			}
			obj := newObj()
			if err := r.Client.Get(ctx, client.ObjectKey{Namespace: il.Namespace, Name: it.ObjectName}, obj); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return nil, fmt.Errorf("importlist: %s %s: %w", kind, it.ObjectName, err)
			}
			at, err := r.Placer.Place(ctx, obj)
			if err != nil {
				return nil, err
			}
			if at.Section != "" {
				group.Add(at, obj)
			}
		}
	}
	return &group, nil
}

// collectionOf is the whole declaration of il's collection at.
func collectionOf(il *catalogv1.ImportList, at plexcollection.Shelf, members *catalogac.PlexMembersApplyConfiguration) *catalogac.PlexCollectionApplyConfiguration {
	spec := il.Spec.Collection
	title := spec.Title
	if title == "" {
		title = il.Name
	}
	prefix := il.Name
	if len(prefix) > maxPrefix {
		prefix = prefix[:maxPrefix]
	}
	cs := catalogac.PlexCollectionSpec().
		WithLibrary(at.Section).
		WithTitle(title).
		WithItemType(at.ItemType).
		WithMembers(members)
	if spec.Summary != "" {
		cs.WithSummary(spec.Summary)
	}
	if v := spec.Visibility; v != nil {
		cs.WithVisibility(catalogac.PlexVisibility().
			WithLibraryRecommended(v.LibraryRecommended).WithHome(v.Home).WithFriendsHome(v.FriendsHome))
	}
	return catalogac.PlexCollection(plexcollection.Name("importlist-"+prefix, at), il.Namespace).
		WithOwnerReferences(metav1ac.OwnerReference().
			WithAPIVersion(catalogv1.GroupVersion.String()).WithKind("ImportList").
			WithName(il.Name).WithUID(il.UID)).
		WithSpec(cs)
}
