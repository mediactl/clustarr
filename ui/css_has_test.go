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
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

// TestAppCSSHasIsCheap holds the built stylesheet to the cheap forms of
// :has() ("Cheap :has" in docs/claude/ui.md). With a :has() of the three
// kinds below, Chrome restyled most of a library tab at every element added
// anywhere in it -- a toast, a menu, a swap, a card's action bar: ~95 ms on
// Movies' 1,295 cards (2026-12-08).
//
//   - a :has() inside :is() or :where(), as Tailwind's group-has-* writes
//     it: the whole document is restyled;
//   - a :has() on html, body, #page-body or [data-shell-page]: the page is
//     re-read at every insertion (a page fact on <html> instead,
//     views.pageFacts);
//   - a :has() on an ancestor of the styled element when that element is
//     only a [data-slot], a * or a common tag: every element of that kind in
//     the document is restyled.
func TestAppCSSHasIsCheap(t *testing.T) {
	css, err := os.ReadFile("assets/css/app.css")
	require.NoError(t, err)
	require.Empty(t, costlyHas(string(css)),
		"a :has() in ui/assets/css/app.css restyles most of the page at every insertion; "+
			"rewrite it in a cheap form (docs/claude/ui.md, \"Cheap :has\"), or drop a vendored "+
			"utility with @source not inline() and add it back flat in input.css")
}

