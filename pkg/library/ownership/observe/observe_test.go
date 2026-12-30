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

package observe_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/library/ownership/observe"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

func observedStore(t *testing.T, o library.Observer) (*library.Store, *library.Schema) {
	t.Helper()
	st := librarytest.Start(t).StoreWith(t, library.Options{Observer: o})
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Episode"))
	require.NotNil(t, sch)
	return st, sch
}

func episode(status map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Episode",
		"metadata": map[string]any{"name": "pilot", "namespace": "media"},
		"spec":     map[string]any{"seriesRef": "s", "seasonNumber": int64(1), "episodeNumber": int64(1)},
	}}
	if status != nil {
		u.Object["status"] = status
	}
	return u
}

// value is a counter's value.
func value(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

func mediaFileApply(spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "MediaFile",
		"metadata": map[string]any{"name": "heat", "namespace": "media"},
		"spec":     spec,
	}}
}

type panicking struct{}

func (panicking) Observe(context.Context, *library.Schema, library.ObservedWrite, *unstructured.Unstructured, *unstructured.Unstructured) {
	panic("observer broke")
}

// TestAnObserverErrorNeverTouchesTheWrite: an observer that panics leaves
// every write as it would have been, and is counted.
func TestAnObserverErrorNeverTouchesTheWrite(t *testing.T) {
	st, sch := observedStore(t, panicking{})
	ctx := t.Context()
	before := value(t, metrics.LibraryOwnershipErrors.WithLabelValues("Episode"))
	_, err := st.Create(ctx, episode(nil), "clustarr")
	require.NoError(t, err)
	_, err = st.Apply(ctx, episode(map[string]any{"phase": "Wanted"}), "catalog", true, true)
	require.NoError(t, err)
	got, err := st.Get(ctx, sch, "media", "pilot", false)
	require.NoError(t, err)
	phase, _, _ := unstructured.NestedString(got.Object, "status", "phase")
	assert.Equal(t, "Wanted", phase, "the write landed")
	assert.Equal(t, before+2, value(t, metrics.LibraryOwnershipErrors.WithLabelValues("Episode")), "both writes' observations failed and were counted")
}

// TestEachWriteIsCheckedOnce: every write is checked once against its
// share, a create included.
func TestEachWriteIsCheckedOnce(t *testing.T) {
	st, sch := observedStore(t, observe.New(ownership.Default()))
	ctx := t.Context()
	checked := func(manager, sub string) float64 {
		return value(t, metrics.LibraryOwnershipChecked.WithLabelValues("Episode", manager, sub))
	}
	c0, s0, u0 := checked("clustarr", "main"), checked("catalog", "status"), checked("clustarr-ui", "main")
	_, err := st.Create(ctx, episode(nil), "clustarr")
	require.NoError(t, err)
	_, err = st.Apply(ctx, episode(map[string]any{"phase": "Wanted"}), "catalog", true, true)
	require.NoError(t, err)
	_, err = st.Patch(ctx, sch, "media", "pilot", []byte(`{"spec":{"monitored":false}}`), "clustarr-ui", false)
	require.NoError(t, err)
	assert.Equal(t, c0+1, checked("clustarr", "main"))
	assert.Equal(t, s0+1, checked("catalog", "status"))
	assert.Equal(t, u0+1, checked("clustarr-ui", "main"))
}

// TestALegalSequenceHasNoDivergence: the Series' status writes, catalog's
// and grab's, and a person's monitored flag compose to what server-side
// apply wrote, with nothing refused.
func TestALegalSequenceHasNoDivergence(t *testing.T) {
	st, sch := observedStore(t, observe.New(ownership.Default()))
	ctx := t.Context()
	div := func(manager, sub string) float64 {
		return value(t, metrics.LibraryOwnershipDivergences.WithLabelValues("Episode", manager, sub)) +
			value(t, metrics.LibraryOwnershipViolations.WithLabelValues("Episode", manager, sub))
	}
	before := div("catalog", "status") + div("catalog-series", "status") + div("catalog-grab", "status") + div("clustarr-ui", "main")
	_, err := st.Create(ctx, episode(nil), "clustarr")
	require.NoError(t, err)
	for _, w := range []struct {
		manager string
		status  map[string]any
	}{
		{"catalog", map[string]any{"phase": "Wanted", "hasFile": false}},
		{"catalog-series", map[string]any{"title": "Pilot", "airDate": "2020-01-01T00:00:00Z"}},
		{"catalog-grab", map[string]any{"lastSearchedAt": "2026-12-01T00:00:00Z"}},
		{"catalog", map[string]any{"phase": "Downloading"}},
		{"catalog-series", map[string]any{"title": "Pilot"}},
	} {
		_, err := st.Apply(ctx, episode(w.status), w.manager, true, true)
		require.NoError(t, err)
	}
	_, err = st.Patch(ctx, sch, "media", "pilot", []byte(`{"spec":{"monitored":false}}`), "clustarr-ui", false)
	require.NoError(t, err)
	after := div("catalog", "status") + div("catalog-series", "status") + div("catalog-grab", "status") + div("clustarr-ui", "main")
	assert.Equal(t, before, after, "no violation and no divergence")
}

