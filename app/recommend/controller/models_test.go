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
	"strings"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

type modelsRig struct {
	clock     *clockwork.FakeClock
	bus       *membus.Bus
	store     events.ObjectStore
	sent      *dueBus
	models    *controller.Models
	libraries []controller.LibraryTitles
}

func idsFrom(first, n int) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = int32(first + i)
	}
	return out
}

func newModelsRig(t *testing.T, dataset string, kind recommend.Kind) *modelsRig {
	t.Helper()
	clock := clockwork.NewFakeClockAt(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	r := &modelsRig{
		clock: clock, bus: bus, store: bus.ObjectStore(events.BucketRecommendModels),
		sent:      &dueBus{inner: bus},
		libraries: []controller.LibraryTitles{{Library: "Films", Kind: kind, IDs: idsFrom(1, 2000)}},
	}
	r.models = &controller.Models{
		Bus: r.sent, Signals: bus.KV(events.BucketRecommendSignals), Store: r.store,
		Libraries: func() ([]controller.LibraryTitles, bool) { return r.libraries, true },
		Dataset:   dataset, Fetch: dataset != "", Encoder: "facts", Clock: clock.Now,
	}
	return r
}

// once runs a pass and returns the trainings and ratings tasks it published.
func (r *modelsRig) once(t *testing.T) (trains []schema.RecommendTrainTask, fetches int) {
	t.Helper()
	before := len(r.sent.sent)
	require.NoError(t, r.models.Once(t.Context()))
	for _, s := range r.sent.sent[before:] {
		switch s.env.Schema {
		case (schema.RecommendTrainTask{}).Schema():
			var task schema.RecommendTrainTask
			require.NoError(t, schema.Decode(s.env.Schema, s.env.Data, &task))
			trains = append(trains, task)
		case (schema.RecommendRatingsTask{}).Schema():
			fetches++
		}
	}
	return trains, fetches
}

// publish writes the model the agent would have written for task.
func (r *modelsRig) publish(t *testing.T, meta train.Meta) {
	t.Helper()
	meta.Built = r.clock.Now()
	_, err := r.store.Put(t.Context(), train.ModelObject("Films"), strings.NewReader("model"),
		events.ObjectMeta{Metadata: meta.Metadata("test")})
	require.NoError(t, err)
}

func (r *modelsRig) putRatings(t *testing.T, body, sum string) events.ObjectInfo {
	t.Helper()
	md := map[string]string{}
	if sum != "" {
		md[train.MetaDatasetVersion] = sum
	}
	info, err := r.store.Put(t.Context(), train.RatingsObject(ratings.MovieLens32MName), strings.NewReader(body),
		events.ObjectMeta{Metadata: md})
	require.NoError(t, err)
	return info
}

func TestAModelIsDueForEachReasonAndNoOftenerThanDaily(t *testing.T) {
	params := train.Defaults().Digest("facts")
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, r *modelsRig)
		after  time.Duration
		due    bool
	}{
		{name: "nothing changed", after: 2 * day},
		{name: "a week old", after: 7 * day, due: true},
		{name: "the parameters changed", after: day, due: true, change: func(t *testing.T, r *modelsRig) {
			t.Helper()
			r.publish(t, train.Meta{Params: "other"})
		}},
		{name: "the ratings changed", after: day, due: true, change: func(t *testing.T, r *modelsRig) {
			t.Helper()
			r.publish(t, train.Meta{Params: params, Dataset: "gone", DatasetVersion: "x"})
		}},
		{name: "one title added", after: day, due: true, change: func(_ *testing.T, r *modelsRig) { r.libraries[0].IDs = idsFrom(1, 2001) }},
		{name: "one title removed", after: day, due: true, change: func(_ *testing.T, r *modelsRig) { r.libraries[0].IDs = idsFrom(1, 1999) }},
		{name: "one title swapped", after: day, due: true, change: func(_ *testing.T, r *modelsRig) { r.libraries[0].IDs = idsFrom(2, 2000) }},
		{name: "changed within a day", after: day - time.Minute, change: func(_ *testing.T, r *modelsRig) { r.libraries[0].IDs = idsFrom(1, 3000) }},
		{name: "the model is gone", after: day, due: true, change: func(t *testing.T, r *modelsRig) {
			t.Helper()
			require.NoError(t, r.store.Delete(t.Context(), train.ModelObject("Films")))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newModelsRig(t, "", recommend.KindMovie)
			trains, fetches := r.once(t)
			require.Len(t, trains, 1, "no model")
			assert.Zero(t, fetches)
			assert.Equal(t, schema.RecommendTrainTask{Library: "Films", Kind: recommend.KindMovie, Encoder: "facts"}, trains[0])
			r.publish(t, train.Meta{Params: params})
			if tc.change != nil {
				tc.change(t, r)
			}
			r.clock.Advance(tc.after)
			trains, _ = r.once(t)
			assert.Len(t, trains, map[bool]int{true: 1}[tc.due])
		})
	}
}

