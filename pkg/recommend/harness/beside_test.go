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

package harness_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// models answers with one model for the Movies library.
type models struct{ m *linear.Model }

func (s models) Model(library string) *linear.Model {
	if library != recommendtest.Section {
		return nil
	}
	return s.m
}

// contentModel is a crowd library's model of films, none with a crowd row,
// whose content table stands near beside of.
func contentModel(t *testing.T, films []string, of string, near ...string) *linear.Model {
	t.Helper()
	var ids []int32
	for _, id := range films {
		_, tmdb, ok := recommend.ParseTitleID(id)
		require.True(t, ok)
		ids = append(ids, int32(tmdb))
	}
	slices.Sort(ids)
	at := func(id string) int {
		_, tmdb, _ := recommend.ParseTitleID(id)
		p, ok := slices.BinarySearch(ids, int32(tmdb))
		require.True(t, ok)
		return p
	}
	table := make([][]linear.Neighbor, len(ids))
	for place, id := range near {
		table[at(of)] = append(table[at(of)], linear.Neighbor{Index: uint32(at(id)), Weight: 1 / float32(place+1)})
	}
	content, err := linear.NewTable(linear.Content, len(near), table)
	require.NoError(t, err)
	walk, err := linear.NewTable(linear.Walk, 1, make([][]linear.Neighbor, len(ids)))
	require.NoError(t, err)
	m, err := linear.New(recommendtest.Now, ids, make([]uint32, len(ids)), walk, content)
	require.NoError(t, err)
	return m
}

var rowLine = regexp.MustCompile(`(?m)^(m\d+) `)

// TestALibrarySearchForTitlesLikeOneReadsTheModel: the exploring turn's
// search_library answers what stands beside the title in the library's model
// first, and by likeness alone where there is no model. The westerns are alike
// to one another on their facts and to no crime film, and there are more of
// them than the turn's window holds.
func TestALibrarySearchForTitlesLikeOneReadsTheModel(t *testing.T) {
	seed := recommendtest.ID("crime", 0)
	for _, tt := range []struct {
		name   string
		models bool
	}{{"with a model", true}, {"with none", false}} {
		t.Run(tt.name, func(t *testing.T) {
			var result string
			args := fmt.Sprintf(`{"kind":"movie","genres":["western"],"like":[%q],"limit":25}`, seed)
			r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
				switch n {
				case 0:
					return llm.Answer{ToolCalls: []llm.ToolCall{{ID: "s", Name: "search_library", Arguments: args}}}, nil
				case 1:
					for _, m := range req.Messages {
						if m.Role == llm.RoleTool {
							result = m.Content
						}
					}
				}
				if req.ToolChoice != "none" {
					return llm.Answer{}, nil
				}
				return llm.Answer{Content: mustJSON(map[string]any{"top": []any{}, "notes": []any{}, "passed": []any{}})}, nil
			})
			extras := r.moreFilms(t, 300)
			near := []string{extras[299], extras[298]}
			if tt.models {
				films := slices.Clone(extras)
				for _, ti := range recommendtest.Catalog() {
					if ti.Kind == recommend.KindMovie {
						films = append(films, ti.ID)
					}
				}
				r.h.Libraries = models{contentModel(t, films, seed, near...)}
			}
			r.watch(t, recommendtest.Account, true, recommendtest.Loved()...)
			_ = r.h.Run(t.Context(), turn(recommend.TurnRebuild, recommendtest.Declared(1, 10)), true)
			var got []string
			for _, m := range rowLine.FindAllStringSubmatch(result, -1) {
				got = append(got, m[1])
			}
			require.GreaterOrEqual(t, len(got), 2, "the search answered: %s", result)
			if tt.models {
				assert.Equal(t, near, got[:2])
			} else {
				assert.NotContains(t, got[:2], near[0])
			}
		})
	}
}

// asSeries is the id of the series that stands for a film.
func asSeries(film string) string {
	_, tmdb, _ := recommend.ParseTitleID(film)
	return recommend.TitleID(recommend.KindSeries, 1000+tmdb)
}

// showLibrary puts a series for every film of the test catalog in the Shows
// library, alike to one another as the films are, and writes the signals of a
// person who did to them what Loved does to the films. It returns their ids.
func (r *rig) showLibrary(t *testing.T, thin bool) []string {
	t.Helper()
	var shows []recommend.Title
	var ids []string
	for _, title := range recommendtest.Catalog() {
		if title.Kind != recommend.KindMovie {
			continue
		}
		title.ID, title.Kind, title.Section = asSeries(title.ID), recommend.KindSeries, recommendtest.Shows
		title.TmdbID += 1000
		title.TvdbID = title.TmdbID
		similar := slices.Clone(title.Similar)
		for i := range similar {
			similar[i] = asSeries(similar[i])
		}
		title.Similar, title.Seasons, title.Episodes, title.Status = similar, 1, 1, "ended"
		b, err := json.Marshal(title)
		require.NoError(t, err)
		_, err = r.cat.Put(t.Context(), recommend.CatalogKey(title.Kind, title.TmdbID), b)
		require.NoError(t, err)
		shows, ids = append(shows, title), append(ids, title.ID)
	}
	watches := slices.Clone(recommendtest.Loved())
	if thin {
		watches = watches[len(watches)-3:]
	}
	for i := range watches {
		watches[i].ID = asSeries(watches[i].ID)
	}
	rec := recommendtest.Record(true, shows, watches...)
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	_, err = r.sig.Put(t.Context(), signals.Key(recommendtest.Account), b)
	require.NoError(t, err)
	return ids
}

