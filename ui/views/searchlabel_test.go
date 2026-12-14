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
	"testing"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"

	"github.com/stretchr/testify/require"
)

func TestSearchLabel(t *testing.T) {
	for kind, want := range map[mediakind.Kind]string{
		mediakind.Author: "Search Monitored Books",
		mediakind.Artist: "Search Monitored Albums",
		mediakind.Comic:  "Search Monitored Issues",
		mediakind.Movie:  "Search Movie",
		mediakind.Book:   "Search Book",
	} {
		require.Equal(t, want, searchLabel(cards.LibraryItem{Kind: kind}), "kind %s", kind)
	}
	// An author carded with the audiobooks holds audiobooks, and its
	// counts are worded by them too.
	author := cards.LibraryItem{Kind: mediakind.Author, Tab: cards.TabAudiobooks}
	require.Equal(t, "Search Monitored Audiobooks", searchLabel(author))
	require.Equal(t, "1 of 6 audiobooks", availCount(Card{Kind: mediakind.Author, Tab: cards.TabAudiobooks, Avail: cards.Avail{Have: 1, Total: 6}}))
	require.Equal(t, "1 of 6 books", availCount(Card{Kind: mediakind.Author, Tab: cards.TabBooks, Avail: cards.Avail{Have: 1, Total: 6}}))
	require.Equal(t, "Audiobooks", authorXLeafNoun(AuthorXView{Item: author}))
	require.Equal(t, "Books", authorXLeafNoun(AuthorXView{}))
}
