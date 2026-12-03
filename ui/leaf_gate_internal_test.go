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
	"github.com/mediactl/clustarr/ui/views"
)

// A row reads unmonitored when its container gates it, not missing (owner,
// 2026-11-28: only monitored releases are tracked). The fan-out creates
// every album, book, issue and episode with its own flag on; one whose
// artist, author, comic or series is unmonitored reads Unmonitored to the
// controllers (itemread.Monitored) and is never searched, so its row must
// not say it is missing.
func TestARowItsContainerGatesIsUnmonitoredNotMissing(t *testing.T) {
	now := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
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
	for name, st := range map[string]views.RowStatus{
		"album":     albumStatus(albumMsg(album), true, now),
		"book":      bookStatus(bookMsg(book), true, now),
		"issue":     issueStatus(issueMsg(issue), true, now),
		"audiobook": audiobookStatus(audiobookMsg(audiobook), true, now),
		"episode":   episodeStatus(episodeMsg(episode, nil), true, now),
	} {
		assert.Equal(t, "unmonitored", st.Kind, name)
	}
}
