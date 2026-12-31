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
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui/views"
)

var (
	cardRootRE    = regexp.MustCompile(`<div[^>]*\bid="(card-[^"]+)"[^>]*\bdata-ref="[^>]*>`)
	blankRootRE   = regexp.MustCompile(`<div id="card-[^"]+" data-ref="[^"/]+/[^"]+" data-kind="[^"]+" data-fp="[^"]+" data-blank></div>`)
	anyCardRefRE  = regexp.MustCompile(`data-ref="`)
	anyCardLinkRE = regexp.MustCompile(`data-card-link`)
)

// requireEveryCardOnThePage holds a library page to its contract with
// ui/assets/js/library.js: every card the view keeps has its root in the grid,
// the first views.LibraryFirstCards rendered whole and the rest empty
// (data-blank), each empty one with its id, ref, kind and fingerprint and
// nothing else, so the page's height, the A-Z index, the count and Select
// All are the whole view's from the first paint. want is how many cards the
// view keeps.
func requireEveryCardOnThePage(t *testing.T, body string, want int, msg ...any) {
	t.Helper()
	whole := min(want, views.LibraryFirstCards)
	require.Len(t, anyCardRefRE.FindAllString(body, -1), want, msg...)
	require.Len(t, anyCardLinkRE.FindAllString(body, -1), whole, msg...)
	require.Len(t, blankRootRE.FindAllString(body, -1), want-whole, msg...)
	seen := map[string]bool{}
	for i, m := range cardRootRE.FindAllStringSubmatch(body, -1) {
		require.False(t, seen[m[1]], "one root a card: %s", m[1])
		seen[m[1]] = true
		require.Equal(t, i >= whole, strings.Contains(m[0], " data-blank"), "the whole cards come first: %s", m[1])
	}
	require.Len(t, seen, want, msg...)
	require.NotContains(t, body, `id="library-manifest"`, "the roots are the page's manifest")
}
