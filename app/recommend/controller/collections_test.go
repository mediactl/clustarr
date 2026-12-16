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
	"strconv"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// sections answers each guid's section.
type sections struct{ by map[string]string }

func (s *sections) Section(_ context.Context, guid string) (string, error) { return s.by[guid], nil }

type published struct {
	subject string
	env     *events.Envelope
}

type recorder struct{ got []published }

func (r *recorder) Publish(_ context.Context, subject string, e *events.Envelope, _ ...events.PublishOption) (events.Receipt, error) {
	r.got = append(r.got, published{subject, e})
	return events.Receipt{}, nil
}

func decode(t *testing.T, p published) recommend.Task {
	t.Helper()
	var task schema.RecommendTask
	require.NoError(t, schema.Decode(p.env.Schema, p.env.Data, &task))
	return task.Task
}

func ownedMovie(name string, tmdb int64, plexID string) *catalogv1.Movie {
	m := movie(name, types.UID("u-"+name), tmdb)
	m.Status.Metadata = &catalogv1.MovieMetadata{ExternalIDs: map[string]string{"tmdb": strconv.FormatInt(tmdb, 10), "plex": plexID}}
	return m
}

func recommended(name string, uid types.UID, prompt string) *catalogv1.PlexCollection {
	return &catalogv1.PlexCollection{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid},
		Spec: catalogv1.PlexCollectionSpec{
			Library: "Movies", Title: "Weeknight", ItemType: catalogv1.PlexItemMovie,
			Recommended: &catalogv1.PlexRecommended{Prompt: prompt, Limit: 5},
		},
	}
}

type fixture struct {
	keeper *controller.Collections
	client client.Client
	rec    *recorder
	clock  *clockwork.FakeClock
}

func newKeeper(t *testing.T, objs ...client.Object) fixture {
	t.Helper()
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	c := withIndexes(fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)).Build()
	clock := clockwork.NewFakeClockAt(now)
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	hist := bus.KV(events.BucketRecommendHistory)
	b, err := json.Marshal(recommend.History{
		Account: owner, Username: "owner", Owner: true, BuiltAt: now,
		Recent: []recommend.Watched{{Kind: recommend.KindMovie, Title: "Arrival", Year: 2016, TmdbID: 329865, ViewedAt: now}},
		Candidates: []recommend.Candidate{
			{Kind: recommend.KindMovie, Title: "Interstellar", TmdbID: 157336, Score: 900},
			{Kind: recommend.KindMovie, Title: "Contact", TmdbID: 686, InLibrary: true, Score: 800},
			{Kind: recommend.KindMovie, Title: "Gravity", TmdbID: 49047, InLibrary: true, Score: 700},
			{Kind: recommend.KindMovie, Title: "Moon", TmdbID: 17431, InLibrary: true, Score: 600},
			{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523, InLibrary: true, Score: 500},
		},
	})
	require.NoError(t, err)
	_, err = hist.Put(t.Context(), recommend.AccountKey(owner), b)
	require.NoError(t, err)
	rec := &recorder{}
	plex := &sections{by: map[string]string{
		"plex://movie/p-contact": "Movies", "plex://movie/p-moon": "Movies", "plex://movie/p-gravity": "Kids",
	}}
	return fixture{
		keeper: &controller.Collections{
			Client: c, Namespace: ns, History: hist, Picks: bus.KV(events.BucketRecommend), Bus: rec,
			Placer: &collection.Placer{Plex: plex}, Clock: clock.Now,
		},
		client: c, rec: rec, clock: clock,
	}
}

func (f fixture) answer(t *testing.T, uid string, inputs string, names ...string) {
	t.Helper()
	picks := recommend.Picks{Collection: uid, BuiltAt: f.clock.Now(), Model: "m", Inputs: inputs}
	ids := map[string]int64{"Contact": 686, "Moon": 17431, "Gravity": 49047}
	for i, n := range names {
		picks.Picks = append(picks.Picks, recommend.Pick{Kind: recommend.KindMovie, Title: n, TmdbID: ids[n], Rank: i + 1})
	}
	b, err := json.Marshal(picks)
	require.NoError(t, err)
	_, err = f.keeper.Picks.Put(t.Context(), uid, b)
	require.NoError(t, err)
}

// edit changes the collection as whoever declared it would. The fake
// client keeps an apply as a typed object, which clears the spec's
// non-omitempty fields the keeper never sent (library, itemType); a real
// server keeps them (TestTheKeeperAppliesOnlyTheMembers), so they are put
// back first.
func (f fixture) edit(t *testing.T, name string, change func(*catalogv1.PlexCollection)) {
	t.Helper()
	var pc catalogv1.PlexCollection
	require.NoError(t, f.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &pc))
	pc.Spec.Library, pc.Spec.ItemType = "Movies", catalogv1.PlexItemMovie
	change(&pc)
	require.NoError(t, f.client.Update(t.Context(), &pc))
}

func (f fixture) members(t *testing.T, name string) []string {
	t.Helper()
	var pc catalogv1.PlexCollection
	require.NoError(t, f.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &pc))
	if pc.Spec.Members == nil {
		return nil
	}
	var out []string
	for _, m := range pc.Spec.Members.Items {
		out = append(out, m.Kind+"/"+m.Name)
	}
	return out
}

