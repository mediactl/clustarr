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
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// provider is a scripted metadata provider: what TMDB would answer.
type provider struct {
	busy    bool
	similar map[string][]recommend.Title
	calls   int
}

var offServer = recommend.Title{
	ID: "m9001", Kind: recommend.KindMovie, TmdbID: 9001, Title: "Heat", Year: 1995,
	Genres: []string{"crime"}, Runtime: 170, Summary: "A crew of thieves and the cop who hunts them.",
}

func (p *provider) Title(_ context.Context, kind recommend.Kind, tmdb int64) (recommend.Title, error) {
	p.calls++
	if p.busy {
		return recommend.Title{}, media.ErrBusy
	}
	if recommend.TitleID(kind, tmdb) == offServer.ID {
		return offServer, nil
	}
	return recommend.Title{}, errors.New("no such title")
}

func (p *provider) Similar(_ context.Context, kind recommend.Kind, tmdb int64) ([]recommend.Title, error) {
	p.calls++
	if p.busy {
		return nil, media.ErrBusy
	}
	return p.similar[recommend.TitleID(kind, tmdb)], nil
}

func (p *provider) Search(_ context.Context, _ recommend.Kind, query string, _ int32) ([]recommend.Title, error) {
	p.calls++
	if p.busy {
		return nil, media.ErrBusy
	}
	if strings.EqualFold(query, "heat") {
		return []recommend.Title{offServer}, nil
	}
	return nil, nil
}

// rig is the server and a client connected to it over the SDK's in-memory
// transport.
type rig struct {
	cs    *mcp.ClientSession
	srv   *media.Server
	shown *media.Shown
	gw    *provider
}

func newRig(t *testing.T, mem memory.Record) *rig {
	t.Helper()
	p := recommendtest.Profile(false, &mem, recommendtest.Loved()...)
	gw := &provider{similar: map[string][]recommend.Title{
		recommendtest.ID("crime", 5): {
			{ID: recommendtest.ID("crime", 6), Kind: recommend.KindMovie, TmdbID: 106, Title: "crime 06"},
			{ID: recommendtest.ID("crime", 0), Kind: recommend.KindMovie, TmdbID: 100, Title: "crime 00"},
			offServer,
		},
	}}
	shown := &media.Shown{}
	srv := media.New(media.Options{
		Person: media.Person{
			Taste: p, Signals: p.Record(), Memory: mem, Titles: recommendtest.Catalog(),
			Ledger: p.Ledger(), Declared: []recommend.Declared{recommendtest.Declared(1, 10)},
		},
		Gateway: gw, Shown: shown, Now: func() time.Time { return recommendtest.Now },
	})
	st, ct := mcp.NewInMemoryTransports()
	ctx := t.Context()
	ss, err := srv.MCP.Connect(ctx, st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return &rig{cs: cs, srv: srv, shown: shown, gw: gw}
}

func (r *rig) read(t *testing.T, uri string) (string, error) {
	t.Helper()
	res, err := r.cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return "", err
	}
	require.Len(t, res.Contents, 1)
	return res.Contents[0].Text, nil
}

func (r *rig) call(t *testing.T, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := r.cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err, "a bad argument is a tool result the model reads, never a protocol error")
	return res
}

func textOf(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func structured(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	m, ok := res.StructuredContent.(map[string]any)
	require.True(t, ok, "StructuredContent reaches a client as a map, got %T", res.StructuredContent)
	return m
}

func n(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case json.Number:
		i, _ := v.Int64()
		return int(i)
	case float64:
		return int(v)
	}
	return -1
}

func rowIDs(m map[string]any) []string {
	var out []string
	rows, _ := m["rows"].([]any)
	for _, r := range rows {
		out = append(out, r.(map[string]any)["id"].(string))
	}
	return out
}

func TestServerIdentifiesItselfAndInstructsTheModel(t *testing.T) {
	r := newRig(t, memory.Record{})
	init := r.cs.InitializeResult()
	assert.Equal(t, media.ServerName, init.ServerInfo.Name)
	assert.Equal(t, media.Instructions, init.Instructions)
	assert.NotNil(t, init.Capabilities.Tools)
	assert.NotNil(t, init.Capabilities.Resources)
	assert.NotNil(t, init.Capabilities.Prompts)
}

