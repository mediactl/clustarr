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

package ui_test

import (
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
)

// scriptFacts are the html facts views.pageFacts (the inline script) sets
// for a document, by its own selectors, read here over the rendered page:
// the values the script reaches once it has run.
func scriptFacts(doc *goquery.Document) []string {
	body := doc.Find("#page-body").First()
	top := body.ChildrenFiltered("[data-topbar]").First()
	inPage := func(s *goquery.Selection) bool {
		return s.ParentsFiltered("#page-body").Length() > 0 && s.Closest("[data-shell-page]").Length() > 0
	}
	lib := body.Find("#library-page").Length() > 0
	hero, head, home := false, false, false
	doc.Find("body [data-hero-art], body [data-hero-banner], body [data-page-head-actions], body [data-page-search-home]").Each(func(_ int, el *goquery.Selection) {
		switch {
		case el.Is("[data-page-head-actions]"):
			head = true
		case el.Is("[data-page-search-home]"):
			home = home || inPage(el)
		default:
			hero = hero || el.ParentsFiltered("#page-body").Length() > 0
		}
	})
	shown, page := false, false
	doc.Find("body [data-bottom-bar]").Each(func(_ int, el *goquery.Selection) {
		if el.Is("[data-selection-only]") && el.Closest("[data-selecting]").Length() == 0 {
			return
		}
		shown = true
		if inPage(el) {
			page = true
		}
	})
	back := top.Find("[data-back]:not([data-root-back])").Length() > 0
	empty := top.Length() > 0 && !lib && top.Find("[data-back]:not([data-root-back]), [data-page-actions] > *").Length() == 0
	on := map[string]bool{
		"data-with-hero": hero, "data-with-head-actions": head, "data-with-search-home": home,
		"data-with-library": lib, "data-with-strip": body.ChildrenFiltered("[data-section-strip]").Length() > 0,
		"data-with-back": back, "data-with-empty-nav-row": empty,
		"data-with-bottom-bar": shown, "data-with-page-bar": page,
	}
	var out []string
	for k, v := range on {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// htmlFacts are the data-with-* attributes the server wrote on <html>.
func htmlFacts(doc *goquery.Document) []string {
	var out []string
	for _, a := range doc.Find("html").Get(0).Attr {
		if strings.HasPrefix(a.Key, "data-with-") {
			out = append(out, a.Key)
		}
	}
	sort.Strings(out)
	return out
}

// TestShellFactsAreServerRendered holds the facts before first paint (the
// designer, R4-carried-content-B4-regression-1, 2026-12-13): every html
// fact that changes the shell's geometry is rendered by the server on
// <html>, in the document's first bytes, so a first paint taken while the
// parser yields before the inline script already has them (an anime
// series' hero moved #page-body by --topbar-h when data-with-hero arrived
// after it). The script still re-reads them after a swap or a restore, and
// over the same page it reaches the same values: a hero page, an item
// page, a library tab, a settings list, and the Live TV page that renders a
// foot bar and a search home.
func TestShellFactsAreServerRendered(t *testing.T) {
	movies, _ := movieFixture(t, false)
	series := seriesFixture(t)
	bare := ui.NewServer(t.Context(), ui.Options{})
	pages := []struct {
		srv  *ui.Server
		path string
		want []string // the facts the page must carry, at least
	}{
		{movies, "/library/default/movie/nerve", []string{"data-with-back", "data-with-hero"}},
		{series, "/library/default/series/andor", []string{"data-with-back"}},
		{series, "/library/default/series/andor/seasons/1", []string{"data-with-back"}},
		{movies, "/library/movies", []string{"data-with-library", "data-with-strip"}},
		{bare, "/settings/downloadclients", []string{"data-with-back", "data-with-head-actions"}},
		{bare, "/import-lists", []string{"data-with-head-actions"}},
		{bare, "/activity/transcodes", []string{"data-with-strip"}},
		{bare, "/dashboard", nil},
		{bare, "/settings", nil},
	}
	for _, p := range pages {
		rec := getPath(t, p.srv, p.path, false)
		require.Equal(t, http.StatusOK, rec.Code, p.path)
		raw := rec.Body.String()
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(raw))
		require.NoError(t, err, p.path)
		server := htmlFacts(doc)
		require.Equal(t, scriptFacts(doc), server, "%s: the facts the server writes on <html> are the inline script's for the same page", p.path)
		for _, f := range p.want {
			require.Contains(t, server, f, "%s: the page carries %s from its first byte", p.path, f)
		}
		// In the document's first bytes: on the <html> start tag, before <head>.
		head := strings.Index(raw, "<head>")
		require.Positive(t, head, p.path)
		for _, f := range server {
			require.Contains(t, raw[:head], " "+f, "%s: %s is on <html>, before anything else is parsed", p.path, f)
		}
	}

	// The script reads these facts by these selectors; the server's reading
	// (views.shellFacts) is held to them by the comparison above.
	rec := getPath(t, movies, "/library/default/movie/nerve", false)
	for _, sel := range []string{
		`"[data-hero-art], [data-hero-banner], [data-page-head-actions], [data-page-search-home]"`,
		`"[data-back]:not([data-root-back])"`,
		`"[data-back]:not([data-root-back]), [data-page-actions] > *"`,
		`":scope > [data-section-strip]"`,
		`hasAttribute("data-selection-only")`,
	} {
		require.Contains(t, rec.Body.String(), sel, "pageFacts still queries %s", sel)
	}
}