// showModels answers with one model for the series' library.
type showModels struct{ m *linear.Model }

func (s showModels) Model(library string) *linear.Model {
	if library != recommendtest.Shows {
		return nil
	}
	return s.m
}

// TestASeriesLibraryWithAContentModelIsAsWithNone: the public rated no series,
// so their model holds the content table alone, and the turn's search and the
// seeds' panels are what they are with no model. The list is planted as one of
// a crowd, which is what lets a panel be cut from it: the one a library had
// before its model lost the crowd.
func TestASeriesLibraryWithAContentModelIsAsWithNone(t *testing.T) {
	seed := asSeries(recommendtest.ID("crime", 4))
	declared := recommendtest.Declared(6, 4)
	declared.Section, declared.Kind = recommendtest.Shows, recommend.KindSeries
	run := func(t *testing.T, content, listed bool) (search string, panels []recommend.Row) {
		t.Helper()
		args := fmt.Sprintf(`{"kind":"series","like":[%q],"limit":25}`, seed)
		r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
			for _, m := range req.Messages {
				if m.Role == llm.RoleTool && search == "" {
					search = m.Content
				}
			}
			if n == 0 {
				return llm.Answer{ToolCalls: []llm.ToolCall{{ID: "s", Name: "search_library", Arguments: args}}}, nil
			}
			if req.ToolChoice != "none" {
				return llm.Answer{}, nil
			}
			return llm.Answer{Content: mustJSON(map[string]any{"top": []any{}, "notes": []any{}, "passed": []any{}})}, nil
		})
		shows := r.showLibrary(t, listed)
		if content {
			var ids []int32
			for _, id := range shows {
				_, tmdb, ok := recommend.ParseTitleID(id)
				require.True(t, ok)
				ids = append(ids, int32(tmdb))
			}
			slices.Sort(ids)
			_, tmdb, _ := recommend.ParseTitleID(seed)
			at, ok := slices.BinarySearch(ids, int32(tmdb))
			require.True(t, ok)
			table := make([][]linear.Neighbor, len(ids))
			for place := range rows.PanelSize {
				table[at] = append(table[at], linear.Neighbor{Index: uint32(len(ids) - 1 - place), Weight: 1 / float32(place+1)})
			}
			near, err := linear.NewTable(linear.Content, rows.PanelSize, table)
			require.NoError(t, err)
			m, err := linear.New(recommendtest.Now, ids, make([]uint32, len(ids)), near)
			require.NoError(t, err)
			r.h.Libraries = showModels{m}
		}
		// A shelf the list orders is asked no search, and only it has
		// panels cut with the model: one run of each.
		if listed {
			r.plantList(t, list.Record{
				Account: recommendtest.Account, Library: recommendtest.Shows, Kind: recommend.KindSeries,
				BuiltAt: recommendtest.Now, Crowd: true, Source: "crowd", Entries: entries(shows),
			})
		}
		// The shelf as the list task left it.
		_, err := recommend.UpdatePicks(t.Context(), r.picks, declared.UID, func(p *recommend.Picks) error {
			p.Account, p.BuiltAt = recommendtest.Account, recommendtest.Now
			_, stood, _ := recommend.ParseTitleID(shows[len(shows)-1])
			p.Picks = []recommend.Pick{{Kind: recommend.KindSeries, Title: "stood", TmdbID: stood, Rank: 1}}
			return nil
		})
		require.NoError(t, err)
		require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, declared), true))
		picks, ok := r.picksFor(t, declared.UID)
		require.True(t, ok)
		for _, row := range picks.Rows {
			if strings.HasPrefix(row.Key, "seed-") {
				panels = append(panels, row)
			}
		}
		return search, panels
	}

	wantSearch, _ := run(t, false, false)
	search, _ := run(t, true, false)
	require.NotEmpty(t, wantSearch)
	assert.Equal(t, wantSearch, search, "the search orders by likeness alone")

	_, wantPanels := run(t, false, true)
	_, panels := run(t, true, true)
	require.NotEmpty(t, wantPanels, "a panel to compare")
	assert.Equal(t, wantPanels, panels)
}

// plantList gives the harness a KV of lists holding l.
func (r *rig) plantList(t *testing.T, l list.Record) {
	t.Helper()
	bus := membus.New(r.clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	r.h.Lists = bus.KV(events.BucketRecommendLists)
	require.NoError(t, list.Put(t.Context(), r.h.Lists, l))
}

// entries are ids as a list's entries, best first.
func entries(ids []string) []merge.Entry {
	out := make([]merge.Entry, len(ids))
	for i, id := range ids {
		out[i] = merge.Entry{ID: id}
	}
	return out
}