func TestResourcesAreListedWithPrioritiesAndAllRead(t *testing.T) {
	r := newRig(t, memory.Record{})
	res, err := r.cs.ListResources(t.Context(), nil)
	require.NoError(t, err)
	got := map[string]*mcp.Resource{}
	for _, x := range res.Resources {
		got[x.URI] = x
	}
	for _, uri := range []string{
		media.URILedger, media.URIProfile, media.URIPools, media.URIDislikes, media.URIActivity, media.URINotes,
		media.URIRatings, media.URIHabits, media.URIArrivals, media.URIOverview, media.URIRows,
	} {
		x, ok := got[uri]
		require.True(t, ok, "%s is listed", uri)
		assert.Equal(t, "text/plain", x.MIMEType)
		require.NotNil(t, x.Annotations, uri)
		assert.Positive(t, x.Annotations.Priority, uri)
		text, err := r.read(t, uri)
		require.NoError(t, err, uri)
		assert.NotEmpty(t, strings.TrimSpace(text), "%s reads as something, even if only that there is none yet", uri)
	}
	assert.Greater(t, got[media.URILedger].Annotations.Priority, got[media.URIOverview].Annotations.Priority, "the ledger outranks the overview")

	ledger, _ := r.read(t, media.URILedger)
	assert.Contains(t, ledger, "crime 00", "the ledger is the profile's own")
}

func TestResourceTemplatesMatchAndOptionalExpressionsAreOptional(t *testing.T) {
	r := newRig(t, memory.Record{})
	res, err := r.cs.ListResourceTemplates(t.Context(), nil)
	require.NoError(t, err)
	var got []string
	for _, x := range res.ResourceTemplates {
		got = append(got, x.URITemplate)
	}
	assert.ElementsMatch(t, []string{
		"clustarr://library/{kind}/index{?state,cursor}",
		"clustarr://library/{kind}/{id}",
		"clustarr://title/{kind}/{id}",
		"clustarr://me/shelf/{collection}",
		"clustarr://me/pool/{pool}",
		"clustarr://me/window/{collection}{?size}",
	}, got)

	page := func(uri string) map[string]any {
		text, err := r.read(t, uri)
		require.NoError(t, err, uri)
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(text), &m))
		return m
	}
	all := page("clustarr://library/movie/index")
	assert.EqualValues(t, 66, all["total"], "every film of the library, with no query")
	assert.Len(t, all["rows"], 66, "fewer than a page: no next cursor")
	assert.NotContains(t, all, "next")
	assert.Contains(t, all["columns"], "state")

	rest := page("clustarr://library/movie/index?cursor=60")
	assert.Len(t, rest["rows"], 6, "the cursor is an offset")
	assert.Empty(t, page("clustarr://library/movie/index?cursor=200")["rows"])

	unwatched := page("clustarr://library/movie/index?state=unwatched")
	watched := page("clustarr://library/movie/index?state=watched")
	assert.Equal(t, 66, n(unwatched, "total")+n(watched, "total"))
	assert.Positive(t, n(watched, "total"))
	assert.Equal(t, "watched", watched["rows"].([]any)[0].([]any)[7])

	series := page("clustarr://library/series/index")
	assert.EqualValues(t, 4, series["total"], "the index of a kind is that kind's, not index read as an id")

	_, err = r.read(t, "clustarr://library/movie/index?state=nonsense")
	require.Error(t, err)
	_, err = r.read(t, "clustarr://library/podcast/index")
	assert.Error(t, err)
}

func TestItemsShelvesPoolsAndWindowsRead(t *testing.T) {
	r := newRig(t, memory.Record{})
	id := recommendtest.ID("crime", 9)

	text, err := r.read(t, "clustarr://library/movie/"+id)
	require.NoError(t, err)
	var item map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &item))
	assert.Equal(t, id, item["id"])
	assert.Equal(t, "crime 09", item["title"])

	_, err = r.read(t, "clustarr://library/movie/m424242")
	require.Error(t, err, "a title the server lacks is not an item of the library")

	text, err = r.read(t, "clustarr://title/movie/m9001")
	require.NoError(t, err)
	assert.Contains(t, text, "Heat", "a title the server lacks is read through the provider")
	assert.Positive(t, r.gw.calls)

	text, err = r.read(t, "clustarr://me/shelf/recs")
	require.NoError(t, err)
	assert.NotEmpty(t, text)
	_, err = r.read(t, "clustarr://me/shelf/nope")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recs", "the error lists the shelves that exist")

	text, err = r.read(t, "clustarr://me/window/recs")
	require.NoError(t, err)
	assert.Contains(t, text, "crime", "the window is worked out when read")
	small, err := r.read(t, "clustarr://me/window/recs?size=5")
	require.NoError(t, err)
	assert.Less(t, len(small), len(text))
	assert.True(t, r.shown.Has(strings.Fields(small)[0]), "a window's titles join the set the answer may name")

	pools, _ := r.read(t, media.URIPools)
	require.NotEmpty(t, pools)
	_, err = r.read(t, "clustarr://me/pool/nope")
	require.Error(t, err)
	_, err = r.read(t, "clustarr://nothing/here")
	assert.Error(t, err)
}

