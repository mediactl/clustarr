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
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata/extended"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/recommend"
)

const (
	ns     = "clustarr-system"
	owner  = int64(13371337)
	friend = int64(886297044)
	gone   = int64(866316766)
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

type plex struct {
	views []sharing.View
	items map[string]sharing.Item
	asked []string
}

func (p *plex) History(_ context.Context, since time.Time, _ int) ([]sharing.View, error) {
	var out []sharing.View
	for _, v := range p.views {
		if !v.ViewedAt.Before(since) {
			out = append(out, v)
		}
	}
	return out, nil
}

func (p *plex) Items(_ context.Context, keys []string) ([]sharing.Item, error) {
	p.asked = append(p.asked, keys...)
	var out []sharing.Item
	for _, k := range keys {
		if it, ok := p.items[k]; ok {
			out = append(out, it)
		}
	}
	return out, nil
}

type published struct {
	subject string
	env     *events.Envelope
}

type recorder struct{ got []published }

func (r *recorder) Publish(_ context.Context, subject string, e *events.Envelope, _ ...events.PublishOption) (events.Receipt, error) {
	r.got = append(r.got, published{subject, e})
	return events.Receipt{}, nil
}

func movie(name string, uid types.UID, tmdb int64) *catalogv1.Movie {
	m := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid}}
	m.Spec.TmdbID = tmdb
	return m
}

func series(name string, uid types.UID, tvdb int64, tmdb string) *catalogv1.Series {
	s := &catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid}}
	s.Spec.TvdbID = tvdb
	s.Status.Metadata = &catalogv1.SeriesMetadata{ExternalIDs: map[string]string{"tmdb": tmdb}}
	return s
}

func at(days int) time.Time { return now.Add(-time.Duration(days) * 24 * time.Hour) }

func setup(t *testing.T, p *plex, objs ...client.Object) (*controller.Pass, *recorder, events.KV, events.KV) {
	t.Helper()
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	sharingObj := &catalogv1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "plex"}}
	sharingObj.Status.OwnerID, sharingObj.Status.Owner = owner, "owner"
	active := &catalogv1.PlexUser{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "friend"}}
	active.Status.State, active.Status.ID, active.Status.Username = catalogv1.PlexUserActive, friend, "friend"
	removed := &catalogv1.PlexUser{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "gone"}}
	removed.Status.State, removed.Status.ID = catalogv1.PlexUserRemoved, gone
	b := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(append(objs, sharingObj, active, removed)...).
		WithStatusSubresource(sharingObj, active, removed)
	for _, kind := range []client.Object{&catalogv1.Movie{}, &catalogv1.Series{}} {
		k := "Movie"
		if _, ok := kind.(*catalogv1.Series); ok {
			k = "Series"
		}
		b = b.WithIndex(kind, lookup.External, lookup.Extractor(k, lookup.External))
	}
	bus := membus.New(clockwork.NewFakeClockAt(now))
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	rec := &recorder{}
	ext, dis := bus.KV(events.BucketMetadataExtended), bus.KV(events.BucketRecommendDismissed)
	return &controller.Pass{
		Plex: p, Reader: b.Build(), Namespace: ns, Extended: ext, Dismissed: dis, Picks: bus.KV(events.BucketRecommend), Bus: rec,
		Every: 24 * time.Hour, Clock: func() time.Time { return now },
	}, rec, ext, dis
}

func putDoc(t *testing.T, kv events.KV, kind commonv1.MediaKind, uid types.UID, similar ...extended.Similar) {
	t.Helper()
	b, err := extended.Encode(extended.Doc{Similar: similar})
	require.NoError(t, err)
	_, err = kv.Put(t.Context(), extended.Key(kind, uid), b)
	require.NoError(t, err)
}

func decode(t *testing.T, p published) recommend.Task {
	t.Helper()
	var task schema.RecommendTask
	require.NoError(t, schema.Decode(p.env.Schema, p.env.Data, &task))
	return task.Task
}

