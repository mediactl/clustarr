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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/release"
)

// bookCase is one release of a book search: the item's authors, the row
// as the search gives it, and how the row names it.
type bookCase struct {
	name     string
	kind     mediakind.Kind
	creators []string
	row      ReleaseRow
	want     releaseName
}

// bookCases are names as indexers hold them: the owner's two (2026-12-30),
// the direct indexer's composition (app/indexer/clients.libgenRelease:
// "Authors - Title (Year) [EXT]", the title the site's own), the scene and
// posted names the parser's tests hold (pkg/release/book_test.go) and the
// names of 2026-12-14 that no shape reads (pkg/release/book_words.go).
func bookCases() []bookCase {
	dostoyevsky := []string{"Fyodor Dostoyevsky"}
	rowling := []string{"J.K. Rowling"}
	return []bookCase{
		{
			"the owner's scene name: the author's words in the other order, no break before the title",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "Dostoyevsky.Fyodor.The.Double.2017.RETAIL.EPUB.eBook", Quality: "EPUB", Protocol: "usenet"},
			releaseName{Name: "The Double", By: "Fyodor Dostoyevsky", Year: "2017", Notes: []string{"RETAIL"}},
		},
		{
			"the same with its group, which is a badge",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "Dostoyevsky.Fyodor.The.Double.2017.RETAIL.EPUB.eBook-CTO", Quality: "EPUB", Protocol: "usenet", Group: "CTO"},
			releaseName{Name: "The Double", By: "Fyodor Dostoyevsky", Year: "2017", Notes: []string{"RETAIL"}},
		},
		{
			"the owner's edition and year",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "Fyodor Dostoyevsky - The Double and The Gambler (Everyman's Library Classics) (2005) [AZW3]", Quality: "AZW3", Protocol: "direct"},
			releaseName{Name: "The Double and The Gambler", By: "Fyodor Dostoyevsky", Year: "2005", Editions: []string{"Everyman's Library Classics"}},
		},
		{
			"a direct name's authors are the by-line as written",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "Fyodor Dostoyevsky & Constance Garnett - The Double (2017) [EPUB]", Quality: "EPUB", Protocol: "direct"},
			releaseName{Name: "The Double", By: "Fyodor Dostoyevsky & Constance Garnett", Year: "2017"},
		},
		{
			"a group that opens with its year gives the year, the rest an edition",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "Fyodor Dostoyevsky - The Double: A Petersburg Poem (Penguin Classics) (1972, Penguin) [EPUB]", Quality: "EPUB", Protocol: "direct"},
			releaseName{Name: "The Double: A Petersburg Poem", By: "Fyodor Dostoyevsky", Year: "1972", Editions: []string{"Penguin Classics", "Penguin"}},
		},
		{
			"a posted name with the author after the title",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "The Double - Fyodor Dostoyevsky (2017) (Retail) [EPUB]", Quality: "EPUB", Protocol: "usenet"},
			releaseName{Name: "The Double", By: "Fyodor Dostoyevsky", Year: "2017", Notes: []string{"Retail"}},
		},
		{
			"the item's author alone is written as the item writes it",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "Dostoyevsky, Fyodor - The Double (2017) [EPUB]", Quality: "EPUB", Protocol: "usenet"},
			releaseName{Name: "The Double", By: "Fyodor Dostoyevsky", Year: "2017"},
		},
		{
			"title by author",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "The Double by Fyodor Dostoyevsky (2017) EPUB", Quality: "EPUB", Protocol: "usenet"},
			releaseName{Name: "The Double", By: "Fyodor Dostoyevsky", Year: "2017"},
		},
		{
			"a scene name with no author has no by-line",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "The.Double.2017.RETAIL.EPUB.eBook-CTO", Quality: "EPUB", Protocol: "usenet", Group: "CTO"},
			releaseName{Name: "The Double", Year: "2017", Notes: []string{"RETAIL"}},
		},
		{
			"another author's book says whose it is",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "Jose Saramago - The Double (2004) [EPUB]", Quality: "EPUB", Protocol: "usenet"},
			releaseName{Name: "The Double", By: "Jose Saramago", Year: "2004"},
		},
		{
			"another author's scene name is not cut where no one can tell: its words stay the name",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "Saramago.Jose.The.Double.2004.GERMAN.EPUB.eBook-GRP", Quality: "EPUB", Protocol: "usenet", Group: "GRP"},
			releaseName{Name: "Saramago Jose The Double", Year: "2004", Notes: []string{"GERMAN"}},
		},
		{
			"an item with no author known still loses its tags",
			mediakind.Book, nil,
			ReleaseRow{Title: "Dostoyevsky.Fyodor.The.Double.2017.RETAIL.EPUB.eBook", Quality: "EPUB", Protocol: "usenet"},
			releaseName{Name: "Dostoyevsky Fyodor The Double", Year: "2017", Notes: []string{"RETAIL"}},
		},
		{
			"a scene name with its dash is the parser's own shape; a reposter's suffix goes with the group",
			mediakind.Book,
			[]string{"Albert Camus"},
			ReleaseRow{Title: "Albert.Camus.-.The.Stranger.2012.Retail.EPUB.eBook-BitBook-xpost", Quality: "EPUB", Protocol: "usenet", Group: "BitBook"},
			releaseName{Name: "The Stranger", By: "Albert Camus", Year: "2012", Notes: []string{"Retail"}},
		},
		{
			"a title that is a year keeps it, and the year after it is the year",
			mediakind.Book,
			[]string{"George Orwell"},
			ReleaseRow{Title: "Orwell.George.1984.2013.Retail.EPUB.eBook-GROUP", Quality: "EPUB", Protocol: "usenet", Group: "GROUP"},
			releaseName{Name: "1984", By: "George Orwell", Year: "2013", Notes: []string{"Retail"}},
		},
		{
			"a title's own word is no tag",
			mediakind.Book,
			[]string{"Some Author"},
			ReleaseRow{Title: "Some Author - The Retail Revolution (2015) [EPUB]", Quality: "EPUB", Protocol: "direct"},
			releaseName{Name: "The Retail Revolution", By: "Some Author", Year: "2015"},
		},
		{
			"a title's word that is a tag elsewhere stays in it",
			mediakind.Book,
			[]string{"E.B. White"},
			ReleaseRow{Title: "E.B.White.Charlottes.Web.2012.EPUB", Quality: "EPUB", Protocol: "usenet"},
			releaseName{Name: "Charlottes Web", By: "E.B. White", Year: "2012"},
		},
		{
			"a part of the author's name is a title's word",
			mediakind.Book,
			[]string{"Stephen King"},
			ReleaseRow{Title: "King.of.Shadows.2020.EPUB-GRP", Quality: "EPUB", Protocol: "usenet", Group: "GRP"},
			releaseName{Name: "King of Shadows", Year: "2020"},
		},
		{
			"a series before the title stays with it when the author is named",
			mediakind.Book,
			[]string{"Brandon Sanderson"},
			ReleaseRow{Title: "Brandon Sanderson - Mistborn 01 - The Final Empire (2006) (retail) (epub)", Quality: "EPUB", Protocol: "usenet"},
			releaseName{Name: "Mistborn 01 - The Final Empire", By: "Brandon Sanderson", Year: "2006", Notes: []string{"retail"}},
		},
		{
			"2026-12-14: title, edition, by, author",
			mediakind.Audiobook, rowling,
			ReleaseRow{Title: "Harry.Potter.and.the.Chamber.of.Secrets.(Full-Cast.Edition).by.J.K..Rowling.2025.Audiobook.[M4b]-xpost", Quality: "M4B", Protocol: "usenet"},
			releaseName{Name: "Harry Potter and the Chamber of Secrets", By: "J.K. Rowling", Year: "2025", Editions: []string{"Full-Cast Edition"}},
		},
		{
			"2026-12-14: the author run together with the title, tags the parser does not know, a reposter",
			mediakind.Audiobook, rowling,
			ReleaseRow{Title: "J.K.Rowling.Harry.Potter.and.the.Prisoner.of.Azkaban.Full.Cast.Edition.2026.WEB.AAC.AUDiOBOOK-SOCiAL-AsRequested", Quality: "AAC", Protocol: "usenet", Group: "SOCiAL"},
			releaseName{Name: "Harry Potter and the Prisoner of Azkaban Full Cast Edition", By: "J.K. Rowling", Year: "2026", Notes: []string{"WEB"}},
		},
		{
			"2026-12-14: bracketed edition and year, a number before the title",
			mediakind.Audiobook, rowling,
			ReleaseRow{Title: "Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]", Quality: "Unknown Audio", Protocol: "usenet"},
			releaseName{Name: "Book 4-Harry Potter and the Goblet of Fire", Year: "2026", Editions: []string{"Full-Cast Edition"}},
		},
		{
			"2026-12-14: a name cut off inside its author",
			mediakind.Audiobook, rowling,
			ReleaseRow{Title: "6 Harry Potter and the Half-Blood Prince [Full-Cast Edition] by J.K", Quality: "Unknown Audio", Protocol: "usenet"},
			releaseName{Name: "6 Harry Potter and the Half-Blood Prince", By: "J.K", Editions: []string{"Full-Cast Edition"}},
		},
		{
			"an audiobook's abridgement and bitrate are notes",
			mediakind.Audiobook,
			[]string{"Andy Weir"},
			ReleaseRow{Title: "Andy Weir - Project Hail Mary (Unabridged) [M4B 64kbps]", Quality: "M4B", Protocol: "torrent"},
			releaseName{Name: "Project Hail Mary", By: "Andy Weir", Notes: []string{"Unabridged", "64kbps"}},
		},
		{
			"an audiobook's narrator is a note, its ASIN nothing",
			mediakind.Audiobook,
			[]string{"J.R.R. Tolkien"},
			ReleaseRow{Title: "The Hobbit - J.R.R. Tolkien {Rob Inglis} [ASIN B002V1O37S] [M4B]", Quality: "M4B", Protocol: "torrent"},
			releaseName{Name: "The Hobbit", By: "J.R.R. Tolkien", Notes: []string{"Read by Rob Inglis"}},
		},
		{
			"a name with nothing to read stays as it is",
			mediakind.Book, dostoyevsky,
			ReleaseRow{Title: "5f3a9c0e7b1d4f2a8c6e", Quality: "Unknown", Protocol: "usenet"},
			releaseName{Name: "5f3a9c0e7b1d4f2a8c6e"},
		},
	}
}

