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
	"fmt"
	"maps"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// TestPlexRecommendedRowsCEL holds the rules the recommender's rows added
// to a recommended PlexCollection (the recommender design, 2026-12-16,
// §5.10): spec.recommended.rows is 1 to 10, more than one row is for one
// person (at most one user), spec.labels holds at most 8 labels none of
// which has a comma, a pipe or an equals sign, and status.recommended.rows
// holds at most 10. It writes through a dynamic client so an absent key
// stays absent on the wire.
func TestPlexRecommendedRowsCEL(t *testing.T) {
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
	cols := dyn.Resource(schema.GroupVersionResource{Group: "catalog.clustarr.io", Version: "v1alpha1", Resource: "plexcollections"}).Namespace("default")

	collection := func(name string, recommended map[string]any, spec map[string]any) *unstructured.Unstructured {
		s := map[string]any{"library": "Movies", "title": name, "itemType": "movie", "recommended": recommended}
		maps.Copy(s, spec)
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "PlexCollection",
			"metadata": map[string]any{"name": name}, "spec": s,
		}}
	}
	const oneRule = "more than one row is for one person: name at most one user"

	// rows: 1 to 10, and defaulted to 1.
	made, err := cols.Create(ctx, collection("default-rows", map[string]any{}, nil), metav1.CreateOptions{})
	require.NoError(t, err)
	rows, _, _ := unstructured.NestedInt64(made.Object, "spec", "recommended", "rows")
	require.EqualValues(t, 1, rows, "a recommended collection is Top picks alone unless it asks for more")
	for _, c := range []struct {
		name string
		rows int64
		ok   bool
	}{
		{"rows-1", 1, true}, {"rows-10", 10, true}, {"rows-0", 0, false}, {"rows-11", 11, false}, {"rows-neg", -1, false},
	} {
		_, err := cols.Create(ctx, collection(c.name, map[string]any{"rows": c.rows}, nil), metav1.CreateOptions{})
		if c.ok {
			require.NoError(t, err, c.name)
		} else {
			require.Error(t, err, c.name)
		}
	}

	// More than one row is for one person.
	for _, c := range []struct {
		name  string
		rows  int64
		users []any
		ok    bool
	}{
		{"many-rows-no-users", 6, nil, true},
		{"many-rows-one-user", 6, []any{"alice"}, true},
		{"many-rows-two-users", 6, []any{"alice", "bob"}, false},
		{"two-rows-two-users", 2, []any{"alice", "bob"}, false},
		{"one-row-two-users", 1, []any{"alice", "bob"}, true},
	} {
		rec := map[string]any{"rows": c.rows}
		if c.users != nil {
			rec["users"] = c.users
		}
		_, err := cols.Create(ctx, collection(c.name, rec, nil), metav1.CreateOptions{})
		if c.ok {
			require.NoError(t, err, c.name)
		} else {
			require.ErrorContains(t, err, oneRule, c.name)
		}
	}

	// spec.labels: at most 8, none with a comma, a pipe or an equals sign.
	nine := make([]any, 9)
	eight := make([]any, 8)
	for i := range nine {
		nine[i] = fmt.Sprintf("label-%d", i)
		if i < 8 {
			eight[i] = nine[i]
		}
	}
	for _, c := range []struct {
		name   string
		labels []any
		ok     bool
	}{
		{"labels-rec", []any{"clustarr-rec-13371337"}, true},
		{"labels-eight", eight, true},
		{"labels-nine", nine, false},
		{"labels-comma", []any{"a,b"}, false},
		{"labels-pipe", []any{"a|b"}, false},
		{"labels-equals", []any{"a=b"}, false},
		{"labels-empty", []any{""}, false},
	} {
		_, err := cols.Create(ctx, collection(c.name, map[string]any{}, map[string]any{"labels": c.labels}), metav1.CreateOptions{})
		if c.ok {
			require.NoError(t, err, c.name)
		} else {
			require.Error(t, err, c.name)
		}
	}

	// status.recommended.rows: at most 10.
	row := func(i int) any {
		return map[string]any{"kind": "pool", "key": fmt.Sprintf("pool-p%d", i), "title": "More like", "titles": int64(6)}
	}
	for _, c := range []struct {
		n  int
		ok bool
	}{{10, true}, {11, false}} {
		got, err := cols.Get(ctx, "rows-10", metav1.GetOptions{})
		require.NoError(t, err)
		var items []any
		for i := range c.n {
			items = append(items, row(i))
		}
		require.NoError(t, unstructured.SetNestedSlice(got.Object, items, "status", "recommended", "rows"))
		_, err = cols.UpdateStatus(ctx, got, metav1.UpdateOptions{})
		if c.ok {
			require.NoError(t, err, "%d rows", c.n)
		} else {
			require.Error(t, err, "%d rows", c.n)
		}
	}
}
