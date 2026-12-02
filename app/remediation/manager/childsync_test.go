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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/remediation/childsync"
	"github.com/mediactl/clustarr/pkg/daily"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// The containers' fan-out memo outlives the manager in the library store:
// what one manager records, the next reads back as the same Key, written
// when it was. A memo made by another version of the fan-outs is
// forgotten, and with no usable store there is no record, which costs one
// fan-out.
func TestTheChildSyncMemoOutlivesTheManager(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	open := func(version string) *readwrite.Applied {
		a := &readwrite.Applied{DB: st.DB(), Manager: ChildSyncManager, Schemas: version}
		require.NoError(t, a.Open(ctx))
		return a
	}
	refreshed := time.Date(2026, 11, 28, 12, 0, 0, 123, time.FixedZone("west", -5*3600))
	k := childsync.KeyAt(7, refreshed)
	at := time.Date(2026, 11, 28, 17, 30, 0, 999, time.UTC)

	assert.Nil(t, ChildSyncStore(nil), "no store is no childsync.Store, not one that panics")
	unopened := ChildSyncStore(&readwrite.Applied{DB: st.DB(), Manager: ChildSyncManager, Schemas: "v1"})
	unopened.Record("series", k, at)
	_, _, ok := unopened.Last("series")
	assert.False(t, ok, "a memory that was not opened answered")

	first := open("v1")
	ChildSyncStore(first).Record("series", k, at)
	require.NoError(t, first.Flush(ctx))

	second := ChildSyncStore(open("v1"))
	got, when, ok := second.Last("series")
	require.True(t, ok, "the next manager has no record of the last one's fan-out")
	assert.Equal(t, k, got, "the Key did not come back as it was recorded")
	assert.True(t, when.Equal(at.Truncate(time.Second)), "the record's time is %s, not %s", when, at)
	_, _, ok = second.Last("another")
	assert.False(t, ok)

	// The memo of the last manager decides the next one's fan-out.
	var memo childsync.Memo
	assert.False(t, memo.Due(second, "series", k, true, at.Add(time.Hour)))
	assert.True(t, new(childsync.Memo).Due(second, "series", k, true, daily.After("series", at.Truncate(time.Second))))

	_, _, ok = ChildSyncStore(open("v2")).Last("series")
	assert.False(t, ok, "a record made by another version of the fan-outs was kept")
}