func TestToolsAreListedAsReadOnlyWithFlatSchemas(t *testing.T) {
	r := newRig(t, memory.Record{})
	res, err := r.cs.ListTools(t.Context(), nil)
	require.NoError(t, err)
	byName := map[string]*mcp.Tool{}
	for _, x := range res.Tools {
		byName[x.Name] = x
	}
	require.Len(t, byName, 6)
	for _, name := range []string{"similar_titles", "search_library", "search_titles", "get_titles", "fit_titles", "watch_history"} {
		x, ok := byName[name]
		require.True(t, ok, name)
		assert.NotEmpty(t, x.Description)
		require.NotNil(t, x.Annotations, name)
		assert.True(t, x.Annotations.ReadOnlyHint, name)
		assert.True(t, x.Annotations.IdempotentHint, name)
		schema, ok := x.InputSchema.(map[string]any)
		require.True(t, ok, "the input schema reaches the client as an object, %T", x.InputSchema)
		assert.Equal(t, "object", schema["type"])
		assert.Equal(t, false, schema["additionalProperties"])
	}
	assert.True(t, *byName["similar_titles"].Annotations.OpenWorldHint, "a tool that asks the provider is open-world")
	assert.Nil(t, byName["search_library"].Annotations.OpenWorldHint)
	lib := byName["search_library"].InputSchema.(map[string]any)["properties"].(map[string]any)
	genres := lib["genres"].(map[string]any)["items"].(map[string]any)["enum"].([]any)
	assert.Contains(t, genres, "crime", "the genres a tool may name come from the library")
}

func TestSimilarTitlesPresentsRowsAndDoesNotShowTwice(t *testing.T) {
	r := newRig(t, memory.Record{})
	id := recommendtest.ID("crime", 5)
	res := r.call(t, "similar_titles", map[string]any{"id": id})
	require.False(t, res.IsError, textOf(res))
	m := structured(t, res)
	assert.Equal(t, []string{recommendtest.ID("crime", 6), recommendtest.ID("crime", 0), "m9001"}, rowIDs(m))
	assert.Equal(t, 3, n(m, "new"))
	var links int
	for _, c := range res.Content {
		if l, ok := c.(*mcp.ResourceLink); ok {
			links++
			assert.True(t, strings.HasPrefix(l.URI, "clustarr://"), l.URI)
		}
	}
	assert.Equal(t, 3, links, "a row is also a link the model may read")
	for _, want := range []string{recommendtest.ID("crime", 6), "m9001"} {
		assert.True(t, r.shown.Has(want), want)
	}
	assert.Equal(t, "similar_titles", r.shown.Source("m9001"))

	again := structured(t, r.call(t, "similar_titles", map[string]any{"id": id}))
	assert.Empty(t, rowIDs(again), "nothing is shown twice in a turn")
	assert.Equal(t, 3, n(again, "alreadyShown"))
	assert.Contains(t, again["note"], "Nothing new")

	capped := newRig(t, memory.Record{})
	one := structured(t, capped.call(t, "similar_titles", map[string]any{"id": id, "limit": 1}))
	assert.Len(t, rowIDs(one), 1)
	assert.Contains(t, one["note"], "2 more")
}

