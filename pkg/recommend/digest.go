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

package recommend

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxAge is how long a person's ranked picks stand while nothing they are
// built from changes: after it they are ranked again regardless.
const MaxAge = 7 * 24 * time.Hour

// Digest names what the model is shown of t: the person, what they
// watched and in what order, and each candidate with what recommends it.
// It leaves out the scores, which fade with every hour, and the candidates'
// order, which follows them, so it changes only when the person watches,
// dismisses or is offered something new.
func Digest(t Task) string {
	h := sha256.New()
	write := func(fields ...string) {
		for _, f := range fields {
			h.Write([]byte(f))
			h.Write([]byte{0})
		}
		h.Write([]byte{'\n'})
	}
	write("v1", AccountKey(t.Account), t.Username)
	for _, w := range t.Recent {
		write("w", string(w.Kind), strconv.FormatInt(w.TmdbID, 10), w.Title, strconv.Itoa(int(w.Year)))
	}
	cs := slices.Clone(t.Candidates)
	slices.SortFunc(cs, func(x, y Candidate) int { return strings.Compare(x.Key(), y.Key()) })
	for _, c := range cs {
		write("c", c.Key(), strconv.FormatBool(c.InLibrary), c.Title, strconv.Itoa(int(c.Year)), c.Poster, strings.Join(c.Because, "\x1f"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Stands says whether prev, a person's last picks, still answer task at
// now: the model ranked them (a fallback is ranked again), from the same
// inputs, less than MaxAge ago.
func Stands(prev Picks, task Task, now time.Time) bool {
	return prev.Model != "" && prev.Inputs != "" && prev.Inputs == task.Inputs && now.Sub(prev.BuiltAt) < MaxAge
}
