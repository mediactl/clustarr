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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/serve"
)

// Every title of the list is because of film 2 first, so film 1's panel has
// none of its own: it is filled with what stands beside film 1 in the model,
// nearest first, a title the list was cut before among them.
func TestASeedsPanelIsFilledFromTheSeedsOwnNeighboursFirst(t *testing.T) {
	titles := fixture.Films(30)
	// Film 1 adds too little to any title of the list to be its first because.
	table := fixture.Rows{1: {{Film: 20, Weight: 0.009}}}
	for q := range 7 {
		table[1] = append(table[1], fixture.Weight{Film: 17 - q, Weight: float32(8-q) / 1000})
	}
	for q := range 8 {
		table[2] = append(table[2], fixture.Weight{Film: 10 + q, Weight: float32(90-10*q) / 100})
	}
	rec := fixture.Record(nil, fixture.Rated(1, 10, 100*day), fixture.Rated(2, 8, 101*day))
	model := fixture.Model(len(titles), table)
	lib, err := list.Library(model, recommend.KindMovie, fixture.Library, titles, fixture.LastDay)
	require.NoError(t, err)
	taste := profile.Build(rec, titles, nil, fixture.Now)
	o := merge.DefaultOptions()
	o.Cut = 8
	l := list.Build(list.Input{Taste: taste, Signals: rec, Library: fixture.Library, Source: lib, Options: o, Now: fixture.Now})
	require.NotContains(t, listIDs(l), fixture.ID(20), "the list is cut before film 20")

	in := rows.Input{
		Taste: taste, Managed: true, Now: fixture.Now,
		Declared: recommend.Declared{UID: "u", Section: fixture.Library, Kind: recommend.KindMovie, Limit: 12, Rows: 2},
	}
	seedPanel := func(in rows.Input) (recommend.Row, rows.Result) {
		res := rows.FromList(in, l)
		for _, r := range res.Rows {
			if r.Key == "seed-"+fixture.ID(1) {
				return r, res
			}
		}
		return recommend.Row{}, res
	}
	without, _ := seedPanel(in)
	assert.NotContains(t, pickIDs(without.Picks), fixture.ID(20))

	view := serve.View{Signals: &rec, Title: taste.Title}
	in.Beside = func(id string) []string {
		return serve.IDs(serve.Near(model, view, fixture.Library, id, 0))
	}
	got, res := seedPanel(in)
	assert.Equal(t, films(20, 17, 16, 15, 14, 13), pickIDs(got.Picks))

	var mem memory.Record
	rows.Remember(&mem, "u", res, nil, fixture.Now)
	require.NotEmpty(t, mem.Rows["u"][got.Key])
	assert.Equal(t, l.Source, mem.Rows["u"][got.Key][0].Source, "a title the list lacks counts under the list's source")

	in.Answer = map[string]packet.Change{fixture.ID(17): {Nudge: packet.Drop}}
	dropped, _ := seedPanel(in)
	assert.NotContains(t, pickIDs(dropped.Picks), fixture.ID(17), "what the standing answer dropped stays off")
}

func listIDs(l list.Record) []string {
	out := []string{}
	for _, e := range l.Entries {
		out = append(out, e.ID)
	}
	return out
}
