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

package titles_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/plex/titles"
)

func TestTheKeysATitleIsKnownBy(t *testing.T) {
	video := titles.VideoKeys("The Americans (2013)")
	assert.True(t, titles.Matches(titles.VideoNorm("The Americans"), video), "a series' title without TVDB's year")
	assert.True(t, titles.Matches(titles.VideoNorm("The Americans (2013)"), video))
	assert.False(t, titles.Matches(titles.VideoNorm("Americans 2"), video))

	names := titles.NameKeys("Kind of Blue (Legacy Edition)")
	assert.True(t, titles.Matches(titles.NameNorm("Kind of Blue"), names), "without its disambiguation")
	assert.True(t, titles.Matches(titles.NameNorm("Kind of Blue (Legacy Edition)"), names))
	assert.False(t, titles.Matches("", names), "an empty request matches nothing")
	assert.Empty(t, titles.NameKeys("", ""))
}
