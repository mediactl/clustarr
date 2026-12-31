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
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mediakind"
)

// Music's images are square (owner, 2026-11-16: "use square image
// containers" for the music library and albums): an artist's fanart.tv
// thumb, an album's or an audiobook's cover is 1:1, and a 2:3 poster frame
// cut its sides off. Every other kind keeps the 2:3 poster, a book's cover
// and an author's photo included.
func TestMusicCardsAreSquareAndTheRestPosters(t *testing.T) {
	// A card's ratio is input.css's, by its data-kind: the square rule names
	// exactly the kinds squareArt does, the rest take the grid's 2:3.
	css := readInputCSS(t)
	rule := regexp.MustCompile(`(?m)^  \[data-library-grid\] > \[data-ref\]:is\(([^)]*)\) \[data-card-poster\] \{\n    aspect-ratio: 1 / 1;`).FindStringSubmatch(css)
	require.NotNil(t, rule, "input.css has no square card rule")
	require.Contains(t, css, "[data-library-grid] > [data-ref] [data-card-poster] {\n    @apply w-full;\n    aspect-ratio: 2 / 3;")
	for _, kind := range []mediakind.Kind{
		mediakind.Artist, mediakind.Album, mediakind.Audiobook, mediakind.Movie,
		mediakind.Series, mediakind.Author, mediakind.Book, mediakind.Comic,
	} {
		assert.Equal(t, squareArt(kind), strings.Contains(rule[1], `[data-kind="`+string(kind)+`"]`), "%s card", kind)
		var buf bytes.Buffer
		require.NoError(t, libraryCard(Card{Kind: kind, Title: "X", Namespace: "ns", Name: "x", Poster: "/art/x"}).Render(context.Background(), &buf))
		assert.Contains(t, buf.String(), `data-kind="`+string(kind)+`"`, "%s card", kind)
	}
}

// An artist's, an album's and an audiobook's page frames its image square,
// art or no art yet; the header search's and Add New's thumbnails of those
// kinds are square too.
func TestMusicPagesAndThumbnailsAreSquare(t *testing.T) {
	for _, url := range []string{"/art/x", ""} {
		var buf bytes.Buffer
		require.NoError(t, squarePoster(url, "X", "k").Render(context.Background(), &buf))
		assert.Contains(t, buf.String(), "aspect-square", "art %q", url)
		assert.NotContains(t, buf.String(), "aspect-[2/3]", "art %q", url)
	}
	assert.Contains(t, artThumbClass(mediakind.Artist), "w-12")
	assert.Contains(t, artThumbClass(mediakind.Movie), "w-8")
	// An Add New hit's poster is square for square art (data-square, the
	// theme's [data-add-hit][data-square]).
	assert.True(t, squareArt(mediakind.Audiobook))
	assert.False(t, squareArt(mediakind.Movie))
}
