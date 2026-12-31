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
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

// The fixture's films: three groups of groupSize, TMDB ids from firstFilm.
// Group 0 is liked by the most people.
const (
	firstFilm = 1001
	groupSize = 20
	groups    = 3
)

func film(group, i int) int { return firstFilm + group*groupSize + i }

// The fixture's populations: one in twenty is held out, so few has 40 people
// to measure, too few to judge a model on, and many has 120.
const (
	few  = 800
	many = 2400
)

// tasteArchive is a ratings archive in the dataset's shape, of invented
// people. With patterns, each person likes films of one group. Without, the
// held-out people (ids divisible by 20) like five films of a small group and
// then ten of the biggest, which only popularity sees coming.
func tasteArchive(t *testing.T, people int, patterns bool, also ...int) []byte {
	t.Helper()
	rng := rand.New(rand.NewPCG(1, 2))
	var rows strings.Builder
	rows.WriteString("userId,movieId,rating,timestamp\n")
	person := 0
	add := func(films []int) {
		for n, f := range films {
			fmt.Fprintf(&rows, "%d,%d,5.0,%d\n", person, f, 1_000_000+n*86400)
		}
	}
	pick := func(group, n int) []int {
		var out []int
		for _, i := range rng.Perm(groupSize)[:n] {
			out = append(out, film(group, i))
		}
		return out
	}
	for person = 1; person <= people; person++ {
		group := 0
		switch {
		case person%8 >= 6:
			group = 2
		case person%8 >= 4:
			group = 1
		}
		if !patterns && person%20 == 0 {
			add(append(pick(1+person%2, 5), pick(0, 12)...))
			continue
		}
		liked := pick(group, 17)
		// Films nobody's library holds that group 0 likes with its own, those
		// from 9100 on group 1.
		for _, id := range also {
			if (id < 9100 && group == 0) || (id >= 9100 && group == 1) {
				liked = append(liked, id)
			}
		}
		add(liked)
	}
	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	ds := ratings.MovieLens32M()
	var links strings.Builder
	links.WriteString("movieId,imdbId,tmdbId\n")
	for id := firstFilm; id < firstFilm+groups*groupSize; id++ {
		fmt.Fprintf(&links, "%d,1,%d\n", id, id)
	}
	// A film the server has none of, liked by many: a lead.
	for p := people + 1; p <= people+40; p++ {
		fmt.Fprintf(&rows, "%d,9001,5.0,1000000\n", p)
	}
	links.WriteString("9001,1,9001\n")
	for _, id := range also {
		fmt.Fprintf(&links, "%d,1,%d\n", id, id)
	}
	for name, body := range map[string]string{ds.RatingsFile: rows.String(), ds.LinksFile: links.String()} {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = io.WriteString(w, body)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return zipped.Bytes()
}

type engineRig struct {
	clock *clockwork.FakeClock
	bus   *membus.Bus
	store events.ObjectStore
}

func newEngineRig(t *testing.T) *engineRig {
	t.Helper()
	clock := clockwork.NewFakeClockAt(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	r := &engineRig{clock: clock, bus: bus, store: bus.ObjectStore(events.BucketRecommendModels)}
	// What the manager's catalog pass would have written.
	for g := range groups {
		for i := range groupSize {
			r.putFilm(t, int64(film(g, i)), g, int64(1000-i))
		}
	}
	return r
}

// putFilm writes a film of the library as the manager's catalog pass does.
func (r *engineRig) putFilm(t *testing.T, id int64, group int, votes int64, library ...string) {
	t.Helper()
	b, err := json.Marshal(recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, id), Kind: recommend.KindMovie, TmdbID: id,
		Title: fmt.Sprintf("Film %d", id), Year: 2000, Votes: votes, Section: append(library, "Films")[0], OnServer: true,
		Genres: []string{fmt.Sprintf("genre%d", group)}, Keywords: []string{fmt.Sprintf("keyword%d", group)},
	})
	require.NoError(t, err)
	_, err = r.bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(recommend.KindMovie, id), b)
	require.NoError(t, err)
}

// putRatings compacts archive as hack/recommend-ratings does and puts it by
// hand.
func (r *engineRig) putRatings(t *testing.T, archive []byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.zip")
	require.NoError(t, os.WriteFile(path, archive, 0o600))
	var out bytes.Buffer
	_, err := ratings.Compact(t.Context(), ratings.MovieLens32M(), path, &out, ratings.CompactOptions{ScratchDir: t.TempDir()})
	require.NoError(t, err)
	_, err = r.store.Put(t.Context(), train.RatingsObject(ratings.MovieLens32MName), &out, events.ObjectMeta{})
	require.NoError(t, err)
}

func (r *engineRig) trainer() *agent.Trainer {
	return &agent.Trainer{
		Catalog: r.bus.KV(events.BucketRecommendCatalog), Signals: r.bus.KV(events.BucketRecommendSignals),
		Store: r.store, Clock: r.clock,
	}
}

