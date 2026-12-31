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
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui"
)

// artImageExempt reports whether img is not an item's art, so it takes no
// stand-in: the chrome's mark and a provider's logo (/static), a title logo
// (transparent art over the hero's own stand-in; one that fails gives way to
// the title in type, input.css), a Live TV logo or
// programme image (Live TV's own tiles), and the page's blurred backdrop,
// whose stand-in is the canvas it fades into (style guide §7.5).
func artImageExempt(img *goquery.Selection) bool {
	if src, _ := img.Attr("src"); strings.HasPrefix(src, "/static/") {
		return true
	}
	for _, attr := range []string{"data-hero-logo", "data-logo", "data-programme-image", "data-programme-backdrop", "data-backdrop"} {
		if _, ok := img.Attr(attr); ok {
			return true
		}
	}
	return false
}

// artSlotOf names the slot an item's image stands in, "" when it stands in
// none: the image itself (img[data-art-slot], the hero's art) or its parent
// ([data-art-slot], a library card's [data-card-poster]).
func artSlotOf(img *goquery.Selection) string {
	if _, ok := img.Attr("data-art-slot"); ok {
		return "img[data-art-slot]"
	}
	parent := img.Parent()
	for _, hook := range []string{"data-art-slot", "data-card-poster", "data-hero-banner", "data-hero-art"} {
		if _, ok := parent.Attr(hook); ok {
			return "[" + hook + "] > img"
		}
	}
	return ""
}

