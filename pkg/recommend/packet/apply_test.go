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

package packet_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
)

// places are n entries, "t1" to "tn".
func places(n int) []merge.Entry {
	out := make([]merge.Entry, n)
	for i := range out {
		out[i] = merge.Entry{ID: fmt.Sprintf("t%d", i+1), Rank: i + 1}
	}
	return out
}

func in(out []merge.Entry, id string) int {
	return slices.IndexFunc(out, func(e merge.Entry) bool { return e.ID == id }) + 1
}

func TestAnAnswerKeepsAFranchiseToTwoInTen(t *testing.T) {
	franchise := func(id string) string {
		if slices.Contains([]string{"t1", "t2", "t11", "t12"}, id) {
			return "saga"
		}
		return ""
	}
	got, _ := packet.Apply(places(30), map[string]packet.Change{"t11": {Nudge: packet.Up2}, "t12": {Nudge: packet.Up2}}, franchise)
	held := 0
	for _, e := range got[:merge.DefaultFranchiseWindow] {
		if franchise(e.ID) != "" {
			held++
		}
	}
	assert.Equal(t, merge.DefaultFranchiseMax, held)
	assert.LessOrEqual(t, 11-in(got, "t11"), packet.MaxMove)
	assert.LessOrEqual(t, 12-in(got, "t12"), packet.MaxMove)
}

func TestAnAnswerKeepsTheReservedPlacesForNewerTitles(t *testing.T) {
	entries := places(30)
	entries[13].Newer = true
	got, marks := packet.Apply(entries, map[string]packet.Change{"t1": {Nudge: packet.Down1}}, nil)
	assert.Equal(t, merge.DefaultReservedWindow, in(got, "t14"))
	assert.Equal(t, 4, marks["t14"].Moved)
}

// TestNoAnswerMovesATitlePastTheLimitWhateverTheListsRules: a random trial
// with franchises and newer titles.
func TestNoAnswerMovesATitlePastTheLimitWhateverTheListsRules(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	nudges := []string{packet.Up2, packet.Up1, packet.Keep, packet.Down1, packet.Down2, packet.Drop, ""}
	for trial := range 2000 {
		entries := places(1 + r.IntN(40))
		franchise := map[string]string{}
		changes := map[string]packet.Change{}
		for i := range entries {
			id := entries[i].ID
			entries[i].Newer = r.IntN(6) == 0
			if r.IntN(2) == 0 {
				franchise[id] = fmt.Sprint(r.IntN(3))
			}
			if n := nudges[r.IntN(len(nudges))]; n != "" {
				changes[id] = packet.Change{Nudge: n}
			}
		}
		got, _ := packet.Apply(entries, changes, func(id string) string { return franchise[id] })
		seen := map[string]bool{}
		for i, e := range got {
			require.False(t, seen[e.ID], "trial %d: %s twice", trial, e.ID)
			seen[e.ID] = true
			if e.Rank <= packet.Head {
				require.LessOrEqual(t, max(e.Rank-(i+1), i+1-e.Rank), packet.MaxMove, "trial %d: %s", trial, e.ID)
			}
		}
		lost := 0
		for _, e := range entries {
			if !seen[e.ID] {
				lost++
				require.Equal(t, packet.Drop, changes[e.ID].Nudge, "trial %d: %s is lost", trial, e.ID)
			}
		}
		require.LessOrEqual(t, lost, packet.MaxDrop, "trial %d", trial)
		require.Len(t, got, len(entries)-lost, "trial %d", trial)
	}
}
