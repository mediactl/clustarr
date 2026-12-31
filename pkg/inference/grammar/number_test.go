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

package grammar

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The integer ranges use only literals, classes, repetition, groups and "|",
// which read the same as a regular expression once the literals are unquoted.
// That lets every integer near the bounds be checked.
func TestIntegerRangesExhaustively(t *testing.T) {
	const none = math.MinInt64
	const all = math.MaxInt64
	number := regexp.MustCompile(`^(0|-?[1-9][0-9]*|-0)$`)
	for _, tc := range []struct{ lo, hi int64 }{
		{0, all},
		{1, all},
		{7, all},
		{10, all},
		{15, all},
		{50, all},
		{99, all},
		{100, all},
		{105, all},
		{150, all},
		{999, all},
		{1005, all},
		{3150, all},
		{-1, all},
		{-15, all},
		{-105, all},
		{none, -1},
		{none, -5},
		{none, -10},
		{none, -100},
		{none, -105},
		{none, 0},
		{none, 7},
		{none, 105},
		{0, 0},
		{0, 9},
		{1, 100},
		{9, 10},
		{17, 3021},
		{95, 1010},
		{100, 199},
		{-20, -3},
		{-7, 12},
		{-105, 105},
	} {
		var out strings.Builder
		minMaxInt(&out, tc.lo, tc.hi, 16, true)
		expr := strings.NewReplacer(`"`, "", " ", "").Replace(out.String())
		re, err := regexp.Compile(`^(?:` + expr + `)$`)
		require.NoError(t, err, expr)
		for n := int64(-12000); n <= 12000; n++ {
			want := (tc.lo == none || n >= tc.lo) && (tc.hi == all || n <= tc.hi)
			s := strconv.FormatInt(n, 10)
			require.Equal(t, want, re.MatchString(s), "%d in [%d,%d]: %s", n, tc.lo, tc.hi, expr)
		}
		// Nothing with a leading zero.
		for _, s := range []string{"00", "05", "-05", "015", "-007"} {
			require.False(t, re.MatchString(s) && !number.MatchString(s), "%q in [%d,%d]: %s", s, tc.lo, tc.hi, expr)
		}
	}
}