// TestEveryItemImageStandsInASlot holds the artwork placeholders (style
// guide §7.5; owner, 2026-12-08: "We also need placeholders for library
// items like movies, series, etc until the image loads", then "Consider
// using the following for the placeholder content as a start:
// https://shadcn-templ.com/docs/components/skeleton"): every image of a
// library item a page renders -- a library tab's cards, an item's hero,
// poster, portrait, cover, still and its children's tiles -- sits in a slot
// carrying the stand-in's hook. A slot that wraps its image holds
// shadcn-templ's Skeleton beside it, before it, so the Skeleton is under it
// while it loads (a library card's is its poster's ::before, no element); a slot with no image holds none and says it is final
// (data-art-empty, or its card's data-poster="none"), so its stand-in is
// the static tile and glyph, never a pulse. Each page is rendered through
// the server, as a browser asks for it. A slot naming a kind names one the
// stylesheet draws a glyph for, and the stylesheet draws each state.
func TestEveryItemImageStandsInASlot(t *testing.T) {
	movies, _ := movieFixture(t, false)
	music, _ := musicFixture(t)
	books, _ := bookFixture(t)
	comics, _ := comicFixture(t)
	series := seriesFixture(t)
	audiobooks, _ := audiobookFixture(t)
	pages := []struct {
		srv   *ui.Server
		paths []string
	}{
		{movies, []string{"/library/movies", "/library/default/movie/nerve"}},
		{music, []string{"/library/music", "/library/default/artist/pink-floyd", "/library/default/album/dsotm"}},
		{books, []string{"/library/books", "/library/default/author/le-guin", "/library/default/book/dispossessed"}},
		{comics, []string{"/library/comics", "/library/default/comic/saga", "/library/default/issue/saga-001.0"}},
		{series, []string{"/library/tv", "/library/default/series/andor", "/library/default/series/andor/seasons/1"}},
		{audiobooks, []string{"/library/audiobooks"}},
	}

	css, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	stylesheet := string(css)

	hooks := map[string]int{}
	kinds := map[string]bool{}
	skeletons, empties := 0, 0
	for _, p := range pages {
		for _, path := range p.paths {
			rec := getPath(t, p.srv, path, false)
			require.Equal(t, http.StatusOK, rec.Code, path)
			doc, err := goquery.NewDocumentFromReader(strings.NewReader(rec.Body.String()))
			require.NoError(t, err, path)
			doc.Find("img").Each(func(_ int, img *goquery.Selection) {
				if artImageExempt(img) {
					return
				}
				html, _ := goquery.OuterHtml(img)
				hook := artSlotOf(img)
				require.NotEmpty(t, hook, "%s: an item's image stands in no artwork slot, so nothing stands in for it while it loads or after it fails: %s", path, html)
				hooks[hook]++
				if hook == "[data-card-poster] > img" {
					// A card's Skeleton is its poster's ::before, drawn for
					// a card that says it has art to load.
					slot, _ := goquery.OuterHtml(img.Parent())
					poster, _ := img.Closest("[data-poster]").Attr("data-poster")
					require.Equal(t, "art", poster, "%s: %s", path, slot)
					require.Zero(t, img.Parent().ChildrenFiltered(`[data-slot="skeleton"]`).Length(), "%s: %s", path, slot)
				}
				if hook == "[data-art-slot] > img" {
					slot, _ := goquery.OuterHtml(img.Parent())
					require.Equal(t, 1, img.Parent().ChildrenFiltered(`[data-slot="skeleton"][data-art-skeleton]`).Length(), "%s: a slot whose image can load holds one Skeleton, with the stylesheet's hook, under the image while it loads: %s", path, slot)
					require.Equal(t, 1, img.PrevAllFiltered(`[data-slot="skeleton"][data-art-skeleton]`).Length(), "%s: the Skeleton comes before the image: %s", path, slot)
					skeletons++
				}
			})
			doc.Find("[data-art-slot], [data-card-poster]").Each(func(_ int, s *goquery.Selection) {
				if v, _ := s.Attr("data-art-slot"); v != "" {
					kinds[v] = true
				}
				if s.Is("img") || s.ChildrenFiltered("img").Length() > 0 {
					return
				}
				html, _ := goquery.OuterHtml(s)
				require.Zero(t, s.ChildrenFiltered(`[data-slot="skeleton"]`).Length(), "%s: a slot with no art holds no Skeleton, its stand-in is final: %s", path, html)
				_, empty := s.Attr("data-art-empty")
				poster, _ := s.Closest("[data-poster]").Attr("data-poster")
				require.True(t, empty || (s.Is("[data-card-poster]") && poster == "none"), "%s: a slot with no art says so (data-art-empty, or its card's data-poster=\"none\"), so the stylesheet draws its tile and glyph: %s", path, html)
				empties++
			})
		}
	}
	// The pages hold art in each kind of slot, so the rule is never held by
	// a page that rendered no image.
	for _, hook := range []string{"[data-card-poster] > img", "[data-art-slot] > img", "[data-hero-banner] > img", "[data-hero-art] > img"} {
		require.Positive(t, hooks[hook], "no page rendered an image in %s: the fixtures no longer exercise it", hook)
	}

	require.Positive(t, skeletons, "no page rendered a Skeleton: the fixtures no longer exercise it")
	require.Positive(t, empties, "no page rendered a slot with no art: the fixtures no longer exercise it")

	// The stand-in itself: the Skeleton filling a slot under its image and
	// taken out of rendering once the image lands or fails; the tile and
	// the glyph on a slot that is final; the tile on an image that is its
	// own slot; and a glyph for every kind a slot names (a kind with none
	// would draw the generic picture).
	for _, rule := range []string{
		"[data-art-loaded] > [data-art-skeleton],\n[data-art-failed] > [data-art-skeleton] {\n  visibility: hidden;\n  animation: none;",
		"[data-poster=\"art\"] [data-card-poster]::before {\n  content: \"\";\n  position: absolute;\n  inset: 0;\n  z-index: -1;\n  border-radius: inherit;\n  background: var(--art-fill);",
		"[data-poster=\"art\"] [data-card-poster][data-art-wait]::before {\n  animation: var(--animate-pulse);",
		"[data-poster=\"art\"] [data-card-poster][data-art-loaded]::before,\n[data-poster=\"art\"] [data-card-poster][data-art-failed]::before {\n  visibility: hidden;\n  animation: none;",
		"[data-art-slot][data-art-empty]:not(img),\n[data-art-slot][data-art-failed]:not(img),\n[data-card-poster][data-art-failed],\n[data-poster=\"none\"] [data-card-poster] {\n  background-color: var(--art-fill);",
		"[data-art-slot][data-art-empty]:not(img, [data-art-slot=\"\"])::after,",
		"img[data-art-slot],\n[data-hero-banner] > img,\n[data-hero-art] > img {\n  background-color: var(--art-fill);",
		// It is still until art.js sees a wait on screen, then pulses: a
		// scroll starts no pulse on the cards each step renders (QA,
		// 2026-12-08: a pulse on every rendered card, the grid's scroll
		// style +54% to +90%).
		"[data-art-skeleton] {\n  position: absolute;\n  inset: 0;\n  z-index: -1;\n  border-radius: inherit;\n  background: var(--art-fill);\n  animation: none;",
		"[data-art-wait] > [data-art-skeleton] {\n  animation: var(--animate-pulse);",
		// A title logo that fails gives way to the title in type: the
		// wide hero's heading, the phone banner's own title.
		// It keeps its box, so its failure moves nothing.
		"img[data-hero-logo][data-art-failed] {\n  visibility: hidden;",
		// One that waits (R3-item-video-6) is not drawn, and the title in
		// type stands in its box until it lands.
		"img[data-hero-logo][data-art-wait]:not([data-art-loaded]) {\n  opacity: 0;",
		"img[data-hero-logo][data-art-wait]:not([data-art-loaded]) ~ [data-hero-banner-title],\nimg[data-hero-logo][data-art-failed] ~ [data-hero-banner-title] {\n  visibility: visible;",
		// The wide heading is laid out in the logo's box from the first
		// frame, only its paint changing, so its coming moves nothing.
		"img[data-hero-logo] ~ h1[data-display] {\n    position: absolute;",
		"img[data-hero-logo][data-art-wait]:not([data-art-loaded]) ~ h1[data-display],\n  img[data-hero-logo][data-art-failed] ~ h1[data-display] {\n    opacity: 1;",
	} {
		require.Contains(t, stylesheet, rule, "input.css's \"Artwork placeholders\" draws the stand-in")
	}
	// Every rule ends in a hook of its own, never an :is() list the browser
	// cannot file under one attribute: those are tried on every element a
	// grid of 1,295 cards styles (QA, 2026-12-08: the grid's fill and scroll
	// style +54% and +90%).
	start := strings.Index(stylesheet, "/* --- Artwork placeholders")
	end := strings.Index(stylesheet, "/* --- Item pages")
	require.True(t, start >= 0 && end > start, "input.css has its \"Artwork placeholders\" block")
	for _, slow := range []string{`:is([data-art-slot], [data-card-poster])`, `> [data-slot="skeleton"]`, `> img::after`} {
		require.NotContains(t, stylesheet[start:end], slow, "an artwork placeholder rule is keyed on its own hook ([data-art-skeleton], [data-art-slot], [data-card-poster], img)")
	}
	for _, k := range []mediakind.Kind{mediakind.Movie, mediakind.Series, mediakind.Episode, mediakind.Artist, mediakind.Album, mediakind.Author, mediakind.Book, mediakind.Comic, mediakind.Issue, mediakind.Audiobook} {
		kinds[string(k)] = true
	}
	for k := range kinds {
		require.Regexp(t, `\[data-art-slot="`+regexp.QuoteMeta(k)+`"\][^{]*\{\s*--art-glyph:`, stylesheet, "the stylesheet draws no glyph for a %q slot", k)
		require.Regexp(t, `\[data-kind="`+regexp.QuoteMeta(k)+`"\][^{]*\{\s*--art-glyph:`, stylesheet, "the stylesheet draws no glyph for a %q card", k)
	}
}

