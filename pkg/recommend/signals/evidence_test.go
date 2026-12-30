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

package signals

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEvidenceIn(t *testing.T) {
	r := &Record{Entries: []Entry{
		{ID: "touched", Plays: 1},
		{ID: "rated", Rated: true},
		{ID: "wanted", Wanted: true},
		{ID: "neither"},
		{ID: "other-library", Marked: true},
	}}
	assert.True(t, r.Entries[0].Evidence())
	assert.True(t, r.Entries[2].Evidence())
	assert.False(t, r.Entries[2].Touched(), "a wanted-only title is not touched")
	assert.False(t, r.Entries[3].Evidence())

	all := func(string) bool { return true }
	assert.Equal(t, 4, r.EvidenceIn(all))
	assert.Equal(t, 3, r.EvidenceIn(func(id string) bool { return id != "other-library" }))
	assert.Zero(t, r.EvidenceIn(func(string) bool { return false }))
	assert.Zero(t, (&Record{}).EvidenceIn(all))
}
