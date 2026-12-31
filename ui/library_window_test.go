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
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Only the cards near the screen hold their insides (owner, 2026-12-31:
// "Remove far cards and fill on approach"). That filling and emptying move
// nothing, and that a fast scroll shows skeletons, only a browser shows;
// what keeps the three files in step is held here.

func quoted(s string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`"(data-[a-z-]+|id|class)"|\b(id|class): 1`).FindAllStringSubmatch(s, -1) {
		out = append(out, m[1]+m[2])
	}
	slices.Sort(out)
	return out
}

// An emptied card is the server's empty card: the attributes library.js
// keeps (and data-selected, the reader's) are those views.libraryBlank
// writes, and a card the stream adds is made with them too.
func TestAnEmptiedCardIsTheServersEmptyCard(t *testing.T) {
	js := scriptSource(t, "library.js")
	keeps := regexp.MustCompile(`var blankKeeps = \{([^}]*)\};`).FindStringSubmatch(js)
	require.NotNil(t, keeps)
	want := []string{"data-fp", "data-kind", "data-ref", "data-selected", "id"}
	require.Equal(t, want, quoted(keeps[1]))

	src, err := os.ReadFile("views/library.templ")
	require.NoError(t, err)
	_, blank, ok := strings.Cut(string(src), "templ libraryBlank(c Card) {")
	require.True(t, ok)
	blank, _, _ = strings.Cut(blank, "\n}\n")
	for _, attr := range []string{"id=", "data-ref=", "data-kind=", "data-fp=", "data-blank"} {
		require.Contains(t, blank, attr)
	}
	require.NotContains(t, blank, "class=", "1,434 of them on Movies: nothing they do not need")
	require.Contains(t, jsFunction(t, js, "empty"), `card.setAttribute("data-blank", "");`)
	add := jsFunction(t, js, "blankFor")
	for _, attr := range []string{"card.id = en.id;", `"data-ref"`, `"data-kind"`, `"data-fp"`, `"data-blank"`} {
		require.Contains(t, add, attr)
	}
}

// Every card, filled or empty, is as tall as a measured one, and an empty
// one is as tall as it will be before any script: by its art's ratio and
// its title's lines. The kinds with two title lines are the same in the
// script that measures them and the sheet that sizes them.
func TestAnEmptyCardHoldsItsPlace(t *testing.T) {
	js := scriptSource(t, "library.js")
	b, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	css := string(b)

	tall := regexp.MustCompile(`var TALL = \{ ([^}]*) \};`).FindStringSubmatch(js)
	require.NotNil(t, tall)
	require.Equal(t, "comic: true, book: true, audiobook: true", tall[1])
	require.Contains(t, css, `[data-library-grid] > [data-ref]:is([data-kind="comic"], [data-kind="book"], [data-kind="audiobook"]) {
  height: var(--card-h-tall, auto);`)
	require.Contains(t, css, "height: var(--card-h, auto);")
	require.Contains(t, css, "[data-library-grid] > [data-ref] > * {\n  flex-shrink: 0;")

	for selector, pad := range map[string]string{
		`[data-blank] {`:                                             "150% + 0.625rem + 2 * var(--lh-footnote)",
		`[data-blank][data-kind="artist"] {`:                         "100% + 1.625rem + 2 * var(--lh-footnote)",
		`[data-blank]:is([data-kind="comic"], [data-kind="book"]) {`: "150% + 0.625rem + 3 * var(--lh-footnote)",
		`[data-blank][data-kind="audiobook"] {`:                      "100% + 0.625rem + 3 * var(--lh-footnote)",
	} {
		_, rule, ok := strings.Cut(css, "[data-library-grid] > [data-ref]"+selector)
		require.True(t, ok, selector)
		rule, _, _ = strings.Cut(rule, "}")
		require.Contains(t, rule, pad, selector)
	}
	// The skeleton is the root's background: its pseudo-elements are the
	// select mark's.
	require.NotRegexp(t, `\[data-blank\][^{]*::(before|after)`, css)
}

