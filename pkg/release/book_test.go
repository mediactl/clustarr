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

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

func TestParseBookAndAudiobook(t *testing.T) {
	tests := []struct {
		name       string
		title      string
		author     string
		bookTitle  string
		format     string
		narrator   string
		asin       string
		unabridged bool
	}{
		{
			"ebook", "Andy Weir - Project Hail Mary (2021) [EPUB]",
			"Andy Weir", "Project Hail Mary", "EPUB", "", "", false,
		},
		// quality.md §7.3: rls returns type unknown, title unparsed, for this one.
		{
			"audiobook unabridged", "Andy Weir - Project Hail Mary (Unabridged) [M4B 64kbps]",
			"Andy Weir", "Project Hail Mary", "M4B", "", "", true,
		},
		{
			"audiobook with narrator and asin",
			"Project Hail Mary - Andy Weir {Ray Porter} [ASIN B08GB59RY8] [M4B]",
			"Andy Weir", "Project Hail Mary", "M4B", "Ray Porter", "B08GB59RY8", false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := parseBook(tt.title)
			require.NoError(t, err)
			require.NotNil(t, p.Book)
			assert.Equal(t, tt.author, p.Book.Author)
			assert.Equal(t, tt.bookTitle, p.Book.Title)
			assert.Equal(t, tt.format, p.Book.Format)
			assert.Equal(t, tt.narrator, p.Book.Narrator)
			assert.Equal(t, tt.asin, p.Book.ASIN)
			assert.Equal(t, tt.unabridged, p.Book.Unabridged)
		})
	}
}

// TestParseBookAsIndexersNameIt: the titles nzb-life and nzbgeek answered a
// search for Camus's The Stranger and The Fall with (talos, 2026-12-01),
// each refused as unparsable when only "Author - Title (Year) [Format]"
// was read, and the shapes around them that must keep reading as they did.
// The first half is the author: which half is cannot be told from the title
// alone, so "The stranger - Albert Camus" reads backwards here and the
// identity check and the RSS matcher read it the other way round as well.
func TestParseBookAsIndexersNameIt(t *testing.T) {
	tests := []struct {
		title, author, bookTitle string
		titles                   []string
		year                     int
		format, group, narrator  string
		unabridged               bool
	}{
		{title: "Albert.Camus.-.The.Stranger.2012.Retail.EPUB.eBook-BitBook", author: "Albert Camus", bookTitle: "The Stranger", year: 2012, format: "EPUB", group: "BitBook"},
		{title: "Albert.Camus.-.The.Stranger.2012.Retail.EPUB.eBook-BitBook-xpost", author: "Albert Camus", bookTitle: "The Stranger", year: 2012, format: "EPUB", group: "BitBook"},
		{title: "Albert.Camus.-.The.Fall.2012.RETAIL.EPUB.eBook-CTO-xpost", author: "Albert Camus", bookTitle: "The Fall", year: 2012, format: "EPUB", group: "CTO"},
		{title: "Camus, Albert - The Stranger", author: "Camus, Albert", bookTitle: "The Stranger"},
		{title: "The stranger - Albert Camus", author: "The stranger", bookTitle: "Albert Camus"},
		{
			title: "Albert Camus - The Stranger (The Outsider) (retail) (epub)", author: "Albert Camus", bookTitle: "The Stranger",
			titles: []string{"The Stranger", "The Outsider", "The Stranger (The Outsider)"}, format: "EPUB",
		},
		{title: "Albert Camus - The Fall (retail) (epub)", author: "Albert Camus", bookTitle: "The Fall", format: "EPUB"},
		{title: "Andy Weir - Project Hail Mary (2021) [EPUB]", author: "Andy Weir", bookTitle: "Project Hail Mary", year: 2021, format: "EPUB"},
		{title: "Andy Weir - Project Hail Mary (Unabridged) [M4B 64kbps]", author: "Andy Weir", bookTitle: "Project Hail Mary", format: "M4B", unabridged: true},
		// A title that is a year, and a title word that is a tag, stay the title.
		{title: "George.Orwell.-.1984.2013.Retail.EPUB.eBook-GROUP", author: "George Orwell", bookTitle: "1984", year: 2013, format: "EPUB", group: "GROUP"},
		{title: "Some Author - The Retail Revolution (2015) [EPUB]", author: "Some Author", bookTitle: "The Retail Revolution", year: 2015, format: "EPUB"},
		{
			title: "Brandon Sanderson - Mistborn 01 - The Final Empire (retail) (epub)", author: "Brandon Sanderson", bookTitle: "Mistborn 01 - The Final Empire",
			titles: []string{"Mistborn 01 - The Final Empire", "Mistborn 01", "The Final Empire"}, format: "EPUB",
		},
		{title: "Albert Camus - The Stranger.epub", author: "Albert Camus", bookTitle: "The Stranger", format: "EPUB"},
		// "Title by Author" (talos, 2026-12-08: refused as unparsable).
		{
			title:  "Harry.Potter.and.the.Chamber.of.Secrets.(Full-Cast.Edition).by.J.K..Rowling.2025.Audiobook.[M4b]-xpost",
			author: "J K Rowling", bookTitle: "Harry Potter and the Chamber of Secrets",
			titles: []string{
				"Harry Potter and the Chamber of Secrets", "Full-Cast Edition",
				"Harry Potter and the Chamber of Secrets (Full-Cast Edition)",
			},
			year: 2025, format: "M4B",
		},
		{
			title: "Dune by Frank Herbert, read by Scott Brick (Unabridged) [MP3]", author: "Frank Herbert", bookTitle: "Dune",
			narrator: "Scott Brick", format: "MP3", unabridged: true,
		},
		{title: "Stand by Me by Stephen King 2020 EPUB", author: "Stephen King", bookTitle: "Stand by Me", year: 2020, format: "EPUB"},
		{title: "Stephen.King.-.Stand.by.Me.2020.EPUB-GRP", author: "Stephen King", bookTitle: "Stand by Me", year: 2020, format: "EPUB", group: "GRP"},
	}
	for _, tt := range tests {
		t.Run(tt.title, func(t *testing.T) {
			p, err := ParseKind(tt.title, commonv1.MediaKindBook)
			require.NoError(t, err)
			require.NotNil(t, p.Book)
			assert.Equal(t, tt.author, p.Book.Author)
			assert.Equal(t, tt.bookTitle, p.Book.Title)
			assert.Equal(t, tt.bookTitle, p.Title)
			if tt.titles == nil {
				tt.titles = []string{tt.bookTitle}
			}
			assert.Equal(t, tt.titles, p.Titles)
			assert.Equal(t, tt.year, p.Book.Year)
			assert.Equal(t, tt.format, p.Book.Format)
			assert.Equal(t, tt.group, p.Group)
			assert.Equal(t, tt.unabridged, p.Book.Unabridged)
			assert.Equal(t, tt.narrator, p.Book.Narrator)
		})
	}

	// Neither " - " nor " by " leaves nothing to tell the author from the
	// title by.
	_, err := ParseKind("Albert Camus The Stranger", commonv1.MediaKindBook)
	assert.Error(t, err)
}
