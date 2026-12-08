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

package release

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseComicAndManga(t *testing.T) {
	tests := []struct {
		name   string
		title  string
		series string
		issue  string
		volume int
		year   int
		format string
		manga  bool
	}{
		// quality.md §7.3: rls parses title as "Saga 001", group as "Empire" —
		// both wrong; series and issue number must be split ourselves.
		{
			"western comic", "Saga 001 (2012) (Digital) (Zone-Empire).cbz",
			"Saga", "001", 0, 2012, "CBZ", false,
		},
		{
			"manga volume+chapter", "One Piece v107 c1088 (2023) (Digital) (LuffyGroup).cbz",
			"One Piece", "1088", 107, 2023, "CBZ", true,
		},
		// The forms Mylar reads beside "Series NNN (Year)" (2026-12-03:
		// each was UnableToParse, so no such release could be grabbed).
		{"a hash before the number", "Batman #1 (2016) (Digital)", "Batman", "1", 0, 2016, "", false},
		{"one digit", "Saga 1 (2012) (Digital) (Zone-Empire)", "Saga", "1", 0, 2012, "", false},
		{"a point issue", "Batman 0.5 (2020) [CBR]", "Batman", "0.5", 0, 2020, "CBR", false},
		{"a limited series' count", "Hellboy in Hell 01 (of 10) (2013) (Digital)", "Hellboy in Hell", "01", 0, 2013, "", false},
		{"a number in the series", "Fantastic Four 2099 001 (2019)", "Fantastic Four 2099", "001", 0, 2019, "", false},
		{"a count in the series", "Batman 3 Jokers 1 (of 3) (2020)", "Batman 3 Jokers", "1", 0, 2020, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := parseComic(tt.title)
			require.NoError(t, err)
			require.NotNil(t, p.Comic)
			assert.Equal(t, tt.series, p.Comic.Series)
			assert.Equal(t, tt.issue, p.Comic.Issue)
			assert.Equal(t, tt.volume, p.Comic.Volume)
			assert.Equal(t, tt.year, p.Comic.Year)
			assert.Equal(t, tt.format, p.Comic.Format)
			assert.Equal(t, tt.manga, p.Comic.Manga)
		})
	}
}

// What stays unparsed: a release without the year that tells volumes of one
// title apart, and a collected volume, which names no issue.
func TestParseComicLeavesYearlessAndCollectedReleases(t *testing.T) {
	for _, title := range []string{
		"Batman 001 (Digital) (Zone-Empire)",
		"Saga Vol. 01 (2012) (Digital)",
		"Saga (2012) Complete",
	} {
		_, err := parseComic(title)
		assert.Error(t, err, title)
	}
}