// The far cards are emptied, but never under a menu or a dialog, and the
// first ones and the focused card's neighbours stay.
func TestTheCardsInView(t *testing.T) {
	js := scriptSource(t, "library.js")
	require.Contains(t, jsFunction(t, js, "sweep"), "cardsHeld()")
	require.Contains(t, jsFunction(t, js, "cardsHeld"), `[data-slot="context-menu-content"][data-open]`)
	band := jsFunction(t, js, "band")
	require.Contains(t, band, "add(0, HEAD);")
	require.Contains(t, band, "add(at - NEAR, at + NEAR + 1);")
	require.Contains(t, band, "if (need.length && (onScreen || need.length >= FEW))", "a scroll is not a request a frame")
	require.NotContains(t, js, "FILL_CHUNK", "no background fill")
}

// A cards request that failed is asked again without a scroll (designer,
// 2026-12-31: "if cards don't arrive, the grid must retry and not stay grey
// for good"), each wait twice the last, and at once when the network is back.
func TestAFailedCardsRequestIsAskedAgain(t *testing.T) {
	js := scriptSource(t, "library.js")
	fetch := jsFunction(t, js, "fetchCards")
	require.Contains(t, fetch, "retryTimer = window.setTimeout(scheduleBand, retryWait + 20);")
	require.Contains(t, fetch, "Math.min(retryWait ? retryWait * 2 : RETRY_MS, RETRY_MAX_MS)")
	require.Contains(t, js, `window.addEventListener("online", function () {`)
}

// A skeleton that is still on screen a second after the page last scrolled
// pulses, and only then (designer, 2026-12-31): a scroll stills every one, a
// card filled loses the mark, the runs are the art's and Reduce Motion has
// none.
func TestAWaitedForSkeletonPulses(t *testing.T) {
	js := scriptSource(t, "library.js")
	require.Contains(t, js, "var PULSE_WAIT = 1000;")
	require.Regexp(t, `"scroll",\s*function \(\) \{\s*stillPulse\(\);\s*armPulse\(\);`, js)
	require.Contains(t, jsFunction(t, js, "stillPulse"), `card.removeAttribute("data-blank-wait");`)
	require.Contains(t, jsFunction(t, js, "fill"), `card.removeAttribute("data-blank-wait");`)
	require.Contains(t, jsFunction(t, js, "band"), "armPulse();", "a skeleton with no scroll pulses too")

	b, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	_, rule, ok := strings.Cut(string(b), `@media (prefers-reduced-motion: no-preference) {
  #library-page:not([data-selecting]) [data-library-grid] > [data-blank-wait] {`)
	require.True(t, ok, "only where motion is wanted, and not under the select mark")
	rule, _, _ = strings.Cut(rule, "}")
	require.Contains(t, rule, "animation-iteration-count: var(--art-pulse-runs);")
	require.Equal(t, 1, strings.Count(string(b), "[data-blank-wait]"))
}

// A filled card is a list item that says its place in the whole view
// (designer, 2026-12-31); an empty one is none, and the copy kept for a
// refill holds no place, the view's order being what gives it.
func TestAFilledCardSaysItsPlaceInTheView(t *testing.T) {
	js := scriptSource(t, "library.js")
	number := jsFunction(t, js, "numberCards")
	require.Contains(t, number, `card.hasAttribute("data-blank")`)
	require.Contains(t, number, `"aria-posinset"`)
	require.Contains(t, number, `"aria-setsize"`)
	require.Contains(t, js, `var PLACE_ATTRS = ["role", "aria-posinset", "aria-setsize"];`)
	require.Contains(t, jsFunction(t, js, "pristine"), "PLACE_ATTRS.forEach")
	for _, f := range []string{"placedCards", "orderCards", "takePage"} {
		require.Contains(t, jsFunction(t, js, f), "numberCards(g, ", f)
	}
}
