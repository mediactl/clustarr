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

package ui

import (
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// The A-Z jump bar (design 2026-09-24, after Radarr's): a letter per
// entry, # for a title that starts with anything else, and a link to the
// card where that letter's titles begin in the tab's title order -- on the
// one page since the library stopped paginating (2026-11-10).

const jumpLetters = "#ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// jumps builds the bar from the service's (pb.LibraryJump, each letter a
// kept title files under, with its first card): a link per such letter to
// that card (#<card id>, for a reader without JavaScript) with its index
// for ui/static/jump.js, and a disabled entry per letter none does. kept is
// how many cards the view keeps.
func jumps(ns string, got []*pb.LibraryJump, kept int) []views.Jump {
	if kept == 0 {
		return nil
	}
	at := make(map[string]*pb.LibraryJump, len(got))
	for _, j := range got {
		at[j.GetLetter()] = j
	}
	out := make([]views.Jump, 0, len(jumpLetters))
	for i := range len(jumpLetters) {
		letter := string(jumpLetters[i])
		j := views.Jump{Letter: letter}
		if first, ok := at[letter]; ok {
			j.Enabled, j.Index = true, int(first.GetIndex())
			j.Href = "#" + views.CardID(projection.KindOf(first.GetKind()), ns, first.GetName())
		}
		out = append(out, j)
	}
	return out
}
