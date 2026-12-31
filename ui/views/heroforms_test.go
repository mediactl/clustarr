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
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/views"
)

// requireNoNativePost fails on a form of an item page's action bar (its
// hidden action forms, its bookmark) that posts natively: one that lacks
// hx-post or hx-sync would, tapped while another action runs, replace the
// page with the answer (2026-12-08, round 2: Refresh & Scan, then Monitor).
func requireNoNativePost(t *testing.T, page, html string) {
	t.Helper()
	forms := regexp.MustCompile(`<form\b[^>]*>`).FindAllString(html, -1)
	bar := 0
	for _, f := range forms {
		action := strings.Contains(f, `id="refresh-`) || strings.Contains(f, `id="search-`) || strings.Contains(f, `id="rename-`) ||
			strings.Contains(f, `class="contents"`)
		if !action || !strings.Contains(f, `method="post"`) {
			continue
		}
		bar++
		require.Contains(t, f, `hx-post=`, "%s: %s", page, f)
		require.Contains(t, f, `hx-sync="#action-status:drop"`, "%s: %s", page, f)
		// A button of the form's own (form="<id>") is what hx-disabled-elt disables; a form that
		// stands beside the "…" menu (a menu row submits it) has none, and claims no disable, or
		// htmx logs "hx-disabled-elt ... returned no matches" at every use (R3-overlay-B3).
		id := regexp.MustCompile(`\bid="([^"]+)"`).FindStringSubmatch(f)
		if id != nil && strings.Contains(html, ` form="`+id[1]+`"`) {
			require.Contains(t, f, `hx-disabled-elt=`, "%s: %s", page, f)
		} else if id != nil {
			require.NotContains(t, f, `hx-disabled-elt=`, "%s: a host form claims no disable: %s", page, f)
		}
		require.Contains(t, f, `hx-target="#action-status"`, "%s: %s", page, f)
	}
	require.Positive(t, bar, "%s: no action form found", page)
}

func TestNoItemActionFormPostsNatively(t *testing.T) {
	item := func(kind mediakind.Kind, tab cards.Tab, name string) views.Detail {
		return views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: name}, Kind: kind, Tab: tab, Title: name, Monitored: true}, CanScan: true, HasFolder: true}
	}
	t.Run("movie", func(t *testing.T) {
		requireNoNativePost(t, "movie", render(t, views.LibraryDetail(item(mediakind.Movie, cards.TabMovies, "arrival"))))
	})
	t.Run("artist", func(t *testing.T) {
		requireNoNativePost(t, "artist", render(t, views.LibraryDetail(item(mediakind.Artist, cards.TabMusic, "greedo"))))
	})
	t.Run("album", func(t *testing.T) {
		d := item(mediakind.Album, cards.TabMusic, "alb")
		d.HasFolder = true
		requireNoNativePost(t, "album", render(t, views.AlbumPage(views.AlbumView{Detail: d, Artist: item(mediakind.Artist, cards.TabMusic, "greedo").Item, Row: views.AlbumRow{Namespace: "media", Name: "alb", Monitored: true}})))
	})
	t.Run("episode", func(t *testing.T) {
		d := item(mediakind.Series, cards.TabTV, "show")
		requireNoNativePost(t, "episode", render(t, views.EpisodePage(views.EpisodeView{Detail: d, Row: views.EpisodeRow{Namespace: "media", Name: "ep", Monitored: true}})))
	})
	t.Run("issue", func(t *testing.T) {
		d := item(mediakind.Comic, cards.TabComics, "saga")
		requireNoNativePost(t, "issue", render(t, views.IssuePage(views.IssueView{Detail: d, Row: views.IssueRow{Namespace: "media", Name: "iss", Monitored: true}})))
	})
}

// One overflow action is a circle in the group, not a menu of one
// (style guide 4.5.1): a bar whose only other action renders is Refresh,
// Search beside Interactive Search. (A book's bar has its Edit too since
// 2026-12-14, R5-item-other-1, so it draws the "…".)
func TestALoneOverflowActionIsACircleNotAMenu(t *testing.T) {
	d := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "dune"}, Kind: mediakind.Book, Tab: cards.TabBooks, Title: "Dune", Monitored: true}}
	html := render(t, views.ItemActions(d, []views.Action{views.ActionRefresh, views.ActionSearch, views.ActionInteractive, views.ActionRename, views.ActionDelete}))
	require.NotContains(t, html, `aria-label="More actions"`, "nothing of the overflow renders but one action")
	require.NotContains(t, html, `data-act-more`)
	require.Contains(t, html, `data-action="search-now"`)
	require.Contains(t, html, `data-action="book-interactive-search"`)
}

func TestAMenuRowsLabelIsOneSpan(t *testing.T) {
	d := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "arrival"}, Kind: mediakind.Movie, Tab: cards.TabMovies, Title: "Arrival", Monitored: true}, CanScan: true, HasFolder: true}
	html := render(t, views.ItemActions(d, []views.Action{views.ActionRefresh, views.ActionSearch, views.ActionRename, views.ActionDelete}))
	require.Contains(t, html, `<span class="flex-1">Refresh &amp; Scan</span>`)
	require.Contains(t, html, `<span class="flex-1">Preview Rename…</span>`)
}

// A season's Monitor bookmark is state, not an action: no hover-reveal rule
// that sets opacity 0 may name it (R6-item-video-4, 2026-12-14); "More" hands
// the focus to the text it reveals (R6-item-video-5); an issue row's title
// link and search circles answer on a hit region (R6 regression-2).
func TestSeasonMonitorShownAtRestMoreKeepsFocusIssueRowsHit(t *testing.T) {
	css, err := os.ReadFile("../assets/css/input.css")
	require.NoError(t, err)
	for _, rule := range regexp.MustCompile(`(?s)[^{}]*\{[^{}]*opacity:\s*0;[^{}]*\}`).FindAllString(string(css), -1) {
		sel := rule[:strings.Index(rule, "{")]
		if strings.Contains(sel, "season-header") {
			require.NotContains(t, sel, "set-season-monitored", "a season's Monitor state shows at rest")
		}
	}
	require.Contains(t, string(css), "[data-clamp] > [tabindex=\"-1\"]:focus {\n  outline: none;")
	require.Contains(t, string(css), "  a[data-imageset-source],\n  a[data-issue-title],\n")
	require.Contains(t, string(css), "[data-issue-actions] {\n    column-gap: calc(var(--hit-min) - var(--ctl-h-sm));")
	js, err := os.ReadFile("../assets/js/shell.js")
	require.NoError(t, err)
	require.Contains(t, string(js), `text.focus({ preventScroll: true });`)
}
