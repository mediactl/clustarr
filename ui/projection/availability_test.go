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

package projection

import (
	"testing"

	"github.com/stretchr/testify/assert"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// The availability mark (style guide §7.4): a movie is one unit; a
// series' units are its episodes, a container's its children; what is
// neither on disk, in flight nor wanted-and-missing (unaired, unwanted)
// is the bare track, never red; below the cutoff is orange only while an
// upgrade is wanted; the glyph is one, by priority.
func TestAvailabilityCountsWhatIsHere(t *testing.T) {
	movie := LibraryItem{Kind: commonv1.MediaKindMovie, Monitored: true}
	tests := []struct {
		name  string
		li    LibraryItem
		want  Avail
		glyph string
	}{
		{"movie on disk", with(movie, func(l *LibraryItem) { l.HasFile = true; l.Phase = "Imported" }), Avail{Have: 1, Total: 1, Wanted: true}, ""},
		{"movie below the cutoff, monitored", with(movie, func(l *LibraryItem) { l.HasFile = true; l.Phase = "CutoffUnmet" }), Avail{Have: 1, Total: 1, Cutoff: true, Wanted: true}, "cutoff"},
		{"movie below the cutoff, unmonitored: nothing will upgrade it", with(movie, func(l *LibraryItem) { l.HasFile = true; l.Phase = "CutoffUnmet"; l.Monitored = false }), Avail{Have: 1, Total: 1}, ""},
		{"movie downloading", with(movie, func(l *LibraryItem) { l.Phase = "Downloading" }), Avail{Flight: 1, Total: 1, Wanted: true}, "flight"},
		{"movie missing", movie, Avail{Missing: 1, Total: 1, Wanted: true}, "missing"},
		{"movie unmonitored, not on disk: the bare track", with(movie, func(l *LibraryItem) { l.Monitored = false }), Avail{Total: 1}, ""},
		{"series: the unaired rest is never red", LibraryItem{Kind: commonv1.MediaKindSeries, Monitored: true, EpisodeCount: 62, EpisodeFileCount: 41, DownloadingEpisodes: 2, MissingEpisodes: 3}, Avail{Have: 41, Flight: 2, Missing: 3, Total: 62, Wanted: true}, "flight"},
		{"artist: its albums", LibraryItem{Kind: commonv1.MediaKindArtist, Monitored: true, ChildCount: 20, ChildFileCount: 19, MissingChildren: 1, HasFile: true}, Avail{Have: 19, Missing: 1, Total: 20, Wanted: true}, "missing"},
		{"a rollup ahead of the count never overflows", LibraryItem{Kind: commonv1.MediaKindSeries, Monitored: true, EpisodeCount: 2, EpisodeFileCount: 3}, Avail{Have: 3, Total: 3, Wanted: true}, ""},
		{"an artist not following new releases is wanted while an album is monitored", LibraryItem{Kind: commonv1.MediaKindArtist, ChildCount: 3, ChildFileCount: 3, ChildMonitoredCount: 1, HasFile: true}, Avail{Have: 3, Total: 3, Wanted: true}, ""},
		{"an artist with nothing monitored is not wanted", LibraryItem{Kind: commonv1.MediaKindArtist, ChildCount: 3, ChildFileCount: 3, HasFile: true}, Avail{Have: 3, Total: 3}, ""},
		{"deleting", with(movie, func(l *LibraryItem) { l.HasFile = true; l.DeleteMode = "files" }), Avail{Total: 1, Deleting: true, Wanted: true}, "deleting"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Availability(tt.li)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.glyph, got.Glyph())
		})
	}
}

func with(li LibraryItem, f func(*LibraryItem)) LibraryItem {
	f(&li)
	return li
}