func TestTheRatingsAreAskedForAndAFilmLibraryWaitsForThem(t *testing.T) {
	r := newModelsRig(t, ratings.MovieLens32MName, recommend.KindMovie)
	trains, fetches := r.once(t)
	assert.Equal(t, 1, fetches)
	assert.Empty(t, trains, "a first model waits for the ratings")
	_, fetches = r.once(t)
	assert.Zero(t, fetches, "asked once in six hours")

	info := r.putRatings(t, "ratings", ratings.MovieLens32M().SHA256)
	trains, fetches = r.once(t)
	assert.Zero(t, fetches)
	require.Len(t, trains, 1)
	assert.Equal(t, ratings.MovieLens32MName, trains[0].Dataset)

	// A model trained from them is not replaced while they are gone.
	r.publish(t, train.Meta{Params: train.Defaults().Digest("facts"), Dataset: ratings.MovieLens32MName, DatasetVersion: info.Digest})
	require.NoError(t, r.store.Delete(t.Context(), train.RatingsObject(ratings.MovieLens32MName)))
	r.clock.Advance(8 * 24 * time.Hour)
	trains, fetches = r.once(t)
	assert.Equal(t, 1, fetches)
	assert.Empty(t, trains)
}

func TestAnotherArchivesRatingsAreFetchedAgain(t *testing.T) {
	r := newModelsRig(t, ratings.MovieLens32MName, recommend.KindMovie)
	r.putRatings(t, "old", "another archive")
	_, fetches := r.once(t)
	assert.Equal(t, 1, fetches)
	r.putRatings(t, "by hand", "")
	r.clock.Advance(7 * time.Hour)
	_, fetches = r.once(t)
	assert.Zero(t, fetches, "one put by hand stands")
}

func TestWithoutRatingsAfterAnHourAFilmLibraryIsGivenItsContent(t *testing.T) {
	r := newModelsRig(t, ratings.MovieLens32MName, recommend.KindMovie)
	r.once(t)
	r.clock.Advance(time.Hour)
	trains, _ := r.once(t)
	require.Len(t, trains, 1)
	assert.Empty(t, trains[0].Dataset)
}

// The switch governs fetching alone: an object put by hand is trained from, one
// of another archive is left as it is, and without one a film library is given
// its content at once.
func TestWithFetchingOffTheObjectInTheStoreIsStillUsed(t *testing.T) {
	for _, tc := range []struct {
		name, sum string
		object    bool
		dataset   string
	}{
		{name: "put by hand", object: true, dataset: ratings.MovieLens32MName},
		{name: "another archive's", object: true, sum: "0000", dataset: ratings.MovieLens32MName},
		{name: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newModelsRig(t, ratings.MovieLens32MName, recommend.KindMovie)
			r.models.Fetch = false
			if tc.object {
				r.putRatings(t, "x", tc.sum)
			}
			trains, fetches := r.once(t)
			assert.Zero(t, fetches)
			require.Len(t, trains, 1)
			assert.Equal(t, tc.dataset, trains[0].Dataset)
		})
	}
}

func TestTheFloorBetweenTrainingsIsConfigurable(t *testing.T) {
	r := newModelsRig(t, "", recommend.KindSeries)
	r.models.Floor = time.Minute
	trains, _ := r.once(t)
	require.Len(t, trains, 1)
	r.clock.Advance(30 * time.Second)
	trains, _ = r.once(t)
	assert.Empty(t, trains)
	r.clock.Advance(time.Minute)
	trains, _ = r.once(t)
	assert.Len(t, trains, 1, "no model yet: asked again once the floor is past")
}