func filmsTask(dataset string) schema.RecommendTrainTask {
	return schema.RecommendTrainTask{Library: "Films", Kind: recommend.KindMovie, Dataset: dataset, Encoder: "facts"}
}

func (r *engineRig) model(t *testing.T) (*linear.Model, train.Meta) {
	t.Helper()
	info, body, err := r.store.Get(t.Context(), train.ModelObject("Films"))
	require.NoError(t, err)
	defer func() { _ = body.Close() }()
	m, err := linear.Load(body, 1<<24)
	require.NoError(t, err)
	return m, train.ParseMeta(info.Metadata)
}

// A training asked for over the bus, as the manager publishes it, writes the
// library's model.
func TestATrainingTaskOverTheBusPublishesTheLibrarysModel(t *testing.T) {
	r := newEngineRig(t)
	r.putRatings(t, tasteArchive(t, many, true))
	mgr := &registerMgr{}
	_, err := agent.Register(t.Context(), mgr, r.bus, agent.Options{LLMURL: "http://127.0.0.1:9", LLMModel: "m"})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for _, run := range mgr.runnables {
		wg.Go(func() { _ = run.Start(ctx) })
	}
	t.Cleanup(func() { cancel(); wg.Wait() })

	name, data, err := schema.Encode(filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	_, err = r.bus.Publish(t.Context(), events.WorkRecommendTrainSubject("Films"), &events.Envelope{
		ID: "train-1", Type: "catalog.RecommendTrainTask", Schema: name, Source: "test", Key: "k", Time: r.clock.Now(), Data: data,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		r.clock.Advance(time.Second)
		_, err := r.store.Info(t.Context(), train.ModelObject("Films"))
		return err == nil
	}, 30*time.Second, 20*time.Millisecond)

	m, meta := r.model(t)
	assert.Equal(t, groups*groupSize, m.Len(), "the library alone: the lead is left out")
	assert.Equal(t, []string{linear.EASE, linear.Walk, linear.Content}, m.Tables())
	_, ok := m.Index(9001)
	assert.False(t, ok, "Params.Leads is 0")
	i, ok := m.Index(int32(film(0, 0)))
	require.True(t, ok)
	assert.Positive(t, m.Likes(i))
	assert.Equal(t, time.Date(1970, 1, 28, 0, 0, 0, 0, time.UTC), meta.LastDay)
	assert.Equal(t, ratings.MovieLens32MName, meta.Dataset)
	assert.NotEmpty(t, meta.DatasetVersion)
	assert.Equal(t, train.Defaults().Digest("facts"), meta.Params)
	assert.Equal(t, m.Built(), meta.Built)
	join, popular := meta.Quality["join"]["5"], meta.Quality["popularity"]["5"]
	assert.Greater(t, join.NDCG, popular.NDCG)
	assert.True(t, meta.Judged)
	assert.Equal(t, 120, meta.People, "2400 people, one in twenty held out")
}

func TestAModelNoBetterThanPopularityIsRefusedAndTheOneThatStoodStays(t *testing.T) {
	r := newEngineRig(t)
	r.putRatings(t, tasteArchive(t, many, true))
	outcome, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	require.Equal(t, agent.TrainDone, outcome)
	before, err := r.store.Info(t.Context(), train.ModelObject("Films"))
	require.NoError(t, err)

	r.putRatings(t, tasteArchive(t, many, false))
	r.clock.Advance(time.Hour)
	outcome, err = r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	assert.Equal(t, agent.TrainRefused, outcome)
	after, err := r.store.Info(t.Context(), train.ModelObject("Films"))
	require.NoError(t, err)
	assert.Equal(t, before.Digest, after.Digest)
}

func TestALibraryWithNoDatasetHasTheContentTableAlone(t *testing.T) {
	r := newEngineRig(t)
	outcome, err := r.trainer().Train(t.Context(), filmsTask(""))
	require.NoError(t, err)
	require.Equal(t, agent.TrainDone, outcome)
	m, meta := r.model(t)
	assert.Equal(t, []string{linear.Content}, m.Tables())
	assert.Equal(t, groups*groupSize, m.Len(), "no leads without a dataset")
	assert.Zero(t, m.Likes(0))
	assert.Empty(t, meta.Dataset)
	assert.Zero(t, meta.LastDay)
	assert.Nil(t, meta.Quality)
	assert.False(t, meta.Judged)
	assert.Zero(t, meta.People)
}

// Under a hundred measured people refuse nothing: the model the refusal test
// turns away is published, and says it was not judged.
func TestALibraryNobodyCanBeMeasuredOnIsPublishedUnjudged(t *testing.T) {
	r := newEngineRig(t)
	r.putRatings(t, tasteArchive(t, few, false))
	outcome, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	require.Equal(t, agent.TrainDone, outcome)
	_, meta := r.model(t)
	assert.False(t, meta.Judged)
	assert.Equal(t, 40, meta.People)
	assert.LessOrEqual(t, meta.Quality["join"]["5"].NDCG, meta.Quality["popularity"]["5"].NDCG,
		"the fixture is one the rule would refuse")
}

// A library title no public person liked has no crowd row: the dataset can
// never call it a hit, so it is no candidate of the measurement (section 6.2
// step 5).
func TestTitlesWithNoCrowdRowAreNoCandidatesOfTheMeasurement(t *testing.T) {
	archive := tasteArchive(t, many, true)
	quality := func(rowless int) train.Quality {
		r := newEngineRig(t)
		r.putRatings(t, archive)
		for i := range rowless {
			g := i % groups
			r.putFilm(t, int64(5001+i), g, 1_000_000)
		}
		outcome, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
		require.NoError(t, err)
		require.Equal(t, agent.TrainDone, outcome)
		_, meta := r.model(t)
		return meta.Quality
	}
	without, with := quality(0), quality(90)
	for _, model := range []string{"popularity", "ease", "walk", "crowd", "join"} {
		assert.InDelta(t, without[model]["5"].NDCG, with[model]["5"].NDCG, 100, "%s, in ten-thousandths", model)
	}
}

func TestATrainingNamingAMissingRatingsObjectFails(t *testing.T) {
	r := newEngineRig(t)
	_, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.ErrorIs(t, err, events.ErrObjectNotFound)
}

// Holders follows the store while eight goroutines score: a swap leaves the
// model a reader holds as it was.
func TestHoldersSwapWhileEightGoroutinesScore(t *testing.T) {
	r := newEngineRig(t)
	_, err := r.trainer().Train(t.Context(), filmsTask(""))
	require.NoError(t, err)
	holders := &agent.Holders{Store: r.store}
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { _ = holders.Run(ctx) })
	defer func() { cancel(); wg.Wait() }()
	require.Eventually(t, func() bool { return holders.Model("Films") != nil }, 10*time.Second, 5*time.Millisecond,
		"a model that stood before the start is loaded")
	first := holders.Model("Films")

	var stop atomic.Bool
	var scorers sync.WaitGroup
	for range 8 {
		scorers.Go(func() {
			for !stop.Load() {
				m := holders.Model("Films")
				out := m.GetScores()
				assert.True(t, m.Score(linear.Content, []int{0, 1}, nil, *out))
				m.PutScores(out)
			}
		})
	}
	r.putRatings(t, tasteArchive(t, few, true))
	r.clock.Advance(time.Hour)
	outcome, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	require.Equal(t, agent.TrainDone, outcome)
	require.Eventually(t, func() bool { return holders.Model("Films").Built().After(first.Built()) },
		10*time.Second, 5*time.Millisecond)
	stop.Store(true)
	scorers.Wait()
	swapped := holders.Model("Films")
	assert.Equal(t, []string{linear.Content}, first.Tables())

	// A damaged file is never swapped in.
	_, err = r.store.Put(t.Context(), train.ModelObject("Films"), strings.NewReader("CRLM, and no model"), events.ObjectMeta{})
	require.NoError(t, err)
	time.Sleep(200 * time.Millisecond)
	assert.Same(t, swapped, holders.Model("Films"))
}

