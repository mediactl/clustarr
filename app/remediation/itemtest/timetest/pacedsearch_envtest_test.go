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

package timetest_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/remediation"
)

// A wanted item's live search through the namespace's pace is a paced
// request, and the search block it moves with it is the request's own: the
// pass is noted paced, so a start whose empty pacer releases the live
// searches the last leader held reads them as brought forward, not missed
// (the architect's paced rule, for items, on set 17's kill start). The
// search stage's own request, through the loop.
func TestALiveSearchThroughThePaceIsPaced(t *testing.T) {
	const ns = "paced-search"
	l := start(t, ns)
	long := stamp(l.Clock.Now().Add(-20 * 365 * 24 * time.Hour))
	m := aMovie(t, l, ns, "movie-paced", map[string]any{"digitalRelease": long, "physicalRelease": long, "inCinemas": long}, nil)
	var dispatched *remediation.PassReport
	var seen []string
	for i := 0; i < 8 && dispatched == nil; i++ {
		l.Synced(t, m)
		_, report := l.PassReported(t, remediation.KindMovie, ns, m.Name)
		seen = append(seen, report.By+" "+strings.Join(report.Fields, ","))
		if slices.ContainsFunc(report.Fields, func(f string) bool { return strings.HasPrefix(f, "searchDispatch") }) {
			dispatched = &report
		}
	}
	require.NotNil(t, dispatched, "no pass dispatched the search: %v", seen)
	assert.True(t, dispatched.PacedOnly, "the live search's pass: by %s, fields %v", dispatched.By, dispatched.Fields)
	assert.Equal(t, "search", dispatched.By)
}
