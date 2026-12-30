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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// TestImportListPlexAccountsCEL holds whose watchlists a Plex list may say
// it follows (the Home watchlists design, 2026-12-30): its own, which is
// also what saying nothing means and what every list made before the field
// says, or its Home's managed members, all of them or the ones it names;
// and names only with managed. It writes through a dynamic client so an
// absent key stays absent on the wire, and reads each admitted list back:
// no default is written into a list that says nothing.
func TestImportListPlexAccountsCEL(t *testing.T) {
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
	lists := dyn.Resource(schema.GroupVersionResource{Group: "catalog.clustarr.io", Version: "v1alpha1", Resource: "importlists"}).Namespace("default")

	const needsManaged = "members names managed members of the Plex Home: it needs accounts: managed"
	cases := []struct {
		name    string
		plex    map[string]any
		refused string // part of the refusal; empty is admitted
	}{
		{name: "nothing-said", plex: map[string]any{}},
		{name: "own", plex: map[string]any{"accounts": "own"}},
		{name: "managed", plex: map[string]any{"accounts": "managed"}},
		{name: "managed-named", plex: map[string]any{"accounts": "managed", "members": []any{"Robin", "Sam"}}},
		{name: "own-no-names", plex: map[string]any{"accounts": "own", "members": []any{}}},
		{name: "names-alone", plex: map[string]any{"members": []any{"Robin"}}, refused: needsManaged},
		{name: "own-named", plex: map[string]any{"accounts": "own", "members": []any{"Robin"}}, refused: needsManaged},
		{name: "another-word", plex: map[string]any{"accounts": "friends"}, refused: "Unsupported value"},
		{name: "a-name-twice", plex: map[string]any{"accounts": "managed", "members": []any{"Robin", "Robin"}}, refused: "Duplicate value"},
		{name: "an-empty-name", plex: map[string]any{"accounts": "managed", "members": []any{""}}, refused: "members[0]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "ImportList",
				"metadata": map[string]any{"name": tc.name},
				"spec": map[string]any{
					"kinds": []any{"movie", "series"}, "plex": tc.plex,
					"secretRef": map[string]any{"name": "plex-token"},
					"defaults":  map[string]any{"qualityProfileRef": "any", "rootFolderRef": "movies"},
				},
			}}
			made, err := lists.Create(ctx, obj, metav1.CreateOptions{})
			if tc.refused != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.refused)
				return
			}
			require.NoError(t, err)
			got, _, err := unstructured.NestedMap(made.Object, "spec", "plex")
			require.NoError(t, err)
			_, said := tc.plex["accounts"]
			_, kept := got["accounts"]
			assert.Equal(t, said, kept, "accounts is what the list said, and nothing where it said nothing: %v", got)
		})
	}
}