// TestAPosterWithNoArtNamesItsItemUnderTheGlyph: a library card with no
// poster draws the slot's stand-in, final, with the item's title under the
// glyph (the TV app's title card), and no image at all.
func TestAPosterWithNoArtNamesItsItemUnderTheGlyph(t *testing.T) {
	heat := libMovie("default", "heat", "Heat", 1995, func(m *catalogv1.Movie) {
		m.Status.Phase = catalogv1.MoviePhaseWanted
	})
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", heat))
	rec := getPath(t, srv, "/library/movies", false)
	require.Equal(t, http.StatusOK, rec.Code)
	doc, err := goquery.NewDocumentFromReader(rec.Body)
	require.NoError(t, err)
	slot := doc.Find(`[data-ref="default/heat"] [data-card-poster]`)
	require.Equal(t, 1, slot.Length(), "the card has its poster slot")
	require.Zero(t, slot.Find("img").Length(), "no art, no image: never a broken one")
	require.Zero(t, slot.Find(`[data-slot="skeleton"]`).Length(), "no art, no Skeleton: nothing is loading, the stand-in is final")
	poster, _ := doc.Find(`[data-ref="default/heat"]`).Attr("data-poster")
	require.Equal(t, "none", poster, "the card says it has no art, which the stylesheet's final tile reads")
	require.Equal(t, "Heat", strings.TrimSpace(slot.Find("[data-art-none]").Text()), "the slot names the film")
}
