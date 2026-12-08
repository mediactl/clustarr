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

package metadata_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/metadata"
)

func TestSeriesIsAnimeByTheTVDBsGenre(t *testing.T) {
	assert.True(t, metadata.SeriesIsAnime([]string{"Fantasy", "Anime"}))
	assert.True(t, metadata.SeriesIsAnime([]string{" anime "}))
	assert.False(t, metadata.SeriesIsAnime([]string{"Animation", "Comedy"}), "animation is not anime for a series")
	assert.False(t, metadata.SeriesIsAnime(nil))
}
