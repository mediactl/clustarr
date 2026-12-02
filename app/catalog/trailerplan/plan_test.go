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

package trailerplan_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/trailerplan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/trailers"
)

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// A task carries what a look reads of its item and nothing else of it
// (ADR-0028, the data service design §7.2): the ids the providers are
// asked by, the Plex ids whose own extras are asked for first -- a
// series' seasons after its own, in their order, the specials left out --
// and the root folder's path. There is none until the item's metadata is
// there and its root folder's path is known.
func TestATaskCarriesWhatALookReadsOfItsItem(t *testing.T) {
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat-949", Namespace: "media", UID: "uid-heat"},
		Spec:       catalogv1.MovieSpec{RootFolderRef: "movies", QualityProfileRef: "hd", TmdbID: 949},
		Status: catalogv1.MovieStatus{HasFile: true, Path: "/data/media/movies/Heat (1995)", Metadata: &catalogv1.MovieMetadata{
			Title: "Heat", Overview: "A crew.", ExternalIDs: map[string]string{"tmdb": "949", "plex": "plex-heat"},
		}},
	}
	task, ok := trailerplan.Task(movie, "/data/media/movies")
	require.True(t, ok)
	assert.Equal(t, schema.TrailerLookTask{
		Item: schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: "media", Name: "heat-949", UID: "uid-heat"}},
		IDs:  map[string]string{"tmdb": "949", "plex": "plex-heat"}, PlexIDs: []string{"plex-heat"}, Root: "/data/media/movies",
	}, task)
	assert.Equal(t, trailers.KindMovie, trailerplan.KindOf(task))
	assert.Equal(t, trailers.KindMovie, trailerplan.Kind(movie))
	assert.Equal(t, "movies", trailerplan.RootFolder(movie))

	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "the-wire", Namespace: "media", UID: "uid-wire"},
		Spec:       catalogv1.SeriesSpec{RootFolderRef: "tv"},
		Status: catalogv1.SeriesStatus{Metadata: &catalogv1.SeriesMetadata{
			ExternalIDs: map[string]string{"tvdb": "79126", "plex": "plex-wire"},
			PlexSeasons: []catalogv1.PlexSeasonRef{{Number: 2, ID: "s2"}, {Number: 0, ID: "specials"}, {Number: 1, ID: "s1"}, {Number: 3}},
		}},
	}
	task, ok = trailerplan.Task(series, "/data/media/tv")
	require.True(t, ok)
	assert.Equal(t, "Series", task.Item.Kind)
	assert.Equal(t, []string{"plex-wire", "s1", "s2"}, task.PlexIDs)
	assert.Equal(t, trailers.KindSeries, trailerplan.KindOf(task))

	_, ok = trailerplan.Task(movie, "")
	assert.False(t, ok, "no root folder's path: nowhere to place a trailer")
	bare := movie.DeepCopy()
	bare.Status.Metadata = nil
	_, ok = trailerplan.Task(bare, "/data/media/movies")
	assert.False(t, ok, "no metadata yet: nothing to ask the providers by")
	_, ok = trailerplan.Task(&catalogv1.Artist{}, "/data/media/music")
	assert.False(t, ok)

	// A trailer is kept for an item that is monitored or holds a file.
	for name, c := range map[string]struct {
		obj  *catalogv1.Movie
		want bool
	}{
		"holds a file": {&catalogv1.Movie{Status: catalogv1.MovieStatus{HasFile: true}}, true},
		"monitored":    {&catalogv1.Movie{Spec: catalogv1.MovieSpec{Monitored: ptr.To(true)}}, true},
		"neither":      {&catalogv1.Movie{Spec: catalogv1.MovieSpec{Monitored: ptr.To(false)}}, false},
	} {
		got, ok := trailerplan.Wanted(c.obj)
		assert.True(t, ok)
		assert.Equal(t, c.want, got, name)
	}
	got, _ := trailerplan.Wanted(&catalogv1.Series{Status: catalogv1.SeriesStatus{EpisodeFileCount: 3}})
	assert.True(t, got)
	_, ok = trailerplan.Wanted(&catalogv1.Artist{})
	assert.False(t, ok)
}

