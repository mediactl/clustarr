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

package agent

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/internal/cli/librarycli"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestAnAgentCacheNeverResyncs (the ADR-0025 batch, C7; the architect): an
// agent's cache, built as Run builds it -- managerOptions, and for a domain
// that reads the library the read-only wiring over the store -- resyncs no
// informer, as the manager's does. An agent registers no event handler
// today (docs/claude/resync-audit-2026-12.md), so a resync replayed into
// nothing; one that did would turn the ten-hour replay of every library
// object into a burst of records and requests at the manager.
func TestAnAgentCacheNeverResyncs(t *testing.T) {
	store := librarytest.Start(t).Store(t, nil)
	for _, domain := range Domains() {
		t.Run(domain, func(t *testing.T) {
			o := DefaultOptions()
			o.Domain = domain
			opts := managerOptions(o)
			if readsLibrary(domain) {
				_, err := librarycli.WireReadOnly(&opts, store)
				require.NoError(t, err)
			}
			require.NotNil(t, opts.Cache.SyncPeriod, "unset is controller-runtime's ten-hour default")
			assert.Zero(t, *opts.Cache.SyncPeriod, "no informer resyncs")
			for obj, by := range opts.Cache.ByObject {
				if by.SyncPeriod != nil {
					assert.Zero(t, *by.SyncPeriod, "%s's informer resyncs", fmt.Sprintf("%T", obj))
				}
			}
		})
	}
}
