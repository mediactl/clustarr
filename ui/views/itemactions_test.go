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

package views_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/views"
)

// primaryOf is the data-action of a bar's capsule.
func primaryOf(t *testing.T, html string) string {
	t.Helper()
	m := regexp.MustCompile(`data-act="primary"[^>]*>(?s:.*?)data-action="([^"]+)"`).FindStringSubmatch(html)
	require.NotNil(t, m, "the bar has a capsule")
	return m[1]
}

// One rule for the bar's prominent action, every kind alike (2026-12-08,
// round 2, R1-item-other-7): Search leads, tinted, while the item is
// monitored and lacks a wanted file; otherwise Refresh leads in gray glass
// and Search is a row of the "…".
func TestDetailBarSearchLeadsOnlyWhenMonitoredAndMissing(t *testing.T) {
	item := func(kind mediakind.Kind, monitored, hasFile bool, phase string) views.Detail {
		return views.Detail{Item: cards.LibraryItem{
			Ref: cards.Ref{Namespace: "media", Name: "x"}, Kind: kind, Tab: cards.TabMovies, Title: "X",
			Monitored: monitored, HasFile: hasFile, Phase: phase,
		}}
	}
	for _, tc := range []struct {
		name   string
		d      views.Detail
		search bool
	}{
		{"monitored movie without its file", item(mediakind.Movie, true, false, "Wanted"), true},
		{"unmonitored movie without its file", item(mediakind.Movie, false, false, "Unmonitored"), false},
		{"monitored movie with its file", item(mediakind.Movie, true, true, "Imported"), false},
		{"monitored movie below its cutoff", item(mediakind.Movie, true, true, "CutoffUnmet"), false},
		{"monitored movie in flight", item(mediakind.Movie, true, false, "Downloading"), false},
		{"album of an unmonitored artist", item(mediakind.Album, true, false, "Unmonitored"), false},
		{"monitored book without its file", item(mediakind.Book, true, false, "Wanted"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			html := render(t, views.ItemActions(tc.d, []views.Action{views.ActionRefresh, views.ActionSearch, views.ActionInteractive}))
			want := "refresh-metadata"
			if tc.search {
				want = "search-now"
			}
			require.Equal(t, want, primaryOf(t, html))
			require.Equal(t, tc.search, strings.Contains(html, "data-act-search"), "the capsule is tinted exactly when it is Search")
		})
	}
	artist := views.Detail{Item: cards.LibraryItem{
		Ref: cards.Ref{Namespace: "media", Name: "a"}, Kind: mediakind.Artist, Tab: cards.TabMusic, Title: "A",
		Monitored: true, Phase: "Ready", HasFile: true, MissingChildren: 2,
	}}
	require.Equal(t, "search-now", primaryOf(t, render(t, views.ItemActions(artist, views.ArtistActions))), "a container with a monitored child missing")
	artist.Item.MissingChildren = 0
	require.Equal(t, "refresh-metadata", primaryOf(t, render(t, views.ItemActions(artist, views.ArtistActions))))
}

