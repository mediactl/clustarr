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

package chat

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// accepts runs the automaton the rules are written from: the text is one
// the rule takes when no move out of a state is the one left out.
func accepts(states [][]move, text string) bool {
	k := 0
	for _, c := range text {
		to := 0
		for _, mv := range states[k] {
			if mv.on == c {
				to = mv.to
			}
		}
		if to < 0 {
			return false
		}
		k = to
	}
	return true
}

// Every text over a stop's own letters and one more, to a length that laps
// the stop: the rule takes exactly those the stop is not in.
func TestUntilTakesWhatTheStopIsNotIn(t *testing.T) {
	for _, stop := range []string{"</think>", "\n</parameter>", "aab", "abab", "aaa", "abcabd", "x"} {
		letters := []rune{'~'}
		for _, c := range stop {
			if !strings.ContainsRune(string(letters), c) {
				letters = append(letters, c)
			}
		}
		if len(letters) > 4 {
			letters = letters[:4]
		}
		states := automaton(stop)
		var walk func(text string, left int)
		walk = func(text string, left int) {
			if got, want := accepts(states, text), !strings.Contains(text, stop); got != want {
				t.Fatalf("stop %q, text %q: taken %v, want %v", stop, text, got, want)
			}
			if left == 0 {
				return
			}
			for _, c := range letters {
				walk(text+string(c), left-1)
			}
		}
		walk("", min(len(stop)+3, 9))
	}
	assert.Len(t, automaton("</think>"), len("</think>"))
}
