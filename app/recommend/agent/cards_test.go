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

package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/embed"
	"github.com/mediactl/clustarr/pkg/recommend/content/vectors"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

const (
	shows     = 40
	showModel = "test-embed"
)

// embedServer answers each card with a vector that says whether its themes
// are the sea's or the desert's, and notes what it was asked.
type embedServer struct {
	mu    sync.Mutex
	cards []string
	// limit, when above zero, is the longest input taken.
	limit int
	// dims is the length of a vector; 3 when zero.
	dims int
	// onRequest is told how many cards were answered before a request.
	onRequest func(answered int)
}

func (s *embedServer) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.cards
	s.cards = nil
	return out
}

func (s *embedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input []string `json:"input"`
	}
	b, _ := io.ReadAll(r.Body)
	if json.Unmarshal(b, &req) != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.onRequest != nil {
		s.onRequest(len(s.cards))
	}
	var data []map[string]any
	for i, in := range req.Input {
		if s.limit > 0 && len(in) > s.limit {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"input %d: the input does not fit the model's context"}}`, i)
			return
		}
		v := []float32{1, 0, float32(len(in)%7) / 100}
		if strings.Contains(in, "Themes: desert") {
			v[0], v[1] = 0, 1
		}
		if s.dims > 0 {
			v = append(v, make([]float32, s.dims-len(v))...)
		}
		data = append(data, map[string]any{"index": i, "embedding": v})
	}
	s.cards = append(s.cards, req.Input...)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

// putShow writes a series as the manager's catalog pass does: the sea's at
// even ids, the desert's at odd.
func (r *engineRig) putShow(t *testing.T, id int64, summary string) {
	t.Helper()
	theme := "sea"
	if id%2 == 1 {
		theme = "desert"
	}
	b, err := json.Marshal(recommend.Title{
		ID: recommend.TitleID(recommend.KindSeries, id), Kind: recommend.KindSeries, TmdbID: id,
		Title: fmt.Sprintf("Show %d", id), Year: 2001, Section: "Shows", OnServer: true,
		Keywords: []string{theme}, Summary: summary,
	})
	require.NoError(t, err)
	_, err = r.bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(recommend.KindSeries, id), b)
	require.NoError(t, err)
}

// showsRig is a library with no dataset, its endpoint, and the task the
// manager's due pass would publish under auto.
func showsRig(t *testing.T) (*engineRig, *embedServer, *agent.Trainer, *httptest.Server, schema.RecommendTrainTask) {
	t.Helper()
	r := newEngineRig(t)
	for id := int64(1); id <= shows; id++ {
		r.putShow(t, 9000+id, "An invented story.")
	}
	s := &embedServer{}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	trainer := r.trainer()
	trainer.EmbedModel = showModel
	trainer.Embed = &embed.Client{BaseURL: srv.URL, Model: showModel, HTTP: srv.Client()}
	task := schema.RecommendTrainTask{
		Library: "Shows", Kind: recommend.KindSeries,
		Encoder: train.EncoderFor("auto", recommend.KindSeries, true),
	}
	return r, s, trainer, srv, task
}

func (r *engineRig) shows(t *testing.T) (*linear.Model, train.Meta) {
	t.Helper()
	info, body, err := r.store.Get(t.Context(), train.ModelObject("Shows"))
	require.NoError(t, err)
	defer func() { _ = body.Close() }()
	m, err := linear.Load(body, 1<<24)
	require.NoError(t, err)
	return m, train.ParseMeta(info.Metadata)
}

func (r *engineRig) vectors(t *testing.T) (*vectors.Set, string) {
	t.Helper()
	info, body, err := r.store.Get(t.Context(), train.VectorsObject("Shows"))
	require.NoError(t, err)
	defer func() { _ = body.Close() }()
	set, err := vectors.Load(body, 1<<24)
	require.NoError(t, err)
	return set, info.Digest
}

// neighbours are the ids the content table keeps for id.
func neighbours(t *testing.T, m *linear.Model, id int32) []int64 {
	t.Helper()
	i, ok := m.Index(id)
	require.True(t, ok)
	table, ok := m.Table(linear.Content)
	require.True(t, ok)
	idx, weights := table.Row(i)
	var out []int64
	for k, w := range weights {
		if w > 0 {
			out = append(out, int64(m.ID(int(idx[k]))))
		}
	}
	return out
}

func embeds(t *testing.T, outcome string) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, metrics.RecommendEmbedsTotal.WithLabelValues(outcome).Write(&m))
	return m.GetCounter().GetValue()
}

func train1(t *testing.T, trainer *agent.Trainer, task schema.RecommendTrainTask) {
	t.Helper()
	outcome, err := trainer.Train(t.Context(), task)
	require.NoError(t, err)
	require.Equal(t, agent.TrainDone, outcome)
}

func TestALibraryWithNoDatasetIsTrainedByCardsAndOnlyChangedCardsAreEmbeddedAgain(t *testing.T) {
	r, s, trainer, _, task := showsRig(t)
	require.Equal(t, "cards", task.Encoder)
	done := embeds(t, "done")
	train1(t, trainer, task)
	asked := s.asked()
	require.Len(t, asked, shows)
	assert.True(t, strings.HasPrefix(asked[0], "search_document: Title: Show "), asked[0])
	assert.InDelta(t, shows, embeds(t, "done")-done, 0)

	m, meta := r.shows(t)
	assert.Equal(t, "cards", meta.Encoder)
	assert.Equal(t, train.Defaults().Digest("cards:test-embed/card1"), meta.Params)
	// The sea's shows keep the sea's and nothing of the desert's, whose
	// vectors point the other way once the mean is out.
	near := neighbours(t, m, 9002)
	require.NotEmpty(t, near)
	for _, id := range near {
		assert.Zero(t, id%2, "show %d is a neighbour of a sea show", id)
	}
	set, digest := r.vectors(t)
	assert.Equal(t, "test-embed/card1", set.Encoder)
	assert.Len(t, set.IDs, shows)

	// Nothing changed: nothing is asked and the object stands.
	train1(t, trainer, task)
	assert.Empty(t, s.asked())
	_, again := r.vectors(t)
	assert.Equal(t, digest, again)

	// One card changed and one title came.
	r.putShow(t, 9003, "Another story.")
	r.putShow(t, 9000+shows+1, "A new story.")
	train1(t, trainer, task)
	asked = s.asked()
	require.Len(t, asked, 2)
	slices.Sort(asked)
	assert.Contains(t, asked[0]+asked[1], "Another story.")
	assert.Contains(t, asked[0]+asked[1], "A new story.")
	set, _ = r.vectors(t)
	assert.Len(t, set.IDs, shows+1)
}

func TestWithTheEndpointDownTheTableIsMadeByFacts(t *testing.T) {
	r, s, trainer, srv, task := showsRig(t)
	train1(t, trainer, task)
	s.asked()
	_, digest := r.vectors(t)

	srv.Close()
	r.putShow(t, 9003, "Another story.")
	facts, failed := embeds(t, "facts"), embeds(t, "failed")
	train1(t, trainer, task)
	m, meta := r.shows(t)
	assert.Equal(t, "facts", meta.Encoder)
	assert.Equal(t, train.Defaults().Digest("cards:test-embed/card1"), meta.Params,
		"the digest is of what was asked, so the manager does not ask again at once")
	assert.InDelta(t, 1, embeds(t, "facts")-facts, 0)
	assert.InDelta(t, 1, embeds(t, "failed")-failed, 0)
	assert.NotEmpty(t, neighbours(t, m, 9002))
	set, after := r.vectors(t)
	// The 39 whose cards still have their vectors are kept.
	assert.Len(t, set.IDs, shows-1)
	assert.NotEqual(t, digest, after)

	// With no endpoint at all the same, and no object is needed.
	trainer.Embed, trainer.EmbedModel = nil, ""
	train1(t, trainer, task)
	_, meta = r.shows(t)
	assert.Equal(t, "facts", meta.Encoder)
	assert.InDelta(t, 2, embeds(t, "facts")-facts, 0)
}

func TestATitleWithNoVectorMakesTheTableByFactsAndTheOthersAreKept(t *testing.T) {
	r, s, trainer, _, task := showsRig(t)
	// 600 characters are 75 after three cuts, still over the limit; every
	// other card is under it.
	r.putShow(t, 9004, strings.Repeat("y", 600))
	s.limit = 150
	facts := embeds(t, "facts")
	train1(t, trainer, task)
	_, meta := r.shows(t)
	assert.Equal(t, "facts", meta.Encoder)
	assert.InDelta(t, 1, embeds(t, "facts")-facts, 0)
	set, _ := r.vectors(t)
	assert.Len(t, set.IDs, shows-1)
	assert.NotContains(t, set.IDs, int32(9004))
}

func TestADamagedVectorsObjectIsEmbeddedAgain(t *testing.T) {
	r, s, trainer, _, task := showsRig(t)
	_, err := r.store.Put(t.Context(), train.VectorsObject("Shows"), strings.NewReader("CRLVnot a file"), events.ObjectMeta{})
	require.NoError(t, err)
	train1(t, trainer, task)
	assert.Len(t, s.asked(), shows)
	set, _ := r.vectors(t)
	assert.Len(t, set.IDs, shows)
}

// A pod stopped during a first pass is redelivered the task, and asks only for
// what the object does not hold.
func TestATrainingStoppedAfterAChunkAsksOnlyForTheRest(t *testing.T) {
	r, s, trainer, _, task := showsRig(t)
	const all = 200
	for id := int64(shows + 1); id <= all; id++ {
		r.putShow(t, 9000+id, "An invented story.")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.onRequest = func(answered int) {
		if answered >= 160 {
			cancel()
		}
	}
	_, err := trainer.Train(ctx, task)
	require.ErrorIs(t, err, context.Canceled)
	set, _ := r.vectors(t)
	require.Len(t, set.IDs, 160)

	s.onRequest = nil
	s.asked()
	train1(t, trainer, task)
	assert.Len(t, s.asked(), all-160)
	set, _ = r.vectors(t)
	assert.Len(t, set.IDs, all)
	_, meta := r.shows(t)
	assert.Equal(t, "cards", meta.Encoder)
}

func TestAnotherVectorLengthEmbedsEverythingAgain(t *testing.T) {
	r, s, trainer, _, task := showsRig(t)
	s.dims = 16
	train1(t, trainer, task)
	s.asked()

	s.dims = 8
	r.putShow(t, 9003, "Another story.")
	train1(t, trainer, task)
	// The changed card, then every card.
	assert.Len(t, s.asked(), 1+shows)
	set, _ := r.vectors(t)
	require.Len(t, set.IDs, shows)
	for _, v := range set.Vectors {
		require.Len(t, v, 8)
	}
	_, meta := r.shows(t)
	assert.Equal(t, "cards", meta.Encoder)
}

func TestRegisterRefusesAnEndpointURLWithAUserInIt(t *testing.T) {
	r := newEngineRig(t)
	_, err := agent.Register(t.Context(), nil, r.bus, agent.Options{
		LLMURL: "http://llm", LLMModel: "m", EmbedURL: "http://someuser:hunter2@model", EmbedModel: "m",
	})
	require.ErrorContains(t, err, "--content-embed-url")
	assert.NotContains(t, err.Error(), "someuser")
}
