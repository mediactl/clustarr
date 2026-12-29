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

package controller_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// complementLibrary puts the complement films on the server.
func complementLibrary() []client.Object {
	var out []client.Object
	for _, ti := range rt.Complements() {
		if ti.Genres[0] == "documentary" {
			out = append(out, ownedMovie(fmt.Sprintf("m%d", ti.TmdbID), ti.TmdbID, fmt.Sprintf("p%d", ti.TmdbID)))
		}
	}
	return out
}

// farRow is Something different as the band forms it from the real taste,
// with n of its titles.
func farRow(t *testing.T, n int) recommend.Row {
	t.Helper()
	p := rt.FarProfile(true, nil, rt.Loved()...)
	srcs := rows.Far(rows.FarInput{Taste: p, Section: rt.Section, Kind: recommend.KindMovie})
	require.NotEmpty(t, srcs)
	row := recommend.Row{Kind: recommend.RowFar, Key: recommend.FarKey, Title: "Something different"}
	for _, id := range srcs[0].Candidates[:n] {
		ti, _ := p.Title(id)
		row.Picks = append(row.Picks, recommend.Pick{Kind: ti.Kind, Title: ti.Title, TmdbID: ti.TmdbID, Reason: "Shares: a nerve. Differs: a decade.", Rank: len(row.Picks) + 1})
	}
	return row
}

// answerFar writes the model's answer with the settler's rows and the far
// row beside them.
func (r childrenRig) answerFar(t *testing.T, rs []recommend.Row, far *recommend.Row) {
	t.Helper()
	_, err := recommend.UpdatePicks(t.Context(), r.keeper.Picks, "u-weeknight", func(p *recommend.Picks) error {
		p.BuiltAt, p.Model, p.Account, p.Rows, p.Far = now, "m", owner, rs, far
		return nil
	})
	require.NoError(t, err)
}

func TestSomethingDifferentIsAChildOnlyFromFiveRowsAndWithFourTitlesTheLibraryHas(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rowsN   int
		titles  int
		library int
		want    bool
	}{
		{"five rows and four titles", 5, 4, 8, true},
		{"six rows and eight titles", 6, 8, 8, true},
		{"four rows is one short", 4, 8, 8, false},
		{"three titles are too few", 5, 3, 8, false},
		{"the library has only three of four", 5, 4, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := childrenNew(t, tc.rowsN, 0, complementLibrary()[:tc.library]...)
			far := farRow(t, tc.titles)
			r.answerFar(t, childrenRows(t, tc.rowsN), &far)
			require.NoError(t, r.keeper.Once(t.Context()))

			var got *struct{ title, sort string }
			for _, k := range r.children(t) {
				if k.Labels["clustarr.io/recommend-row"] == "far" {
					st := ""
					if k.Spec.SortTitle != nil {
						st = *k.Spec.SortTitle
					}
					got = &struct{ title, sort string }{k.Spec.Title, st}
				}
			}
			if !tc.want {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got, "Something different is made")
			assert.Equal(t, "Something different", got.title)
			for _, k := range r.children(t) {
				assert.LessOrEqual(t, *k.Spec.SortTitle, got.sort, "%s sorts before Something different, which is last", k.Name)
			}
			assert.LessOrEqual(t, len(r.children(t)), tc.rowsN-1, "the declared collection's rows are not exceeded: panels give their place")
		})
	}
}
