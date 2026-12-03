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
	"context"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// setPath sets the value at a dotted path of an object, making what is
// between.
func setPath(obj map[string]any, path string, v any) {
	segs := strings.Split(path, ".")
	at := obj
	for _, s := range segs[:len(segs)-1] {
		next, ok := at[s].(map[string]any)
		if !ok {
			next = map[string]any{}
			at[s] = next
		}
		at = next
	}
	at[segs[len(segs)-1]] = v
}

// valuesOf are the values a typed column's field takes in the seeded rows:
// none (absent), and by type what the CRD admits, an empty string included.
func valuesOf(c library.TypedColumn) []any {
	switch c.Type {
	case library.TypeBoolean:
		return []any{nil, true, false}
	case library.TypeInteger:
		return []any{nil, int64(0), int64(5), int64(12), int64(10), int64(-3), int64(9)}
	case library.TypeBigint:
		return []any{nil, int64(0), int64(5), int64(12), int64(10), int64(-3), int64(5368709120)}
	default:
		return []any{nil, "a", "b", "Ab", "", "10", "9", "x_y", "100%"}
	}
}

// seedKind writes rows of the kind through CopyIn, each field of the
// registry given one of its values by a seeded random choice, over two
// namespaces. It answers the rows' names.
func seedKind(t *testing.T, st *library.Store, sch *library.Schema, n int) {
	t.Helper()
	rng := rand.New(rand.NewSource(7))
	for i := range n {
		obj := map[string]any{
			"apiVersion": sch.GVK.GroupVersion().String(), "kind": sch.GVK.Kind,
			"metadata": map[string]any{"name": fmt.Sprintf("r%02d", i), "namespace": []string{"default", "other"}[i%2]},
			"spec":     map[string]any{},
		}
		for _, c := range sch.TypedColumns() {
			vals := valuesOf(c)
			if v := vals[rng.Intn(len(vals))]; v != nil {
				setPath(obj, c.Path, v)
			}
		}
		if _, ok := obj["status"]; !ok {
			delete(obj, "status")
		}
		wrote, err := st.CopyIn(t.Context(), sch, &unstructured.Unstructured{Object: obj})
		require.NoError(t, err)
		require.True(t, wrote)
	}
}

// namesOf lists the rows a query picks, in the order they come.
func namesOf(ctx context.Context, c *library.ReadClient, sch *library.Schema, q library.RowQuery) ([]string, error) {
	var out []string
	_, err := c.ListBytes(ctx, sch, q, func(r library.Raw) error {
		out = append(out, r.Namespace+"/"+r.Name)
		return nil
	})
	return out, err
}

// queriesFor are the queries a typed column answers: every clause the planner
// rewrites, on values the rows hold and values no row can, ordered and not.
func queriesFor(c library.TypedColumn) []library.RowQuery {
	pool := []string{"", "a", "Ab", "10", "9", "5", "05", "+5", "-3", "0", "12", "5368709120", "99999999999999999999", "true", "false", "True", "x_y", "100%", " 5", "5.0"}
	var out []library.RowQuery
	for _, v := range pool {
		out = append(out,
			library.RowQuery{Where: []library.RowMatch{{Path: c.Path, Values: []string{v}}}},
			library.RowQuery{Where: []library.RowMatch{{Path: c.Path, Values: []string{v}, OrAbsent: true}}},
		)
	}
	out = append(out,
		library.RowQuery{Where: []library.RowMatch{{Path: c.Path, Values: []string{"a", "5", "true", "10"}}}},
		library.RowQuery{Where: []library.RowMatch{{Path: c.Path, Values: []string{"nonsense", "05"}}}},
		library.RowQuery{Where: []library.RowMatch{{Path: c.Path, OrAbsent: true}}},
		library.RowQuery{Where: []library.RowMatch{{Path: c.Path, Values: []string{"false"}, OrAbsent: true}}, Namespace: "other"},
	)
	for _, desc := range []bool{false, true} {
		for _, num := range []bool{false, true} {
			o := library.RowOrder{Path: c.Path, Descending: desc, Numeric: num}
			out = append(out,
				library.RowQuery{OrderBy: []library.RowOrder{o}},
				library.RowQuery{OrderBy: []library.RowOrder{o}, Limit: 7},
				library.RowQuery{OrderBy: []library.RowOrder{o}, Limit: 5, Continue: "o5", Where: []library.RowMatch{{Path: c.Path, OrAbsent: true, Values: []string{"a", "5", "false"}}}},
			)
		}
	}
	if c.Type == library.TypeText {
		for _, text := range []string{"a", "A", "x_y", "%", "_", "10", "zzz"} {
			out = append(out, library.RowQuery{Search: text, SearchPaths: []string{c.Path}})
		}
	}
	return out
}

