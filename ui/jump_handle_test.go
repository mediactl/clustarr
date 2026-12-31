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
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
)

// TestTheLibraryHasAFastScrollHandle: under 64rem, where the A-Z bar is
// hidden, a library tab's index is the fast-scroll handle (owner,
// 2026-12-08, after the Plex app on an iPhone; style guide §4.5.8). It
// renders ahead of the grid on every tab that keeps a card: a fixed
// track ui/assets/js/jump.js places a knob along, the knob carrying the letter
// circle and the handle. The handle is a vertical slider a screen reader
// can use (its name the tab's, its value the letter jump.js writes) and the
// keyboard can reach once jump.js finds the grid long enough to show it:
// it is rendered out of reach (tabindex -1, aria-hidden), so a short grid,
// or a page without the script, has no invisible Tab stop (QA,
// 2026-12-08). The circle repeats the value for the eye only. Under
// a sort with no letters the handle stays and the circle goes; an empty tab
// has neither.
func TestTheLibraryHasAFastScrollHandle(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", letteredMovies("default", 120)...))
	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}

	body := get("/library/movies")
	barAt := strings.Index(body, `data-jump-bar`)
	scrubAt := strings.Index(body, `data-jump-scrub`)
	require.GreaterOrEqual(t, barAt, 0, "the title sort has the A-Z bar")
	require.GreaterOrEqual(t, scrubAt, 0, "and the handle")
	require.Less(t, strings.Index(body, `id="library-page"`), scrubAt, "inside the library page, whose select mode moves its foot")
	require.Less(t, scrubAt, strings.Index(body, `id="library-rows"`), "ahead of the grid, so the keyboard reaches it before the cards")
	scrub := tagWith(t, body, `data-jump-scrub`)
	require.Contains(t, scrub, `data-lettered`, "the sort gives letters")
	requireTag(t, body[scrubAt:], `data-jump-knob`)
	requireTag(t, body[scrubAt:], `data-jump-handle`, `class="glass"`, `role="slider"`, `tabindex="-1"`, `aria-hidden="true"`,
		`aria-label="Scroll Movies"`, `aria-orientation="vertical"`, `aria-valuemin="0"`, `aria-valuemax="100"`, `aria-valuenow="0"`)
	requireTag(t, body[scrubAt:], `data-jump-circle`, `class="glass"`, `data-glass="panel"`, `aria-hidden="true"`)
	require.Less(t, strings.Index(body[scrubAt:], `data-jump-circle`), strings.Index(body[scrubAt:], `data-jump-handle`), "the circle stands to the handle's leading side")
	require.Contains(t, body[scrubAt:], `lucide-chevrons-up-down`, "the handle's glyph")
	require.Equal(t, 27, strings.Count(body, `data-jump="`), "the handle adds no letter of its own")

	body = get("/library/movies?sort=year")
	require.NotContains(t, body, `data-jump-bar`, "no letters under a year sort")
	scrubAt = strings.Index(body, `data-jump-scrub`)
	require.GreaterOrEqual(t, scrubAt, 0, "the handle still fast-scrolls")
	require.NotContains(t, tagWith(t, body, `data-jump-scrub`), `data-lettered`)
	requireTag(t, body[scrubAt:], `data-jump-handle`, `role="slider"`, `aria-label="Scroll Movies"`)
	require.NotContains(t, body, `data-jump-circle`, "no circle without letters")

	// The movies are the only items: TV keeps none.
	require.NotContains(t, get("/library/tv"), `data-jump-scrub`, "an empty tab has nothing to scroll")
}