// One rule for every hero (R3-carried-review-05e-3): an episode's and an
// issue's bar lead with Search on the same rule as every other kind --
// monitored, phase not Unmonitored, status missing -- never on a missing
// file alone or a file below its cutoff; their bookmark is the bar's one
// unwrapped circle, ranked with a twin, and the title row draws none.
func TestEpisodeAndIssueBarsFollowTheOneRule(t *testing.T) {
	missing := views.RowStatus{Kind: "missing", Label: "Missing"}
	warn := views.RowStatus{Kind: "file", Label: "WEBDL-1080p", Warn: true}
	pending := views.RowStatus{Kind: "pending", Label: "Pending"}
	series := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "show"}, Kind: mediakind.Series, Tab: cards.TabTV, Title: "Show"}}
	comic := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "saga"}, Kind: mediakind.Comic, Tab: cards.TabComics, Title: "Saga"}}
	for _, tc := range []struct {
		name      string
		monitored bool
		hasFile   bool
		phase     string
		status    views.RowStatus
		search    bool
	}{
		{"monitored and missing", true, false, "Wanted", missing, true},
		{"unmonitored and missing", false, false, "Unmonitored", missing, false},
		{"monitored, phase unmonitored", true, false, "Unmonitored", missing, false},
		{"below its cutoff", true, true, "CutoffUnmet", warn, false},
		{"a grab in flight", true, false, "Downloading", pending, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pages := map[string]string{
				"episode": render(t, views.EpisodePage(views.EpisodeView{Detail: series, Row: views.EpisodeRow{
					Namespace: "media", Name: "show-s01e01", Series: "show", Season: 1, Number: 1,
					Monitored: tc.monitored, HasFile: tc.hasFile, Phase: tc.phase, Status: tc.status,
				}})),
				"issue": render(t, views.IssuePage(views.IssueView{Detail: comic, Row: views.IssueRow{
					Namespace: "media", Name: "saga-001", Number: "1",
					Monitored: tc.monitored, HasFile: tc.hasFile, Phase: tc.phase, Status: tc.status,
				}})),
			}
			for kind, html := range pages {
				want := "refresh-metadata"
				if tc.search {
					want = "search-now"
				}
				require.Equal(t, want, primaryOf(t, html), kind)
				require.Equal(t, tc.search, strings.Contains(html, "data-act-search"), "%s: tinted exactly when it is Search", kind)
				require.Equal(t, 1, strings.Count(html, `data-action="set-monitored"`), "%s: the bar's circle is the hero's one bookmark", kind)
				require.Regexp(t, `data-action="set-monitored"[^>]*><svg`, html, "%s: its glyph is not wrapped", kind)
				require.Regexp(t, `data-overflow-rank="3"[^>]*>\s*<form[^>]*>(?s:.*?)data-action="set-monitored"`, html, "%s: the bookmark is ranked", kind)
				require.Regexp(t, `data-overflow-twin="3"`, html, "%s: and has a twin in the \"…\"", kind)
				bar := strings.Index(html, "data-action-bar")
				require.Less(t, bar, strings.Index(html, `data-action="set-monitored"`), "%s: no bookmark before the bar (the title row)", kind)
			}
		})
	}
}

// Large text never clips the row (R1-lens-input-11): each circle that can
// leave the row is ranked, and has a twin row in the "…" that is hidden,
// drives nothing itself (actionbar.js presses the circle) and carries no
// data-action of its own. A bar with no overflow of two keeps a hidden
// "…" for the twins alone.
func TestDetailBarCirclesHaveHiddenTwins(t *testing.T) {
	d := views.Detail{Item: cards.LibraryItem{
		Ref: cards.Ref{Namespace: "media", Name: "heat"}, Kind: mediakind.Movie, Tab: cards.TabMovies, Title: "Heat",
		Monitored: true, HasFile: true, Phase: "Imported",
	}, CanScan: true, HasFolder: true}
	html := render(t, views.ItemActions(d, views.DefaultActions(d)))
	require.Contains(t, html, `data-overflow-rank="2"`, "the interactive search")
	require.Contains(t, html, `data-overflow-rank="3"`, "the bookmark")
	twins := regexp.MustCompile(`<[^>]*data-overflow-twin="(\d)"[^>]*>`).FindAllStringSubmatch(html, -1)
	require.Len(t, twins, 2)
	for _, tw := range twins {
		require.Contains(t, tw[0], " hidden")
		require.NotContains(t, tw[0], "data-action=")
		require.NotContains(t, tw[0], "data-submit-form=")
	}
	require.Contains(t, html, `data-act-more`)
	// No element is the overflow circle (the delete form's data-busy-for
	// names the selector in its value, which is not the attribute).
	require.NotRegexp(t, `<[^>]*\sdata-act-overflow[\s=>]`, html)

	// A book's lone overflow is a circle; its "…" holds the twins alone and
	// is hidden until one is shown.
	book := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "dune"}, Kind: mediakind.Book, Tab: cards.TabBooks, Title: "Dune", Monitored: true}}
	html = render(t, views.ItemActions(book, []views.Action{views.ActionRefresh, views.ActionSearch, views.ActionInteractive}))
	require.Contains(t, html, `data-overflow-rank="1"`, "the lone action")
	require.Regexp(t, `<button[^>]*data-act-overflow[^>]*hidden`, html)
	require.Len(t, regexp.MustCompile(`data-overflow-twin=`).FindAllString(html, -1), 3)
}

