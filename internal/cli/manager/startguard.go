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

package manager

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"

	"github.com/mediactl/clustarr/pkg/library"
)

// declaredResources are the custom resources whose kinds became rows
// (ADR-0030), by the resource name discovery lists them under.
var declaredResources = map[string]string{
	"movies": "Movie", "series": "Series", "artists": "Artist", "authors": "Author", "comics": "Comic",
}

// copyRunbook is the document a refused start names.
const copyRunbook = "docs/runbooks/declared-kinds-into-postgres.md"

// checkDeclaredCopy refuses to start a manager that would meet the five
// declared kinds' tables empty while their custom resources still exist
// (review of ADR-0030's cutover). With the tables empty, the collector's
// start sweep deletes every child of the five, the artwork reaper's first
// sweep deletes their artwork, and the import lists create the Movies and
// Series again under new uids, which the copy then skips by name.
//
// It refuses when discovery, which needs no RBAC, still serves one of
// movies, series, artists, authors or comics in catalog.clustarr.io and
// the store has no library.copied row for that kind in a namespace the kind
// has objects in (hack/librarycopy writes it when a kind's copy of a
// namespace finishes). A cluster whose CRDs are gone, or
// a fresh install that never had them, starts. The marker is only as true as
// the tool keeps it: it says the rows are the apiserver's objects under
// their uids. The guard cannot check that against the objects themselves
// (the new chart grants the manager no list of the five, and this runs
// before it could be given one), so the way back deletes the markers
// instead (librarycopy --forget-copy before step 10, and --reparent --write
// after it), and only a new copy writes them again. The check runs after the
// store is open and before any controller, collector or reaper is built.
func checkDeclaredCopy(ctx context.Context, disc discovery.DiscoveryInterface, store *library.Store, namespaces namespacesOf, own string) error {
	list, err := disc.ServerResourcesForGroupVersion("catalog.clustarr.io/v1alpha1")
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("discover the catalog group: %w", err)
	}
	type served struct{ kind, resource string }
	var found []served
	for _, r := range list.APIResources {
		if kind, ok := declaredResources[r.Name]; ok && r.Kind == kind {
			found = append(found, served{kind, r.Name})
		}
	}
	if len(found) == 0 {
		return nil
	}
	copied, err := store.Copied(ctx)
	if err != nil {
		return err
	}
	var missing []string
	narrowed := false
	for _, f := range found {
		// The marker is per kind and namespace: a copy of one namespace
		// says nothing of the others. Each namespace the kind has objects
		// in needs its marker (or the every-namespace one). The new chart
		// grants the manager no list of the five; when the list is
		// forbidden only its own namespace can be checked, and the error
		// says so.
		nss, err := namespaces(ctx, f.resource)
		switch {
		case apierrors.IsForbidden(err):
			nss, narrowed = []string{own}, true
		case err != nil:
			return fmt.Errorf("list the namespaces of %s: %w", f.resource, err)
		case len(nss) == 0:
			nss = []string{own}
		}
		for _, ns := range nss {
			if !library.CopiedIn(copied, f.kind, ns) {
				missing = append(missing, f.kind+" in "+ns)
			}
		}
	}
	slices.Sort(missing)
	if len(missing) == 0 {
		return nil
	}
	note := ""
	if narrowed {
		note = " (the manager may not list them, so only its own namespace " + own + " was checked for a kind it could not list)"
	}
	return fmt.Errorf("the apiserver still serves %s as custom resources and the library store holds no copy of them: "+
		"starting now would sweep their children and artwork and make the items again under new uids. "+
		"Copy them first (hack/librarycopy), as %s says%s", strings.Join(missing, ", "), copyRunbook, note)
}

// namespacesOf answers the namespaces a served resource has objects in.
type namespacesOf func(ctx context.Context, resource string) ([]string, error)

// namespacesFor lists a resource's objects' metadata, a page at a time, and
// answers their namespaces.
func namespacesFor(cfg *rest.Config) (namespacesOf, error) {
	mc, err := metadata.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("metadata client: %w", err)
	}
	return func(ctx context.Context, resource string) ([]string, error) {
		gvr := schema.GroupVersionResource{Group: "catalog.clustarr.io", Version: "v1alpha1", Resource: resource}
		seen := map[string]bool{}
		opts := metav1.ListOptions{Limit: 500}
		for {
			l, err := mc.Resource(gvr).List(ctx, opts)
			if err != nil {
				return nil, err
			}
			for _, o := range l.Items {
				seen[o.Namespace] = true
			}
			if l.Continue == "" {
				break
			}
			opts.Continue = l.Continue
		}
		return slices.Sorted(maps.Keys(seen)), nil
	}, nil
}

// checkDeclaredCopyFor is checkDeclaredCopy over a rest config, in the
// manager's namespace own.
func checkDeclaredCopyFor(ctx context.Context, cfg *rest.Config, store *library.Store, own string) error {
	disc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return fmt.Errorf("discovery: %w", err)
	}
	namespaces, err := namespacesFor(cfg)
	if err != nil {
		return err
	}
	return checkDeclaredCopy(ctx, disc, store, namespaces, own)
}