// Section 6.3: a library with no dataset takes the cards encoder once an
// endpoint is set, and its model is due again for it; films stay on facts.
func TestAnEndpointAppearingRetrainsALibraryWithNoDataset(t *testing.T) {
	for _, tc := range []struct {
		kind  recommend.Kind
		after []string
	}{
		{recommend.KindSeries, []string{"cards"}},
		{recommend.KindMovie, nil},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			r := newModelsRig(t, "", tc.kind)
			r.models.Encoder = "auto"
			trains, _ := r.once(t)
			require.Len(t, trains, 1)
			require.Equal(t, "facts", trains[0].Encoder)
			r.publish(t, train.Meta{Params: train.Defaults().Digest("facts")})
			r.clock.Advance(25 * time.Hour)
			trains, _ = r.once(t)
			require.Empty(t, trains)

			r.models.EmbedModel = "m"
			trains, _ = r.once(t)
			var got []string
			for _, task := range trains {
				got = append(got, task.Encoder)
			}
			assert.Equal(t, tc.after, got)
			if len(got) == 0 {
				return
			}
			// What the agent records for that task is not due again.
			r.publish(t, train.Meta{Encoder: "cards", Params: train.Defaults().Digest(train.ParamsEncoder("cards", "m"))})
			r.clock.Advance(25 * time.Hour)
			trains, _ = r.once(t)
			assert.Empty(t, trains)
			// Another model is another table.
			r.models.EmbedModel = "n"
			trains, _ = r.once(t)
			assert.Len(t, trains, 1)
		})
	}
}

// The agent made the table from facts where cards were asked: the library is
// due again once the floor is past. Forced cards with no endpoint is not.
func TestAFallbackToFactsIsDueAgainWithAnEndpointAndNotWithout(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		want        int
	}{
		{"an endpoint", "m", 1},
		{"forced with none", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newModelsRig(t, "", recommend.KindSeries)
			r.models.Encoder, r.models.EmbedModel = "cards", tc.model
			trains, _ := r.once(t)
			require.Len(t, trains, 1)
			r.publish(t, train.Meta{Encoder: "facts", Params: train.Defaults().Digest(train.ParamsEncoder("cards", tc.model))})
			r.clock.Advance(23 * time.Hour)
			trains, _ = r.once(t)
			require.Empty(t, trains, "under the floor")
			r.clock.Advance(2 * time.Hour)
			trains, _ = r.once(t)
			assert.Len(t, trains, tc.want)
		})
	}
}

// A film model trained from the ratings has a leads file of its build: one
// with none, or with another build's, is trained again, once a day at most. A
// series library, and a film library with no dataset, have none and are not.
func TestALibraryIsTrainedAgainForItsLeads(t *testing.T) {
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name  string
		kind  recommend.Kind
		leads func(built time.Time) (time.Time, bool)
		due   bool
	}{
		{name: "no leads", kind: recommend.KindMovie, due: true},
		{name: "another build's", kind: recommend.KindMovie, due: true, leads: func(b time.Time) (time.Time, bool) { return b.Add(-time.Hour), true }},
		{name: "its own", kind: recommend.KindMovie, leads: func(b time.Time) (time.Time, bool) { return b, true }},
		{name: "a series library", kind: recommend.KindSeries},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newModelsRig(t, ratings.MovieLens32MName, tc.kind)
			info := r.putRatings(t, "ratings", ratings.MovieLens32M().SHA256)
			trains, _ := r.once(t)
			require.Len(t, trains, 1)
			meta := train.Meta{Params: train.Defaults().Digest("facts")}
			if tc.kind == recommend.KindMovie {
				meta.Dataset, meta.DatasetVersion = ratings.MovieLens32MName, info.Digest
			}
			r.publish(t, meta)
			if tc.leads != nil {
				built, _ := tc.leads(r.clock.Now())
				_, err := r.store.Put(t.Context(), train.LeadsObject("Films"), strings.NewReader("leads"),
					events.ObjectMeta{Metadata: train.LeadsMetadata("Films", built, "test")})
				require.NoError(t, err)
			}
			r.clock.Advance(day - time.Minute)
			trains, _ = r.once(t)
			assert.Empty(t, trains, "no oftener than daily")
			r.clock.Advance(time.Minute)
			trains, _ = r.once(t)
			assert.Len(t, trains, map[bool]int{true: 1}[tc.due])
		})
	}
}

// Publishing a library's leads changes its stamp, once: a settle writes no
// object, so the stamp stands until the next training.
func TestAStampNamesTheLeads(t *testing.T) {
	r := newModelsRig(t, "", recommend.KindMovie)
	stamp := func() string {
		got, err := r.models.Stamps(t.Context())
		require.NoError(t, err)
		return got["Films"]
	}
	r.publish(t, train.Meta{})
	without := stamp()
	assert.Equal(t, 1, strings.Count(without, "/"), "a library with no leads is stamped as before")
	_, err := r.store.Put(t.Context(), train.LeadsObject("Films"), strings.NewReader("leads"),
		events.ObjectMeta{Metadata: train.LeadsMetadata("Films", r.clock.Now(), "test")})
	require.NoError(t, err)
	with := stamp()
	assert.NotEqual(t, without, with)
	r.clock.Advance(time.Hour)
	assert.Equal(t, with, stamp(), "it stands")
}