// A book's or an audiobook's release is named by its parts (the owner,
// 2026-12-30: "For Dostoyevsky.Fyodor.The.Double.2017.RETAIL.EPUB.eBook -
// we should parse the title and display it as we are the others. We should
// also parse the edition/published ie (Everyman's Library Classics) (2005)
// - and display the year and edition accordingly"): the title, the author
// as the by-line, the year, each edition, and as notes what else the
// reading took out.
func TestABooksNameIsReadIntoItsParts(t *testing.T) {
	for _, tc := range bookCases() {
		t.Run(tc.name, func(t *testing.T) {
			got := displayName(SearchPanel{Kind: tc.kind, Creators: tc.creators}, tc.row)
			require.Equal(t, tc.want, got)
		})
	}
}

// The reading loses nothing a person chooses by: every word of a release's
// name is printed in the row -- in its name, by-line, year, editions or
// notes, or as its format or group badge -- but the few it says another
// way or not at all: the kind's own word, an ASIN, the joining "by", the
// author's own words in a name read by them, a narration's "read by", and
// a reposter's suffix. The corpus is the cases above and the parser's own
// (test/data/releases).
func TestABooksNameLosesNoWord(t *testing.T) {
	cases := bookCases()
	for _, file := range []string{"books.json", "audiobooks.json"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "test", "data", "releases", file))
		require.NoError(t, err)
		var corpus []struct {
			Title string         `json:"title"`
			Kind  mediakind.Kind `json:"kind"`
		}
		require.NoError(t, json.Unmarshal(raw, &corpus))
		require.NotEmpty(t, corpus)
		for _, c := range corpus {
			row := ReleaseRow{Title: c.Title, Protocol: "usenet"}
			if pr, err := release.ParseKind(c.Title, c.Kind); err == nil {
				row.Quality, row.Group = pr.Quality.Name, pr.Group
			}
			cases = append(cases, bookCase{name: c.Title, kind: c.Kind, row: row})
		}
	}
	unsaid := map[string]bool{
		"ebook": true, "audiobook": true, "asin": true, "by": true, "xpost": true, "asrequested": true,
		"unabridged": true, "unabr": true,
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := displayName(SearchPanel{Kind: tc.kind, Creators: tc.creators}, tc.row)
			require.NotEmpty(t, n.Name)
			printed := map[string]bool{}
			for _, s := range append(append([]string{n.Name, n.By, n.Year, tc.row.Quality, tc.row.Group}, n.Editions...), n.Notes...) {
				for _, w := range release.BookWords(s) {
					printed[foldWord(w.Text)] = true
				}
			}
			for _, c := range tc.creators {
				for _, key := range creatorKeys(c) {
					printed[key] = true
				}
			}
			for _, w := range release.BookWords(tc.row.Title) {
				key := foldWord(w.Text)
				if unsaid[key] || strings.HasPrefix(key, "b0") && len(key) == 10 {
					continue
				}
				require.True(t, printed[key], "%q of %q is printed nowhere in %+v", w.Text, tc.row.Title, n)
			}
			if strings.Contains(strings.ToLower(tc.row.Title), "unabr") {
				require.Contains(t, n.Notes, "Unabridged")
			}
		})
	}
}

