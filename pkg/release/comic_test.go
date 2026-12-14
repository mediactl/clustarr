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
		// The names an indexer listed for Hellblazer that were not read
		// (talos, 2026-12-14: 100 of the volume search's 100).
		{"dots for spaces", "Hellblazer.026.(1990).(digital).(Marika-Empire)", "Hellblazer", "026", 0, 1990, "", false},
		{"dots, the tags run together", "Hellblazer.014.(1988).(digitalEmpire)", "Hellblazer", "014", 0, 1988, "", false},
		{
			"dots, an extension and a reposter", "John.Constantine,.Hellblazer.-.Dead.in.America.002.(2024).(Digital).(Walkabout-Empire).cbz-xpost",
			"John Constantine, Hellblazer - Dead in America", "002", 0, 2024, "CBZ", false,
		},
		{"dots, a series that ends in a number", "Injustice.2.001.(2017).(digital).(Son.of.Ultron-Empire)", "Injustice 2", "001", 0, 2017, "", false},
		{"a scene name", "DC.Comics.-.Hellblazer.No.117.1997.HYBRID.COMIC.eBook-21A1-xpost", "Hellblazer", "117", 0, 1997, "", false},
		{"a scene name as another indexer lists it", "DC.Comics-Hellblazer.No.60.1992.HYBRID.COMIC", "Hellblazer", "60", 0, 1992, "", false},
		{"a scene name, a hyphen in the series", "Marvel.Comics.-.Spider-Man.No.5.1990.RETAIL.COMIC.eBook-GRP", "Spider-Man", "5", 0, 1990, "", false},
		{"a reposter after the extension", "Saga 001 (2012) (Digital) (Zone-Empire).cbz-xpost", "Saga", "001", 0, 2012, "CBZ", false},
		// The names an indexer listed for The Incal (2001), the year in
		// square brackets (talos, 2026-12-14: none of them was read).
		{"the year in square brackets", "The Incal 006 [2001]", "The Incal", "006", 0, 2001, "", false},
		{"a square year and a repost's count", "The Incal 002 [2001] 1", "The Incal", "002", 0, 2001, "", false},
		{"a square year and a count in brackets", "The Incal 003 [2001] [2]", "The Incal", "003", 0, 2001, "", false},
		{"a square year and tags", "The Incal 004 [2001] [humanoids] [nuther]", "The Incal", "004", 0, 2001, "", false},
		{"a square year, dots for spaces", "The.Incal.001.[2001].1", "The Incal", "001", 0, 2001, "", false},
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
		// A bare year is read only in the scene's own shape, with its "No"
		// and its COMIC tag; a year between hyphens is the volume's, not
		// the issue's, and is not read as either.
		"The.Hellblazer.015.2017.2.covers.digital.Son.of.Ultron-Empire",
		"Hellblazer - 1988 - 014",
		"DC.Comics.-.Hellblazer.No.117.1997.RETAIL.EPUB.eBook-GRP",
		"Saga.Vol.01.(2012).(Digital)",
		// A square bracket holds a year only where a round one would: no
		// year, a publisher in the brackets, a collected volume, a book.
		"The Incal 001",
		"The Incal 01 [Humanoids]",
		"The Incal v02-The Luminous Incal [1982] [digital] [Minutemen-Excelsior]",
		"The Incal Vol. 04-What is Above [1985] [digital] [Minutemen-Excelsior]",
		"Incal [2012] [digital] [The Magcians-Empire]",
		"Incal-The Epic Journey TPB DC [01 pgs] fc only",
	} {
		_, err := parseComic(title)
		assert.Error(t, err, title)
	}
}