func TestTheRatingsTaskFetchesOnceAndOnlyWhenSwitchedOn(t *testing.T) {
	archive := tasteArchive(t, few, true)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	sum := sha256.Sum256(archive)
	fixture := ratings.MovieLens32M()
	fixture.URL, fixture.SHA256, fixture.Size = srv.URL, hex.EncodeToString(sum[:]), int64(len(archive))
	lookup := func(string) (ratings.Dataset, bool) { return fixture, true }

	for _, tc := range []struct {
		name     string
		enabled  string
		byHand   bool
		requests int32
		object   bool
	}{
		{name: "switched off", enabled: "", requests: 0},
		{name: "put by hand", enabled: fixture.Name, byHand: true, requests: 0, object: true},
		{name: "fetched once", enabled: fixture.Name, requests: 1, object: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests.Store(0)
			r := newEngineRig(t)
			if tc.byHand {
				r.putRatings(t, archive)
			}
			scratch := t.TempDir()
			task := &agent.Ratings{Store: r.store, Dataset: tc.enabled, Lookup: lookup, ScratchDir: scratch}
			require.NoError(t, task.Fetch(t.Context(), fixture.Name))
			require.NoError(t, task.Fetch(t.Context(), fixture.Name))
			assert.Equal(t, tc.requests, requests.Load())
			info, err := r.store.Info(t.Context(), train.RatingsObject(fixture.Name))
			if !tc.object {
				assert.ErrorIs(t, err, events.ErrObjectNotFound)
				return
			}
			require.NoError(t, err)
			if !tc.byHand {
				assert.Equal(t, fixture.SHA256, info.Metadata[train.MetaDatasetVersion])
				assert.NotEmpty(t, info.Metadata[train.MetaAcknowledged])
				assert.Equal(t, "840", info.Metadata[train.MetaPeople])
			}
			left, err := os.ReadDir(scratch)
			require.NoError(t, err)
			assert.Empty(t, left, "nothing is left on the scratch volume")
		})
	}
}
