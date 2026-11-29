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

package metadatainputs_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
)

// An item awaiting its document asks once and records it; read again at
// any moment short of the retry it asks nothing and names the same retry;
// at the retry it asks again; and an item whose inputs moved asks at once.
// Before the ask was recorded it published on every pass (2026-11-28).
func TestAnItemAsksForItsDocumentOnceUntilTheRetry(t *testing.T) {
	now := time.Date(2026, 11, 28, 23, 30, 0, 250_000_000, time.UTC)
	first := metadatainputs.PlanAsk(nil, "inputs-a", now)
	require.True(t, first.Publish, "an item that never asked does not ask")
	require.NotNil(t, first.Dispatch)
	assert.Equal(t, metadatainputs.Seq(now), first.Dispatch.Seq)
	assert.Equal(t, now.Truncate(time.Second), first.Dispatch.DispatchedAt.Time)
	assert.Equal(t, metadatainputs.Durable, first.Dispatch.Destination)
	assert.Equal(t, "inputs-a", first.Dispatch.Inputs)
	retry := first.Dispatch.DispatchedAt.Add(pkgmetadata.RefreshRetry)
	assert.Equal(t, retry, now.Add(first.In), "the pass is not owed again at the retry")

	for _, on := range []time.Duration{time.Second, time.Minute, 30 * time.Minute, pkgmetadata.RefreshRetry - 2*time.Second} {
		at := now.Add(on)
		again := metadatainputs.PlanAsk(first.Dispatch, "inputs-a", at)
		assert.False(t, again.Publish, "asked again %s on, before the retry", on)
		assert.Same(t, first.Dispatch, again.Dispatch, "the block on record is not the one kept")
		assert.Equal(t, retry, at.Add(again.In), "read %s on, the pass names another retry", on)
	}

	at := retry
	second := metadatainputs.PlanAsk(first.Dispatch, "inputs-a", at)
	require.True(t, second.Publish, "no second ask when the retry has come")
	assert.Greater(t, second.Dispatch.Seq, first.Dispatch.Seq)
	assert.Equal(t, at, second.Dispatch.DispatchedAt.Time)

	moved := metadatainputs.PlanAsk(first.Dispatch, "inputs-b", now.Add(time.Minute))
	require.True(t, moved.Publish, "an item whose inputs moved waits out the retry of another ask")
	assert.Equal(t, "inputs-b", moved.Dispatch.Inputs)

	// The block as a status apply carries it.
	ac := metadatainputs.DispatchAC(first.Dispatch)
	require.NotNil(t, ac)
	assert.Equal(t, first.Dispatch.Seq, *ac.Seq)
	assert.Equal(t, "inputs-a", *ac.Inputs)
	assert.Nil(t, metadatainputs.DispatchAC(nil))
}
