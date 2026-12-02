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
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui/views"
)

var (
	renderedCardRE   = regexp.MustCompile(`<div[^>]*\bid="(card-[^"]+)"[^>]*\bdata-ref="`)
	pageManifestRE   = regexp.MustCompile(`(?s)<script id="library-manifest" type="application/json">(.*?)</script>`)
	anyRenderedRefRE = regexp.MustCompile(`data-ref="`)
)

// requireEveryCardOnThePage holds a library page to its contract with
// ui/static/library.js: it renders the first views.LibraryFirstCards cards
// the view keeps, and, when the view keeps more, names every one of them,
// in order, in its inline manifest, the rendered ones at its head, so the
// script fetches exactly the rest. want is how many cards the view keeps.
func requireEveryCardOnThePage(t *testing.T, body string, want int, msg ...any) {
	t.Helper()
	rendered := min(want, views.LibraryFirstCards)
	require.Equal(t, rendered, len(anyRenderedRefRE.FindAllString(body, -1)), msg...)
	m := pageManifestRE.FindStringSubmatch(body)
	if want <= views.LibraryFirstCards {
		require.Nil(t, m, "a page that renders every card needs no manifest")
		return
	}
	require.NotNil(t, m, msg...)
	var data string
	require.NoError(t, json.Unmarshal([]byte(m[1]), &data))
	lines := strings.Split(data, "\n")
	require.True(t, strings.HasPrefix(lines[0], "total "), "the manifest's first line is the tab's total")
	ids := make([]string, 0, len(lines)-1)
	for _, l := range lines[1:] {
		id, _, ok := strings.Cut(l, " ")
		require.True(t, ok, "each line is a card's id and fingerprint: %q", l)
		ids = append(ids, id)
	}
	require.Len(t, ids, want, msg...)
	var head []string
	for _, sm := range renderedCardRE.FindAllStringSubmatch(body, -1) {
		head = append(head, sm[1])
	}
	require.Equal(t, ids[:rendered], head, "the rendered cards are the manifest's first, in its order")
}
