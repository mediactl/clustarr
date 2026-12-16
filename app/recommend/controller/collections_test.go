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
	"errors"
	"strconv"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// sections answers each guid's section; err fails every lookup.
type sections struct {
	by  map[string]string
	err error
}

func (s *sections) Section(_ context.Context, guid string) (string, error) {
	return s.by[guid], s.err
}

func ownedMovie(name string, tmdb int64, plexID string) *catalogv1.Movie {
	m := movie(name, types.UID("u-"+name), tmdb)
	m.Status.Metadata = &catalogv1.MovieMetadata{ExternalIDs: map[string]string{"tmdb": strconv.FormatInt(tmdb, 10), "plex": plexID}}
	return m
}

func ownedSeries(name string, tvdb, tmdb int64, plexID string) *catalogv1.Series {
	s := series(name, types.UID("u-"+name), tvdb, strconv.FormatInt(tmdb, 10))
	s.Status.Metadata.ExternalIDs["plex"] = plexID
	return s
}

func keeper(t *testing.T, plex collection.Sections, objs ...client.Object) (*controller.Collections, client.Client, events.KV) {
	t.Helper()
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)
	b = b.WithIndex(&catalogv1.Movie{}, lookup.External, lookup.Extractor("Movie", lookup.External))
	b = b.WithIndex(&catalogv1.Series{}, lookup.External, lookup.Extractor("Series", lookup.External))
	c := b.Build()
	bus := membus.New(clockwork.NewFakeClockAt(now))
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	return &controller.Collections{
		Client: c, Namespace: ns, Picks: bus.KV(events.BucketRecommend), Dismissed: bus.KV(events.BucketRecommendDismissed),
		Placer: &collection.Placer{Plex: plex}, Visibility: catalogv1.PlexVisibility{LibraryRecommended: true},
	}, c, bus.KV(events.BucketRecommendDismissed)
}

func entry(t *testing.T, p recommend.Picks) events.Entry {
	t.Helper()
	b, err := json.Marshal(p)
	require.NoError(t, err)
	return events.Entry{Bucket: events.BucketRecommend, Key: recommend.AccountKey(p.Account), Value: b}
}

func collections(t *testing.T, c client.Client) map[string]catalogv1.PlexCollection {
	t.Helper()
	var l catalogv1.PlexCollectionList
	require.NoError(t, c.List(t.Context(), &l, client.InNamespace(ns)))
	out := map[string]catalogv1.PlexCollection{}
	for _, pc := range l.Items {
		out[pc.Spec.Library+"/"+string(pc.Spec.ItemType)+"/"+pc.Labels[controller.LabelAccount]] = pc
	}
	return out
}

func members(pc catalogv1.PlexCollection) []string {
	var out []string
	for _, m := range pc.Spec.Members.Items {
		out = append(out, m.Kind+"/"+m.Name)
	}
	return out
}

func TestEachPersonsPicksFromTheLibraryAreTheirCollectionInEachSection(t *testing.T) {
	plex := &sections{by: map[string]string{
		"plex://movie/5d7768ba96b655001fdc0408": "Movies",
		"plex://movie/5d776825880197001ec90e1c": "Movies",
		"plex://show/5d9c086c46115600200aa2fe":  "TV Shows",
		"plex://show/5d9c08544eefaa001f5daa45":  "Anime",
	}}
	other := &catalogv1.PlexCollection{}
	other.Namespace, other.Name = ns, "someone-elses"
	other.Labels = map[string]string{clustarrv1.LabelOrigin: clustarrv1.OriginRecommend, controller.LabelAccount: "77"}
	k, c, dis := keeper(t, plex,
		ownedMovie("contact-1997", 686, "5d7768ba96b655001fdc0408"),
		ownedMovie("arrival-2016", 329865, "5d776825880197001ec90e1c"),
		ownedMovie("no-plex-id", 999, ""),
		ownedSeries("dark", 334824, 70523, "5d9c086c46115600200aa2fe"),
		ownedSeries("frieren", 424536, 209867, "5d9c08544eefaa001f5daa45"),
		other,
	)
	d := recommend.Dismissed{}
	d.Add(recommend.Key(recommend.KindMovie, 329865))
	b, err := json.Marshal(d)
	require.NoError(t, err)
	_, err = dis.Put(t.Context(), recommend.AccountKey(owner), b)
	require.NoError(t, err)

	picks := recommend.Picks{Account: owner, Username: "appkins", Picks: []recommend.Pick{
		{Kind: recommend.KindMovie, Title: "Dune", TmdbID: 438631, Rank: 1},
		{Kind: recommend.KindMovie, Title: "Contact", TmdbID: 686, InLibrary: true, Rank: 1},
		{Kind: recommend.KindMovie, Title: "Arrival", TmdbID: 329865, InLibrary: true, Rank: 2},
		{Kind: recommend.KindMovie, Title: "Not in Plex", TmdbID: 999, InLibrary: true, Rank: 3},
		{Kind: recommend.KindMovie, Title: "Gone since", TmdbID: 12, InLibrary: true, Rank: 4},
		{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523, InLibrary: true, Rank: 1},
		{Kind: recommend.KindSeries, Title: "Frieren", TmdbID: 209867, InLibrary: true, Rank: 2},
	}}
	require.NoError(t, k.Keep(t.Context(), entry(t, picks)))

	got := collections(t, c)
	require.Len(t, got, 4, "a movie collection, one in each show section, and someone else's")
	mine := got["Movies/movie/13371337"]
	assert.Equal(t, []string{"Movie/contact-1997"}, members(mine),
		"never a title the library lacks, one they dismissed, one Plex does not hold or one gone from the library")
	assert.Equal(t, "Recommended for appkins", mine.Spec.Title)
	assert.Equal(t, clustarrv1.OriginRecommend, mine.Labels[clustarrv1.LabelOrigin])
	require.NotNil(t, mine.Spec.Visibility)
	assert.True(t, mine.Spec.Visibility.LibraryRecommended)
	assert.False(t, mine.Spec.Visibility.Home)
	assert.Equal(t, []string{"Series/dark"}, members(got["TV Shows/show/13371337"]))
	assert.Equal(t, []string{"Series/frieren"}, members(got["Anime/show/13371337"]))

	picks.Picks = picks.Picks[:2]
	require.NoError(t, k.Keep(t.Context(), entry(t, picks)))
	got = collections(t, c)
	require.Len(t, got, 2, "the show collections their picks no longer fill are deleted")
	assert.Contains(t, got, "Movies/movie/13371337")
	assert.Contains(t, got, "/"+"/77", "another person's collection is theirs")
}

func TestAPlexOutageDeletesNoCollection(t *testing.T) {
	plex := &sections{by: map[string]string{"plex://movie/5d7768ba96b655001fdc0408": "Movies"}}
	k, c, _ := keeper(t, plex, ownedMovie("contact-1997", 686, "5d7768ba96b655001fdc0408"))
	picks := recommend.Picks{Account: owner, Username: "appkins", Picks: []recommend.Pick{
		{Kind: recommend.KindMovie, Title: "Contact", TmdbID: 686, InLibrary: true, Rank: 1},
	}}
	require.NoError(t, k.Keep(t.Context(), entry(t, picks)))
	require.Len(t, collections(t, c), 1)

	plex.err = errors.New("plex: 503")
	k.Placer = &collection.Placer{Plex: plex} // nothing remembered
	require.Error(t, k.Keep(t.Context(), entry(t, picks)))
	assert.Len(t, collections(t, c), 1)
}
