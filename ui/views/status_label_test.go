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

package views

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// TestStatusLabelReadsAnUnmonitoredContainerAsUnmonitored: the Status fact
// of an artist, an author or a comic with nothing on disk and nothing
// wanted reads Unmonitored, as a series' does, not Radarr's Missing, which
// stays the word for a movie or a book without a file (2026-11-10 design
// §9.1); a container with missing children reads Missing.
func TestStatusLabelReadsAnUnmonitoredContainerAsUnmonitored(t *testing.T) {
	for _, kind := range []mediakind.Kind{mediakind.Artist, mediakind.Author, mediakind.Comic, mediakind.Series} {
		require.Equal(t, "Unmonitored", statusLabel(cards.LibraryItem{Kind: kind, Monitored: false, Phase: "Unmonitored"}), kind)
		require.Equal(t, "Unmonitored", statusLabel(cards.LibraryItem{Kind: kind, Monitored: true, Phase: "Ready"}), "%s with nothing wanted", kind)
	}
	for _, kind := range []mediakind.Kind{mediakind.Artist, mediakind.Author, mediakind.Comic} {
		require.Equal(t, "Missing", statusLabel(cards.LibraryItem{Kind: kind, Monitored: true, MissingChildren: 2}), kind)
		require.Equal(t, "Downloaded", statusLabel(cards.LibraryItem{Kind: kind, Monitored: true, HasFile: true}), kind)
	}
	for _, kind := range []mediakind.Kind{mediakind.Movie, mediakind.Book, mediakind.Audiobook} {
		require.Equal(t, "Missing", statusLabel(cards.LibraryItem{Kind: kind, Monitored: false, Phase: "Unmonitored"}), kind)
	}
}

// A grid's count names the kinds of tile it shows, each through countOf,
// joined with a comma, a kind at 0 left out (2026-12-14, R5-grids-other-1:
// Books' 2 authors and 9 books read "11 authors"); a tab of one kind is
// unchanged. Books' Add names both of its kinds.
func TestTheCountNamesTheKindsItsGridShows(t *testing.T) {
	require.Equal(t, "1,295 movies", countPhrase(cards.TabMovies, 1295, KindsOf(nil)))
	require.Equal(t, "387 artists", countPhrase(cards.TabMusic, 387, nil))
	require.Equal(t, "1 series", countPhrase(cards.TabTV, 1, nil))
	two := KindsOf([]mediakind.Kind{mediakind.Author, mediakind.Book, mediakind.Author, mediakind.Book, mediakind.Book})
	require.Equal(t, "2 authors, 3 books", countPhrase(cards.TabBooks, 5, two))
	require.Equal(t, "9 books", countPhrase(cards.TabBooks, 9, map[mediakind.Kind]int{mediakind.Book: 9}))
	require.Equal(t, "2 authors", countPhrase(cards.TabAudiobooks, 2, map[mediakind.Kind]int{mediakind.Author: 2}))
	require.Equal(t, "1 author, 1 audiobook", countPhrase(cards.TabAudiobooks, 2, map[mediakind.Kind]int{mediakind.Author: 1, mediakind.Audiobook: 1}))
	require.Equal(t, "1,200 books", countPhrase(cards.TabBooks, 1200, map[mediakind.Kind]int{mediakind.Book: 1200}))
	nouns := strings.Split(gridNounsAttr(cards.TabBooks), "|")
	require.Len(t, nouns, 2)
	require.Equal(t, []string{"author", "author", "authors"}, strings.Fields(nouns[0]))
	require.Equal(t, []string{"book", "book", "books"}, strings.Fields(nouns[1]))
	require.Empty(t, gridNounsAttr(cards.TabMovies))
	// HIG title case, a verb and a noun, no article and no "new"
	// (R6-carried-review-f4f-8).
	for tab, want := range map[cards.Tab]string{
		cards.TabMovies:     "Add Movie",
		cards.TabTV:         "Add Series",
		cards.TabAnime:      "Add Anime",
		cards.TabMusic:      "Add Artist",
		cards.TabBooks:      "Add Author or Book",
		cards.TabComics:     "Add Comic",
		cards.TabAudiobooks: "Add Audiobook",
	} {
		require.Equal(t, want, addTitle(tab), tab)
	}
}

// TestCardLabelAndTabWordsForTheSixTabs: a card without a year is its title
// alone (an artist's, an author's; 2026-11-10 design §9.1), and each tab
// names what it holds and what it adds (design D1).
func TestCardLabelAndTabWordsForTheSixTabs(t *testing.T) {
	require.Equal(t, "Björk", cardLabel(Card{Title: "Björk", Kind: mediakind.Artist}))
	require.Equal(t, "Saga (2012)", cardLabel(Card{Title: "Saga", Year: 2012, Kind: mediakind.Comic}))
	for tab, want := range map[cards.Tab][3]string{
		cards.TabMovies:     {"Movies", "movie", "movies"},
		cards.TabTV:         {"TV", "series", "series"},
		cards.TabMusic:      {"Music", "artist", "artists"},
		cards.TabBooks:      {"Books", "author", "authors or books"},
		cards.TabComics:     {"Comics", "comic", "comics"},
		cards.TabAudiobooks: {"Audiobooks", "audiobook", "authors or audiobooks"},
	} {
		require.Equal(t, want[0], tabLabel(tab), tab)
		require.Equal(t, want[1], addLabel(tab), tab)
		require.Equal(t, want[2], findNoun(tab), tab)
	}
}
