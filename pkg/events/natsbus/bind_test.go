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
package natsbus_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/natsbus"
)

// TestAHandleTakenBeforeItsBucketExistsBindsOnceItDoes: an agent may start
// before the manager has made a bucket (clustarr-recommend-lists on the first
// roll that has it).
func TestAHandleTakenBeforeItsBucketExistsBindsOnceItDoes(t *testing.T) {
	bus, err := natsbus.New(connect(t))
	require.NoError(t, err)
	kv := bus.KV(events.BucketRecommendLists)
	_, err = kv.Put(t.Context(), "7.Movies", []byte("a list"))
	assert.ErrorIs(t, err, events.ErrBucketNotFound)
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	_, err = kv.Put(t.Context(), "7.Movies", []byte("a list"))
	require.NoError(t, err)
}