func TestALimitAboveTheMaximumIsHeldToIt(t *testing.T) {
	r := newRig(t, memory.Record{})
	m := structured(t, r.call(t, "search_library", map[string]any{"kind": "movie", "state": "any", "limit": 100}))
	assert.Len(t, rowIDs(m), media.MaxLimit)
	assert.Equal(t, 66, n(m, "total"))
	assert.Contains(t, m["note"], "more")
	d := structured(t, newRig(t, memory.Record{}).call(t, "search_library", map[string]any{"kind": "movie", "state": "any"}))
	assert.Len(t, rowIDs(d), media.DefaultLimit)
}

func TestSimilarTitlesBadAndBusy(t *testing.T) {
	r := newRig(t, memory.Record{})
	bad := r.call(t, "similar_titles", map[string]any{"id": "banana"})
	assert.True(t, bad.IsError)
	assert.Contains(t, textOf(bad), "search_titles", "the error says what to do next")

	r.gw.busy = true
	held := r.call(t, "similar_titles", map[string]any{"id": recommendtest.ID("crime", 5)})
	assert.False(t, held.IsError)
	// The catalog's own similar list answers when the provider cannot.
	assert.NotEmpty(t, rowIDs(structured(t, held)))

	none := r.call(t, "similar_titles", map[string]any{"id": "m9001"})
	assert.Contains(t, textOf(none), "busy")
}

func TestSearchLibraryFiltersSortsAndSteers(t *testing.T) {
	r := newRig(t, memory.Record{})
	res := r.call(t, "search_library", map[string]any{"kind": "movie", "genres": []string{"comedy"}, "limit": 5})
	require.False(t, res.IsError, textOf(res))
	m := structured(t, res)
	ids := rowIDs(m)
	require.Len(t, ids, 5)
	for _, id := range ids {
		assert.True(t, strings.HasPrefix(id, "m3"), "only comedies: %s", id)
	}
	assert.NotContains(t, ids, recommendtest.ID("comedy", 0), "a title they watched is not offered unless state says so")
	assert.Positive(t, n(m, "total"), "the ones their taste does not rule out")
	assert.LessOrEqual(t, n(m, "total"), 13)

	watched := structured(t, r.call(t, "search_library", map[string]any{"kind": "movie", "genres": []string{"comedy"}, "state": "watched"}))
	assert.Equal(t, []string{recommendtest.ID("comedy", 0)}, rowIDs(watched))

	like := structured(t, r.call(t, "search_library", map[string]any{"kind": "movie", "like": []string{recommendtest.ID("crime", 0)}, "sort": "score", "limit": 3}))
	assert.Len(t, rowIDs(like), 3)

	for _, args := range []map[string]any{
		{"kind": "podcast"},
		{"kind": "movie", "state": "sometimes"},
		{"kind": "movie", "sort": "loudest"},
		{"kind": "movie", "limit": "ten"},
	} {
		bad := r.call(t, "search_library", args)
		assert.True(t, bad.IsError, "%v: %s", args, textOf(bad))
		assert.NotEmpty(t, textOf(bad))
	}
	for _, args := range []map[string]any{
		{"kind": "movie", "query": "zzzzqqq"},
		{"kind": "movie", "genres": []string{"not a genre"}},
	} {
		nothing := r.call(t, "search_library", args)
		assert.Contains(t, textOf(nothing), "Nothing unwatched matches", "the answer says what to loosen")
		assert.Equal(t, 0, n(structured(t, nothing), "total"))
	}
}

func TestSearchTitlesJoinsTheLibraryAndTheProvider(t *testing.T) {
	r := newRig(t, memory.Record{})
	m := structured(t, r.call(t, "search_titles", map[string]any{"kind": "movie", "query": "heat"}))
	assert.Equal(t, []string{"m9001"}, rowIDs(m))
	rows := m["rows"].([]any)[0].(map[string]any)
	assert.Equal(t, "not on the server", rows["state"])

	lib := structured(t, r.call(t, "search_titles", map[string]any{"kind": "movie", "query": "crime 07"}))
	assert.Equal(t, []string{recommendtest.ID("crime", 7)}, rowIDs(lib))

	r.gw.busy = true
	busy := r.call(t, "search_titles", map[string]any{"kind": "movie", "query": "crime 08"})
	assert.False(t, busy.IsError)
	assert.Contains(t, textOf(busy), "provider could not be asked")
	assert.Equal(t, []string{recommendtest.ID("crime", 8)}, rowIDs(structured(t, busy)))

	assert.True(t, r.call(t, "search_titles", map[string]any{"kind": "movie", "query": "  "}).IsError)
	assert.True(t, r.call(t, "search_titles", map[string]any{"kind": "radio", "query": "x"}).IsError)
	assert.True(t, r.call(t, "search_titles", map[string]any{"kind": "movie"}).IsError)
}

