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
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/inference/grammar"
)

// until adds the rules for any text that does not hold stop, and returns
// the name of the first. The text may end with a beginning of stop, so the
// rule is followed by stop itself.
//
// GBNF has no "anything but this string". The rules are the states of the
// automaton that looks for stop: state k has read stop's first k runes, and
// each rune moves to the state of the longest beginning of stop that the
// text now ends with. The one move left out is the rune that would finish
// stop.
func until(b *grammar.Builder, name, stop string) string {
	state := func(k int) string { return fmt.Sprintf("%s-%d", name, k) }
	for k, moves := range automaton(stop) {
		// The empty alternative first: the text may end in any state.
		var alts []string
		var class strings.Builder
		class.WriteString("[^")
		for _, mv := range moves {
			class.WriteString(classRune(mv.on))
			if mv.to >= 0 {
				alts = append(alts, grammar.Literal(string(mv.on))+" "+state(mv.to))
			}
		}
		class.WriteString("] " + state(0))
		alts = append(alts, class.String())
		b.Rule(state(k), "| "+strings.Join(alts, " | "))
	}
	return state(0)
}

// move is one rune's step out of a state: to another state, or, with to
// -1, nowhere, since it would finish the stop. A rune a state has no move
// for goes back to state 0.
type move struct {
	on rune
	to int
}

// automaton is each state's moves, for the states 0 to len(stop)-1.
func automaton(stop string) [][]move {
	rs := []rune(stop)
	// fail[k] is the longest proper beginning of stop that rs[:k] ends with.
	fail := make([]int, len(rs)+1)
	for k := 1; k < len(rs); k++ {
		j := fail[k]
		for j > 0 && rs[k] != rs[j] {
			j = fail[j]
		}
		if rs[k] == rs[j] {
			j++
		}
		fail[k+1] = j
	}
	next := func(k int, c rune) int {
		for {
			if rs[k] == c {
				return k + 1
			}
			if k == 0 {
				return 0
			}
			k = fail[k]
		}
	}
	var distinct []rune
	seen := map[rune]bool{}
	for _, c := range rs {
		if !seen[c] {
			seen[c] = true
			distinct = append(distinct, c)
		}
	}
	states := make([][]move, len(rs))
	for k := range rs {
		for _, c := range distinct {
			switch to := next(k, c); to {
			case 0:
			case len(rs):
				states[k] = append(states[k], move{on: c, to: -1})
			default:
				states[k] = append(states[k], move{on: c, to: to})
			}
		}
	}
	return states
}

// classRune is c inside a GBNF character class.
func classRune(c rune) string {
	switch c {
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	case '\t':
		return `\t`
	case ']', '[', '\\', '^', '-':
		return `\` + string(c)
	}
	return string(c)
}
