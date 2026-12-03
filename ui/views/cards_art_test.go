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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// ArtPath builds the exact route ui/art.go's handleArt serves, with the
// digest carried as ?v so a cache can tell a fresh link from a stale one.
func TestArtPath(t *testing.T) {
	got := cards.ArtPath(string(mediakind.Movie), "11111111-1111-1111-1111-111111111111", cards.ImagePoster, "deadbeef")
	require.Equal(t, "/art/movie/11111111-1111-1111-1111-111111111111/poster?v=deadbeef", got)
}

// TestArtPathVariesByEveryPart: two calls differing in only one part of the
// path or the digest never collide, since handleArt keys strictly on
// kind/uid/type and compares ?v against the digest it actually served.
func TestArtURLVariesByEveryPart(t *testing.T) {
	base := cards.ArtPath(string(mediakind.Movie), "uid", cards.ImagePoster, "digest")
	require.NotEqual(t, base, cards.ArtPath(string(mediakind.Series), "uid", cards.ImagePoster, "digest"))
	require.NotEqual(t, base, cards.ArtPath(string(mediakind.Movie), "other-uid", cards.ImagePoster, "digest"))
	require.NotEqual(t, base, cards.ArtPath(string(mediakind.Movie), "uid", cards.ImageFanart, "digest"))
	require.NotEqual(t, base, cards.ArtPath(string(mediakind.Movie), "uid", cards.ImagePoster, "other-digest"))
}
