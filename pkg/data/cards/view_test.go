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

package cards_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
)

// The library toolbar's Sort and Filter menus (design 2026-09-24, after
// Radarr's) are pure functions over the projection's items: LibraryStatus
// is the stripe under a poster, a LibraryFilter keeps the items Radarr's
// preset of that name keeps, and Arrange filters then orders a tab.

func viewItem(name string, monitored, hasFile bool, phase string, year int32, profile string) cards.LibraryItem {
	return cards.LibraryItem{
		Ref: cards.Ref{Namespace: "default", Name: name}, Title: name,
		Monitored: monitored, HasFile: hasFile, Phase: phase, Year: year, QualityProfileRef: profile,
	}
}

func names(items []cards.LibraryItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Ref.Name)
	}
	return out
}

func TestLibraryStatusFollowsRadarrsStripe(t *testing.T) {
	for name, tc := range map[string]struct {
		item cards.LibraryItem
		want string
	}{
		"on disk":            {cards.LibraryItem{HasFile: true, Monitored: true, Phase: "Imported"}, "downloaded"},
		"transcoded":         {cards.LibraryItem{HasFile: true, Monitored: true, Phase: "Transcoded"}, "downloaded"},
		"cutoff unmet":       {cards.LibraryItem{HasFile: true, Monitored: true, Phase: "CutoffUnmet"}, "cutoff-unmet"},
		"cutoff unevaluated": {cards.LibraryItem{HasFile: true, Monitored: true, Phase: "CutoffUnevaluated"}, "cutoff-unmet"},
		"downloading":        {cards.LibraryItem{Monitored: true, Phase: "Downloading"}, "downloading"},
		"delayed":            {cards.LibraryItem{Monitored: true, Phase: "Delayed"}, "downloading"},
		"grabbed":            {cards.LibraryItem{Monitored: true, Phase: "Grabbed"}, "downloading"},
		"missing":            {cards.LibraryItem{Monitored: true, Phase: "Wanted"}, "missing"},
		"unmonitored":        {cards.LibraryItem{Monitored: false, Phase: "Unmonitored"}, "unmonitored"},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, cards.LibraryStatus(tc.item))
		})
	}
}

func TestParseLibrarySortAndFilterFallBackToTheDefault(t *testing.T) {
	s, ok := cards.ParseLibrarySort(cards.TabMovies, "year")
	require.True(t, ok)
	require.Equal(t, cards.SortYear, s)
	s, ok = cards.ParseLibrarySort(cards.TabMovies, "")
	require.False(t, ok)
	require.Equal(t, cards.SortTitle, s, "an absent sort is the title")
	s, ok = cards.ParseLibrarySort(cards.TabMovies, "nope")
	require.False(t, ok)
	require.Equal(t, cards.SortTitle, s, "an unknown sort is the title")
	s, ok = cards.ParseLibrarySort(cards.TabMovies, "nextAiring")
	require.False(t, ok, "a TV sort is not a movie sort")
	require.Equal(t, cards.SortTitle, s)
	s, ok = cards.ParseLibrarySort(cards.TabTV, "nextAiring")
	require.True(t, ok)
	require.Equal(t, cards.SortNextAiring, s)

	f, ok := cards.ParseLibraryFilter(cards.TabMovies, "cutoff-unmet")
	require.True(t, ok)
	require.Equal(t, cards.FilterCutoffUnmet, f)
	f, ok = cards.ParseLibraryFilter(cards.TabMovies, "nope")
	require.False(t, ok)
	require.Equal(t, cards.FilterAll, f, "an unknown filter shows everything")
	f, ok = cards.ParseLibraryFilter(cards.TabMovies, "continuing")
	require.False(t, ok, "Sonarr's Continuing Only is TV's")
	require.Equal(t, cards.FilterAll, f)
	f, ok = cards.ParseLibraryFilter(cards.TabTV, "continuing")
	require.True(t, ok)
	require.Equal(t, cards.FilterContinuing, f)

	require.Equal(t, []cards.LibrarySort{
		cards.SortTitle, cards.SortYear, cards.SortProfile, cards.SortStatus, cards.SortAdded,
		cards.SortReleased, cards.SortRuntime, cards.SortRating, cards.SortSize,
	}, cards.LibrarySorts(cards.TabMovies))
	require.Equal(t, []cards.LibraryFilter{
		cards.FilterAll, cards.FilterMonitored, cards.FilterUnmonitored,
		cards.FilterMissing, cards.FilterWanted, cards.FilterCutoffUnmet, cards.FilterDownloading,
		cards.FilterContinuing, cards.FilterEnded,
	}, cards.LibraryFilters(cards.TabTV))
	for _, tab := range cards.Tabs() {
		for _, s := range cards.LibrarySorts(tab) {
			if s != cards.SortTitle {
				// Label falls back to "Title" for a key it does not name.
				require.NotEqual(t, "Title", s.Label(), "sort %q has its own menu label", s)
			}
		}
		for _, f := range cards.LibraryFilters(tab) {
			require.NotEmpty(t, f.Label(), "filter %q has a menu label", f)
		}
	}
	require.Equal(t, "Quality Profile", cards.SortProfile.Label())
	require.Equal(t, "Monitored Only", cards.FilterMonitored.Label())
	require.Equal(t, "Cutoff Unmet", cards.FilterCutoffUnmet.Label())
}