func TestAPassHandsEachPersonTheTitlesTheirWatchingRecommends(t *testing.T) {
	p := &plex{
		views: []sharing.View{
			{Account: 1, RatingKey: "10", Type: "movie", ViewedAt: at(3)},
			{Account: 1, RatingKey: "21", ShowKey: "20", Type: "episode", ViewedAt: at(1)},
			{Account: friend, RatingKey: "22", ShowKey: "20", Type: "episode", ViewedAt: at(5)},
			{Account: friend, RatingKey: "10", Type: "movie", ViewedAt: at(6)},
			{Account: friend, RatingKey: "40", Type: "movie", ViewedAt: at(7)},
			{Account: gone, RatingKey: "10", Type: "movie", ViewedAt: at(2)},
			{Account: 1, RatingKey: "30", Type: "movie", ViewedAt: at(400)},
		},
		items: map[string]sharing.Item{
			"10": {RatingKey: "10", Type: "movie", Title: "Arrival", Year: 2016, Guids: map[string]string{"tmdb": "329865", "imdb": "tt2543164"}},
			"20": {RatingKey: "20", Type: "show", Title: "Severance", Year: 2022, Guids: map[string]string{"tvdb": "371980"}},
			"40": {RatingKey: "40", Type: "movie", Title: "Annihilation", Year: 2018, Guids: map[string]string{"tmdb": "300668"}},
		},
	}
	pass, rec, ext, _ := setup(t, p,
		movie("arrival", "u-arrival", 329865),
		movie("annihilation", "u-annihilation", 300668),
		series("severance", "u-severance", 371980, "95396"),
	)
	putDoc(t, ext, commonv1.MediaKindMovie, "u-arrival",
		extended.Similar{Title: "Interstellar", Year: 2014, TmdbID: 157336, Poster: "https://image.tmdb.org/t/p/w500/i.jpg"},
		extended.Similar{Title: "Annihilation", Year: 2018, TmdbID: 300668})
	putDoc(t, ext, commonv1.MediaKindSeries, "u-severance",
		extended.Similar{Title: "Dark", Year: 2017, TmdbID: 70523})

	require.NoError(t, pass.Once(t.Context()))
	require.Len(t, rec.got, 2, "the owner and the Active friend; never the removed user")
	assert.ElementsMatch(t, []string{"10", "20", "40"}, p.asked, "an episode is asked for by its show, a year-old view not at all")

	byAccount := map[int64]recommend.Task{}
	for _, g := range rec.got {
		task := decode(t, g)
		byAccount[task.Account] = task
		assert.Equal(t, events.WorkRecommendSubject(recommend.AccountKey(task.Account)), g.subject)
		inputs := task.Inputs
		task.Inputs = ""
		assert.Equal(t, recommend.Digest(task), inputs, "the task names its inputs")
		assert.Equal(t, "recommend:"+recommend.AccountKey(task.Account)+":"+inputs[:16], g.env.ID, "one task per person's inputs")
	}
	mine := byAccount[owner]
	assert.Equal(t, "owner", mine.Username)
	titles := func(cs []recommend.Candidate) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Title)
		}
		return out
	}
	assert.Equal(t, []string{"Interstellar", "Annihilation", "Dark"}, titles(mine.Candidates))
	assert.Equal(t, "https://image.tmdb.org/t/p/w500/i.jpg", mine.Candidates[0].Poster, "a candidate carries its document's poster")
	assert.Equal(t, []string{"Arrival (2016)"}, mine.Candidates[0].Because)
	assert.False(t, mine.Candidates[0].InLibrary)
	assert.True(t, mine.Candidates[1].InLibrary, "Annihilation is in the library, and the owner has not watched it")
	require.Len(t, mine.Recent, 2)
	assert.Equal(t, "Severance", mine.Recent[0].Title, "most recent first")
	assert.Equal(t, int64(95396), mine.Recent[0].TmdbID, "a series' TMDB id from its metadata")

	theirs := byAccount[friend]
	assert.Equal(t, []string{"Interstellar", "Dark"}, titles(theirs.Candidates),
		"the friend watched Annihilation, though it has no extended document yet")
	assert.Len(t, theirs.Recent, 3)
}

func TestAPassLeavesOutWhatAPersonDismissed(t *testing.T) {
	p := &plex{
		views: []sharing.View{{Account: 1, RatingKey: "10", Type: "movie", ViewedAt: at(3)}},
		items: map[string]sharing.Item{
			"10": {RatingKey: "10", Type: "movie", Title: "Arrival", Year: 2016, Guids: map[string]string{"tmdb": "329865"}},
		},
	}
	pass, rec, ext, dis := setup(t, p, movie("arrival", "u-arrival", 329865))
	putDoc(t, ext, commonv1.MediaKindMovie, "u-arrival",
		extended.Similar{Title: "Interstellar", Year: 2014, TmdbID: 157336},
		extended.Similar{Title: "Contact", Year: 1997, TmdbID: 686})
	d := recommend.Dismissed{}
	d.Add(recommend.Key(recommend.KindMovie, 157336))
	b, err := json.Marshal(d)
	require.NoError(t, err)
	_, err = dis.Put(t.Context(), recommend.AccountKey(owner), b)
	require.NoError(t, err)

	require.NoError(t, pass.Once(t.Context()))
	require.Len(t, rec.got, 1)
	task := decode(t, rec.got[0])
	require.Len(t, task.Candidates, 1)
	assert.Equal(t, "Contact", task.Candidates[0].Title)
}

