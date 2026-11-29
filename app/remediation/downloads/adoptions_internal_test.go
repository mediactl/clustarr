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

package downloads

import (
	"context"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/lifecycle"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// Each entry taken as issued without a recorded hash is counted once, and
// leaves the unhashed count when an issue records its hash or the entry
// goes (TRANSITIONAL, set 17: the architect's condition on the adoption).
func TestAnAdoptionIsCountedOnceUntilItsHashIsRecorded(t *testing.T) {
	ctx := context.Background()
	b := newAdoptionBook()
	ow := owner{ref: schema.ItemRef{Kind: "Series", Ref: schema.Ref{Namespace: "media", Name: "one-piece"}}}
	adopted := func() float64 {
		var m dto.Metric
		require.NoError(t, metrics.EngineCommandAdoptionsTotal.WithLabelValues().Write(&m))
		return m.GetCounter().GetValue()
	}
	unhashed := func() float64 {
		var m dto.Metric
		require.NoError(t, metrics.EngineCommandsUnhashed.WithLabelValues().Write(&m))
		return m.GetGauge().GetValue()
	}
	a0 := adopted()

	plan := lifecycle.Plan{Adopted: []types.UID{"e1", "e2"}, Entries: []catalogv1alpha1.DownloadEntry{{UID: "e1"}, {UID: "e2"}}}
	b.note(ctx, ow, plan)
	b.note(ctx, ow, plan)
	assert.Equal(t, a0+2, adopted(), "each entry counted once")
	assert.Equal(t, 2.0, unhashed())

	b.note(ctx, ow, lifecycle.Plan{Entries: []catalogv1alpha1.DownloadEntry{{UID: "e1", CommandHash: "h"}, {UID: "e2"}}})
	assert.Equal(t, 1.0, unhashed(), "an issue recorded e1's hash")
	b.forget(ctx, []types.UID{"e2"})
	assert.Equal(t, 0.0, unhashed(), "e2 went")
	assert.Equal(t, a0+2, adopted())
}
