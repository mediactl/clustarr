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
package events_test

import (
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
)

// TestAListNobodyWritesAgainExpires: a list is rebuilt at least weekly while
// its person is here.
func TestAListNobodyWritesAgainExpires(t *testing.T) {
	clock := clockwork.NewFakeClock()
	bus := membus.New(clock)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	kv := bus.KV(events.BucketRecommendLists)
	_, err := kv.Put(t.Context(), "7.Movies", []byte("a list"))
	require.NoError(t, err)
	clock.Advance(29 * 24 * time.Hour)
	_, err = kv.Get(t.Context(), "7.Movies")
	require.NoError(t, err)
	clock.Advance(2 * 24 * time.Hour)
	_, err = kv.Get(t.Context(), "7.Movies")
	assert.ErrorIs(t, err, events.ErrKeyNotFound)
}