// TestLibraryFilterMatchesRadarrsPresets pins each preset's rule: Missing
// is monitored with nothing on disk, Wanted is Missing for a released
// item (not Pending, not Unavailable), Cutoff Unmet is monitored, on disk
// and below the profile's cutoff.
func TestLibraryFilterMatchesRadarrsPresets(t *testing.T) {
	imported := viewItem("imported", true, true, "Imported", 2016, "hd")
	cutoff := viewItem("cutoff", true, true, "CutoffUnmet", 2016, "hd")
	cutoffUnmonitored := viewItem("cutoff-unmonitored", false, true, "CutoffUnmet", 2016, "hd")
	wanted := viewItem("wanted", true, false, "Wanted", 2016, "hd")
	pending := viewItem("pending", true, false, "Pending", 0, "hd")
	unavailable := viewItem("unavailable", true, false, "Unavailable", 2027, "hd")
	unmonitoredMissing := viewItem("unmonitored-missing", false, false, "Unmonitored", 2016, "hd")

	for name, tc := range map[string]struct {
		filter cards.LibraryFilter
		want   map[string]bool
	}{
		"all": {cards.FilterAll, map[string]bool{
			"imported": true, "cutoff": true, "cutoff-unmonitored": true, "wanted": true, "pending": true, "unavailable": true, "unmonitored-missing": true,
		}},
		"monitored": {cards.FilterMonitored, map[string]bool{
			"imported": true, "cutoff": true, "wanted": true, "pending": true, "unavailable": true,
		}},
		"unmonitored": {cards.FilterUnmonitored, map[string]bool{
			"cutoff-unmonitored": true, "unmonitored-missing": true,
		}},
		"missing": {cards.FilterMissing, map[string]bool{
			"wanted": true, "pending": true, "unavailable": true,
		}},
		"wanted": {cards.FilterWanted, map[string]bool{
			"wanted": true,
		}},
		"cutoff unmet": {cards.FilterCutoffUnmet, map[string]bool{
			"cutoff": true,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, it := range []cards.LibraryItem{imported, cutoff, cutoffUnmonitored, wanted, pending, unavailable, unmonitoredMissing} {
				require.Equal(t, tc.want[it.Ref.Name], tc.filter.Matches(it), "%s under %s", it.Ref.Name, tc.filter)
			}
		})
	}
}