// TestARefusedWriteIsAViolationAndADivergence: catalog-grab sends the
// phase, which is catalog's. Server-side apply, forcing ownership, takes
// it; static ownership refuses it. Observe mode counts both.
func TestARefusedWriteIsAViolationAndADivergence(t *testing.T) {
	st, _ := observedStore(t, observe.New(ownership.Default()))
	ctx := t.Context()
	v0 := value(t, metrics.LibraryOwnershipViolations.WithLabelValues("Episode", "catalog-grab", "status"))
	d0 := value(t, metrics.LibraryOwnershipDivergences.WithLabelValues("Episode", "catalog-grab", "status"))
	_, err := st.Create(ctx, episode(nil), "clustarr")
	require.NoError(t, err)
	_, err = st.Apply(ctx, episode(map[string]any{"phase": "Wanted"}), "catalog", true, true)
	require.NoError(t, err)
	_, err = st.Apply(ctx, episode(map[string]any{"phase": "Downloading", "lastSearchedAt": "2026-12-01T00:00:00Z"}), "catalog-grab", true, true)
	require.NoError(t, err, "observe mode refuses nothing")
	assert.Equal(t, v0+1, value(t, metrics.LibraryOwnershipViolations.WithLabelValues("Episode", "catalog-grab", "status")))
	assert.Equal(t, d0+1, value(t, metrics.LibraryOwnershipDivergences.WithLabelValues("Episode", "catalog-grab", "status")))
}

// TestARetiredWritersKeyIsNoViolationOfAnother: an annotation a person set
// with kubectl before the library left the apiserver stays where catalog's
// apply cannot reach it, in both stores, and catalog's write is clean.
func TestARetiredWritersKeyIsNoViolationOfAnother(t *testing.T) {
	st := librarytest.Start(t).StoreWith(t, library.Options{Observer: observe.New(ownership.Default())})
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("MediaFile"))
	ctx := t.Context()
	bad := func() float64 {
		return value(t, metrics.LibraryOwnershipViolations.WithLabelValues("MediaFile", "catalog", "main")) +
			value(t, metrics.LibraryOwnershipDivergences.WithLabelValues("MediaFile", "catalog", "main"))
	}
	before := bad()
	_, err := st.Apply(ctx, mediaFileApply(map[string]any{
		"path": "/a.mkv", "sizeBytes": int64(1), "modTime": "2026-12-01T00:00:00Z",
		"mediaRef": map[string]any{"kind": "movie", "name": "heat"},
	}), "import-worker", false, true)
	require.NoError(t, err)
	_, err = st.Patch(ctx, sch, "media", "heat", []byte(`{"metadata":{"annotations":{"transcode.clustarr.io/retry":"n1"}}}`), "kubectl-annotate", false)
	require.NoError(t, err)
	labels := mediaFileApply(nil)
	delete(labels.Object, "spec")
	labels.SetLabels(map[string]string{"catalog.clustarr.io/hdr": "true"})
	_, err = st.Apply(ctx, labels, "catalog", false, true)
	require.NoError(t, err)
	assert.Equal(t, before, bad())
}

// TestAFindingIsWrittenToTheFindingsFile: under CLUSTARR_OWNERSHIP_FINDINGS
// a refused write is one violation line and one divergence line, naming
// the object and the path (the strict mode a test run reads at its gate).
func TestAFindingIsWrittenToTheFindingsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "findings.jsonl")
	t.Setenv(observe.FindingsEnv, file)
	st, _ := observedStore(t, observe.New(ownership.Default()))
	ctx := t.Context()
	_, err := st.Create(ctx, episode(nil), "clustarr")
	require.NoError(t, err)
	_, err = st.Apply(ctx, episode(map[string]any{"phase": "Wanted"}), "catalog", true, true)
	require.NoError(t, err)
	_, err = st.Apply(ctx, episode(map[string]any{"phase": "Downloading"}), "catalog-grab", true, true)
	require.NoError(t, err)
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	var got []observe.Finding
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var f observe.Finding
		require.NoError(t, json.Unmarshal([]byte(line), &f))
		got = append(got, f)
	}
	require.Len(t, got, 2)
	assert.Equal(t, observe.Finding{What: "violation", Kind: "Episode", Manager: "catalog-grab", Subresource: "status", Namespace: "media", Name: "pilot", Paths: []string{"status.phase"}}, got[0])
	assert.Equal(t, "divergence", got[1].What)
	assert.Contains(t, got[1].Paths, "status.phase")
}
