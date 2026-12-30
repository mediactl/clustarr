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

package readwrite_test

import (
	"sort"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

var invariantIx = readwrite.InvariantIndexes{Item: "remediation.mediafile.item", Path: "remediation.mediafile.path", FloorSource: func(kind string) string { return "kind/" + kind }}

func issueObject(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Issue",
		"metadata": map[string]any{"name": name, "namespace": "default"},
		"spec":     map[string]any{"comicRef": "saga", "number": "1", "calculatedNumberCentis": int64(100)},
	}}
}

func schemaOf(t *testing.T, st *library.Store, kind string) *library.Schema {
	t.Helper()
	for _, sch := range st.Schemas() {
		if sch.GVK.Kind == kind {
			return sch
		}
	}
	t.Fatalf("no %s schema", kind)
	return nil
}

// TestEachInvariantFindsItsDrift (the ADR-0025 batch, C4; A1-11): each
// structural invariant, made to break through the store's own writes,
// answers exactly the keys that break it.
func TestEachInvariantFindsItsDrift(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	p := &readwrite.Progress{DB: st.DB()}
	issues, files := schemaOf(t, st, "Issue"), schemaOf(t, st, "MediaFile")
	kept, err := st.Create(ctx, issueObject("kept"), "clustarr")
	require.NoError(t, err)
	stale, err := st.Create(ctx, issueObject("stale"), "clustarr")
	require.NoError(t, err)
	head, err := st.Head(ctx, issues)
	require.NoError(t, err)
	// Rows the index has not reached (no index drift), then the kind's
	// floor: every row so far is at or below it. One written after it is
	// in flight -- its wakes not yet passed -- and is no drift.
	for _, name := range []string{"owed-only", "event-only"} {
		_, err = st.Create(ctx, issueObject(name), "clustarr")
		require.NoError(t, err)
	}
	floor, err := st.Head(ctx, issues)
	require.NoError(t, err)
	_, err = st.DB().ExecContext(ctx, `INSERT INTO library.cursor (source, floor) VALUES ('kind/Issue', $1)`, floor)
	require.NoError(t, err)
	_, err = st.Create(ctx, issueObject("fresh"), "clustarr")
	require.NoError(t, err)
	version := func(o *unstructured.Unstructured) int64 {
		v, err := strconv.ParseInt(o.GetResourceVersion(), 10, 64)
		require.NoError(t, err)
		return v
	}

	it, err := st.IndexStart(ctx, issues)
	require.NoError(t, err)
	require.NoError(t, st.PutIndex(ctx, issues, it.Epoch, []library.IndexRow{
		{Namespace: "default", Name: "kept", Version: version(kept), Values: map[string][]string{"comic": {"saga"}}},
		{Namespace: "default", Name: "stale", Version: version(stale) - 1, Values: map[string][]string{"comic": {"saga"}}},
		{Namespace: "default", Name: "gone", Version: 1, Values: map[string][]string{"comic": {"saga"}}},
	}, nil, head))
	ft, err := st.IndexStart(ctx, files)
	require.NoError(t, err)
	row := func(name string, values map[string][]string) library.IndexRow {
		return library.IndexRow{Namespace: "default", Name: name, Version: 1, Values: values}
	}
	require.NoError(t, st.PutIndex(ctx, files, ft.Epoch, []library.IndexRow{
		row("backs-kept", map[string][]string{invariantIx.Item: {"issue/kept"}, invariantIx.Path: {"/data/comics/a.cbz"}}),
		row("backs-nothing", map[string][]string{invariantIx.Item: {"issue/missing"}, invariantIx.Path: {"/data/comics/b.cbz"}}),
		row("twin", map[string][]string{invariantIx.Path: {"/data/comics/a.cbz"}}),
	}, nil, 0))
	_, err = st.DB().ExecContext(ctx, `INSERT INTO library.progress (kind, namespace, name, uid) VALUES
		('Issue', 'default', 'kept', 'u1'), ('Issue', 'default', 'gone', 'u2'), ('Issue', 'default', 'event-only', '')`)
	require.NoError(t, err)
	_, err = st.DB().ExecContext(ctx, `INSERT INTO library.owed (kind, namespace, name, trigger) VALUES
		('Issue', 'default', 'kept', 'S1'), ('Issue', 'default', 'gone', 'S1'), ('Issue', 'default', 'owed-only', 'S1')`)
	require.NoError(t, err)

	names := func(reason string) []string {
		t.Helper()
		keys, err := p.Invariant(ctx, st.Schemas(), reason, invariantIx, 100)
		require.NoError(t, err)
		var out []string
		for _, k := range keys {
			out = append(out, k.Kind+"/"+k.Name)
		}
		sort.Strings(out)
		return out
	}
	assert.Equal(t, []string{"Issue/gone", "MediaFile/backs-kept", "MediaFile/backs-nothing", "MediaFile/twin"}, names(readwrite.InvariantIndexOrphan),
		"index rows of objects not in their tables (the MediaFiles here are index rows only)")
	assert.Equal(t, []string{"Issue/gone"}, names(readwrite.InvariantProgressOrphan), "a passed key's row, its object gone; an event's row is not a pass")
	assert.Equal(t, []string{"Issue/gone"}, names(readwrite.InvariantOwedOrphan))
	assert.Equal(t, []string{"Issue/event-only", "Issue/stale"}, names(readwrite.InvariantProgressMissing),
		"a row at or below its kind's floor that no pass was recorded for and nothing owes: not one past the floor, not one owed, and an event's row is not a pass")
	assert.Equal(t, []string{"MediaFile/backs-nothing"}, names(readwrite.InvariantMediaRefDangling), "a file backing an Issue that is no row")
	assert.Equal(t, []string{"MediaFile/backs-kept", "MediaFile/twin"}, names(readwrite.InvariantDuplicatePath))
	assert.Equal(t, []string{"Issue/stale"}, names(readwrite.InvariantIndexStale), "indexed through its version, its index rows from an older one")
}

// TestEveryInvariantReadsByIndex (A1-11; the architect: each plan pinned):
// every invariant statement has a plan with no sequential scan when one is
// refused -- each is answerable from keys and indexes, never a read of every
// body.
func TestEveryInvariantReadsByIndex(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	for _, reason := range []string{
		readwrite.InvariantIndexOrphan, readwrite.InvariantProgressOrphan, readwrite.InvariantOwedOrphan,
		readwrite.InvariantMediaRefDangling, readwrite.InvariantDuplicatePath, readwrite.InvariantIndexStale, readwrite.InvariantProgressMissing,
	} {
		queries, err := readwrite.InvariantQueries(st.Schemas(), reason, invariantIx, 100)
		require.NoError(t, err)
		require.NotEmpty(t, queries, reason)
		for _, q := range queries {
			tx, err := st.DB().BeginTx(ctx, nil)
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`)
			require.NoError(t, err)
			var plan string
			require.NoError(t, tx.QueryRowContext(ctx, `EXPLAIN (FORMAT JSON) `+q.SQL, q.Args...).Scan(&plan))
			require.NoError(t, tx.Rollback())
			assert.NotContains(t, plan, `"Seq Scan"`, "%s of %s reads a table whole", reason, q.Kind)
			assert.NotRegexp(t, `\bbody\b|\bstatus\b`, plan, "%s of %s reads a body or a status", reason, q.Kind)
		}
	}
}
