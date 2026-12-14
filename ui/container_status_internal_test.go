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

// One status word a container (R4-item-other-3, the designer's ruling
// R4-content-B3): a leaf whose own flag is on (its bookmark filled, its
// action "Unmonitor") but whose container keeps it unmonitored reads
// "<Container> Unmonitored", so the page says why; a leaf whose own flag is
// off still reads "Unmonitored". Through each kind's real status function.
func TestALeafItsContainerKeepsOffNamesTheContainer(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	aired := metav1.NewTime(now.AddDate(-1, 0, 0))
	album := &catalogv1.Album{}
	album.Status.Phase = catalogv1.AlbumPhaseUnmonitored
	book := &catalogv1.Book{}
	book.Status.Phase = catalogv1.BookPhaseUnmonitored
	issue := &catalogv1.Issue{}
	issue.Status.Phase, issue.Status.Date = catalogv1.IssuePhaseUnmonitored, &aired
	audiobook := &catalogv1.Audiobook{}
	audiobook.Status.Phase = catalogv1.AudiobookPhaseUnmonitored
	episode := &catalogv1.Episode{}
	episode.Status.Phase, episode.Status.AirDate = catalogv1.EpisodePhaseUnmonitored, &aired

	for name, tc := range map[string]struct {
		on, off     func() views.RowStatus
		label, gist string
	}{
		"album": {
			func() views.RowStatus { return albumStatus(albumMsg(album), true, now) },
			func() views.RowStatus { return albumStatus(albumMsg(album), false, now) },
			"Artist Unmonitored", "The artist is not monitored, so this album is not searched",
		},
		"book": {
			func() views.RowStatus { return bookStatus(bookMsg(book), true, now) },
			func() views.RowStatus { return bookStatus(bookMsg(book), false, now) },
			"Author Unmonitored", "The author is not monitored, so this book is not searched",
		},
		"audiobook": {
			func() views.RowStatus { return audiobookStatus(audiobookMsg(audiobook), true, now) },
			func() views.RowStatus { return audiobookStatus(audiobookMsg(audiobook), false, now) },
			"Author Unmonitored", "The author is not monitored, so this audiobook is not searched",
		},
		"issue": {
			func() views.RowStatus { return issueStatus(issueMsg(issue), true, now) },
			func() views.RowStatus { return issueStatus(issueMsg(issue), false, now) },
			"Volume Unmonitored", "The volume is not monitored, so this issue is not searched",
		},
		"episode, its series unknown": {
			func() views.RowStatus { return episodeStatus(episodeMsg(episode, nil), true, now) },
			func() views.RowStatus { return episodeStatus(episodeMsg(episode, nil), false, now) },
			"Series Unmonitored", "The series is not monitored, so this episode is not searched",
		},
		"episode of a season that is off": {
			func() views.RowStatus { return episodeRowIn("ns", episodeMsg(episode, nil), "Season", now).Status },
			func() views.RowStatus { return episodeStatusIn(episodeMsg(episode, nil), false, "Season", now) },
			"Season Unmonitored", "The season is not monitored, so this episode is not searched",
		},
	} {
		on := tc.on()
		assert.Equal(t, views.RowStatus{Kind: "unmonitored", Label: tc.label, Title: tc.gist}, on, name)
		off := tc.off()
		assert.Equal(t, "unmonitored", off.Kind, name)
		assert.Equal(t, "Unmonitored", off.Label, "%s: its own flag off reads the plain word", name)
	}
}

// An episode's container is the season while the series is on and the
// season off; the series otherwise.
func TestAnEpisodesContainerIsTheOneThatIsOff(t *testing.T) {
	on, off := true, false
	season := func(n int32, m *bool) *pb.SeasonSpec { return &pb.SeasonSpec{Number: n, Monitored: m} }
	for name, tc := range map[string]struct {
		series *pb.Series
		want   string
	}{
		"season off":          {&pb.Series{Monitored: &on, Seasons: []*pb.SeasonSpec{season(1, &off)}}, "Season"},
		"series off":          {&pb.Series{Monitored: &off, Seasons: []*pb.SeasonSpec{season(1, &on)}}, "Series"},
		"both off":            {&pb.Series{Monitored: &off, Seasons: []*pb.SeasonSpec{season(1, &off)}}, "Series"},
		"neither, so unknown": {&pb.Series{Monitored: &on}, "Series"},
	} {
		assert.Equal(t, tc.want, episodeContainer(tc.series, 1), name)
	}
}
