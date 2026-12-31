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

package taste_test

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/test/fixtures/taste"
)

// The archive is one the ratings task reads, and its last rating is of the
// dataset's own last year: the scenarios' newer film is newer by that.
func TestTheArchiveCompactsAsTheDatasetDoes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ratings.zip")
	require.NoError(t, taste.Write(file,
		taste.Group{People: 40, Films: taste.Liked(1, 1, 2, 3)},
		taste.Group{People: 30, Films: taste.Liked(0.5, 4, 5)}))
	ds := ratings.MovieLens32M()
	var out bytes.Buffer
	got, err := ratings.Compact(t.Context(), ds, file, &out, ratings.CompactOptions{ScratchDir: t.TempDir()})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, got.People, 40)
	assert.LessOrEqual(t, got.People, 70)
	assert.Equal(t, ds.LastDay.Year(), time.Unix(int64(got.LastDay)*86400, 0).UTC().Year())
}
