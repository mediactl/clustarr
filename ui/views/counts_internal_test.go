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
	"bytes"
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/stretchr/testify/require"
)

// One of a thing reads singular (R4-carried-content-B5-copies, the
// designer's ruling R4-content-B3): every count of these pages goes
// through countOf, so 1 reads "1 song", never "1 songs".
func TestACountOfOneIsSingular(t *testing.T) {
	for name, tc := range map[string]struct {
		one, two func() string
		w1, w2   string
	}{
		"album songs": {
			func() string { return albumFooter(AlbumView{Tracks: make([]TrackRow, 1)}) },
			func() string { return albumFooter(AlbumView{Tracks: make([]TrackRow, 2)}) },
			"1 song", "2 songs",
		},
		"edition pages": {
			func() string { return editionSub(BookXEdition{Pages: 1}) },
			func() string { return editionSub(BookXEdition{Pages: 2}) },
			"1 page", "2 pages",
		},
		"comic issues":   {func() string { return issuesWord(1) }, func() string { return issuesWord(2) }, "1 issue", "2 issues"},
		"add hit issues": {func() string { return issueCountLabel(1) }, func() string { return issueCountLabel(2) }, "1 issue", "2 issues"},
		"other titles":   {func() string { return otherTitlesLabel(1) }, func() string { return otherTitlesLabel(2) }, "1 release for other titles", "2 releases for other titles"},
		"search summary": {
			func() string { return searchSummary(SearchPanel{Results: make([]ReleaseRow, 1), Indexers: 1}) },
			func() string { return searchSummary(SearchPanel{Results: make([]ReleaseRow, 2), Indexers: 2}) },
			"1 result from 1 indexer", "2 results from 2 indexers",
		},
		"channels": {func() string { return channelCount(1) }, func() string { return channelCount(2) }, "1 channel", "2 channels"},
		"find results": {
			func() string { return renderText(t, findCount(1)) },
			func() string { return renderText(t, findCount(2)) },
			">1 result<", ">2 results<",
		},
	} {
		require.Contains(t, tc.one(), tc.w1, name)
		require.Contains(t, tc.two(), tc.w2, name)
	}
}

// No count of these templates is a bare "%d <noun>s": each goes through
// countOf (the grep the ruling's acceptance names).
func TestNoBarePluralCount(t *testing.T) {
	bare := regexp.MustCompile(`"[^"]*%d [a-z]+s\b`)
	for _, f := range []string{"album.templ", "book_page.templ", "comic.templ", "add.templ", "episode.templ", "library_find.templ", "livetv_sources.templ"} {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		require.Empty(t, bare.FindAllString(string(b), -1), f)
	}
}

func renderText(t *testing.T, c templ.Component) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, c.Render(context.Background(), &b))
	return strings.Join(strings.Fields(b.String()), " ")
}