func TestAPassWithNothingToRecommendPublishesNothing(t *testing.T) {
	p := &plex{
		views: []sharing.View{{Account: 1, RatingKey: "10", Type: "movie", ViewedAt: at(3)}},
		items: map[string]sharing.Item{
			"10": {RatingKey: "10", Type: "movie", Title: "Not in the library", Guids: map[string]string{"tmdb": "1"}},
		},
	}
	pass, rec, _, _ := setup(t, p)
	require.NoError(t, pass.Once(t.Context()))
	assert.Empty(t, rec.got)
}

// A person whose last picks the model ranked from the same inputs, within
// recommend.MaxAge, is not ranked again; one whose picks fell back, are old,
// or were built from something else is (owner, 2026-12-16: "skip unchanged
// history for person").
func TestAPassSkipsAPersonWhoseRankedPicksStillStand(t *testing.T) {
	p := &plex{
		views: []sharing.View{
			{Account: 1, RatingKey: "10", Type: "movie", ViewedAt: at(3)},
			{Account: friend, RatingKey: "10", Type: "movie", ViewedAt: at(6)},
		},
		items: map[string]sharing.Item{
			"10": {RatingKey: "10", Type: "movie", Title: "Arrival", Year: 2016, Guids: map[string]string{"tmdb": "329865"}},
		},
	}
	pass, rec, ext, _ := setup(t, p, movie("arrival", "u-arrival", 329865))
	putDoc(t, ext, commonv1.MediaKindMovie, "u-arrival", extended.Similar{Title: "Interstellar", Year: 2014, TmdbID: 157336})

	require.NoError(t, pass.Once(t.Context()))
	require.Len(t, rec.got, 2)
	tasks := map[int64]recommend.Task{}
	for _, g := range rec.got {
		task := decode(t, g)
		tasks[task.Account] = task
	}
	put := func(account int64, picks recommend.Picks) {
		t.Helper()
		b, err := json.Marshal(picks)
		require.NoError(t, err)
		_, err = pass.Picks.Put(t.Context(), recommend.AccountKey(account), b)
		require.NoError(t, err)
	}
	accounts := func() []int64 {
		var out []int64
		for _, g := range rec.got {
			out = append(out, decode(t, g).Account)
		}
		return out
	}

	put(owner, recommend.Picks{Account: owner, BuiltAt: now.Add(-time.Hour), Model: "m", Inputs: tasks[owner].Inputs})
	put(friend, recommend.Picks{Account: friend, BuiltAt: now.Add(-time.Hour), Inputs: tasks[friend].Inputs})
	rec.got = nil
	require.NoError(t, pass.Once(t.Context()))
	assert.Equal(t, []int64{friend}, accounts(), "the owner's ranked picks stand; the friend's fallback is ranked again")

	put(owner, recommend.Picks{Account: owner, BuiltAt: now.Add(-recommend.MaxAge), Model: "m", Inputs: tasks[owner].Inputs})
	rec.got = nil
	require.NoError(t, pass.Once(t.Context()))
	assert.ElementsMatch(t, []int64{owner, friend}, accounts(), "picks MaxAge old are ranked again")

	put(owner, recommend.Picks{Account: owner, BuiltAt: now.Add(-time.Hour), Model: "m", Inputs: tasks[owner].Inputs})
	rec.got = nil
	require.NoError(t, pass.Once(t.Context()))
	assert.Equal(t, []int64{friend}, accounts(), "nothing new: the owner's picks still stand")

	putDoc(t, ext, commonv1.MediaKindMovie, "u-arrival",
		extended.Similar{Title: "Interstellar", Year: 2014, TmdbID: 157336},
		extended.Similar{Title: "Contact", Year: 1997, TmdbID: 686})
	rec.got = nil
	require.NoError(t, pass.Once(t.Context()))
	assert.ElementsMatch(t, []int64{owner, friend}, accounts(), "a new candidate changes the owner's inputs")
}
