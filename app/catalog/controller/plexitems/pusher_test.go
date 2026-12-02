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

package plexitems_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	push "github.com/mediactl/clustarr/app/catalog/controller/plexitems"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plexitems"
)

const ns = "media"

func rating(source catalogv1.RatingSource, centis int32) catalogv1.Rating {
	return catalogv1.Rating{Source: source, ValueCentis: centis, Votes: 1000}
}

func movie(name, plexID string, ratings ...catalogv1.Rating) *catalogv1.Movie {
	m := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID("uid-" + name)}}
	m.Status.Metadata = &catalogv1.MovieMetadata{Ratings: ratings}
	if plexID != "" {
		m.Status.Metadata.ExternalIDs = map[string]string{"plex": plexID}
	}
	return m
}

func series(name string, ratings ...catalogv1.Rating) *catalogv1.Series {
	s := &catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID("uid-" + name)}}
	s.Status.Metadata = &catalogv1.SeriesMetadata{Ratings: ratings}
	return s
}

func doc(t *testing.T, it plexitems.Item) string {
	t.Helper()
	b, err := json.Marshal(it)
	require.NoError(t, err)
	return string(b)
}

// An item's two sortable ratings are picked from its ratings by source:
// the critics' is Rotten Tomatoes' Tomatometer, the audience's IMDb's,
// else TMDB's, else Rotten Tomatoes' audience score, each to a tenth of a
// point out of ten, half up. Both are always told, none as null, so a
// rating clustarr no longer has is taken off Plex's row.
func TestAnItemsSortableRatingsArePickedBySource(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ratings []catalogv1.Rating
		want    string
	}{
		{"none", nil, `"rating":null,"audienceRating":null`},
		{"all four: IMDb is the audience's", []catalogv1.Rating{
			rating(catalogv1.RatingSourceTMDB, 790), rating(catalogv1.RatingSourceRTAudience, 9400),
			rating(catalogv1.RatingSourceIMDb, 830), rating(catalogv1.RatingSourceRTCritic, 8700),
			rating(catalogv1.RatingSourceMetacritic, 7600),
		}, `"rating":8.7,"audienceRating":8.3`},
		{"no IMDb: TMDB's", []catalogv1.Rating{rating(catalogv1.RatingSourceTMDB, 790), rating(catalogv1.RatingSourceRTAudience, 9400)},
			`"rating":null,"audienceRating":7.9`},
		{"neither: Rotten Tomatoes' audience score", []catalogv1.Rating{rating(catalogv1.RatingSourceRTAudience, 9400), rating(catalogv1.RatingSourceLetterboxd, 820)},
			`"rating":null,"audienceRating":9.4`},
		{"rounded to a tenth, half up", []catalogv1.Rating{rating(catalogv1.RatingSourceIMDb, 745), rating(catalogv1.RatingSourceRTCritic, 8650)},
			`"rating":8.7,"audienceRating":7.5`},
		{"a perfect score keeps its decimal", []catalogv1.Rating{rating(catalogv1.RatingSourceIMDb, 1000), rating(catalogv1.RatingSourceRTCritic, 10000)},
			`"rating":10.0,"audienceRating":10.0`},
		{"a source the item was never rated by is none", []catalogv1.Rating{rating(catalogv1.RatingSourceIMDb, 0), rating(catalogv1.RatingSourceTrakt, 800)},
			`"rating":null,"audienceRating":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.JSONEq(t, `{"ratingKey":"uid-heat","type":"movie","guids":["tv.plex.agents.custom.clustarr.movies://movie/uid-heat"],`+tc.want+`}`,
				doc(t, push.MovieItem(movie("heat", "", tc.ratings...))))
		})
	}
}

// A document names every guid a Plex row of the item may carry: plex://
// once the item records a well-formed Plex id, which is what the provider
// answers for it then, and the provider's own form, which a row holds
// until then. An item with no metadata yet is told too, as unrated.
func TestADocumentNamesTheGuidsARowMayCarry(t *testing.T) {
	id := "5d776825880197001ec9038f"
	assert.Equal(t, []string{"plex://movie/" + id, "tv.plex.agents.custom.clustarr.movies://movie/uid-heat"},
		push.MovieItem(movie("heat", id)).GUIDs)
	assert.Equal(t, []string{"tv.plex.agents.custom.clustarr.movies://movie/uid-heat"},
		push.MovieItem(movie("heat", "not-a-plex-id")).GUIDs, "an id that is not Plex's is not a guid Plex stored")
	s := push.SeriesItem(series("show"))
	assert.Equal(t, "show", s.Type)
	assert.Equal(t, []string{"tv.plex.agents.custom.clustarr.tv://show/uid-show"}, s.GUIDs)

	bare := push.MovieItem(&catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "new", UID: "uid-new"}})
	assert.JSONEq(t, `{"ratingKey":"uid-new","type":"movie","guids":["tv.plex.agents.custom.clustarr.movies://movie/uid-new"],"rating":null,"audienceRating":null}`, doc(t, bare))
}

// put is one request the receiver was sent.
type put struct {
	items   []string // ratingKeys
	forget  []string
	replace bool
}

// receiver stands in for cluster-plex: it keeps a revision as the store
// does and records what it was sent.
type receiver struct {
	puts     []put
	revision int64
	err      error
}

func (r *receiver) Put(_ context.Context, items []plexitems.Item, forget []string, replace bool) (plexitems.Result, error) {
	p := put{forget: forget, replace: replace}
	for _, it := range items {
		p.items = append(p.items, it.RatingKey)
	}
	r.puts = append(r.puts, p)
	if r.err != nil {
		return plexitems.Result{}, r.err
	}
	res := plexitems.Result{Previous: r.revision}
	r.revision++
	res.Revision = r.revision
	return res, nil
}

func pusher(t *testing.T, r *receiver, objs ...client.Object) (*push.Pusher, client.Client, *time.Time) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, k8s.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithStatusSubresource(&catalogv1.Movie{}, &catalogv1.Series{}).Build()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	return &push.Pusher{Reader: c, Namespace: ns, Receiver: r, Now: func() time.Time { return now }}, c, &now
}

func tell(t *testing.T, p *push.Pusher, kind, name string, it *plexitems.Item) time.Duration {
	t.Helper()
	wait, err := p.Tell(context.Background(), kind, name, it)
	require.NoError(t, err)
	return wait
}

func item(m *catalogv1.Movie) *plexitems.Item {
	it := push.MovieItem(m)
	return &it
}

// A manager that starts knows nothing of what Plex holds, so the first
// item it is asked about tells everything with a replace. After that an
// item is told only when its document moved, and a deleted one is
// forgotten: the work is the change's, never the library's.
func TestEverythingIsToldOnceThenOnlyWhatChanged(t *testing.T) {
	heat := movie("heat", "", rating(catalogv1.RatingSourceIMDb, 830))
	ronin := movie("ronin", "")
	r := &receiver{}
	p, _, _ := pusher(t, r, heat, ronin, series("show"))

	tell(t, p, push.KindMovie, "heat", item(heat))
	require.Equal(t, []put{{items: []string{"uid-heat", "uid-ronin", "uid-show"}, replace: true}}, r.puts)

	// The rest of the start's reconciles find their documents told.
	tell(t, p, push.KindMovie, "ronin", item(ronin))
	show := push.SeriesItem(series("show"))
	tell(t, p, push.KindSeries, "show", &show)
	tell(t, p, push.KindMovie, "heat", item(heat))
	require.Len(t, r.puts, 1, "nothing changed: nothing is sent")

	// A status write that moves nothing Plex is told (a vote count).
	heat.Status.Metadata.Ratings[0].Votes = 2000
	tell(t, p, push.KindMovie, "heat", item(heat))
	require.Len(t, r.puts, 1)

	heat.Status.Metadata.Ratings[0].ValueCentis = 840
	tell(t, p, push.KindMovie, "heat", item(heat))
	require.Equal(t, put{items: []string{"uid-heat"}}, r.puts[1])

	// Gone: forgotten by the ratingKey it was told under.
	tell(t, p, push.KindMovie, "ronin", nil)
	require.Equal(t, put{forget: []string{"uid-ronin"}}, r.puts[2])
	tell(t, p, push.KindMovie, "ronin", nil)
	tell(t, p, push.KindMovie, "never-told", nil)
	require.Len(t, r.puts, 3, "an item the receiver was never told of is not forgotten twice")
}

// The receiver's store not being what this process left -- its database
// restored, another pusher on the source -- shows as an answer whose
// previous revision is not the one last answered. Everything is told
// again, at once.
func TestAStoreThatIsNotWhatWasLeftIsToldEverythingAgain(t *testing.T) {
	heat := movie("heat", "", rating(catalogv1.RatingSourceIMDb, 830))
	r := &receiver{}
	p, _, _ := pusher(t, r, heat, movie("ronin", ""))
	tell(t, p, push.KindMovie, "heat", item(heat))
	require.Len(t, r.puts, 1)

	r.revision = 0 // restored to before the sync
	heat.Status.Metadata.Ratings[0].ValueCentis = 840
	tell(t, p, push.KindMovie, "heat", item(heat))
	require.Len(t, r.puts, 3)
	require.Equal(t, put{items: []string{"uid-heat"}}, r.puts[1])
	require.Equal(t, put{items: []string{"uid-heat", "uid-ronin"}, replace: true}, r.puts[2])

	// And then it is as left again.
	heat.Status.Metadata.Ratings[0].ValueCentis = 850
	tell(t, p, push.KindMovie, "heat", item(heat))
	require.Len(t, r.puts, 4)
}

// A start with the receiver down is one request per step of the backoff,
// not one per item: every item asked about meanwhile is told how long to
// wait, and the first asked once the wait is over tells everything.
func TestAFailedFullSyncIsWaitedOutNotRetriedPerItem(t *testing.T) {
	heat, ronin := movie("heat", ""), movie("ronin", "")
	r := &receiver{err: plexitems.ErrUnavailable}
	p, _, now := pusher(t, r, heat, ronin)

	require.Equal(t, 5*time.Second, tell(t, p, push.KindMovie, "heat", item(heat)))
	require.Equal(t, 5*time.Second, tell(t, p, push.KindMovie, "ronin", item(ronin)))
	require.Len(t, r.puts, 1, "the second item waits; it does not ask again")

	*now = now.Add(5 * time.Second)
	require.Equal(t, 10*time.Second, tell(t, p, push.KindMovie, "heat", item(heat)), "the wait doubles")
	require.Len(t, r.puts, 2)

	*now = now.Add(10 * time.Second)
	r.err = nil
	require.Zero(t, tell(t, p, push.KindMovie, "ronin", item(ronin)))
	require.Len(t, r.puts, 3)
	require.True(t, r.puts[2].replace)
	require.Zero(t, tell(t, p, push.KindMovie, "heat", item(heat)))
	require.Len(t, r.puts, 3)
}

// One item's push that fails is an error, which the controller retries on
// its backoff; the item is not taken as told.
func TestAFailedItemPushIsRetried(t *testing.T) {
	heat := movie("heat", "", rating(catalogv1.RatingSourceIMDb, 830))
	r := &receiver{}
	p, _, _ := pusher(t, r, heat)
	tell(t, p, push.KindMovie, "heat", item(heat))

	heat.Status.Metadata.Ratings[0].ValueCentis = 840
	r.err = errors.Join(plexitems.ErrUnavailable, errors.New("503"))
	_, err := p.Tell(context.Background(), push.KindMovie, "heat", item(heat))
	require.ErrorIs(t, err, plexitems.ErrUnavailable)
	r.err = nil
	tell(t, p, push.KindMovie, "heat", item(heat))
	require.Equal(t, put{items: []string{"uid-heat"}}, r.puts[len(r.puts)-1], "told on the retry")
}