// TestNoElementHoldingTheGridLooksThroughIt: a :has() on the styled
// element itself, its argument reaching every descendant, reads all of
// that element at every element added inside it. The sidebar wrapper (the
// whole page) and the library grid (every card) carried two such vendored
// utilities until 2026-12-08: ~6 ms each at every insertion on a library
// tab of 1,295 cards. No element from <html> down to the grid carries one.
func TestNoElementHoldingTheGridLooksThroughIt(t *testing.T) {
	css, err := os.ReadFile("assets/css/app.css")
	require.NoError(t, err)
	h, _ := bulkServer(t, bulkMovie("arrival", false), bulkMovie("heat", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, gridLookers(t, string(css), rec.Body.String()))
}

// gridLookers lists the classes of the elements holding the library grid
// in page whose rule in css is a :has() looking through all of the element.
func gridLookers(t *testing.T, css, page string) []string {
	t.Helper()
	looking := descendantHas(css)
	require.Contains(t, looking, "has-aria-expanded:bg-muted/50", "a vendored utility of the kind, so the scan reads them")
	doc, err := html.Parse(strings.NewReader(page))
	require.NoError(t, err)
	grid := withAttr(doc, "data-library-grid")
	require.NotNil(t, grid, "the library grid")
	var found []string
	for n := grid; n != nil; n = n.Parent {
		for _, a := range n.Attr {
			if a.Key != "class" {
				continue
			}
			for c := range strings.FieldsSeq(a.Val) {
				if looking[c] {
					found = append(found, "<"+n.Data+"> "+c)
				}
			}
		}
	}
	return found
}

// withAttr is the first element under n carrying the attribute key.
func withAttr(n *html.Node, key string) *html.Node {
	if n.Type == html.ElementNode {
		for _, a := range n.Attr {
			if a.Key == key {
				return n
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := withAttr(c, key); found != nil {
			return found
		}
	}
	return nil
}

// descendantHas is the set of classes css styles by a :has() on the styled
// element whose argument reaches past its children.
func descendantHas(css string) map[string]bool {
	set := map[string]bool{}
	for _, m := range cssPrelude.FindAllStringSubmatch(cssComment.ReplaceAllString(css, ""), -1) {
		prelude := strings.TrimSpace(m[1])
		if !strings.Contains(prelude, ":has(") || strings.HasPrefix(prelude, "@") {
			continue
		}
		for _, sel := range splitTop(prelude, ',') {
			sel = strings.TrimSpace(sel)
			at := strings.Index(sel, ":has(")
			if at < 0 || topCombinator(sel[:at]) >= 0 {
				continue
			}
			end := closing(sel, at+len(":has"), '(', ')')
			if _, nonSubject := styled(sel[end+1:]); nonSubject {
				continue
			}
			for _, arg := range splitTop(sel[at+len(":has("):end], ',') {
				if arg = strings.TrimSpace(arg); arg != "" && !strings.ContainsAny(arg[:1], ">+~") {
					for _, c := range cssClass.FindAllStringSubmatch(outsideParens(sel[:at]), -1) {
						set[cssUnescape.ReplaceAllString(c[1], "$1")] = true
					}
					break
				}
			}
		}
	}
	return set
}

// outsideParens is s without what its parentheses hold: the compound's
// own classes, not an :is()'s or a :where()'s.
func outsideParens(s string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s):
			if depth == 0 {
				b.WriteString(s[i : i+2])
			}
			i++
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// topCombinator is the index of the last combinator of sel outside
// brackets and parentheses, or -1.
func topCombinator(sel string) int {
	last, depth := -1, 0
	for i := 0; i < len(sel); i++ {
		switch c := sel[i]; {
		case c == '\\':
			i++
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
		case depth == 0 && (c == ' ' || c == '>' || c == '+' || c == '~'):
			last = i
		}
	}
	return last
}

var (
	cssClass    = regexp.MustCompile(`\.((?:\\.|[a-zA-Z0-9_-])+)`)
	cssUnescape = regexp.MustCompile(`\\(.)`)
	cssComment  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssPrelude  = regexp.MustCompile(`([^{};]*)\{`)
	// pageAnchor is a compound on the page as a whole.
	pageAnchor = regexp.MustCompile(`^(html|body)([^a-zA-Z0-9_-]|$)|#page-body([^a-zA-Z0-9_-]|$)|\[data-shell-page\]`)
	// broadSubject is a styled compound most of the page matches, once its
	// pseudo-elements and argument-less pseudo-classes are gone.
	broadSubject = regexp.MustCompile(`^(\*?|div|span|a|p|svg|button|(\[data-slot(=[^\]]*)?\])+)$`)
	bareColons   = regexp.MustCompile(`::?[a-z-]+$`)
)

// costlyHas lists the selectors of css whose :has() is of a costly kind
// (TestAppCSSHasIsCheap).
func costlyHas(css string) []string {
	var found []string
	for _, m := range cssPrelude.FindAllStringSubmatch(cssComment.ReplaceAllString(css, ""), -1) {
		prelude := strings.TrimSpace(m[1])
		if !strings.Contains(prelude, ":has(") || strings.HasPrefix(prelude, "@") {
			continue
		}
		for _, sel := range splitTop(prelude, ',') {
			if why := hasCost(strings.TrimSpace(sel)); why != "" {
				found = append(found, why+": "+sel)
			}
		}
	}
	return found
}

// hasCost says why one complex selector's :has() is costly, or "".
func hasCost(sel string) string {
	var stack []string // the function each open parenthesis belongs to
	compound := 0      // where the current top-level compound starts
	for i := 0; i < len(sel); i++ {
		switch c := sel[i]; {
		case c == '\\':
			i++
		case c == '"' || c == '\'':
			for i++; i < len(sel) && sel[i] != c; i++ {
				if sel[i] == '\\' {
					i++
				}
			}
		case c == '[':
			i = closing(sel, i, '[', ']')
		case c == '(':
			name := sel[strings.LastIndexAny(sel[:i], ":(, >+~")+1 : i]
			if name == "has" {
				for _, open := range stack {
					if open == "is" || open == "where" || open == "matches" {
						return "a :has() inside :" + open + "()"
					}
				}
				if len(stack) == 0 {
					if pageAnchor.MatchString(sel[compound:i]) {
						return "a :has() on the page"
					}
					end := closing(sel, i, '(', ')')
					if subject, ok := styled(sel[end+1:]); ok && broadSubject.MatchString(subject) {
						return "a :has() above a broad subject " + subject
					}
				}
			}
			stack = append(stack, name)
		case c == ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case len(stack) == 0 && (c == ' ' || c == '>' || c == '+' || c == '~'):
			compound = i + 1
		}
	}
	return ""
}

// styled is the styled compound of what follows a top-level :has(), with
// its pseudo-elements and argument-less pseudo-classes gone; ok is false
// when no combinator follows, the :has() being on the styled element.
func styled(rest string) (subject string, ok bool) {
	parts := splitTop(strings.NewReplacer(">", " ", "+", " ", "~", " ").Replace(rest), ' ')
	var last string
	for _, p := range parts {
		if p != "" {
			last = p
		}
	}
	if len(parts) < 2 || last == "" {
		return "", false
	}
	for bareColons.MatchString(last) {
		last = bareColons.ReplaceAllString(last, "")
	}
	return last, true
}

// closing is the index of the bracket closing the one at open.
func closing(s string, open int, in, out byte) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case in:
			depth++
		case out:
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(s) - 1
}

// splitTop splits s at sep outside brackets and parentheses.
func splitTop(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}