func TestGetTitlesReadsInFullAndMarksThemRead(t *testing.T) {
	r := newRig(t, memory.Record{})
	id := recommendtest.ID("crime", 9)
	res := r.call(t, "get_titles", map[string]any{"ids": []string{id, "m9001", "m77777"}})
	require.False(t, res.IsError, textOf(res))
	m := structured(t, res)
	assert.Equal(t, []string{id, "m9001"}, rowIDs(m))
	assert.Contains(t, m["note"], "m77777", "the title that could not be read is named")
	assert.True(t, r.shown.WasRead(id))
	assert.True(t, r.shown.WasRead("m9001"))
	assert.False(t, r.shown.WasRead("m77777"))
	assert.Contains(t, textOf(res), "A crew of thieves")

	assert.True(t, r.call(t, "get_titles", map[string]any{"ids": []string{}}).IsError)
	assert.True(t, r.call(t, "get_titles", map[string]any{"ids": []string{"nope"}}).IsError, "nothing read is an error")

	six := []string{}
	for i := range 8 {
		six = append(six, recommendtest.ID("scifi", i+5))
	}
	got := structured(t, r.call(t, "get_titles", map[string]any{"ids": six}))
	assert.Len(t, rowIDs(got), media.MaxGet)
}

func TestWatchHistoryFiltersByDateRatingAndWords(t *testing.T) {
	r := newRig(t, memory.Record{})
	all := structured(t, r.call(t, "watch_history", map[string]any{"limit": 25}))
	ids := rowIDs(all)
	assert.Len(t, ids, 9, "every title they touched")
	assert.Equal(t, recommendtest.ID("scifi", 2), ids[0], "newest first")

	oldest := rowIDs(structured(t, newRig(t, memory.Record{}).call(t, "watch_history", map[string]any{"sort": "oldest", "limit": 1})))
	assert.Equal(t, []string{recommendtest.ID("scifi", 0)}, oldest)

	rated := newRig(t, memory.Record{})
	top := rowIDs(structured(t, rated.call(t, "watch_history", map[string]any{"rated_only": true, "sort": "rating", "limit": 1})))
	require.Len(t, top, 1)
	assert.True(t, strings.HasPrefix(top[0], "m1"), "a ten is a crime film: %s", top[0])

	since := recommendtest.Now.AddDate(0, 0, -15).Format("2006-01-02")
	recent := newRig(t, memory.Record{})
	rows := rowIDs(structured(t, recent.call(t, "watch_history", map[string]any{"since": since})))
	assert.Len(t, rows, 5, "plays of the last fortnight")
	until := recommendtest.Now.AddDate(0, 0, -40).Format("2006-01-02")
	old := rowIDs(structured(t, newRig(t, memory.Record{}).call(t, "watch_history", map[string]any{"until": until})))
	assert.Len(t, old, 2)
	byWord := rowIDs(structured(t, newRig(t, memory.Record{}).call(t, "watch_history", map[string]any{"query": "comedy"})))
	assert.Equal(t, []string{recommendtest.ID("comedy", 0)}, byWord)

	for _, args := range []map[string]any{{"since": "last week"}, {"until": "2026-13-45"}, {"sort": "random"}} {
		bad := r.call(t, "watch_history", args)
		assert.True(t, bad.IsError, "%v", args)
	}
}

func TestFitTitlesRefusesWhatItWasNotAskedProperly(t *testing.T) {
	r := newRig(t, memory.Record{})
	res := r.call(t, "fit_titles", map[string]any{"ids": []string{recommendtest.ID("crime", 9)}, "pool": "p1"})
	assert.False(t, res.IsError, textOf(res))
	assert.NotEmpty(t, textOf(res))
	bad := r.call(t, "fit_titles", map[string]any{"ids": []string{}})
	assert.True(t, bad.IsError)
}

