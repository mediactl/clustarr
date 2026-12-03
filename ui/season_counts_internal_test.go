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

package ui

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/views"
)

// A season's availability bar reads its episodes as their rows do (style
// guide §7.4): aired, monitored and not on disk is missing; a grab in
// flight or waiting is in flight; unaired and unmonitored are neither, so
// they are not counted, never red; nor is an episode its series does not
// want (owner, 2026-11-28: only monitored releases are tracked).
func TestSeasonCountsReadTheEpisodesAsTheirRows(t *testing.T) {
	now := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	aired := metav1.NewTime(now.AddDate(0, -1, 0))
	future := metav1.NewTime(now.AddDate(0, 1, 0))
	off := false
	ep := func(season int32, st catalogv1.EpisodeStatus, monitored *bool) *pb.Episode {
		e := catalogv1.Episode{}
		e.Spec.SeasonNumber, e.Spec.Monitored, e.Status = season, monitored, st
		return episodeMsg(&e, nil)
	}
	episodes := []*pb.Episode{
		ep(1, catalogv1.EpisodeStatus{AirDate: &aired, HasFile: true}, nil),
		ep(1, catalogv1.EpisodeStatus{AirDate: &aired}, nil),
		ep(1, catalogv1.EpisodeStatus{AirDate: &aired, Phase: catalogv1.EpisodePhaseDownloading}, nil),
		ep(1, catalogv1.EpisodeStatus{AirDate: &future}, nil),
		ep(1, catalogv1.EpisodeStatus{AirDate: &aired}, &off),
		ep(2, catalogv1.EpisodeStatus{AirDate: &aired}, nil),
		// Its own flag on, its series' off: the controllers read it
		// Unmonitored (itemread.Monitored) and never search it.
		ep(3, catalogv1.EpisodeStatus{AirDate: &aired, Phase: catalogv1.EpisodePhaseUnmonitored}, nil),
	}
	seasons := []views.SeasonRow{{Number: 1, Episodes: 5, Files: 1}, {Number: 2, Episodes: 1}, {Number: 3, Episodes: 1}}
	withSeasonCounts(seasons, episodes, now)
	assert.Equal(t, int32(1), seasons[0].Missing, "the aired, monitored episode without a file")
	assert.Equal(t, int32(1), seasons[0].Downloading)
	assert.Equal(t, int32(3), seasons[0].Tracked(), "on disk, in flight and missing; never the unaired or the unmonitored")
	assert.Equal(t, int32(1), seasons[1].Missing)
	assert.Equal(t, int32(0), seasons[2].Missing, "an unmonitored series' episode is never missing")
	assert.Equal(t, "idle", seasons[2].CountState())
	assert.Equal(t, "1 episode", seasons[2].CountWords(), "nothing tracked: its episodes alone")
}
