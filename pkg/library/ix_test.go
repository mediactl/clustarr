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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

func tagRow(name string, version int64, tags ...string) library.IndexRow {
	return library.IndexRow{Namespace: "media", Name: name, Version: version, Values: map[string][]string{"tag": tags}}
}

func indexKeys(t *testing.T, st *library.Store, sch *library.Schema, ix, value string) []types.NamespacedName {
	t.Helper()
	got, err := st.IndexKeys(t.Context(), sch, "", ix, value)
	require.NoError(t, err)
	return got
}

// TestPutIndexReplacesAnObjectsRows: an object's index rows are its values
// of the last write, whole -- a value it no longer has is gone -- and the
// kind is recorded as indexed through the write's version.
func TestPutIndexReplacesAnObjectsRows(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	term, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{tagRow("x", 4, "a", "b")}, nil, 4))
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{tagRow("x", 7, "b")}, nil, 7))
	assert.Empty(t, indexKeys(t, st, sch, "tag", "a"), "a value the object no longer has is gone")
	b, err := st.IndexKeys(ctx, sch, "media", "tag", "b")
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{{Namespace: "media", Name: "x"}}, b)
	indexed, _, err := st.IndexState(ctx, sch)
	require.NoError(t, err)
	assert.Equal(t, int64(7), indexed)

	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{{Namespace: "media", Name: "x", Version: 9, Gone: true}}, nil, 9))
	assert.Empty(t, indexKeys(t, st, sch, "tag", "b"), "a gone object's rows go")
}

// TestIndexOrphansDropsGoneRows: the rows of an object that is no longer in
// its kind's table go; an object that is keeps its rows.
func TestIndexOrphansDropsGoneRows(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	_, err := st.Create(ctx, newIssue("kept"), "clustarr")
	require.NoError(t, err)
	term, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{
		{Namespace: "default", Name: "kept", Version: 1, Values: map[string][]string{"tag": {"a"}}},
		{Namespace: "default", Name: "gone", Version: 1, Values: map[string][]string{"tag": {"a"}}},
	}, nil, 1))
	require.NoError(t, st.IndexOrphans(ctx, sch))
	assert.Equal(t, []types.NamespacedName{{Namespace: "default", Name: "kept"}}, indexKeys(t, st, sch, "tag", "a"))
}

// TestADeposedIndexerCannotWrite (B2b): a second term fences the first --
// the first's next write is refused whole and writes nothing -- and the
// second's rows stand.
func TestADeposedIndexerCannotWrite(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	old, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	current, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	require.NoError(t, st.PutIndex(ctx, sch, current.Epoch, []library.IndexRow{tagRow("x", 5, "new")}, nil, 5))

	err = st.PutIndex(ctx, sch, old.Epoch, []library.IndexRow{tagRow("x", 9, "stale"), tagRow("y", 9, "stale")}, nil, 9)
	require.ErrorIs(t, err, library.ErrIndexFenced)
	assert.Empty(t, indexKeys(t, st, sch, "tag", "stale"), "a fenced write writes nothing")
	assert.Equal(t, []types.NamespacedName{{Namespace: "media", Name: "x"}}, indexKeys(t, st, sch, "tag", "new"))
	indexed, _, err := st.IndexState(ctx, sch)
	require.NoError(t, err)
	assert.Equal(t, int64(5), indexed, "a fenced write moves nothing forward")
	require.ErrorIs(t, st.ResetIndexes(ctx, sch, old.Epoch, map[string]int{"tag": 2}, nil), library.ErrIndexFenced)
	require.ErrorIs(t, st.IndexesBuilt(ctx, sch, old.Epoch, []string{"tag"}), library.ErrIndexFenced)
}

// TestAnOlderWriteLeavesTheNewerRows (B2b): within a term, a write computed
// from an older version of an object than its rows were never replaces
// them; a rebuild may write the same version again.
func TestAnOlderWriteLeavesTheNewerRows(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	term, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{tagRow("x", 12, "twelve")}, nil, 12))
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{tagRow("x", 10, "ten")}, nil, 12))
	assert.Empty(t, indexKeys(t, st, sch, "tag", "ten"))
	assert.Len(t, indexKeys(t, st, sch, "tag", "twelve"), 1, "the newer rows stand")
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{tagRow("x", 12, "same")}, nil, 12))
	assert.Len(t, indexKeys(t, st, sch, "tag", "twelve"), 1, "a normal write at the same version is a repeat, left alone")
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{tagRow("x", 12, "rebuilt")}, []string{"tag"}, 0))
	assert.Len(t, indexKeys(t, st, sch, "tag", "rebuilt"), 1, "a rebuild writes the same version again")
}

