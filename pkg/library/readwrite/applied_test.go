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
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestTheApplyMemoryOutlivesTheManager: what one manager's applies left is
// known to the next, by the rule the in-memory one answers by (the same
// declaration, the item still at the version it left); a memory that was
// not written before the manager died knows nothing of that apply; one made
// under other schemas is forgotten; another field manager's is not touched.
func TestTheApplyMemoryOutlivesTheManager(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	d1, d2 := sha256.Sum256([]byte("one")), sha256.Sum256([]byte("two"))
	open := func(manager, schemas string) *readwrite.Applied {
		a := &readwrite.Applied{DB: st.DB(), Manager: manager, Schemas: schemas}
		require.NoError(t, a.Open(ctx))
		return a
	}

	unopened := &readwrite.Applied{DB: st.DB(), Manager: "catalog", Schemas: "s1"}
	unopened.Applied("u0", "1", d1)
	assert.False(t, unopened.Unchanged("u0", "1", d1), "a memory that was not opened answered")

	first := open("catalog", "s1")
	assert.False(t, first.Unchanged("u1", "7", d1), "an item never applied is known unchanged")
	first.Applied("u1", "7", d1)
	assert.True(t, first.Unchanged("u1", "7", d1), "the manager that applied does not know it")
	require.NoError(t, first.Flush(ctx))
	first.Applied("u3", "1", d1) // the manager dies before this is written

	other := open("catalog-grab", "s1")
	other.Applied("u1", "7", d2)
	require.NoError(t, other.Flush(ctx))

	second := open("catalog", "s1")
	assert.True(t, second.Unchanged("u1", "7", d1), "the next manager does not know what the last applied")
	assert.False(t, second.Unchanged("u1", "8", d1), "an item written since is known unchanged")
	assert.False(t, second.Unchanged("u1", "7", d2), "another declaration is known unchanged")
	assert.False(t, second.Unchanged("u2", "7", d1))
	assert.False(t, second.Unchanged("u3", "1", d1), "an apply whose memory was never written is known")
	assert.False(t, second.Unchanged("", "s1", d1), "the row naming the schemas answers as an item")

	// A newer apply replaces the row.
	second.Applied("u1", "9", d2)
	require.NoError(t, second.Flush(ctx))
	third := open("catalog", "s1")
	assert.True(t, third.Unchanged("u1", "9", d2))
	assert.False(t, third.Unchanged("u1", "7", d1))

	// Other schemas: the memory is forgotten, this manager's alone.
	fourth := open("catalog", "s2")
	assert.False(t, fourth.Unchanged("u1", "9", d2), "a memory made under other schemas answers")
	var n int
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT count(*) FROM library.applied WHERE manager = 'catalog'`).Scan(&n))
	assert.Equal(t, 1, n, "the forgotten memory's rows are still stored")
	assert.True(t, open("catalog-grab", "s1").Unchanged("u1", "7", d2), "another field manager's memory was forgotten with it")
}

// TestTheApplyMemoryIsWrittenBehindThePass: Run writes what was applied
// without the pass waiting, once more as the manager stops, and a write
// that fails stays owed.
func TestTheApplyMemoryIsWrittenBehindThePass(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	d := sha256.Sum256([]byte("one"))
	stored := func(uid string) bool {
		var n int
		require.NoError(t, st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM library.applied WHERE uid = $1 AND manager = 'catalog'`, uid).Scan(&n))
		return n == 1
	}
	a := &readwrite.Applied{DB: st.DB(), Manager: "catalog", Schemas: "s1", FlushEvery: 10 * time.Millisecond}
	require.NoError(t, a.Open(t.Context()))

	// A write that fails keeps what it held.
	a.Applied("u1", "1", d)
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	require.Error(t, a.Flush(gone))
	assert.False(t, stored("u1"))
	require.NoError(t, a.Flush(t.Context()))
	assert.True(t, stored("u1"), "a failed write lost what it held")

	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	a.Applied("u2", "1", d)
	require.Eventually(t, func() bool { return stored("u2") }, 5*time.Second, 5*time.Millisecond, "Run never wrote an apply")
	// Applied as the manager stops: Run's last write holds it.
	a.Applied("u3", "1", d)
	stop()
	require.NoError(t, <-done)
	assert.True(t, stored("u3"), "what was applied as the manager stopped was not written")
}
