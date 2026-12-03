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

package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1alpha1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/ui/mediakind"
)

// FieldManager is the field manager every write in this package is made
// as. It is pkg/k8s.ManagerUI's value, restated here because ui/ never
// imports pkg/k8s (see the package doc); TestFieldManagerIsK8sManagerUI
// pins the two together.
const FieldManager = "clustarr-ui"

// LabelOrigin marks an object this package created; its value is always
// [OriginUI]. It is on every Search and LibraryScan the UI creates, and on
// nothing else.
const (
	LabelOrigin = clustarrv1alpha1.LabelOrigin
	OriginUI    = clustarrv1alpha1.OriginUI
)

// Sentinel errors. A handler maps [ErrInvalid] to 400 and [ErrNoWriter] to
// 503; anything else is the apiserver's own error, wrapped, so
// apierrors.IsNotFound and friends still work through errors.Is/As.
var (
	// ErrInvalid is returned, before any request is sent, for an empty
	// namespace or name or a kind that is not a catalog media kind.
	ErrInvalid = errors.New("actions: invalid request")

	// ErrNoWriter is returned by an [Actions] built with no [Writer]: a ui
	// process with no cluster configured renders its pages and refuses its
	// actions.
	ErrNoWriter = errors.New("actions: no cluster writer configured")
)

// Creator is the one method [SearchNow] and [Rescan] need. A
// controller-runtime client.Client satisfies it.
type Creator interface {
	Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error
}

// Patcher is the one method [SetMonitored] needs. A controller-runtime
// client.Client satisfies it.
type Patcher interface {
	Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error
}

// Deleter is the delete a [Writer] carries.
type Deleter interface {
	Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error
}

// Getter is the one read an action that writes a list under the version it
// read needs: the object as it stands.
type Getter interface {
	Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error
}

// Writer is everything this package ever asks of the cluster: create,
// patch and, since the Settings page configures its kinds (settings CRUD
// design, 2026-09-24), delete. Not Update, Apply or Status --
// config/rbac/ui_role.yaml grants no verb that would let any of those
// succeed, and ui/guard_test.go bans the calls.
type Writer interface {
	Creator
	Patcher
	Deleter
}

// monitorable is one catalog kind whose spec.monitored the UI can toggle:
// the plural resource RBAC names it by, and a constructor for the typed
// object the patch is sent through.
type monitorable struct {
	resource  string
	newObject func() client.Object
}

// monitorables is every mediakind.Kind -- which is exactly the set of
// catalog kinds with a top-level spec.monitored, and the set a Search's
// spec.mediaRef.kind may name. The resource names are RBAC's; the envtest
// holds them to the resource the apiserver actually routes each object to,
// and test/guards/ui_rbac_test.go holds the role to them.
var monitorables = map[mediakind.Kind]monitorable{
	mediakind.Movie:     {"movies", func() client.Object { return &catalogv1alpha1.Movie{} }},
	mediakind.Series:    {"series", func() client.Object { return &catalogv1alpha1.Series{} }},
	mediakind.Episode:   {"episodes", func() client.Object { return &catalogv1alpha1.Episode{} }},
	mediakind.Artist:    {"artists", func() client.Object { return &catalogv1alpha1.Artist{} }},
	mediakind.Album:     {"albums", func() client.Object { return &catalogv1alpha1.Album{} }},
	mediakind.Author:    {"authors", func() client.Object { return &catalogv1alpha1.Author{} }},
	mediakind.Book:      {"books", func() client.Object { return &catalogv1alpha1.Book{} }},
	mediakind.Audiobook: {"audiobooks", func() client.Object { return &catalogv1alpha1.Audiobook{} }},
	mediakind.Comic:     {"comics", func() client.Object { return &catalogv1alpha1.Comic{} }},
	mediakind.Issue:     {"issues", func() client.Object { return &catalogv1alpha1.Issue{} }},
}

