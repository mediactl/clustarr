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

package movie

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

// A Movie's document is due when the Movie's own wake for it lands, and a
// pass before that -- past the bare ttl, inside the spread -- leaves it be
// and asks to be woken at the same moment the pass before it asked for. On
// talos (2026-11-28) two films inside their spread were refreshed by a
// manager's start: MetadataReady, Ready and the phase moved, a day before
// the wake they had on record.
func TestAMoviesDocumentIsDueAtItsWakeNotAtTheBareTTL(t *testing.T) {
	refreshed := time.Date(2026, 11, 27, 21, 0, 0, 0, time.UTC)
	m := &catalogv1alpha1.Movie{}
	m.UID = "b6d84cdd-98d2-423a-8b3c-bdf80deaab3e"
	m.Status.Metadata = &catalogv1alpha1.MovieMetadata{RefreshedAt: metav1.NewTime(refreshed)}
	ttl := metadata.RefreshTTL(commonv1.MediaKindMovie, first(movieRefreshStateAt(m.Status.Metadata, refreshed)), refreshed)
	spread := metadata.RefreshSpread(ttl, string(m.UID))
	require.Greater(t, spread, time.Minute, "setup: the film has no spread to be inside")
	wake := refreshed.Add(ttl + spread)

	for _, at := range []time.Duration{time.Hour, ttl - time.Second, ttl, ttl + spread/2, ttl + spread - time.Second} {
		now := refreshed.Add(at)
		due, in := documentDue(m, now)
		assert.False(t, due, "the document is due %s after its refresh; its wake is at %s", at, ttl+spread)
		assert.Equal(t, wake, now.Add(in), "a pass %s after the refresh asks for another wake than the one on record", at)
	}
	due, in := documentDue(m, wake)
	assert.True(t, due, "the document is not due when its wake lands")
	assert.Equal(t, metadata.RefreshRetry, in)
}

func first(state string, _ time.Time) string { return state }

// A film released 29½ days before its document was refreshed is "released
// recently" (a day's ttl) for twelve hours more, and an old release (a
// week's) by the time that day has run: it is due a week on, and every
// pass before then names that moment, on either side of the window's end.
// Read from the state at the asking moment, a pass inside the window named
// a day on and one after it a week on.
func TestAMoviesDueMomentDoesNotMoveWhenItsRecentWindowCloses(t *testing.T) {
	refreshed := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	released := metav1.NewTime(refreshed.Add(-ReleasedRecentWindow + 12*time.Hour))
	m := &catalogv1alpha1.Movie{}
	m.UID = "b6d84cdd-98d2-423a-8b3c-bdf80deaab3e"
	m.Status.Metadata = &catalogv1alpha1.MovieMetadata{
		Status: catalogv1alpha1.MovieReleaseStatusReleased, DigitalRelease: &released, RefreshedAt: metav1.NewTime(refreshed),
	}
	week := 7 * 24 * time.Hour
	want := refreshed.Add(week + metadata.RefreshSpread(week, string(m.UID)))
	for _, at := range []time.Duration{time.Hour, 11 * time.Hour, 13 * time.Hour, 25 * time.Hour, 6 * 24 * time.Hour} {
		now := refreshed.Add(at)
		due, in := documentDue(m, now)
		require.False(t, due, "%s on", at)
		assert.Equal(t, want, now.Add(in), "read %s on, the pass names another due moment", at)
	}
}