// The bookmark is one clear-glass circle: its glyph is not wrapped in a
// span the circle's tooltip rule would draw as a second ring.
func TestDetailBookmarkIsOneCircle(t *testing.T) {
	d := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "heat"}, Kind: mediakind.Movie, Tab: cards.TabMovies, Title: "Heat", Monitored: true}}
	html := render(t, views.LibraryDetail(d))
	require.Equal(t, 1, strings.Count(html, `data-action="set-monitored"`), "the bar's circle is the hero's one bookmark")
	require.Regexp(t, `data-action="set-monitored"[^>]*><svg`, html)
}

// The Links fact reads the same on every kind (R1-item-other-8): three
// links inline, then a "More" text pull-down with the rest; no pill
// repeats the label.
func TestDetailLinksFactIsThreeThenMore(t *testing.T) {
	var links []views.Link
	for _, p := range []string{"musicbrainz", "discogs", "wikipedia", "", "", ""} {
		links = append(links, views.Link{Label: "L-" + p, Href: "https://example.org/" + p, Provider: p})
	}
	d := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "a"}, Kind: mediakind.Artist, Tab: cards.TabMusic, Title: "A"}, Links: links}
	html := render(t, views.ArtistPage(views.ArtistView{Detail: d}))
	from, to := strings.Index(html, `data-fact="links"`), strings.Index(html, `data-fact="status"`)
	require.True(t, from >= 0 && to > from, "the Links fact, then the Status fact")
	cell := html[from:to]
	more := strings.Index(cell, `data-links-more`)
	require.Positive(t, more)
	require.Equal(t, 3, strings.Count(cell[:more], `data-provider-link=`), "three inline before More")
	require.Equal(t, 3, strings.Count(cell[more:], `data-provider-link=`), "the rest in its menu")
	require.NotContains(t, html, `data-links-menu`)
}

// A discography heading is its label alone (R1-item-other-9); the count
// stays an attribute.
func TestArtistGroupHeadingIsTheLabelAlone(t *testing.T) {
	v := views.ArtistView{
		Detail: views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "a"}, Kind: mediakind.Artist, Tab: cards.TabMusic, Title: "A"}},
		Groups: []views.AlbumGroup{{Key: "album", Label: "Albums", Rows: []views.AlbumRow{{Namespace: "media", Name: "x", Artist: "a", HasFile: true, Monitored: true}}}},
	}
	html := render(t, views.ArtistPage(v))
	require.Regexp(t, `<h2 data-section-header>Albums</h2>`, html)
	require.Contains(t, html, `data-album-group-files="1 / 1"`)
}

// A Manage row on a phone (R1-item-other-6) is a list row: its subtitle and
// its "…" for the page's one row menu, at most 40 elements, and no menu of
// its own.
func TestAlbumAndBookManageRowsAreListRows(t *testing.T) {
	album := render(t, views.AlbumRows([]views.AlbumRow{{
		Namespace: "media", Name: "x", Artist: "a", Title: "Last Night Out", ReleaseDate: "2026-09-02",
		Monitored: true, Status: views.RowStatus{Kind: "missing", Label: "Missing"},
	}}))
	book := render(t, views.BookRows([]views.BookRow{{
		Namespace: "media", Name: "b", Title: "The Fall", ReleaseDate: "1956-05-16",
		Monitored: true, Status: views.RowStatus{Kind: "missing", Label: "Missing"},
	}}))
	for name, html := range map[string]string{"album": album, "book": book} {
		from, to := strings.Index(html, "<tbody"), strings.Index(html, "</tbody>")
		require.True(t, from >= 0 && to > from, name)
		body := html[from:to]
		elements := len(regexp.MustCompile(`<[a-z]`).FindAllString(body, -1)) - 1 // less the tbody
		require.LessOrEqual(t, elements, 40, "%s: a row's elements", name)
		require.Contains(t, body, `data-row-sub>Missing · `, name)
		require.Contains(t, body, `data-rm-more`, name)
		require.NotContains(t, body, `dropdown-menu`, "%s: no menu of its own", name)
	}
}
