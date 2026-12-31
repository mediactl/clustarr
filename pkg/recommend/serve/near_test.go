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

package serve_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	"github.com/mediactl/clustarr/pkg/recommend/serve"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// model is films 1 to n: each table holds the neighbours given for a film,
// heaviest first, and a film in noRow has no crowd row.
func model(t *testing.T, n int, tables map[string]map[int][]int, noRow ...int) *linear.Model {
	t.Helper()
	ids, likes := make([]int32, n), make([]uint32, n)
	for i := range n {
		ids[i], likes[i] = int32(i+1), 100
	}
	for _, f := range noRow {
		likes[f-1] = 0
	}
	var made []*linear.Table
	for _, name := range []string{linear.EASE, linear.Walk, linear.Content} {
		films, ok := tables[name]
		if !ok {
			continue
		}
		rows := make([][]linear.Neighbor, n)
		for f, near := range films {
			for place, other := range near {
				rows[f-1] = append(rows[f-1], linear.Neighbor{Index: uint32(other - 1), Weight: 1 / float32(place+1)})
			}
		}
		table, err := linear.NewTable(name, 8, rows)
		require.NoError(t, err)
		made = append(made, table)
	}
	m, err := linear.New(fixture.Built, ids, likes, made...)
	require.NoError(t, err)
	return m
}

func beside(got []serve.Neighbour) []string {
	out := []string{}
	for _, n := range got {
		out = append(out, n.ID+" "+n.Source)
	}
	return out
}

func crowded(films ...int) []string {
	out := []string{}
	for _, f := range films {
		out = append(out, fixture.ID(f)+" "+source.Crowd)
	}
	return out
}

func content(films ...int) []string {
	out := []string{}
	for _, f := range films {
		out = append(out, fixture.ID(f)+" "+source.Content)
	}
	return out
}

func TestNear(t *testing.T) {
	titles := fixture.Films(12)
	titles[6].OnServer = false // film 7
	titles[7].Keywords = []string{"gore"}
	everyone := serve.View{Title: catalog(titles)}
	rec := fixture.Record(&recommend.PersonProfile{Avoids: []string{"gore"}}, fixture.Played(2, 1, day))
	person := serve.View{Signals: &rec, Title: catalog(titles)}

	full := model(t, 12, map[string]map[int][]int{
		// Film 1's walk neighbours lead; EASE adds 5 and turns their order
		// round, which its share of one in eleven does not overturn.
		linear.Walk:    {1: {2, 3, 4, 7, 8}, 9: {2}},
		linear.EASE:    {1: {4, 3, 2, 5}, 9: {3}},
		linear.Content: {1: {10, 11}, 9: {1, 11, 9, 10}},
	}, 9)
	contentOnly := model(t, 12, map[string]map[int][]int{linear.Content: {1: {10, 11}}})

	for _, tt := range []struct {
		name  string
		model *linear.Model
		view  serve.View
		id    string
		limit int
		want  []string
	}{
		{"a crowd row, for nobody", full, everyone, fixture.ID(1), 0, crowded(2, 3, 4, 8, 5)},
		{"a crowd row, for a person", full, person, fixture.ID(1), 0, crowded(3, 4, 5)},
		{"cut to the limit", full, everyone, fixture.ID(1), 2, crowded(2, 3)},
		{"no crowd row: the content table, never the title itself", full, everyone, fixture.ID(9), 0, content(1, 11, 10)},
		{"no crowd table: the content table", contentOnly, everyone, fixture.ID(1), 0, content(10, 11)},
		{"a title the model lacks", full, everyone, fixture.ID(99), 0, []string{}},
		{"no model", nil, everyone, fixture.ID(1), 0, []string{}},
		{"not an id", full, everyone, "banana", 0, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, beside(serve.Near(tt.model, tt.view, fixture.Library, tt.id, tt.limit)))
		})
	}
	got := serve.Near(full, everyone, fixture.Library, fixture.ID(1), 1)
	require.Len(t, got, 1)
	assert.Equal(t, titles[1], got[0].Title)
	assert.Empty(t, serve.Near(full, everyone, "Other", fixture.ID(1), 0), "another library holds none of them")
}

// Beside is Near only where the model has a crowd table: a title with no crowd
// row still has its content neighbours there, and a model of content alone
// gives none.
func TestBeside(t *testing.T) {
	everyone := serve.View{Title: catalog(fixture.Films(12))}
	crowd := map[int][]int{1: {2}}
	near := map[int][]int{1: {10}, 9: {11}}
	for _, tt := range []struct {
		name  string
		model *linear.Model
		id    string
		want  []string
	}{
		{"both crowd tables", model(t, 12, map[string]map[int][]int{linear.Walk: crowd, linear.EASE: crowd, linear.Content: near}), fixture.ID(1), crowded(2)},
		{"the walk's alone", model(t, 12, map[string]map[int][]int{linear.Walk: crowd}), fixture.ID(1), crowded(2)},
		{"EASE's alone", model(t, 12, map[string]map[int][]int{linear.EASE: crowd}), fixture.ID(1), crowded(2)},
		{"no crowd row in a crowd model", model(t, 12, map[string]map[int][]int{linear.Walk: crowd, linear.Content: near}, 9), fixture.ID(9), content(11)},
		{"content alone", model(t, 12, map[string]map[int][]int{linear.Content: near}), fixture.ID(1), []string{}},
		{"no model", nil, fixture.ID(1), []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, beside(serve.Beside(tt.model, everyone, fixture.Library, tt.id, 0)))
		})
	}
}
