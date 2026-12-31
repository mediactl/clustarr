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
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/views"
)

// TestEveryProviderHasItsLogo: providerLinks shows a link naming a
// provider as /static/images/shared/<provider>.svg (owner, 2026-11-04; the
// non-video providers since 2026-11-10, design §9.6), so every Provider
// constant has its file -- a small, square-ish SVG with its role and label
// for a screen reader -- and every file is a provider the views name, so a
// renamed constant and an orphaned file are both caught.
func TestEveryProviderHasItsLogo(t *testing.T) {
	dir := filepath.Join("..", "assets", "images", "shared")
	providers := views.Providers()
	require.Len(t, providers, 16)
	for _, p := range providers {
		b, err := os.ReadFile(filepath.Join(dir, p+".svg"))
		require.NoError(t, err, "provider %q has no logo under ui/assets/images/shared", p)
		svg := string(b)
		require.True(t, strings.HasPrefix(svg, "<svg"), "%s starts with <svg", p)
		require.Contains(t, svg, `role="img"`, p)
		require.Contains(t, svg, `aria-label="`, p)
		require.Contains(t, svg, `viewBox="`, p)
		require.Less(t, len(b), 3<<10, "%s is under 3 KiB", p)
		require.NotContains(t, svg, "<script", p)
		require.NotContains(t, svg, "<image", "%s loads nothing remote", p)
		require.NotContains(t, svg, "href=", "%s loads nothing remote", p)
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".svg")
		if name == "logo" {
			continue // Clustarr's own mark
		}
		require.Contains(t, providers, name, "ui/assets/images/shared/%s belongs to no Provider constant", e.Name())
	}
	for _, want := range []string{"musicbrainz", "discogs", "wikipedia", "openlibrary", "hardcover", "comicvine", "metron", "mangadex", "anilist", "myanimelist", "audible", "audnexus", "goodreads"} {
		require.Contains(t, providers, want, "design §9.6 names %s", want)
	}
}

// TestEveryProviderMarkHoldsItsShape: a mark's img carries its file's shape
// as width and height (views.ProviderMarkSize), so a mark drawn at a fixed
// height with an auto width is as wide before its file lands as after: an
// IMDb mark at 0 wide moved the hero's facts and links sideways when it
// landed (R3-item-video-1, 2026-12-09). Each ratio is the file's viewBox's.
func TestEveryProviderMarkHoldsItsShape(t *testing.T) {
	viewBox := regexp.MustCompile(`<svg[^>]*viewBox="[-\d.]+ [-\d.]+ ([\d.]+) ([\d.]+)"`)
	for _, p := range views.Providers() {
		b, err := os.ReadFile(filepath.Join("..", "assets", "images", "shared", p+".svg"))
		require.NoError(t, err, p)
		m := viewBox.FindStringSubmatch(string(b))
		require.NotNil(t, m, "%s: its root's viewBox", p)
		vw, err := strconv.ParseFloat(m[1], 64)
		require.NoError(t, err)
		vh, err := strconv.ParseFloat(m[2], 64)
		require.NoError(t, err)
		w, h := views.ProviderMarkSize(p)
		require.InDelta(t, vw/vh, float64(w)/float64(h), 0.0005, "%s: the img's width and height keep the file's shape", p)
	}
	d := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "m"}, Kind: mediakind.Movie, Tab: cards.TabMovies, Title: "M"}}
	d.Links = []views.Link{{Label: "IMDb", Href: "https://www.imdb.com/title/tt0090557/", Provider: views.ProviderIMDb}}
	var buf bytes.Buffer
	require.NoError(t, views.LibraryDetail(d).Render(context.Background(), &buf))
	require.Regexp(t, `<img src="/static/images/shared/imdb.svg" alt="IMDb" class="h-5 w-auto" height="966" width="2118">`, buf.String(), "the hero's mark carries its shape")
}

// TestProviderLinksRenderTheNewLogos: a link naming a non-video provider
// renders in the hero as its logo with the label as alt text, like IMDb's.
func TestProviderLinksRenderTheNewLogos(t *testing.T) {
	var b bytes.Buffer
	d := views.Detail{Item: cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: "rh"}, Kind: mediakind.Artist, Tab: cards.TabMusic, Title: "Radiohead"}}
	d.Links = []views.Link{
		{Label: "MusicBrainz", Href: "https://musicbrainz.org/artist/a74b1b7f", Provider: views.ProviderMusicBrainz},
		{Label: "ComicVine", Href: "https://comicvine.gamespot.com/volume/4050-18166/", Provider: views.ProviderComicVine},
		{Label: "Elsewhere", Href: "https://example.org/"},
	}
	require.NoError(t, views.LibraryDetail(d).Render(context.Background(), &b))
	html := b.String()
	require.Contains(t, html, `<img src="/static/images/shared/musicbrainz.svg" alt="MusicBrainz"`)
	require.Contains(t, html, `data-provider-link="musicbrainz"`)
	// A provider with no brand mark (ComicVine's file is a drawn stand-in),
	// and a link naming none, show the name alone (the designer's round 9).
	require.NotContains(t, html, `<img src="/static/images/shared/comicvine.svg"`)
	require.Regexp(t, `data-provider-link="comicvine"[^>]*><span>ComicVine</span>`, html)
	require.Regexp(t, `href="https://example.org/"[^>]*><span>Elsewhere</span>`, html)
}
