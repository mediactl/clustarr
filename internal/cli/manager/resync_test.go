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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/test/librarytest"
)

// TestTheManagerCacheNeverResyncs (the ADR-0025 batch, C7): the manager's
// cache, built as Run builds it (libraryOptions over the library store),
// resyncs no informer. controller-runtime's default re-delivers every
// cached object about every ten hours -- for the library kinds a re-pass of
// the whole library -- and quietly brought back timed work a reconciler
// forgot to answer a due for; each answers its own now
// (docs/claude/resync-audit-2026-12.md). A per-object entry inherits the
// default unless it names its own, so none may.
func TestTheManagerCacheNeverResyncs(t *testing.T) {
	o := DefaultOptions()
	o.Namespace = "clustarr-system"
	opts, err := libraryOptions(o, librarytest.Start(t).Store(t, nil))
	require.NoError(t, err)

	require.NotNil(t, opts.Cache.SyncPeriod, "unset is controller-runtime's ten-hour default")
	assert.Zero(t, *opts.Cache.SyncPeriod, "no informer resyncs")
	for obj, by := range opts.Cache.ByObject {
		if by.SyncPeriod != nil {
			assert.Zero(t, *by.SyncPeriod, "%s's informer resyncs", fmt.Sprintf("%T", obj))
		}
	}
	require.NotNil(t, opts.NewCache, "the row cache, fed from the library store, is the cache Run builds")
}