// TestAPageIsFourStatements (B2b): a page of any size is written in at most
// four statements -- the fenced state update, the versions, the deletes and
// the inserts -- not a round trip per object or value.
func TestAPageIsFourStatements(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	term, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	for _, size := range []int{1, 50, 500} {
		rows := make([]library.IndexRow, 0, size)
		for i := range size {
			rows = append(rows, tagRow(fmt.Sprintf("o%d-%d", size, i), int64(i+1), "a", "b", "c"))
		}
		before := library.IndexStatementsForTest()
		require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, rows, nil, int64(size)))
		assert.Equal(t, int64(4), library.IndexStatementsForTest()-before, "a page of %d objects", size)
	}
	assert.Len(t, indexKeys(t, st, sch, "tag", "c"), 551)
}

// TestAChangedIndexRebuildsAloneWhileTheOthersKeepTheirRows (B2b): a reset
// of one index empties its rows and marks it rebuilding; every other index
// of the kind keeps its rows and stays usable, and a gone index's rows and
// state go.
func TestAChangedIndexRebuildsAloneWhileTheOthersKeepTheirRows(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	term, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	require.NoError(t, st.ResetIndexes(ctx, sch, term.Epoch, map[string]int{"kept": 1, "changed": 1, "dropped": 1}, nil))
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{{
		Namespace: "media", Name: "x", Version: 3,
		Values: map[string][]string{"kept": {"k"}, "changed": {"c"}, "dropped": {"d"}},
	}}, nil, 3))
	require.NoError(t, st.IndexesBuilt(ctx, sch, term.Epoch, []string{"kept", "changed", "dropped"}))

	require.NoError(t, st.ResetIndexes(ctx, sch, term.Epoch, map[string]int{"changed": 2}, []string{"dropped"}))
	assert.Len(t, indexKeys(t, st, sch, "kept", "k"), 1, "an unchanged index keeps its rows")
	assert.Empty(t, indexKeys(t, st, sch, "changed", "c"), "a changed index is emptied")
	assert.Empty(t, indexKeys(t, st, sch, "dropped", "d"), "a gone index's rows go")
	_, versions, err := st.IndexState(ctx, sch)
	require.NoError(t, err)
	assert.Equal(t, map[string]library.IndexVersion{"kept": {Version: 1}, "changed": {Version: 2, Rebuilding: true}}, versions)

	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{{
		Namespace: "media", Name: "x", Version: 3,
		Values: map[string][]string{"changed": {"c2"}},
	}}, []string{"changed"}, 0))
	assert.Len(t, indexKeys(t, st, sch, "kept", "k"), 1, "a rebuild writes only its own index's rows")
	assert.Len(t, indexKeys(t, st, sch, "changed", "c2"), 1)
	indexed, _, err := st.IndexState(ctx, sch)
	require.NoError(t, err)
	assert.Equal(t, int64(3), indexed, "a rebuild moves nothing forward")
}

// TestARebuildingIndexIsNotUsable (B2b): a reader off the leader is told an
// index being rebuilt, or one never built, is not usable -- never shown its
// partial rows as the answer -- and a built one is.
func TestARebuildingIndexIsNotUsable(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	usable := func(ix string) bool {
		ok, err := st.IndexUsable(ctx, sch, ix)
		require.NoError(t, err)
		return ok
	}
	assert.False(t, usable("tag"), "never built")
	term, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	require.NoError(t, st.ResetIndexes(ctx, sch, term.Epoch, map[string]int{"tag": 1}, nil))
	assert.False(t, usable("tag"), "being rebuilt")
	require.NoError(t, st.IndexesBuilt(ctx, sch, term.Epoch, []string{"tag"}))
	assert.True(t, usable("tag"))
}

// TestIndexFirstReadsInValueOrder (B3, A1-20): the keys under a prefix of
// an index, in bytewise value order, at most limit, of one namespace when
// it is named -- the oldest first of a value ending in a UTC time.
func TestIndexFirstReadsInValueOrder(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	term, err := st.IndexStart(ctx, sch)
	require.NoError(t, err)
	row := func(ns, name, v string) library.IndexRow {
		return library.IndexRow{Namespace: ns, Name: name, Version: 1, Values: map[string][]string{"oldest": {v}}}
	}
	require.NoError(t, st.PutIndex(ctx, sch, term.Epoch, []library.IndexRow{
		row("media", "c", "missing/2026-03-01T00:00:00Z"),
		row("media", "a", "missing/2026-01-01T00:00:00Z"),
		row("media", "never", "missing/0001-01-01T00:00:00Z"),
		row("media", "b", "missing/2026-02-01T00:00:00Z"),
		row("other", "z", "missing/2025-01-01T00:00:00Z"),
		row("media", "cut", "cutoffUnmet/2020-01-01T00:00:00Z"),
	}, nil, 1))
	got, err := st.IndexFirst(ctx, sch, "media", "oldest", "missing/", 3)
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{{Namespace: "media", Name: "never"}, {Namespace: "media", Name: "a"}, {Namespace: "media", Name: "b"}}, got)
	all, err := st.IndexFirst(ctx, sch, "", "oldest", "missing/", 10)
	require.NoError(t, err)
	assert.Len(t, all, 5, "every namespace, and no value outside the prefix")
	assert.Equal(t, "never", all[0].Name)
}
