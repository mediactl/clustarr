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
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestGlassJSMatchesTheCSS: interactive glass (style guide §12.1) is one
// selector list written in input.css's rules -- at rest, its light layer,
// hover, press -- and again in glass.js, which places the light. A control
// in the CSS but not the script lights from the top centre whatever the
// press; one in the script but not the CSS gets --lx and --ly for nothing.
// Every copy is the same list.
func TestGlassJSMatchesTheCSS(t *testing.T) {
	css, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	js, err := os.ReadFile("assets/js/glass.js")
	require.NoError(t, err)

	lists := glassLists(cssComment.ReplaceAllString(string(css), ""))
	require.GreaterOrEqual(t, len(lists), 4, "input.css writes the interactive glass list in its rest, light, hover and press rules")
	for i, l := range lists[1:] {
		require.Equal(t, lists[0], l, "copy %d of the interactive glass list in input.css differs from the first", i+2)
	}
	require.Equal(t, lists[0], glassJSList(t, string(js)), "glass.js's GLASS is not input.css's interactive glass list")
}

// glassLists is every top-level-argument list of an :is() in css that
// names both the back capsule and a poster's action bar: the interactive
// glass list, normalised one selector to an entry.
func glassLists(css string) [][]string {
	var out [][]string
	for i := strings.Index(css, ":is("); i >= 0; {
		open := i + len(":is")
		end := closing(css, open, '(', ')')
		if arg := css[open+1 : end]; strings.Contains(arg, "[data-back]") && strings.Contains(arg, "[data-card-actions]") {
			out = append(out, normaliseSelectors(splitTop(arg, ',')))
		}
		next := strings.Index(css[i+1:], ":is(")
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return out
}

var (
	glassArray = regexp.MustCompile(`(?s)var GLASS = \[(.*?)\]\.join`)
	jsString   = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
	jsEscape   = regexp.MustCompile(`\\(.)`)
)

// glassJSList is glass.js's GLASS, normalised as glassLists is.
func glassJSList(t *testing.T, js string) []string {
	t.Helper()
	m := glassArray.FindStringSubmatch(js)
	require.NotNil(t, m, "glass.js declares var GLASS = [...].join")
	var sels []string
	for _, s := range jsString.FindAllStringSubmatch(m[1], -1) {
		sels = append(sels, jsEscape.ReplaceAllString(s[1], "$1"))
	}
	return normaliseSelectors(sels)
}

// normaliseSelectors trims each selector, writes its quotes one way and
// collapses its whitespace.
func normaliseSelectors(sels []string) []string {
	out := make([]string, 0, len(sels))
	for _, s := range sels {
		s = strings.Join(strings.Fields(strings.ReplaceAll(s, `"`, `'`)), " ")
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