// TestATypedColumnAnswersEveryQueryShapeAsTheJSONDid holds each kind's typed
// paths against the JSON reads: every Where, OrAbsent, Order (text and
// numeric, either way, paged) and Search the rows can be asked, and the
// count, must be exactly what the same query answers with typed reads off.
// The rows hold, per field, absent, ”, zero, negative and wide values.
func TestATypedColumnAnswersEveryQueryShapeAsTheJSONDid(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	rc := library.NewReadClient(nil, st, false)
	for _, sch := range st.Schemas().Sorted() {
		seedKind(t, st, sch, 48)
		plain := sch.WithJSONReadsForTest()
		for _, c := range sch.TypedColumns() {
			t.Run(sch.GVK.Kind+"/"+c.Name, func(t *testing.T) {
				var nonEmpty, readsColumn int
				for i, q := range queriesFor(c) {
					got, gerr := namesOf(t.Context(), rc, sch, q)
					want, werr := namesOf(t.Context(), rc, plain, q)
					require.Equal(t, werr != nil, gerr != nil, "query %d %+v: typed %v, JSON %v", i, q, gerr, werr)
					if gerr == nil {
						unordered := len(q.OrderBy) == 0
						if unordered {
							slices.Sort(got)
							slices.Sort(want)
						}
						require.Equal(t, want, got, "query %d %+v", i, q)
						if len(got) > 0 {
							nonEmpty++
						}
						gc, err := rc.CountRows(t.Context(), sch, q)
						require.NoError(t, err)
						wc, err := rc.CountRows(t.Context(), plain, q)
						require.NoError(t, err)
						require.Equal(t, wc, gc, "count of query %d %+v", i, q)
					}
					page, _, _, _, err := rc.RowsPageSQLForTest(t.Context(), sch, q, 10, 0)
					if err == nil && strings.Contains(page, `"`+c.Name+`"`) {
						readsColumn++
					}
				}
				assert.Positive(t, nonEmpty, "no query found a row: the rows do not exercise the column")
				assert.Positive(t, readsColumn, "no query read the column %s: the typed read is not wired", c.Name)
			})
		}
	}
}

// TestAValueThatIsNoNumberOrBooleanMatchesNothingAndIsNoError: an integer
// column asked for "05", "x" or a number past int64, and a boolean one for
// "True", answers no row, as the JSON text comparison did, and the query is
// not refused.
func TestAValueThatIsNoNumberOrBooleanMatchesNothingAndIsNoError(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	rc := library.NewReadClient(nil, st, false)
	sch := st.Schemas().Sorted()[0]
	for _, s := range st.Schemas().Sorted() {
		if s.GVK.Kind == "Episode" {
			sch = s
		}
	}
	seedKind(t, st, sch, 30)
	for _, c := range []struct {
		path string
		vals []string
	}{
		{"spec.seasonNumber", []string{"05", "x", "99999999999999999999", "+5", "5.0", " 5"}},
		{"status.hasFile", []string{"True", "1", "yes", ""}},
	} {
		got, err := namesOf(t.Context(), rc, sch, library.RowQuery{Where: []library.RowMatch{{Path: c.path, Values: c.vals}}})
		require.NoError(t, err, c.path)
		assert.Empty(t, got, c.path)
	}
	// And a good value beside the bad ones still matches.
	all, err := namesOf(t.Context(), rc, sch, library.RowQuery{Where: []library.RowMatch{{Path: "spec.seasonNumber", Values: []string{"5", "x"}}}})
	require.NoError(t, err)
	only, err := namesOf(t.Context(), rc, sch, library.RowQuery{Where: []library.RowMatch{{Path: "spec.seasonNumber", Values: []string{"5"}}}})
	require.NoError(t, err)
	assert.NotEmpty(t, only)
	assert.Equal(t, only, all)
}
