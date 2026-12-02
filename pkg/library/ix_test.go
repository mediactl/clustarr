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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestPutIndexReplacesAnObjectsRows: an object's index rows are its values
// of the last write, whole -- a value it no longer has is gone -- and the
// kind is recorded as indexed through the write's version.
func TestPutIndexReplacesAnObjectsRows(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	require.NoError(t, st.ResetIndex(ctx, sch, "v1"))
	require.NoError(t, st.PutIndex(ctx, sch, []library.IndexRow{{Namespace: "media", Name: "x", Values: map[string][]string{"tag": {"a", "b"}}}}, 4))
	require.NoError(t, st.PutIndex(ctx, sch, []library.IndexRow{{Namespace: "media", Name: "x", Values: map[string][]string{"tag": {"b"}}}}, 7))
	a, err := st.IndexKeys(ctx, sch, "", "tag", "a")
	require.NoError(t, err)
	assert.Empty(t, a, "a value the object no longer has is gone")
	b, err := st.IndexKeys(ctx, sch, "media", "tag", "b")
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{{Namespace: "media", Name: "x"}}, b)
	set, indexed, err := st.IndexState(ctx, sch)
	require.NoError(t, err)
	assert.Equal(t, "v1", set)
	assert.Equal(t, int64(7), indexed)

	require.NoError(t, st.PutIndex(ctx, sch, []library.IndexRow{{Namespace: "media", Name: "x", Gone: true}}, 9))
	b, err = st.IndexKeys(ctx, sch, "", "tag", "b")
	require.NoError(t, err)
	assert.Empty(t, b, "a gone object's rows go")
}

// TestIndexOrphansDropsGoneRows: the rows of an object that is no longer in
// its kind's table go; an object that is keeps its rows.
func TestIndexOrphansDropsGoneRows(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	_, err := st.Create(ctx, newIssue("kept"), "clustarr")
	require.NoError(t, err)
	require.NoError(t, st.ResetIndex(ctx, sch, "v1"))
	require.NoError(t, st.PutIndex(ctx, sch, []library.IndexRow{
		{Namespace: "default", Name: "kept", Values: map[string][]string{"tag": {"a"}}},
		{Namespace: "default", Name: "gone", Values: map[string][]string{"tag": {"a"}}},
	}, 1))
	require.NoError(t, st.IndexOrphans(ctx, sch))
	got, err := st.IndexKeys(ctx, sch, "", "tag", "a")
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{{Namespace: "default", Name: "kept"}}, got)
}
