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

package why_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/why"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

// Every word a turn journals as a pick's source has its own words on the
// page: the words are the writers' constants, so a source added there and
// not here fails.
func TestEverySourceATurnJournalsIsSaidInWords(t *testing.T) {
	sources := []string{
		// media.Shown.Add's sources.
		"window", "rows", "far", "shelf",
		media.ToolFit, media.ToolSimilar, media.ToolSearchLib, media.ToolSearch, media.ToolGet, media.ToolHistory,
		// The harness's own.
		harness.SourceFill, window.SourceThin,
	}
	for _, src := range sources {
		got := why.SourceLabel(src)
		assert.NotEmpty(t, got, src)
		assert.False(t, strings.HasPrefix(got, "first seen in "), "%q has no words of its own: %q", src, got)
	}
	assert.Equal(t, "first seen in something-new", why.SourceLabel("something-new"), "an unknown word is given as it is")
}