// A pass of an item asks for a look when one is owed -- the item has no
// record, or its record's decision has lapsed -- and otherwise waits for
// the record to lapse; an item that is not wanted is asked nothing, and
// one that is not ready is planned again soon.
func TestALookIsOwedWhenAnItemsRecordIsMissingOrHasLapsed(t *testing.T) {
	ready := trailers.Entry{State: trailers.StateReady, CheckedAt: now.Add(-48 * time.Hour), VerifiedAt: now.Add(-time.Hour)}
	failed := trailers.Entry{State: trailers.StateFailed, Attempts: 1, CheckedAt: now.Add(-10 * time.Minute), RetryAt: now.Add(50 * time.Minute)}
	lapsed := trailers.Entry{State: trailers.StateNone, CheckedAt: now.Add(-trailers.NoneRecheck)}
	for name, c := range map[string]struct {
		in   trailerplan.Input
		want trailerplan.Decision
	}{
		"not wanted":           {trailerplan.Input{Ready: true}, trailerplan.Decision{Settled: true}},
		"not ready":            {trailerplan.Input{Wanted: true}, trailerplan.Decision{Settled: true, Due: now.Add(trailerplan.Unready)}},
		"no record":            {trailerplan.Input{Wanted: true, Ready: true}, trailerplan.Decision{Look: true, Due: now.Add(trailerplan.Lapse)}},
		"a file found lately":  {trailerplan.Input{Wanted: true, Ready: true, Has: true, Entry: ready}, trailerplan.Decision{Settled: true, Due: now.Add(trailers.VerifyEvery - time.Hour)}},
		"a retry not yet due":  {trailerplan.Input{Wanted: true, Ready: true, Has: true, Entry: failed}, trailerplan.Decision{Settled: true, Due: now.Add(50 * time.Minute)}},
		"a decision lapsed":    {trailerplan.Input{Wanted: true, Ready: true, Has: true, Entry: lapsed}, trailerplan.Decision{Look: true, Due: now.Add(trailerplan.Lapse)}},
		"a record of no state": {trailerplan.Input{Wanted: true, Ready: true, Has: true}, trailerplan.Decision{Look: true, Due: now.Add(trailerplan.Lapse)}},
	} {
		c.in.Now = now
		got := trailerplan.Plan(c.in)
		got.Epoch = 0
		assert.Equal(t, c.want, got, name)
	}

	// The epoch names the look: asked again while it is out, it is the
	// same look; once it has lapsed, or the record it was owed for has
	// moved, it is another.
	owed := trailerplan.Input{Wanted: true, Ready: true, Has: true, Entry: lapsed, Now: now}
	first := trailerplan.Plan(owed).Epoch
	owed.Now = now.Add(10 * time.Minute)
	assert.Equal(t, first, trailerplan.Plan(owed).Epoch, "asked again ten minutes on: the same look")
	owed.Now = now.Add(trailerplan.Lapse)
	assert.NotEqual(t, first, trailerplan.Plan(owed).Epoch, "asked again once it has lapsed: another")
	moved := owed
	moved.Now, moved.Entry.CheckedAt = now, lapsed.CheckedAt.Add(-time.Hour)
	assert.NotEqual(t, first, trailerplan.Plan(moved).Epoch, "owed for another decision: another")
	none := trailerplan.Plan(trailerplan.Input{Wanted: true, Ready: true, Now: now}).Epoch
	assert.NotEqual(t, first, none)
}

// A look's message is addressed to the trailers agent's consumer, named so
// the stream absorbs the same look asked twice, and decodes to its task; a
// removal's names the record and every root folder.
func TestALookAndARemovalAreAddressedToTheTrailersConsumer(t *testing.T) {
	task := schema.TrailerLookTask{
		Item: schema.ItemRef{Kind: "Series", Ref: schema.Ref{Namespace: "media", Name: "the-wire", UID: "uid-wire"}},
		IDs:  map[string]string{"tvdb": "79126"}, Root: "/data/media/tv",
	}
	subject, id, env, err := trailerplan.LookMessage(task, 42, now)
	require.NoError(t, err)
	assert.Equal(t, "clustarr.work.catalog.trailers.look.series.uid-wire", subject)
	assert.Equal(t, "trailers/series.uid-wire/42", id)
	assert.Equal(t, id, env.ID)
	assert.Equal(t, "media/the-wire", env.Key)
	var back schema.TrailerLookTask
	require.NoError(t, schema.Decode(env.Schema, env.Data, &back))
	assert.Equal(t, task, back)
	spec, ok := events.Default().Consumer(events.ConsumerTrailers)
	require.True(t, ok)
	assert.Equal(t, []string{events.FilterCatalogTrailers}, spec.Filters)
	assert.Equal(t, events.StreamWorkCatalog, spec.Stream)

	subject, id, env, err = trailerplan.ForgetMessage("movie.uid-heat", []string{"/data/media/movies"}, now)
	require.NoError(t, err)
	assert.Equal(t, "clustarr.work.catalog.trailers.forget.movie.uid-heat", subject)
	assert.Equal(t, "trailers/forget/movie.uid-heat/2026120212", id)
	var forget schema.TrailerForgetTask
	require.NoError(t, schema.Decode(env.Schema, env.Data, &forget))
	assert.Equal(t, schema.TrailerForgetTask{Key: "movie.uid-heat", Roots: []string{"/data/media/movies"}}, forget)
}

// The records of gone items are the ones the library no longer holds; a
// library that reads as empty is a cache with nothing in it yet, and
// removes nothing.
func TestOnlyTheRecordsOfGoneItemsAreRemoved(t *testing.T) {
	keys := []string{"movie.a", "movie.b", "series.c"}
	assert.Equal(t, []string{"movie.b"}, trailerplan.Gone(keys, map[string]bool{"movie.a": true, "series.c": true}))
	assert.Empty(t, trailerplan.Gone(keys, map[string]bool{"movie.a": true, "movie.b": true, "series.c": true}))
	assert.Empty(t, trailerplan.Gone(keys, nil), "an empty library removes nothing")
}