func TestShelfPromptIsTheSessionInItsFixedOrder(t *testing.T) {
	r := newRig(t, memory.Record{})
	res, err := r.cs.GetPrompt(t.Context(), &mcp.GetPromptParams{
		Name: "recommend_shelf", Arguments: map[string]string{"collection": "recs", "turn": "rebuild"},
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(res.Messages), 9)
	first, ok := res.Messages[0].Content.(*mcp.TextContent)
	require.True(t, ok)
	assert.True(t, strings.HasPrefix(first.Text, "You are the film and television recommender"))
	assert.Contains(t, first.Text, media.Instructions)

	var uris []string
	for _, m := range res.Messages[1 : len(res.Messages)-1] {
		er, ok := m.Content.(*mcp.EmbeddedResource)
		require.True(t, ok, "the middle of the session is embedded resources, got %T", m.Content)
		uris = append(uris, er.Resource.URI)
		require.NotNil(t, er.Annotations)
	}
	assert.Equal(t, []string{
		media.URILedger, media.URIProfile, media.URIPools, media.URIDislikes, media.URIHabits, media.URIActivity, media.URINotes,
		"clustarr://me/shelf/recs", "clustarr://me/window/recs?size=120",
	}, uris, "the part that changes least comes first, so llama.cpp keeps its start")
	last, ok := res.Messages[len(res.Messages)-1].Content.(*mcp.TextContent)
	require.True(t, ok)
	assert.Contains(t, last.Text, "Ask: top")
	assert.Contains(t, last.Text, "A title you placed is not passed over", "the ask says what passed is for")
	assert.Contains(t, last.Text, "This is a rebuild")
	assert.Contains(t, last.Text, "Target mix")

	again, err := r.cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "recommend_shelf", Arguments: map[string]string{"collection": "recs", "turn": "rebuild"}})
	require.NoError(t, err)
	b1, _ := json.Marshal(res.Messages[:7])
	b2, _ := json.Marshal(again.Messages[:7])
	assert.JSONEq(t, string(b1), string(b2), "the start is the same text from one turn to the next")
}

func TestShelfPromptNearAskAndRefusals(t *testing.T) {
	r := newRig(t, memory.Record{})
	near, err := r.cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "recommend_shelf", Arguments: map[string]string{"collection": "recs", "ask": "near"}})
	require.NoError(t, err)
	last := near.Messages[len(near.Messages)-1].Content.(*mcp.TextContent)
	assert.Contains(t, last.Text, "Ask: near")
	assert.Contains(t, last.Text, "A title you placed is not passed over", "the ask says what passed is for")

	update, err := r.cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "recommend_shelf", Arguments: map[string]string{"collection": "recs"}})
	require.NoError(t, err)
	tail := update.Messages[len(update.Messages)-1].Content.(*mcp.TextContent)
	assert.Contains(t, tail.Text, "This is an update", "update is the default turn")

	for name, args := range map[string]map[string]string{
		"unknown shelf": {"collection": "nope"},
		"unknown ask":   {"collection": "recs", "ask": "sideways"},
		"bad turn":      {"collection": "recs", "turn": "yearly"},
	} {
		_, err := r.cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "recommend_shelf", Arguments: args})
		require.Error(t, err, name)
	}
	far, err := r.cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "recommend_shelf", Arguments: map[string]string{"collection": "recs", "ask": "far"}})
	require.NoError(t, err)
	farLast := far.Messages[len(far.Messages)-1].Content.(*mcp.TextContent)
	assert.Contains(t, farLast.Text, "Ask: far")
	assert.Contains(t, farLast.Text, "first write its ethos", "the ethos comes first")
	assert.Contains(t, farLast.Text, "without being its neighbour")
	assert.Contains(t, farLast.Text, "in shares")
	assert.Contains(t, farLast.Text, "A title you placed is not passed over")
	list, err := r.cs.ListPrompts(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, list.Prompts, 1)
	assert.Equal(t, "recommend_shelf", list.Prompts[0].Name)
}

func TestShownIsTheTurnsSetInOrder(t *testing.T) {
	var s media.Shown
	assert.True(t, s.Add("a", "window"))
	assert.False(t, s.Add("a", "similar_titles"))
	assert.True(t, s.Add("b", "similar_titles"))
	assert.Equal(t, []string{"a", "b"}, s.IDs())
	assert.Equal(t, "window", s.Source("a"), "the first source stands")
	assert.Empty(t, s.Source("z"))
	assert.False(t, s.Has("z"))
	s.MarkRead("b")
	assert.True(t, s.WasRead("b"))
	assert.False(t, s.WasRead("a"))
}
