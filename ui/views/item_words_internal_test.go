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
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/components/collapsible"
)

// A count of one is singular wherever an item page or a Sources row counts
// (2026-12-14, R5-carried-content-B3-copies and -B5-copies), and the
// thousands keep their separators.
func TestItemPageCountsAreSingularAtOne(t *testing.T) {
	require.Equal(t, "1 entry", countOf(1, "entry", "entries"))
	require.Equal(t, "1,204 entries", countOf(1204, "entry", "entries"))
	require.Equal(t, "1 track", countOf(1, "track", "tracks"))
	require.Equal(t, "1 issue", issuesWord(1))
	require.Equal(t, "1 issue", issueCountLabel(1))
	require.Equal(t, "1 book", countOf(1, "book", "books"))
	require.Equal(t, "1 paired · 1 station", plexGuideCounts(&pb.PlexGuideState{Paired: 1, Stations: 1}))
	require.Equal(t, "1,204 paired · 1,204 stations", plexGuideCounts(&pb.PlexGuideState{Paired: 1204, Stations: 1204}))
}

// A season search that approved nothing is no success (2026-12-14,
// R5-item-video-4): "None approved" in the secondary label, never green;
// one with approvals stays green.
func TestASeasonSearchThatApprovedNothingIsNotGreen(t *testing.T) {
	none := SeasonSearchBadge{Phase: "Answered", Label: SearchedLabel(0), Approved: 0}
	require.Equal(t, "Searched: None approved", none.Label)
	require.Equal(t, "None approved", none.Short())
	require.Equal(t, "Searched: ", none.Lead(), "the screen reader's prefix stays")
	require.NotContains(t, seasonSearchTone(none.Phase, none.Approved), "emerald")
	require.Contains(t, seasonSearchTone(none.Phase, none.Approved), "text-label-2")

	some := SeasonSearchBadge{Phase: "Answered", Label: SearchedLabel(88), Approved: 88}
	require.Equal(t, "88 approved", some.Short())
	require.Contains(t, seasonSearchTone(some.Phase, some.Approved), "emerald")
	require.Contains(t, seasonSearchTone("Searching", 0), "sky")
}

// A failed delete reads "Delete Failed" with a red dot over a plain line,
// for every kind; the engine's error is never the words (2026-12-14,
// R5-item-other-3).
func TestAFailedDeleteIsSaidInPlainWords(t *testing.T) {
	for _, kind := range []mediakind.Kind{mediakind.Movie, mediakind.Series, mediakind.Comic, mediakind.Album, mediakind.Book} {
		li := cards.LibraryItem{Kind: kind, DeleteMode: "files", DeleteError: `librarydelete: refused: folder "/data/media/comics/Transmetropolitan" also holds media file x of issue y`}
		require.Equal(t, "Delete Failed", statusLabel(li), kind)
		require.Equal(t, "bg-status-fail", statusDot(cards.LibraryStatus(li), li), kind)
	}
	require.Equal(t, "Its folder also holds another item's files, so nothing was deleted.", deleteNote(`librarydelete: refused: folder "/x" also holds media file f`))
	require.Equal(t, "The files could not be deleted.", deleteNote("permission denied"))
	require.Equal(t, "Deleting", statusLabel(cards.LibraryItem{Kind: mediakind.Movie, DeleteMode: "files"}))
}

// A provider's paragraphs are each their own <p> (R5-item-other-2).
func TestParagraphsSplitAtBlankLines(t *testing.T) {
	require.Equal(t, []string{"One.", "Two words."}, Paragraphs("One.\n\n Two words. \n\n\n\n"))
	require.Nil(t, Paragraphs(""))
}

// Add New names what it searches by its own word (2026-12-14,
// R5-add-flow-4) and asks nothing below two characters (R5-add-flow-3).
func TestAddNewSearchesAPersonByName(t *testing.T) {
	require.Equal(t, "Search for an artist by name", addPlaceholder(AddKind{Kind: mediakind.Artist, Label: "Artist"}))
	require.Equal(t, "Search for an author by name", addPlaceholder(AddKind{Kind: mediakind.Author, Label: "Author"}))
	require.Equal(t, "Search for a movie by title", addPlaceholder(AddKind{Kind: mediakind.Movie, Label: "Movie"}))
	require.Equal(t, "Search for a book by title", addPlaceholder(AddKind{Kind: mediakind.Book, Label: "Book"}))
	require.Equal(t, "Search for an audiobook by title", addPlaceholder(AddKind{Kind: mediakind.Audiobook, Label: "Audiobook"}))
	require.NotContains(t, addSearchTrigger("a"), "load", "one character asks nothing on arrival")
	require.Contains(t, addSearchTrigger("al"), "load")
	require.Contains(t, addSearchTrigger(""), "[target.value.trim().length>1]")
}

// A closed disclosure's trigger names its panel, and the panel is in the
// document under that id (2026-12-14, R5-carried-review-00e-7): an
// artist's Manage list, a settings section's header and the line of
// reasons under a release an interactive search rejected, each on its
// first, closed render. The line carries data-disclosure, so boost.js names
// it again after a close. A search's other titles are not one: the band is
// a link that asks the server for the panel with it open (2026-12-30), and
// names a panel only while one is drawn.
func TestAClosedDisclosureNamesItsPanel(t *testing.T) {
	html := func(c templ.Component) string {
		var b bytes.Buffer
		require.NoError(t, c.Render(t.Context(), &b))
		return b.String()
	}
	resolves := func(name, page string) {
		m := regexp.MustCompile(`aria-controls="([^"]+)"`).FindStringSubmatch(page)
		require.NotNil(t, m, "%s: no aria-controls while closed", name)
		require.Contains(t, page, `id="`+m[1]+`"`, "%s: aria-controls names no element", name)
	}
	resolves("manage albums", html(albumGroupComponent(AlbumGroup{Key: "album", Label: "Albums", Rows: []AlbumRow{{Namespace: "media", Name: "a1", Title: "One"}}})))
	section := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return collapsible.Collapsible(collapsible.Props{ID: "section-connection"}).Render(templ.WithChildren(ctx, templ.Join(
			templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
				return sectionTitleTrigger().Render(templ.WithChildren(ctx, templ.Raw("Connection")), w)
			}),
			collapsible.Content(),
		)), w)
	})
	resolves("settings section", html(section))
	rows := []ReleaseRow{
		{GUID: "g1", Title: "Show.S01E01.720p", Rejections: []string{"Quality: not wanted"}, Override: true},
		{GUID: "g2", Title: "Other.Show.S01E01", OtherTitle: true},
	}
	panel := html(SearchPanelView(SearchPanel{Name: "s1", Phase: "Answered", Results: rows}))
	resolves("a rejection's line", panel)
	require.Regexp(t, `<button[^>]*aria-controls="`+lineID("rej", "g1")+`"[^>]*data-disclosure|<button[^>]*data-disclosure[^>]*aria-controls="`+lineID("rej", "g1")+`"`, panel)
	require.Equal(t, 1, strings.Count(panel, "aria-controls="), "the closed band of other titles names no panel")
	open := html(SearchPanelView(SearchPanel{Name: "s1", Phase: "Answered", Results: rows, Others: true}))
	require.Regexp(t, `<a[^>]*aria-controls="other-titles-s1-rows"`, open)
	require.Contains(t, open, `id="other-titles-s1-rows"`)
}
