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

package search_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/search"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/embed"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

// engine is an embeddings server: a text of the sea is one way, any other the
// other.
type engine struct {
	mu   sync.Mutex
	asks []string
	down bool
	dims int
}

func (e *engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input []string `json:"input"`
	}
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &req)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.down {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var data []map[string]any
	for i, in := range req.Input {
		v := make([]float32, max(2, e.dims))
		v[1] = 1
		if strings.Contains(in, " sea") || strings.Contains(in, "ocean") {
			v[0], v[1] = 1, 0
		}
		data = append(data, map[string]any{"index": i, "embedding": v})
	}
	e.asks = append(e.asks, req.Input...)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (e *engine) asked() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.asks
	e.asks = nil
	return out
}

func (e *engine) set(down bool, dims int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.down, e.dims = down, dims
}

type rig struct {
	bus    *membus.Bus
	engine *engine
	url    string
	clock  *clockwork.FakeClock
}

func newRig(t *testing.T) *rig {
	t.Helper()
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	e := &engine{}
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	r := &rig{bus: bus, engine: e, url: srv.URL, clock: clockwork.NewFakeClockAt(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))}
	r.put(t, recommend.Title{Kind: recommend.KindMovie, TmdbID: 1, Title: "Tide", Summary: "A crew is lost at sea."})
	r.put(t, recommend.Title{Kind: recommend.KindMovie, TmdbID: 2, Title: "Dune Road", Summary: "Smugglers cross the sand."})
	r.put(t, recommend.Title{Kind: recommend.KindSeries, TmdbID: 1, Title: "Night Ledger", Summary: "An accountant forges the books."})
	return r
}

// put writes a title on the server as the manager's catalog pass does.
func (r *rig) put(t *testing.T, title recommend.Title) {
	t.Helper()
	title.ID, title.OnServer = recommend.TitleID(title.Kind, title.TmdbID), true
	title.Name = strings.ToLower(strings.ReplaceAll(title.Title, " ", "-"))
	b, err := json.Marshal(title)
	require.NoError(t, err)
	_, err = r.bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(title.Kind, title.TmdbID), b)
	require.NoError(t, err)
	r.clock.Advance(time.Hour) // past the catalog's cache
}

// searcher is a fresh process's.
func (r *rig) searcher() *search.Searcher {
	return &search.Searcher{
		Catalog: &profile.Loader{Catalog: r.bus.KV(events.BucketRecommendCatalog)},
		Store:   r.bus.ObjectStore(events.BucketRecommendModels),
		Embed:   &embed.Client{BaseURL: r.url, Model: "m"}, Model: "m", Clock: r.clock,
	}
}

func find(t *testing.T, s *search.Searcher, q string) []string {
	t.Helper()
	resp, err := s.Search(t.Context(), schema.RecommendSearchRequest{Query: q, Limit: 5})
	require.NoError(t, err)
	out := []string{}
	for _, title := range resp.Titles {
		out = append(out, title.Name)
	}
	return out
}

func (r *rig) version(t *testing.T, kind recommend.Kind) string {
	t.Helper()
	info, body, err := r.bus.ObjectStore(events.BucketRecommendModels).Get(t.Context(), train.SearchObject(kind))
	require.NoError(t, err)
	require.NoError(t, body.Close())
	return info.ModTime.String() + info.Digest
}

func TestADescriptionThatSharesNoWordIsFoundByItsVector(t *testing.T) {
	r := newRig(t)
	s := r.searcher()
	require.NoError(t, s.Refresh(t.Context()))
	require.ElementsMatch(t, []string{
		"search_document: Overview: A crew is lost at sea.", "search_document: Overview: Smugglers cross the sand.",
		"search_document: Overview: An accountant forges the books.",
	}, r.engine.asked(), "a plot, and no title or name")
	assert.Equal(t, "tide", find(t, s, "sailors drifting across an ocean")[0])
	assert.Equal(t, []string{"search_query: sailors drifting across an ocean"}, r.engine.asked())
}

func TestAWordOrTwoIsAnsweredByWordsAlone(t *testing.T) {
	r := newRig(t)
	s := r.searcher()
	require.NoError(t, s.Refresh(t.Context()))
	r.engine.asked()
	assert.Equal(t, []string{"dune-road"}, find(t, s, "smugglers"))
	assert.Empty(t, find(t, s, "ocean voyage"))
	assert.Empty(t, r.engine.asked())
}

