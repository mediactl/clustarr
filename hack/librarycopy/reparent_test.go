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

package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

type reparentHarness struct {
	srv *librarytest.Server
	dyn dynamic.Interface
	api client.Client
}

func newReparentHarness(t *testing.T) *reparentHarness {
	t.Helper()
	srv := librarytest.Start(t)
	// The five CRDs as the way back restores them: from the schema files.
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../pkg/library/schemas"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, env.Stop()) })
	dyn, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)
	api, err := client.New(cfg, client.Options{Scheme: runtime.NewScheme()})
	require.NoError(t, err)
	return &reparentHarness{srv: srv, dyn: dyn, api: api}
}

type scenario struct {
	st           *library.Store
	series       *library.Schema
	oldCollector *readwrite.Collector
	dyn          dynamic.Interface
	dump         string
	oldUID       string
	newUID       string
}

// scenario is a store holding an Episode owned by Series "<name>" under
// the uid the dump holds, and an apiserver holding that Series under the
// uid it was restored with.
func (h *reparentHarness) scenario(t *testing.T, name string) *scenario {
	t.Helper()
	dsn := h.srv.DSN(t)
	st, err := library.Open(t.Context(), dsn, library.Options{Migrate: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	// The old release's store: the five are not its kinds.
	old := library.Schemas{}
	for gk, sch := range st.Schemas() {
		switch gk.Kind {
		case "Movie", "Series", "Artist", "Author", "Comic":
		default:
			old[gk] = sch
		}
	}
	oldStore, err := library.Open(t.Context(), dsn, library.Options{Schemas: old})
	require.NoError(t, err)
	t.Cleanup(func() { _ = oldStore.Close() })

	s := &scenario{st: st, dyn: h.dyn, oldUID: "11111111-2222-3333-4444-555555555555"}
	for _, sch := range st.Schemas().Sorted() {
		if sch.GVK.Kind == "Series" {
			s.series = sch
		}
	}
	gvr := s.series.GVK.GroupVersion().WithResource(s.series.Resource)
	created, err := h.dyn.Resource(gvr).Namespace("default").Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Series",
		"metadata": map[string]any{"name": name},
		"spec":     map[string]any{"tvdbID": int64(1), "qualityProfileRef": "hd", "rootFolderRef": "tv"},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	s.newUID = string(created.GetUID())

	episode := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Episode",
		"metadata": map[string]any{
			"name": "ep", "namespace": "default", "uid": "99999999-0000-0000-0000-000000000001",
			"ownerReferences": []any{map[string]any{
				"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Series", "name": name,
				"uid": s.oldUID, "controller": true, "blockOwnerDeletion": true,
			}},
			"managedFields": []any{map[string]any{
				"manager": "clustarr", "operation": "Update", "apiVersion": "catalog.clustarr.io/v1alpha1",
				"fieldsType": "FieldsV1",
				"fieldsV1":   map[string]any{"f:metadata": map[string]any{"f:ownerReferences": map[string]any{`k:{"uid":"` + s.oldUID + `"}`: map[string]any{}}}},
			}},
		},
		"spec": map[string]any{"seriesRef": name, "seasonNumber": int64(1), "episodeNumber": int64(1)},
	}}
	var episodeSch *library.Schema
	for _, sch := range st.Schemas().Sorted() {
		if sch.GVK.Kind == "Episode" {
			episodeSch = sch
		}
	}
	wrote, err := st.CopyIn(t.Context(), episodeSch, episode)
	require.NoError(t, err)
	require.True(t, wrote)

	s.dump = dumpFor(t, name, s.oldUID)
	s.oldCollector = &readwrite.Collector{Store: oldStore, Owners: h.api}
	return s
}

func (s *scenario) reparent(t *testing.T, write bool) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := reparent(t.Context(), s.dyn, s.st, []*library.Schema{s.series}, reparentOptions{dump: s.dump, namespace: "default", page: 500, write: write, out: &out})
	return out.String(), err
}

func (s *scenario) episodeOwnerUID(t *testing.T) string {
	t.Helper()
	var uid string
	require.NoError(t, s.st.DB().QueryRowContext(t.Context(),
		`SELECT body->'metadata'->'ownerReferences'->0->>'uid' FROM library.episode WHERE name = 'ep'`).Scan(&uid))
	return uid
}

func (s *scenario) episodeExists(t *testing.T) bool {
	t.Helper()
	var n int
	require.NoError(t, s.st.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM library.episode WHERE name = 'ep'`).Scan(&n))
	return n == 1
}

