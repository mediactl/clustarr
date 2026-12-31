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
package rows_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
)

func TestWatchedCountsWhatStoodOnARowAndIsNowTheirs(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	r := memory.Record{
		Notes: []memory.Note{{N: 1, Text: "a", Strength: memory.Tentative, Hits: 1}, {N: 2, Text: "b", Strength: memory.Tentative}},
		Rows: map[string]map[string][]memory.Pick{"u": {
			"top":       {{ID: "m1"}},
			"next":      {{ID: "m2", Basis: []string{"n1", "p1"}}, {ID: "m3"}},
			"seed-m603": {{ID: "m4"}, {ID: "m5"}},
			"pool-p3":   {{ID: "m4"}},
			"far":       {{ID: "m6"}},
			"left":      {{ID: "m2", AddedAt: at}},
		}},
	}
	touched := map[string]bool{"m1": true, "m2": true, "m4": true, "m6": true}
	got := rows.Watched(&r, "u", func(id string) bool { return touched[id] })
	assert.Equal(t, map[rows.Tally]int{{Row: "next", Source: "none"}: 1, {Row: "panel", Source: "none"}: 2, {Row: "far", Source: "none"}: 1}, got, "Top picks is the harness's and the left pseudo-row is no row")
	assert.Equal(t, 2, r.Notes[0].Hits, "a note in the basis of a watched pick is hit")
	assert.Equal(t, memory.Firm, r.Notes[0].Strength, "and firm at two hits")
	assert.Equal(t, memory.Tentative, r.Notes[1].Strength)
	assert.Empty(t, rows.Watched(&r, "other", func(string) bool { return true }))
}

// TestAWatchOnSomethingDifferentIsCountedOnce: the settler forms the other
// rows again after counting, and this one only its own ask does, so what
// was watched on it leaves it when it is counted.
func TestAWatchOnSomethingDifferentIsCountedOnce(t *testing.T) {
	r := memory.Record{Rows: map[string]map[string][]memory.Pick{"u": {
		"far":  {{ID: "m6"}, {ID: "m7"}, {ID: "m8"}},
		"next": {{ID: "m2"}},
	}}}
	touched := func(id string) bool { return id == "m6" || id == "m2" }
	assert.Equal(t, map[rows.Tally]int{{Row: "far", Source: "none"}: 1, {Row: "next", Source: "none"}: 1}, rows.Watched(&r, "u", touched))
	assert.Equal(t, []memory.Pick{{ID: "m7"}, {ID: "m8"}}, r.Rows["u"]["far"], "the watched title has left the row")
	assert.Len(t, r.Rows["u"]["next"], 1, "a row the settler forms again is left to it")
	assert.Equal(t, map[rows.Tally]int{{Row: "next", Source: "none"}: 1}, rows.Watched(&r, "u", touched), "and the next settle does not count it again")
}

func farPick(tmdb int64) recommend.Pick {
	return recommend.Pick{Kind: recommend.KindMovie, TmdbID: tmdb, Rank: 9}
}

// TestSomethingDifferentKeepsToWhatNoOtherRowHolds: a writer that forms the
// other rows again takes off it what they now hold and what is gone.
func TestSomethingDifferentKeepsToWhatNoOtherRowHolds(t *testing.T) {
	far := func(ids ...int64) *recommend.Row {
		row := recommend.Row{Kind: recommend.RowFar, Key: recommend.FarKey, Title: "Something different"}
		for _, id := range ids {
			row.Picks = append(row.Picks, farPick(id))
		}
		return &row
	}
	ids := func(r *recommend.Row) []int64 {
		var out []int64
		for _, p := range r.Picks {
			out = append(out, p.TmdbID)
		}
		return out
	}

	p := recommend.Picks{
		Picks: []recommend.Pick{farPick(1)},
		Rows:  []recommend.Row{{Key: rows.NextKey, Picks: []recommend.Pick{farPick(2)}}},
		Far:   far(1, 2, 3, 4, 5, 6, 7),
	}
	was := p.Far
	rows.TrimFar(&p, func(id string) bool { return id == "m3" })
	require.NotNil(t, p.Far)
	assert.Equal(t, []int64{4, 5, 6, 7}, ids(p.Far), "less Top picks' title, Up next's and the one they watched")
	for i, pk := range p.Far.Picks {
		assert.Equal(t, i+1, pk.Rank, "ranked as they now stand")
	}
	assert.Len(t, was.Picks, 7, "the row it was given is not written through")

	p.Far = far(1, 2, 3, 4, 5)
	rows.TrimFar(&p, func(id string) bool { return id == "m3" })
	assert.Nil(t, p.Far, "two titles are no row")

	p.Far = nil
	rows.TrimFar(&p, nil)
	assert.Nil(t, p.Far)

	// The memory's row follows the picks record's.
	r := memory.Record{Rows: map[string]map[string][]memory.Pick{"u": {
		"far":  {{ID: "m3", Reason: "a"}, {ID: "m4", Reason: "b"}, {ID: "m5", Reason: "c"}},
		"next": {{ID: "m2"}},
	}}}
	rows.KeepFar(&r, "u", far(4, 5, 6, 7))
	assert.Equal(t, []memory.Pick{{ID: "m4", Reason: "b"}, {ID: "m5", Reason: "c"}}, r.Rows["u"]["far"])
	rows.KeepFar(&r, "u", nil)
	assert.NotContains(t, r.Rows["u"], "far", "no row on the picks record is no row in the memory")
	assert.Len(t, r.Rows["u"]["next"], 1)
}
