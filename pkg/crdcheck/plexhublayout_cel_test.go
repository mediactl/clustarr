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
package crdcheck

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// TestPlexHubLayoutEntryCEL holds what a PlexHubLayout's entry may be (the
// hub-layouts design, 2026-11-16, §1 and §6): exactly one of identifier,
// collection, collectionTitle and recommended; the recommended entry gives
// a place only, so none of its three booleans is on; and a layout lists the
// recommended collections once. status.hubs takes the mark cluster-plex
// writes on a recommender's hub. It writes through a dynamic client so an
// absent key stays absent on the wire.
func TestPlexHubLayoutEntryCEL(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test` to install the CRDs")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	dyn, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)
	ctx := context.Background()
	layouts := dyn.Resource(schema.GroupVersionResource{Group: "catalog.clustarr.io", Version: "v1alpha1", Resource: "plexhublayouts"}).Namespace("default")

	entry := func(of map[string]any, flags ...bool) map[string]any {
		e := map[string]any{"libraryRecommended": false, "home": false, "friendsHome": false}
		for k, v := range of {
			e[k] = v
		}
		for i, k := range []string{"libraryRecommended", "home", "friendsHome"} {
			if i < len(flags) {
				e[k] = flags[i]
			}
		}
		return e
	}
	layout := func(name string, hubs ...any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "PlexHubLayout",
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"library": name, "hubs": hubs},
		}}
	}
	const (
		oneOf     = "a hub is exactly one of identifier, collection, collectionTitle and recommended"
		placeOnly = "the recommended entry gives a place only"
		once      = "the recommended collections are listed once"
	)
	recent := entry(map[string]any{"identifier": "movie.recentlyadded"}, true, true, true)
	recommended := entry(map[string]any{"recommended": true})

	for _, c := range []struct {
		name string
		hubs []any
		want string
	}{
		{"recommended-second", []any{recent, recommended, entry(map[string]any{"collection": "a24"}, true)}, ""},
		{"recommended-alone", []any{recommended}, ""},
		// recommended: false is the field left out: the entry is whatever
		// else it names, and names nothing when it names nothing else.
		{"recommended-false-named", []any{entry(map[string]any{"identifier": "movie.genre", "recommended": false}, true)}, ""},
		{"recommended-false-alone", []any{entry(map[string]any{"recommended": false})}, oneOf},
		{"names-nothing", []any{entry(nil, true)}, oneOf},
		{"recommended-and-identifier", []any{entry(map[string]any{"recommended": true, "identifier": "movie.genre"})}, oneOf},
		{"recommended-and-collection", []any{entry(map[string]any{"recommended": true, "collection": "a24"})}, oneOf},
		{"recommended-and-title", []any{entry(map[string]any{"recommended": true, "collectionTitle": "A24"})}, oneOf},
		{"recommended-on-home", []any{entry(map[string]any{"recommended": true}, false, true)}, placeOnly},
		{"recommended-on-the-tab", []any{entry(map[string]any{"recommended": true}, true)}, placeOnly},
		{"recommended-on-friends-home", []any{entry(map[string]any{"recommended": true}, false, false, true)}, placeOnly},
		{"recommended-twice", []any{recommended, recent, recommended}, once},
	} {
		_, err := layouts.Create(ctx, layout(c.name, c.hubs...), metav1.CreateOptions{})
		if c.want == "" {
			require.NoError(t, err, c.name)
		} else {
			require.ErrorContains(t, err, c.want, c.name)
		}
	}

	// status.hubs carries the mark: a schema without it would drop the
	// field, and the ui would show every recommended collection as a row.
	got, err := layouts.Get(ctx, "recommended-second", metav1.GetOptions{})
	require.NoError(t, err)
	require.NoError(t, unstructured.SetNestedSlice(got.Object, []any{
		map[string]any{"identifier": "movie.recentlyadded", "title": "Recently Added Movies", "kind": "builtin", "libraryRecommended": true, "home": true, "friendsHome": true},
		map[string]any{"identifier": "custom.collection.1.42", "title": "Recommended Movies for alice", "kind": "collection", "collection": "recommended-movies-alice", "ratingKey": "42", "recommended": true, "libraryRecommended": true, "home": false, "friendsHome": true},
	}, "status", "hubs"))
	kept, err := layouts.UpdateStatus(ctx, got, metav1.UpdateOptions{})
	require.NoError(t, err)
	hubs, _, err := unstructured.NestedSlice(kept.Object, "status", "hubs")
	require.NoError(t, err)
	require.Len(t, hubs, 2)
	require.NotContains(t, hubs[0], "recommended")
	require.Equal(t, true, hubs[1].(map[string]any)["recommended"])
}
