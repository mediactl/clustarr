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

package series

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// A Series' document is due when the Series' own wake for it lands, and a
// pass before that -- past the bare ttl, inside the spread -- leaves it be
// (movie's test of the same name). On talos (2026-11-28) a Series inside
// its spread was refreshed by a manager's start: MetadataReady, Ready, the
// phase and the seasons moved.
func TestASeriesDocumentIsDueAtItsWakeNotAtTheBareTTL(t *testing.T) {
	refreshed := time.Date(2026, 11, 27, 21, 0, 0, 0, time.UTC)
	s := &catalogv1alpha1.Series{}
	s.UID = "e25133b1-9cb6-4bfb-826a-0e3276e2cd30"
	s.Status.Metadata = &catalogv1alpha1.SeriesMetadata{RefreshedAt: metav1.NewTime(refreshed)}
	ttl := metadata.RefreshTTL(commonv1.MediaKindSeries, first(seriesRefreshStateAt(s, refreshed)), refreshed)
	spread := metadata.RefreshSpread(ttl, string(s.UID))
	require.Greater(t, spread, time.Minute, "setup: the series has no spread to be inside")
	wake := refreshed.Add(ttl + spread)

	for _, at := range []time.Duration{time.Hour, ttl - time.Second, ttl, ttl + spread/2, ttl + spread - time.Second} {
		now := refreshed.Add(at)
		due, in := documentDue(s, now)
		assert.False(t, due, "the document is due %s after its refresh; its wake is at %s", at, ttl+spread)
		assert.Equal(t, wake, now.Add(in), "a pass %s after the refresh asks for another wake than the one on record", at)
	}
	due, in := documentDue(s, wake)
	assert.True(t, due, "the document is not due when its wake lands")
	assert.Equal(t, metadata.RefreshRetry, in)
}

func first(state string, _ time.Time) string { return state }