// MediaKinds returns, sorted, every kind of item an action names.
func MediaKinds() []mediakind.Kind {
	kinds := make([]mediakind.Kind, 0, len(monitorables))
	for k := range monitorables {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	return kinds
}

// Grant is one RBAC permission: Verb on Resource in API group Group.
type Grant struct {
	Group    string
	Resource string
	Verb     string
}

// Grants returns every RBAC permission the actions that still write to the
// cluster themselves need, and nothing else: create on each [AddableKinds]
// kind (Add New, 2026-09-29; a Comic, an Audiobook and a standalone Book
// since the 2026-11-10 design §9.1), patch on each catalog kind in
// [MediaKinds] (the Edit dialog, artwork, the image-set policy), plus --
// Task G3-4, the Settings page -- patch on each kind [settingsGrants]
// (settings.go) names. An action asked of the data service (ADR-0028)
// needs none: the list shrinks as the actions move, to nothing.
// It is a declaration, not a computation -- the envtest proves the §A3.2
// actions hit exactly their share of this on a real apiserver, and
// test/guards/ui_rbac_test.go proves ui_role.yaml grants exactly this whole
// set as its only write verbs. envtest does not enforce RBAC, so without
// that pair an action the role does not cover would pass every test and
// fail only in a cluster.
func Grants() []Grant {
	group := catalogv1alpha1.GroupVersion.Group
	// The searches, the scans and what an item is asked whatever its kind
	// are the data service's to write (ADR-0028; items.go, search.go,
	// scan.go): they need no grant of the ui's.
	var grants []Grant
	for _, kind := range AddableKinds {
		grants = append(grants, Grant{Group: group, Resource: monitorables[kind].resource, Verb: "create"})
	}
	for _, kind := range MediaKinds() {
		grants = append(grants, Grant{Group: group, Resource: monitorables[kind].resource, Verb: "patch"})
	}
	grants = append(grants, configGrants()...)
	grants = append(grants, plexCollectionGrants()...)
	grants = append(grants, plexHubLayoutGrants()...)
	return grants
}

// validateItem is the shared precondition of the actions on one item.
func validateItem(namespace string, kind mediakind.Kind, name string) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("%w: need a namespace and a name (got %q/%q)", ErrInvalid, namespace, name)
	}
	if _, ok := monitorables[kind]; !ok {
		return fmt.Errorf("%w: %q is not a catalog media kind (want one of %v)", ErrInvalid, kind, MediaKinds())
	}
	return nil
}

// Actions is how the rest of ui/ reaches this package: the three actions as
// methods, over a [Writer] it holds unexported. A handler holding an
// *Actions can search, rescan and toggle monitored, and has no way to reach
// Create or Patch for anything else.
//
// A nil *Actions, or one built from a nil Writer, is valid and returns
// [ErrNoWriter] from every method.
type Actions struct {
	w Writer
	// data is the manager's data service (ADR-0028): what an action moved
	// off the cluster writer calls.
	data Data
}

// New returns an [Actions] over w. cmd/ui (internal/cli/ui) builds w from a
// controller-runtime client.Client; tests pass a fake.
func New(w Writer) *Actions {
	return &Actions{w: w}
}

// plexCollectionGrants are the writes the Collections page held on the
// cluster before it asked the data service (ADR-0028); the ui's role keeps
// them until it holds no write at all.
func plexCollectionGrants() []Grant {
	group := catalogv1alpha1.GroupVersion.Group
	return []Grant{
		{Group: group, Resource: "plexcollections", Verb: "create"},
		{Group: group, Resource: "plexcollections", Verb: "patch"},
		{Group: group, Resource: "plexcollections", Verb: "delete"},
	}
}

// plexHubLayoutGrants are the Hubs page's, likewise.
func plexHubLayoutGrants() []Grant {
	group := catalogv1alpha1.GroupVersion.Group
	return []Grant{
		{Group: group, Resource: "plexhublayouts", Verb: "create"},
		{Group: group, Resource: "plexhublayouts", Verb: "patch"},
		{Group: group, Resource: "plexhublayouts", Verb: "delete"},
	}
}
