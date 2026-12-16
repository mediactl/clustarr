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
package media_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// fitRig is a server for a person with the rows formed by rows.Make, and
// extra titles on the server.
func fitRig(t *testing.T, mem memory.Record, extra ...recommend.Title) *rig {
	t.Helper()
	r, _ := fitRigRows(t, mem, extra...)
	return r
}

func fitRigRows(t *testing.T, mem memory.Record, extra ...recommend.Title) (*rig, []recommend.Row) {
	t.Helper()
	titles := append(recommendtest.Catalog(), extra...)
	p := recommendtest.Profile(true, &mem, recommendtest.Loved()...)
	d := recommendtest.Declared(6, 12)
	res := rows.Make(rows.Input{Taste: p, Declared: d, Managed: true, Now: recommendtest.Now})
	require.NotEmpty(t, res.Rows)
	shown := &media.Shown{}
	srv := media.New(media.Options{
		Person: media.Person{
			Taste: p, Signals: p.Record(), Memory: mem, Titles: titles, Ledger: p.Ledger(),
			Declared: []recommend.Declared{d}, Near: res.Rows, Recent: res.Recent,
		},
		Gateway: &provider{}, Shown: shown, Now: func() time.Time { return recommendtest.Now },
	})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.MCP.Connect(t.Context(), st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return &rig{cs: cs, srv: srv, shown: shown, gw: &provider{}}, res.Rows
}

func fitNum(v any) float64 {
	switch x := v.(type) {
	case json.Number:
		f, _ := x.Float64()
		return f
	case float64:
		return x
	}
	return -1
}

func fitRowOf(t *testing.T, res *mcp.CallToolResult, id string) map[string]any {
	t.Helper()
	m := structured(t, res)
	for _, r := range m["rows"].([]any) {
		if row := r.(map[string]any); row["id"] == id {
			return row["fit"].(map[string]any)
		}
	}
	require.Failf(t, "no row", "%s in %v", id, m["rows"])
	return nil
}

// fitCrimePool is the pool the crime films the person loves are seeds of.
func fitCrimePool(t *testing.T, mem memory.Record) string {
	t.Helper()
	p := recommendtest.Profile(true, &mem, recommendtest.Loved()...)
	for _, pl := range p.Pools(recommendtest.Section, recommend.KindMovie) {
		if slices.Contains(pl.Seeds(), recommendtest.ID("crime", 0)) {
			return pl.ID
		}
	}
	require.Fail(t, "no crime pool")
	return ""
}

func TestFitTitlesSaysWhereATitleStandsToThePool(t *testing.T) {
	r := fitRig(t, memory.Record{})
	pool := fitCrimePool(t, memory.Record{})
	near, far := recommendtest.ID("crime", 20), recommendtest.ID("scifi", 20)
	res := r.call(t, media.ToolFit, map[string]any{"ids": []string{near, far}, "pool": pool})
	require.False(t, res.IsError, textOf(res))

	n := fitRowOf(t, res, near)
	f := fitRowOf(t, res, far)
	assert.Equal(t, pool, n["pool"])
	assert.Equal(t, "neighbour", n["band"], "a crime film is a neighbour of the crime pool")
	assert.Greater(t, fitNum(n["surface"]), fitNum(f["surface"]), "it is more alike to the pool's seeds on the surface")
	assert.NotEqual(t, "neighbour", f["band"], "a science fiction film is not")
	pools := n["pools"].([]any)
	require.NotEmpty(t, pools)
	assert.LessOrEqual(t, len(pools), 2)
	assert.Equal(t, pool, pools[0].(map[string]any)["pool"], "its best pool first")
	assert.Contains(t, textOf(res), near)
	assert.Contains(t, textOf(res), "neighbour")
	assert.Equal(t, "fit_titles", r.shown.Source(near), "what it checked has been shown")
}

func TestFitTitlesSaysTheNearestDislike(t *testing.T) {
	r := fitRig(t, memory.Record{})
	pool := fitCrimePool(t, memory.Record{})
	comedy := recommendtest.ID("comedy", 3)
	res := r.call(t, media.ToolFit, map[string]any{"ids": []string{comedy}, "pool": pool})
	require.False(t, res.IsError, textOf(res))
	f := fitRowOf(t, res, comedy)
	assert.Equal(t, recommendtest.ID("comedy", 0), f["dislike"], "the comedy they turned off")
	assert.Greater(t, fitNum(f["dislikeLikeness"]), 0.0)
	assert.NotEqual(t, "neighbour", f["band"])
}

func TestFitTitlesJudgesAComplementByTheEthosOfThePool(t *testing.T) {
	// A pool the model has read an ethos into: heists, betrayal.
	first := recommendtest.Profile(true, nil, recommendtest.Loved()...)
	mem := memory.Record{}
	first.Remember(&mem)
	pool := fitCrimePool(t, memory.Record{})
	mp, ok := mem.Pool(pool)
	require.True(t, ok)
	mp.Ethos, mp.EthosKeywords = "Crews and their betrayals", []string{"heist", "betrayal"}

	// Nothing like the pool's seeds on the surface, but about the same thing.
	about := recommend.Title{
		ID: "m9500", Kind: recommend.KindMovie, TmdbID: 9500, Title: "A Documentary of Thieves", Year: 2001,
		Genres: []string{"documentary"}, Keywords: []string{"heist", "betrayal"}, Directors: []string{"Nobody"},
		Cast: []string{"Nobody Else"}, Runtime: 80, Certification: "PG", Language: "fr", Rating: 7, Votes: 900,
		OnServer: true, Name: "doc-thieves", Section: recommendtest.Section, AddedAt: recommendtest.Now.Add(-30 * recommendtest.Day),
	}
	r := fitRig(t, mem, about)
	res := r.call(t, media.ToolFit, map[string]any{"ids": []string{about.ID, recommendtest.ID("crime", 22)}, "pool": pool})
	require.False(t, res.IsError, textOf(res))
	f := fitRowOf(t, res, about.ID)
	assert.InDelta(t, 1.0, fitNum(f["ethos"]), 0.001, "it has all of the pool's ethos keywords")
	assert.LessOrEqual(t, fitNum(f["surface"]), media.ComplementSurface)
	assert.Equal(t, "complement", f["band"])
	assert.NotContains(t, textOf(res), "has no ethos yet")

	// The same call with no ethos: no title is a complement.
	bare := fitRig(t, memory.Record{}, about)
	res = bare.call(t, media.ToolFit, map[string]any{"ids": []string{about.ID}, "pool": pool})
	assert.Equal(t, "far", fitRowOf(t, res, about.ID)["band"])
	assert.Contains(t, textOf(res), "has no ethos yet")
}

func TestFitTitlesRefusesAnUnknownPoolAndChecksNoMoreThanTen(t *testing.T) {
	r := fitRig(t, memory.Record{})
	res := r.call(t, media.ToolFit, map[string]any{"ids": []string{recommendtest.ID("crime", 20)}, "pool": "p99"})
	assert.Contains(t, textOf(res), "No pool p99", "the model is told, in words")

	var ids []string
	for i := range 14 {
		ids = append(ids, recommendtest.ID("crime", 10+i))
	}
	// The schema allows ten; a client that sends more is held to ten.
	res = r.call(t, media.ToolFit, map[string]any{"ids": ids[:media.MaxFit]})
	require.False(t, res.IsError, textOf(res))
	assert.Len(t, structured(t, res)["rows"], media.MaxFit)
	assert.Equal(t, 10, media.MaxFit)
}

func TestTheRowsResourceListsEachRowsCandidatesAndMarksThemShown(t *testing.T) {
	r, formed := fitRigRows(t, memory.Record{})
	text, err := r.read(t, media.URIRows)
	require.NoError(t, err)
	assert.Contains(t, text, "Row next: Up next.")
	assert.Contains(t, text, "Recent titles: "+recommendtest.ID("scifi", 2)+" scifi 02")
	assert.Contains(t, text, "(pool ", "a pool panel names its pool")

	var ids []string
	for _, row := range formed {
		for _, p := range row.Picks {
			ids = append(ids, recommend.TitleID(p.Kind, p.TmdbID))
		}
	}
	require.NotEmpty(t, ids)
	for _, id := range ids {
		assert.Contains(t, text, id, "one line per candidate")
		assert.Equal(t, "rows", r.shown.Source(id))
	}
	assert.Equal(t, strings.Count(text, "\nRow ")+1, strings.Count(text, "Row "), "a heading for each row")
}

func TestTheRowsResourceWithNoRowsSaysSo(t *testing.T) {
	r := newRig(t, memory.Record{})
	text, err := r.read(t, media.URIRows)
	require.NoError(t, err)
	assert.Equal(t, "No rows to order.", text)
}

func TestTheNearPromptEmbedsTheRowsAndNotTheWindow(t *testing.T) {
	r := fitRig(t, memory.Record{})
	res, err := r.cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "recommend_shelf", Arguments: map[string]string{"collection": "recs", "ask": "near", "turn": "rebuild"}})
	require.NoError(t, err)
	var uris []string
	for _, m := range res.Messages[1 : len(res.Messages)-1] {
		if er, ok := m.Content.(*mcp.EmbeddedResource); ok {
			uris = append(uris, er.Resource.URI)
		}
	}
	assert.Contains(t, uris, media.URIRows)
	for _, u := range uris {
		assert.False(t, strings.HasPrefix(u, "clustarr://me/window/"), "the rows are the candidates: %s", u)
	}
	last := res.Messages[len(res.Messages)-1].Content.(*mcp.TextContent)
	assert.Contains(t, last.Text, "Ask: near")
}