// The words of an author's name are found in a release's whole, in the
// name's order, in another, or run together, and never by a part of them.
func TestAnAuthorIsFoundAmongANamesWords(t *testing.T) {
	cases := []struct {
		words    string
		creators []string
		run      string
	}{
		{"Fyodor Dostoyevsky The Double", []string{"Fyodor Dostoyevsky"}, "Fyodor Dostoyevsky"},
		{"Dostoyevsky, Fyodor The Double", []string{"Fyodor Dostoyevsky"}, "Dostoyevsky, Fyodor"},
		{"The Double Fyodor Dostoyévsky 2017", []string{"Fyodor Dostoyevsky"}, "Fyodor Dostoyévsky"},
		{"J K Rowling Harry Potter", []string{"J.K. Rowling"}, "J K Rowling"},
		{"JK Rowling Harry Potter", []string{"J.K. Rowling"}, "JK Rowling"},
		{"Harry Potter by J.K. Rowling", []string{"J.K. Rowling"}, "J.K. Rowling"},
		{"King of Shadows", []string{"Stephen King"}, ""},
		{"The Double (Fyodor Dostoyevsky)", []string{"Fyodor Dostoyevsky"}, ""},
		{"The Double", nil, ""},
		{"Good Omens Neil Gaiman", []string{"Terry Pratchett", "Neil Gaiman"}, "Neil Gaiman"},
	}
	for _, tc := range cases {
		words := strings.Fields(tc.words)
		start, end, creator, ok := creatorRun(words, tc.creators)
		if tc.run == "" {
			require.False(t, ok, tc.words)
			continue
		}
		require.True(t, ok, tc.words)
		require.Equal(t, tc.run, strings.Join(words[start:end], " "), tc.words)
		require.Contains(t, tc.creators, creator)
	}
	require.Equal(t, []string{"The", "Double"}, withoutRun(strings.Fields("Fyodor Dostoyevsky - The Double"), 0, 2))
	require.Equal(t, []string{"The", "Double", "(2017)"}, withoutRun(strings.Fields("The Double - Fyodor Dostoyevsky (2017)"), 3, 5))
	require.Equal(t, []string{"The", "Double", "2017"}, withoutRun(strings.Fields("The Double by Fyodor Dostoyevsky 2017"), 3, 5))
}

// A scene name's words are cut at its dots and underscores, a number's
// own dot aside; a name with spaces is cut at them alone.
func TestANamesWords(t *testing.T) {
	require.Equal(t, []string{"Orwell", "George", "1984", "2013", "EPUB"}, nameWords("Orwell.George.1984.2013.EPUB"))
	require.Equal(t, []string{"Title", "v2.0", "DDP5.1", "EPUB"}, nameWords("Title.v2.0.DDP5.1.EPUB"))
	require.Equal(t, []string{"The", "Long", "Name"}, nameWords("The_Long_Name"))
	require.Equal(t, []string{"J.K.", "Rowling", "-", "Title"}, nameWords("J.K. Rowling - Title"))
	require.Equal(t, "The.Double.2017.EPUB", sceneGroupCut("The.Double.2017.EPUB-CTO"))
	require.Equal(t, "The.Double.2017.AUDiOBOOK", sceneGroupCut("The.Double.2017.AUDiOBOOK-SOCiAL-AsRequested"))
	require.Equal(t, "The Double - CTO", sceneGroupCut("The Double - CTO"))
}