// TestArrangeSortsWithTitleAsTheTiebreak: every sort key orders by that
// key, then by title; desc reverses the key, not the tiebreak; the input
// is never modified.
func TestArrangeSortsWithTitleAsTheTiebreak(t *testing.T) {
	items := []cards.LibraryItem{
		viewItem("Heat", true, true, "CutoffUnmet", 1995, "hd"),
		viewItem("Alien", false, false, "Unmonitored", 1979, "sd"),
		viewItem("Arrival", true, true, "Imported", 2016, "uhd"),
		viewItem("Dune", true, false, "Downloading", 2021, "uhd"),
		viewItem("Brazil", true, false, "Wanted", 1985, "hd"),
	}
	before := names(items)

	for name, tc := range map[string]struct {
		sort cards.LibrarySort
		desc bool
		want []string
	}{
		"title":        {cards.SortTitle, false, []string{"Alien", "Arrival", "Brazil", "Dune", "Heat"}},
		"title desc":   {cards.SortTitle, true, []string{"Heat", "Dune", "Brazil", "Arrival", "Alien"}},
		"year":         {cards.SortYear, false, []string{"Alien", "Brazil", "Heat", "Arrival", "Dune"}},
		"year desc":    {cards.SortYear, true, []string{"Dune", "Arrival", "Heat", "Brazil", "Alien"}},
		"profile":      {cards.SortProfile, false, []string{"Brazil", "Heat", "Alien", "Arrival", "Dune"}},
		"profile desc": {cards.SortProfile, true, []string{"Arrival", "Dune", "Alien", "Brazil", "Heat"}},
		// Status: what needs attention first -- missing, downloading,
		// cutoff unmet, on disk, unmonitored.
		"status":      {cards.SortStatus, false, []string{"Brazil", "Dune", "Heat", "Arrival", "Alien"}},
		"status desc": {cards.SortStatus, true, []string{"Alien", "Arrival", "Heat", "Dune", "Brazil"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := cards.Arrange(items, cards.LibraryQuery{Sort: tc.sort, Desc: tc.desc, Filter: cards.FilterAll})
			require.Equal(t, tc.want, names(got))
			require.Equal(t, before, names(items), "Arrange does not reorder its input")
		})
	}
}

func TestArrangeFiltersBeforeSorting(t *testing.T) {
	items := []cards.LibraryItem{
		viewItem("Heat", true, true, "CutoffUnmet", 1995, "hd"),
		viewItem("Alien", false, false, "Unmonitored", 1979, "sd"),
		viewItem("Dune", true, false, "Downloading", 2021, "uhd"),
		viewItem("Brazil", true, false, "Wanted", 1985, "hd"),
	}
	got := cards.Arrange(items, cards.LibraryQuery{Sort: cards.SortYear, Desc: true, Filter: cards.FilterMissing})
	require.Equal(t, []string{"Dune", "Brazil"}, names(got))
	require.Empty(t, cards.Arrange(nil, cards.LibraryQuery{Sort: cards.SortTitle, Filter: cards.FilterAll}))
	require.NotNil(t, cards.Arrange(nil, cards.LibraryQuery{Sort: cards.SortTitle, Filter: cards.FilterAll}), "an empty tab is an empty slice, not nil, so the stream's manifest renders")
}

// TestJumpLetterFilesTitles: the A-Z bar files a title under its first
// letter, upper-cased, and everything else -- digits, punctuation,
// letters outside A-Z, nothing -- under #.
func TestJumpLetterFilesTitles(t *testing.T) {
	for title, want := range map[string]string{
		"Arrival": "A", "zulu": "Z", "'Round Midnight": "#", "2001: A Space Odyssey": "#", "Éclair": "#", "": "#",
	} {
		require.Equal(t, want, cards.JumpLetter(title), title)
	}
}

func TestLibraryStatusReadsDeletingFirst(t *testing.T) {
	item := cards.LibraryItem{HasFile: true, Monitored: true, Phase: "Imported", DeleteMode: "files"}
	require.Equal(t, "deleting", cards.LibraryStatus(item))
	item.Kind = "series"
	require.Equal(t, "deleting", cards.LibraryStatus(item))
}