func TestOnlyAChangedPlotIsEmbeddedAgain(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.searcher().Refresh(t.Context()))
	r.engine.asked()
	before := r.version(t, recommend.KindMovie)

	s := r.searcher()
	require.NoError(t, s.Refresh(t.Context()))
	assert.Empty(t, r.engine.asked(), "another process reads what is stored")
	assert.Equal(t, before, r.version(t, recommend.KindMovie), "and writes nothing")

	r.put(t, recommend.Title{Kind: recommend.KindMovie, TmdbID: 2, Title: "Dune Road", Summary: "Smugglers take to the sea."})
	require.NoError(t, s.Refresh(t.Context()))
	assert.Equal(t, []string{"search_document: Overview: Smugglers take to the sea."}, r.engine.asked())

	require.NoError(t, r.bus.KV(events.BucketRecommendCatalog).Delete(t.Context(), recommend.CatalogKey(recommend.KindMovie, 2)))
	r.clock.Advance(time.Hour)
	require.NoError(t, s.Refresh(t.Context()))
	assert.NotContains(t, find(t, s, "sailors drifting across an ocean"), "dune-road", "a title that left is not found")
}

func TestWordsAnswerWhileTheModelDoesNot(t *testing.T) {
	r := newRig(t)
	r.engine.set(true, 0)
	s := r.searcher()
	require.Error(t, s.Refresh(t.Context()))
	assert.Equal(t, []string{"dune-road"}, find(t, s, "smugglers who cross the sand"))

	r.engine.set(false, 0)
	r.clock.Advance(time.Hour)
	require.NoError(t, s.Refresh(t.Context()))
	assert.Equal(t, "tide", find(t, s, "sailors drifting across an ocean")[0], "the next pass makes them")
	r.engine.set(true, 0)
	assert.Equal(t, []string{"dune-road"}, find(t, s, "smugglers who cross the sand"))
}

func TestAnotherModelUnderTheSameNameIsEmbeddedAnew(t *testing.T) {
	r := newRig(t)
	s := r.searcher()
	require.NoError(t, s.Refresh(t.Context()))
	r.engine.set(false, 4)
	r.put(t, recommend.Title{Kind: recommend.KindMovie, TmdbID: 3, Title: "Reef", Summary: "Divers under the sea."})
	for range 2 { // what is held is dropped, then made again
		require.NoError(t, s.Refresh(t.Context()))
	}
	assert.ElementsMatch(t, []string{"tide", "reef"}, find(t, s, "sailors drifting across an ocean")[:2])
}

func TestASearchBeforeTheCatalogIsReadFailsAndSaysNothingOfIt(t *testing.T) {
	_, err := newRig(t).searcher().Search(t.Context(), schema.RecommendSearchRequest{Query: "my secret film", Limit: 5})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")
}

func TestTheAgentAnswersOnTheBus(t *testing.T) {
	r := newRig(t)
	s := r.searcher()
	require.NoError(t, s.Refresh(t.Context()))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, r.bus) }()
	var resp schema.RecommendSearchResponse
	require.Eventually(t, func() bool {
		err := r.bus.Request(t.Context(), events.RPCRecommendSearch, schema.RecommendSearchRequest{Query: "accountant", Kind: recommend.KindSeries, Limit: 5}, &resp)
		return !errors.Is(err, events.ErrNoResponders)
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []schema.RecommendSearchTitle{{Kind: recommend.KindSeries, Name: "night-ledger"}}, resp.Titles)
	cancel()
	require.NoError(t, <-done)
}

func TestRegisterRefusesVectorsWithNoModel(t *testing.T) {
	bus := newRig(t).bus
	require.NoError(t, search.Register(nil, bus, search.Options{Mode: search.ModeOff}), "off adds nothing")
	require.Error(t, search.Register(nil, bus, search.Options{Mode: search.ModeVectors}))
	require.Error(t, search.Register(nil, bus, search.Options{Mode: "maybe"}))
	err := search.Register(nil, bus, search.Options{Mode: search.ModeVectors, EmbedURL: "http://someuser:hunter2@model", EmbedModel: "m"})
	require.ErrorContains(t, err, "--content-embed-url")
	assert.NotContains(t, err.Error(), "hunter2")
}
