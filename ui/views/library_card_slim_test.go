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
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/a-h/templ"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

func renderDoc(t *testing.T, c templ.Component) *goquery.Selection {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, c.Render(context.Background(), &b))
	doc, err := goquery.NewDocumentFromReader(&b)
	require.NoError(t, err)
	return doc.Find("body")
}

// A library card is nine elements (owner, 2026-12-31: "Slim the card"), a
// tenth for a third bar segment: a grid renders every card of its tab, so an
// element or a class list on the card is paid a thousand times. Its look is
// input.css's, keyed on its data attributes.
func TestALibraryCardStaysSlim(t *testing.T) {
	for name, tc := range map[string]struct {
		avail    cards.Avail
		elements int
	}{
		"complete": {cards.Avail{Have: 1, Total: 1, Wanted: true}, 9},
		// A glyph's mark and ring or icon are elements still: it shows on
		// few cards.
		"downloading, two segments": {cards.Avail{Have: 2, Flight: 1, Total: 3, Wanted: true}, 11},
		"downloading and missing":   {cards.Avail{Have: 2, Flight: 1, Missing: 1, Total: 4, Wanted: true}, 12},
		"missing":                   {cards.Avail{Missing: 1, Total: 1, Wanted: true}, 13},
		"deleting":                  {cards.Avail{Have: 1, Total: 1, Deleting: true}, 16},
	} {
		t.Run(name, func(t *testing.T) {
			card := renderDoc(t, libraryCard(Card{
				Kind: mediakind.Series, Namespace: "ns", Name: "x", Title: "X", Year: 2001,
				Poster: "/art/x", ArtKey: "series/x/poster", Avail: tc.avail,
			})).Children()
			require.Equal(t, 1, card.Length())
			assert.Equal(t, tc.elements, 1+card.Find("*").Length())
			class, _ := card.Attr("class")
			assert.Equal(t, "group/card", class, "the root's look is input.css's; the class is the action bar's group")
			assert.Zero(t, card.Find("[data-card-link][class], [data-card-art][class], [data-card-poster][class], [data-card-poster] > img[class], [data-card-title][class], [data-card-year][class], [data-card-details][class]").Length(),
				"no utility classes on a card's parts")
		})
	}
}

// A card draws its bar's first and last segments as the bar's ::before and
// ::after and only a third as an element; a tile and a season's row draw a
// span per segment. They must name the same segments with the same shares.
func TestACardsBarHasTheSpansSegments(t *testing.T) {
	grown := regexp.MustCompile(`(--g1|--g2|flex-grow):\s*(\d+)`)
	for name, a := range map[string]cards.Avail{
		"nothing tracked":   {},
		"complete":          {Have: 1, Total: 1},
		"below the cutoff":  {Have: 1, Total: 1, Cutoff: true},
		"missing":           {Missing: 1, Total: 1},
		"untracked rest":    {Have: 3, Total: 9},
		"have and missing":  {Have: 41, Missing: 19, Total: 60},
		"flight, missing":   {Flight: 2, Missing: 9, Total: 11},
		"all three":         {Have: 30, Flight: 2, Missing: 9, Total: 41},
		"a total of no one": {Total: 9},
	} {
		t.Run(name, func(t *testing.T) {
			var want []string
			renderDoc(t, rowAvailBar(a)).Find("[data-seg]").Each(func(_ int, s *goquery.Selection) {
				kind, _ := s.Attr("data-seg")
				style, _ := s.Attr("style")
				want = append(want, kind+" "+grown.FindStringSubmatch(style)[2])
			})
			bar := renderDoc(t, cardStatus(Card{Avail: a})).Find("[data-avail-bar]")
			require.Equal(t, 1, bar.Length())
			style, _ := bar.Attr("style")
			shares := map[string]string{}
			for _, m := range grown.FindAllStringSubmatch(style, -1) {
				shares[m[1]] = m[2]
			}
			// The kinds in the order flexbox lays them out.
			var got []string
			first, hasFirst := bar.Attr("data-a")
			if hasFirst && first != "" {
				got = append(got, first+" "+shares["--g1"])
			}
			bar.Children().Each(func(_ int, s *goquery.Selection) {
				kind, _ := s.Attr("data-seg")
				own, _ := s.Attr("style")
				got = append(got, kind+" "+grown.FindStringSubmatch(own)[2])
			})
			if last, ok := bar.Attr("data-z"); ok {
				got = append(got, last+" "+shares["--g2"])
			}
			// One segment alone fills the bar whatever its share.
			if len(want) == 1 && len(got) == 1 {
				want[0], got[0] = strings.Fields(want[0])[0], strings.Fields(got[0])[0]
			}
			assert.Equal(t, want, got)
		})
	}
}

// Every kind a card's bar can name has its colour on both pseudo-elements.
func TestEverySegmentKindIsColouredOnACard(t *testing.T) {
	css := readInputCSS(t)
	for _, kind := range []string{"have", "cutoff", "flight", "missing", "none"} {
		assert.Contains(t, css, "[data-seg=\""+kind+"\"],\n[data-avail-bar][data-a=\""+kind+"\"]::before,\n[data-avail-bar][data-z=\""+kind+"\"]::after {", kind)
	}
}

// The bar's colours are muted toward #1c1c1e in oklab. In a polar space the
// grey's faint blue hue is blended in by WebKit (and not by Chromium), and
// the green drew as teal on an iPhone's engine.
func TestTheBarIsMutedInASpaceWithNoHue(t *testing.T) {
	css := readInputCSS(t)
	for _, c := range []string{"green", "orange", "blue", "red"} {
		assert.Contains(t, css, "color-mix(in oklab, var(--"+c+"), #1c1c1e var(--avail-mute))", c)
	}
	assert.NotRegexp(t, `color-mix\(in (oklch|lch|hsl|hwb)\b`, css)
}

func readInputCSS(t *testing.T) string {
	t.Helper()
	css, err := os.ReadFile("../assets/css/input.css")
	require.NoError(t, err)
	return string(css)
}
