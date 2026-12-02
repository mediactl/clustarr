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

package library_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/mediactl/clustarr/pkg/crdcheck"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
)

// TestEveryObjectRoundTrips: every kind's objects -- every list at its cap
// and every string at its length, every optional field absent, and 200
// seeded random ones -- come back from their rows exactly, holders
// included, with nothing rewritten (the native-columns design, §2.2).
func TestEveryObjectRoundTrips(t *testing.T) {
	schemas, err := library.Embedded()
	require.NoError(t, err)
	tab := ownership.Default()
	for _, sch := range schemas.Sorted() {
		t.Run(sch.GVK.Kind, func(t *testing.T) {
			l, err := sch.Layout()
			require.NoError(t, err)
			objects := map[string]*unstructured.Unstructured{
				"capped": capped(t, sch),
				"sparse": withMeta(sch, map[string]any{"spec": map[string]any{}}),
			}
			g := &writeGen{tab: tab, kind: sch.GVK.Kind, rng: rand.New(rand.NewPCG(11, 0)), root: sch.StructuralForTest()}
			for i := range 200 {
				body := map[string]any{}
				for _, sh := range g.shares() {
					for k, v := range g.body(sh, false) {
						if k == "metadata" {
							continue
						}
						body[k] = v
					}
				}
				objects[fmt.Sprint("random ", i)] = withMeta(sch, body)
			}
			for name, u := range objects {
				h := ownership.Holders{}
				for _, r := range tab.Rules(sch.GVK.Kind) {
					if r.Class == ownership.Shared {
						h[r.Path] = r.Shares
					}
				}
				rows, canon, err := l.Encode(u, h)
				require.NoError(t, err, name)
				assert.Zero(t, canon, "%s: nothing is rewritten", name)
				back, hb, err := l.Decode(rows)
				require.NoError(t, err, name)
				require.JSONEq(t, mustJSON(u.Object), mustJSON(back.Object), name)
				assert.True(t, sameHolders(h, hb), "%s: holders", name)
			}
		})
	}
}

// TestEmptyAndAbsentStayApart: an empty object, list and map each come
// back empty, and an absent one absent.
func TestEmptyAndAbsentStayApart(t *testing.T) {
	sch := librarySchema(t, "MediaFile")
	l, err := sch.Layout()
	require.NoError(t, err)
	for name, status := range map[string]map[string]any{
		"an empty object": {"transcode": map[string]any{}},
		"an absent one":   {"probeHash": "p"},
		"an empty list":   {"sidecars": []any{}},
		"an empty map":    {"handledNonces": map[string]any{}},
	} {
		u := withMeta(sch, map[string]any{"spec": map[string]any{"path": "/a"}, "status": status})
		rows, _, err := l.Encode(u, nil)
		require.NoError(t, err, name)
		back, _, err := l.Decode(rows)
		require.NoError(t, err, name)
		assert.JSONEq(t, mustJSON(u.Object), mustJSON(back.Object), name)
	}
}

// TestADateTimeComesBackCanonical: a time with an offset, or with
// nanoseconds, comes back in metav1.Time's form, to the microsecond
// Postgres keeps, and is counted.
func TestADateTimeComesBackCanonical(t *testing.T) {
	sch := librarySchema(t, "MediaFile")
	l, err := sch.Layout()
	require.NoError(t, err)
	for in, want := range map[string]string{
		"2026-01-01T01:00:00+01:00":      "2026-01-01T00:00:00Z",
		"2026-01-01T00:00:00.123456789Z": "2026-01-01T00:00:00.123456Z",
	} {
		u := withMeta(sch, map[string]any{"spec": map[string]any{"path": "/a", "modTime": in}})
		rows, canon, err := l.Encode(u, nil)
		require.NoError(t, err)
		assert.Equal(t, library.Canonical(1), canon, in)
		back, _, err := l.Decode(rows)
		require.NoError(t, err)
		got, _, _ := unstructured.NestedString(back.Object, "spec", "modTime")
		assert.Equal(t, want, got)
	}
}

func librarySchema(t *testing.T, kind string) *library.Schema {
	t.Helper()
	schemas, err := library.Embedded()
	require.NoError(t, err)
	for _, sch := range schemas.Sorted() {
		if sch.GVK.Kind == kind {
			return sch
		}
	}
	t.Fatalf("no %s", kind)
	return nil
}

// withMeta is an object of sch's kind with content and the metadata the
// store keeps.
func withMeta(sch *library.Schema, content map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": sch.GVK.GroupVersion().String(), "kind": sch.GVK.Kind,
		"metadata": map[string]any{
			"name": "x", "namespace": "media", "uid": "0b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b",
			"resourceVersion": "7", "generation": int64(2), "creationTimestamp": "2026-12-01T00:00:00Z",
			"labels":      map[string]any{"catalog.clustarr.io/kind": "movie"},
			"annotations": map[string]any{"transcode.clustarr.io/retry": "n1"},
			"finalizers":  []any{"catalog.clustarr.io/episode"},
			"ownerReferences": []any{map[string]any{
				"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Series", "name": "s",
				"uid": "1b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b", "controller": true, "blockOwnerDeletion": true,
			}},
		},
	}}
	for k, v := range content {
		u.Object[k] = v
	}
	return u
}

// capped is an object of sch's kind at its caps (crdcheck.FillToCaps).
func capped(t *testing.T, sch *library.Schema) *unstructured.Unstructured {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("schemas", "catalog.clustarr.io_"+sch.Resource+".yaml"))
	require.NoError(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(raw, &crd))
	root := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
	content := map[string]any{}
	for _, top := range []string{"spec", "status"} {
		s := root.Properties[top]
		v, _ := crdcheck.FillToCaps(&s, 8)
		content[top] = v
	}
	return withMeta(sch, content)
}
