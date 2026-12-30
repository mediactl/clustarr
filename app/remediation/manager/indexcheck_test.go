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
	"strconv"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

func driftCount(t *testing.T, kind, ix string) float64 {
	t.Helper()
	var m dto.Metric
	var c prometheus.Counter = metrics.LibraryIndexDrift.WithLabelValues(kind, ix)
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

// TestAnAuditPassChecksTheObjectsIndexRows (the ADR-0025 batch, C4; the
// architect's second condition on D-2; Postgres only by the owner's
// envtest word): the object an audit pass read, through every extractor
// registered for its kind, against the rows stored for it -- an index row
// removed by hand is one count for that index alone, and rows computed from
// another version of the object (the indexer behind) count nothing.
func TestAnAuditPassChecksTheObjectsIndexRows(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	gvk := catalogv1alpha1.GroupVersion.WithKind("Issue")
	sch := st.Schemas().For(gvk)
	require.NotNil(t, sch)
	reg := &libindex.Registry{}
	reg.Register(gvk, "comic", 1, func(o client.Object) []string { return []string{o.(*catalogv1alpha1.Issue).Spec.ComicRef} })
	reg.Register(gvk, "monitored", 1, func(o client.Object) []string {
		if ptr.Deref(o.(*catalogv1alpha1.Issue).Spec.Monitored, false) {
			return []string{"true"}
		}
		return nil
	})
	created, err := st.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Issue",
		"metadata": map[string]any{"name": "saga-1", "namespace": "media"},
		"spec":     map[string]any{"comicRef": "saga", "number": "1", "calculatedNumberCentis": int64(100), "monitored": true},
	}}, "clustarr")
	require.NoError(t, err)
	var issue catalogv1alpha1.Issue
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(created.Object, &issue))
	version, err := strconv.ParseInt(issue.ResourceVersion, 10, 64)
	require.NoError(t, err)

	index := func(at int64) {
		term, err := st.IndexStart(ctx, sch)
		require.NoError(t, err)
		_, err = st.DB().ExecContext(ctx, `DELETE FROM library.issue_ix; DELETE FROM library.issue_ixv`)
		require.NoError(t, err)
		require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{{
			Namespace: "media", Name: "saga-1", Version: at,
			Values: map[string][]string{"comic": {"saga"}, "monitored": {"true"}},
		}}, nil, at))
	}
	check := StoreIndexCheck(st, reg, k8s.MustNewScheme())
	c0, m0 := driftCount(t, "Issue", "comic"), driftCount(t, "Issue", "monitored")

	index(version)
	check.CheckIndex(context.Background(), &issue)
	assert.Equal(t, c0, driftCount(t, "Issue", "comic"), "rows that match count nothing")

	_, err = st.DB().ExecContext(ctx, `DELETE FROM library.issue_ix WHERE ix = 'comic'`)
	require.NoError(t, err)
	check.CheckIndex(context.Background(), &issue)
	assert.Equal(t, c0+1, driftCount(t, "Issue", "comic"), "a removed row is one count for its index")
	assert.Equal(t, m0, driftCount(t, "Issue", "monitored"), "and none for the others")

	index(version - 1)
	_, err = st.DB().ExecContext(ctx, `DELETE FROM library.issue_ix WHERE ix = 'comic'`)
	require.NoError(t, err)
	check.CheckIndex(context.Background(), &issue)
	assert.Equal(t, c0+1, driftCount(t, "Issue", "comic"), "rows of another version say nothing")
}