func TestARecommendedCollectionIsAskedOfItsLibrarysCandidatesAndTakesTheAnswerAsMembers(t *testing.T) {
	f := newKeeper(t,
		recommended("weeknight", "u-weeknight", "something hopeful"),
		ownedMovie("contact", 686, "p-contact"), ownedMovie("moon", 17431, "p-moon"), ownedMovie("gravity", 49047, "p-gravity"),
	)
	require.NoError(t, f.keeper.Once(t.Context()))
	require.Len(t, f.rec.got, 1)
	task := decode(t, f.rec.got[0])
	assert.Equal(t, events.WorkRecommendSubject("u-weeknight"), f.rec.got[0].subject)
	assert.Equal(t, "u-weeknight", task.Collection)
	assert.Equal(t, "something hopeful", task.Ask.Prompt)
	assert.True(t, task.Ask.InLibrary)
	var titles []string
	for _, c := range task.Ask.Candidates {
		titles = append(titles, c.Title)
	}
	assert.Equal(t, []string{"Contact", "Moon"}, titles,
		"the owner's movies in the library, in its section: not Interstellar (not held), Gravity (Kids) or Dark (a series)")
	assert.Equal(t, recommend.Digest(task.Ask, "", ""), task.Inputs)
	assert.Equal(t, "recommend:u-weeknight:"+task.Inputs[:16], f.rec.got[0].env.ID)
	assert.Nil(t, f.members(t, "weeknight"), "no answer yet")

	f.rec.got = nil
	require.NoError(t, f.keeper.Once(t.Context()))
	assert.Empty(t, f.rec.got, "the same question is not asked again while the agent works on it")

	f.answer(t, "u-weeknight", task.Inputs, "Moon", "Contact")
	f.clock.Advance(2 * time.Hour)
	require.NoError(t, f.keeper.Once(t.Context()))
	assert.Empty(t, f.rec.got, "the answer stands")
	assert.Equal(t, []string{"Movie/moon", "Movie/contact"}, f.members(t, "weeknight"), "the model's order")

	f.edit(t, "weeknight", func(pc *catalogv1.PlexCollection) { pc.Spec.Recommended.Prompt = "something grim" })
	require.NoError(t, f.keeper.Once(t.Context()))
	require.Len(t, f.rec.got, 1, "a new prompt is a new question")
	assert.Equal(t, "something grim", decode(t, f.rec.got[0]).Ask.Prompt)
	assert.Equal(t, []string{"Movie/moon", "Movie/contact"}, f.members(t, "weeknight"), "the last answer holds meanwhile")

	require.NoError(t, f.client.Delete(t.Context(), recommended("weeknight", "u-weeknight", "")))
	require.NoError(t, f.keeper.Once(t.Context()))
	_, err := f.keeper.Picks.Get(t.Context(), "u-weeknight")
	assert.ErrorIs(t, err, events.ErrKeyNotFound, "a collection's picks go with it")
}

func TestARecommendedCollectionWhosePeopleHaveNoCandidatesAsksNothingAndHoldsNothing(t *testing.T) {
	f := newKeeper(t, recommended("kids", "u-kids", ""), ownedMovie("contact", 686, "p-contact"))
	require.NoError(t, f.keeper.Once(t.Context()))
	require.Len(t, f.rec.got, 1)
	f.answer(t, "u-kids", decode(t, f.rec.got[0]).Inputs, "Contact")
	require.NoError(t, f.keeper.Once(t.Context()))
	require.Equal(t, []string{"Movie/contact"}, f.members(t, "kids"))

	f.edit(t, "kids", func(pc *catalogv1.PlexCollection) { pc.Spec.Recommended.Users = []string{"nobody"} })
	f.rec.got = nil
	require.NoError(t, f.keeper.Once(t.Context()))
	assert.Empty(t, f.rec.got, "nothing to choose from, nothing asked")
	assert.Nil(t, f.members(t, "kids"), "the old answer's members are released")
}

// The keeper's apply names the members alone, so a server keeps whatever
// else the collection's declaration says, under its own manager.
func TestTheKeeperAppliesOnlyTheMembers(t *testing.T) {
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	var sent []byte
	c := interceptor.NewClient(withIndexes(fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		recommended("weeknight", "u-weeknight", ""), ownedMovie("contact", 686, "p-contact"))).Build(),
		interceptor.Funcs{Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			sent, err = json.Marshal(obj)
			require.NoError(t, err)
			return c.Apply(ctx, obj, opts...)
		}})
	f := newKeeper(t)
	f.keeper.Client = c
	require.NoError(t, f.keeper.Once(t.Context()))
	f.answer(t, "u-weeknight", decode(t, f.rec.got[0]).Inputs, "Contact")
	require.NoError(t, f.keeper.Once(t.Context()))
	assert.JSONEq(t, `{"kind":"PlexCollection","apiVersion":"catalog.clustarr.io/v1alpha1",`+
		`"metadata":{"name":"weeknight","namespace":"clustarr-system"},"spec":{"members":{"items":[{"kind":"Movie","name":"contact"}]}}}`, string(sent))
}
