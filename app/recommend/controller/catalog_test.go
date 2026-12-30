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
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/metadata/extended"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
)

// catalogSections is Plex's answer to where a guid is held.
type catalogSections struct {
	by   map[string]string
	fail map[string]bool
}

func (s catalogSections) Section(_ context.Context, guid string) (string, error) {
	if s.fail[guid] {
		return "", errors.New("plex is down")
	}
	return s.by[guid], nil
}

// catalogKV counts what the pass writes.
type catalogKV struct {
	events.KV
	puts, deletes []string
}

func (k *catalogKV) Put(ctx context.Context, key string, val []byte) (uint64, error) {
	k.puts = append(k.puts, key)
	return k.KV.Put(ctx, key, val)
}

func (k *catalogKV) Delete(ctx context.Context, key string) error {
	k.deletes = append(k.deletes, key)
	return k.KV.Delete(ctx, key)
}

type catalogRig struct {
	*rig
	pass     *controller.Catalog
	cat      *catalogKV
	ext      events.KV
	sections catalogSections
}

// catalogNew is a catalog pass over the library the other tests use, its
// movies on the server and in Plex's Movies section, its series in TV Shows.
func catalogNew(t *testing.T) *catalogRig {
	t.Helper()
	r := newRig(t, library()...)
	var movies catalogv1.MovieList
	require.NoError(t, r.client.List(t.Context(), &movies))
	for i := range movies.Items {
		m := &movies.Items[i]
		m.Status.HasFile = true
		m.Status.AvailableAt = &metav1.Time{Time: at(40)}
		m.Status.Metadata.Genres = []string{"Science Fiction"}
		m.Status.Metadata.Keywords = []string{"first contact", "linguist"}
		m.Status.Metadata.RuntimeMinutes = 116
		m.Status.Metadata.Ratings = []catalogv1.Rating{{Source: catalogv1.RatingSourceTMDB, ValueCentis: 760, Votes: 9000}}
		require.NoError(t, r.client.Update(t.Context(), m))
	}
	var shows catalogv1.SeriesList
	require.NoError(t, r.client.List(t.Context(), &shows))
	for i := range shows.Items {
		s := &shows.Items[i]
		s.Status.EpisodeFileCount = 9
		s.Status.Metadata.Keywords = []string{"workplace", "memory"}
		s.Status.Seasons = []catalogv1.SeasonStatus{{Number: 0, EpisodeFileCount: 1}, {Number: 1, EpisodeFileCount: 9}}
		require.NoError(t, r.client.Update(t.Context(), s))
	}
	c := &catalogRig{
		rig: r, ext: r.bus.KV(events.BucketMetadataExtended),
		cat:      &catalogKV{KV: r.bus.KV(events.BucketRecommendCatalog)},
		sections: catalogSections{by: map[string]string{guidArrival: "Movies", guidAnnihilation: "Movies", guidSeverance: "TV Shows"}, fail: map[string]bool{}},
	}
	c.pass = &controller.Catalog{
		Reader: r.client, Namespace: ns, Extended: c.ext, Catalog: c.cat,
		Placer: &collection.Placer{Plex: c.sections, Clock: r.clock.Now}, Clock: r.clock.Now,
	}
	return c
}

func (c *catalogRig) titles(t *testing.T) map[string]recommend.Title {
	t.Helper()
	es, err := c.cat.Entries(t.Context())
	require.NoError(t, err)
	out := map[string]recommend.Title{}
	for _, e := range es {
		var ti recommend.Title
		require.NoError(t, json.Unmarshal(e.Value, &ti), e.Key)
		out[e.Key] = ti
	}
	return out
}

func TestTheCatalogPassWritesEachTitleAsTheAgentReadsIt(t *testing.T) {
	c := catalogNew(t)
	b, err := extended.Encode(extended.Doc{
		Director: []extended.Person{{Name: "Denis Villeneuve"}},
		Role:     []extended.Person{{Name: "Amy Adams"}, {Name: "Jeremy Renner"}},
		Similar:  []extended.Similar{{Title: "Contact", TmdbID: 686}, {Title: "No id"}},
	})
	require.NoError(t, err)
	_, err = c.ext.Put(t.Context(), extended.Key(commonv1.MediaKindMovie, "u-arrival"), b)
	require.NoError(t, err)

	require.NoError(t, c.pass.Once(t.Context()))
	got := c.titles(t)
	require.Len(t, got, 3)

	m := got["movie.329865"]
	assert.Equal(t, "m329865", m.ID)
	assert.Equal(t, "Arrival", m.Title)
	assert.EqualValues(t, 2016, m.Year)
	assert.True(t, m.OnServer)
	assert.Equal(t, "Movies", m.Section)
	assert.Equal(t, []string{"Science Fiction"}, m.Genres)
	assert.Equal(t, []string{"first contact", "linguist"}, m.Keywords, "the keywords are the largest share of what makes two titles alike")
	assert.InDelta(t, 7.6, m.Rating, 0.001)
	assert.Equal(t, []string{"Denis Villeneuve"}, m.Directors)
	assert.Equal(t, []string{"Amy Adams", "Jeremy Renner"}, m.Cast)
	assert.Equal(t, []string{"m686"}, m.Similar, "a similar title with no TMDB id is left out")
	assert.False(t, m.AddedAt.IsZero())

	s := got["series.95396"]
	assert.Equal(t, "s95396", s.ID)
	assert.EqualValues(t, 371980, s.TvdbID)
	assert.Equal(t, []string{"workplace", "memory"}, s.Keywords)
	assert.Equal(t, "TV Shows", s.Section)
	assert.True(t, s.OnServer)
	assert.EqualValues(t, 9, s.Episodes)
	assert.EqualValues(t, 1, s.Seasons, "specials are not a season")

	// The agent's own reader reads what the pass wrote.
	loader := &profile.Loader{Catalog: c.cat.KV}
	read, err := loader.Titles(t.Context(), r0(c))
	require.NoError(t, err)
	assert.Len(t, read, 3)
}

func r0(c *catalogRig) time.Time { return c.clock.Now() }

func catalogKey(name string) client.ObjectKey { return client.ObjectKey{Namespace: ns, Name: name} }

func TestTheCatalogPassWritesOnlyWhatChanged(t *testing.T) {
	c := catalogNew(t)
	require.NoError(t, c.pass.Once(t.Context()))
	assert.Len(t, c.cat.puts, 3)

	c.cat.puts = nil
	require.NoError(t, c.pass.Once(t.Context()))
	assert.Empty(t, c.cat.puts, "a pass that finds nothing new writes nothing")
	assert.Empty(t, c.cat.deletes)

	b, err := extended.Encode(extended.Doc{Director: []extended.Person{{Name: "Ridley Scott"}}})
	require.NoError(t, err)
	_, err = c.ext.Put(t.Context(), extended.Key(commonv1.MediaKindMovie, "u-annihilation"), b)
	require.NoError(t, err)
	require.NoError(t, c.pass.Once(t.Context()))
	assert.Equal(t, []string{"movie.300668"}, c.cat.puts, "one title changed, one write")
}

func TestTheCatalogPassDeletesWhatTheLibraryNoLongerHolds(t *testing.T) {
	c := catalogNew(t)
	require.NoError(t, c.pass.Once(t.Context()))
	var m catalogv1.Movie
	require.NoError(t, c.client.Get(t.Context(), catalogKey("annihilation"), &m))
	require.NoError(t, c.client.Delete(t.Context(), &m))

	require.NoError(t, c.pass.Once(t.Context()))
	assert.Equal(t, []string{"movie.300668"}, c.cat.deletes)
	assert.NotContains(t, c.titles(t), "movie.300668")
	assert.Len(t, c.titles(t), 2)
}

func TestAnEntryIsKeptWhileItsReadFailsAndNothingIsDeleted(t *testing.T) {
	c := catalogNew(t)
	require.NoError(t, c.pass.Once(t.Context()))
	var gone catalogv1.Movie
	require.NoError(t, c.client.Get(t.Context(), catalogKey("annihilation"), &gone))
	require.NoError(t, c.client.Delete(t.Context(), &gone))
	// Plex fails for another title the same pass.
	c.sections.fail[guidArrival] = true
	c.pass.Placer = &collection.Placer{Plex: c.sections, Clock: c.clock.Now}

	err := c.pass.Once(t.Context())
	require.Error(t, err)
	assert.Empty(t, c.cat.deletes, "a pass with a failed read deletes nothing")
	assert.Contains(t, c.titles(t), "movie.329865", "the title whose read failed keeps its entry")
	assert.Contains(t, c.titles(t), "movie.300668", "and so does the one that is gone, until a whole pass works")

	c.sections.fail[guidArrival] = false
	c.pass.Placer = &collection.Placer{Plex: c.sections, Clock: c.clock.Now}
	require.NoError(t, c.pass.Once(t.Context()))
	assert.Equal(t, []string{"movie.300668"}, c.cat.deletes)
}

func TestATitleWithNoTMDBIdIsLeftOut(t *testing.T) {
	c := catalogNew(t)
	noID := series("nameless", "u-nameless", 5, "")
	noID.Status.Metadata.ExternalIDs = map[string]string{"tvdb": "5"}
	noMeta := series("bare", "u-bare", 6, "1")
	noMeta.Status.Metadata = nil
	noMovie := movie("untagged", "u-untagged", 0)
	require.NoError(t, c.client.Create(t.Context(), noID))
	require.NoError(t, c.client.Create(t.Context(), noMeta))
	require.NoError(t, c.client.Create(t.Context(), noMovie))

	require.NoError(t, c.pass.Once(t.Context()))
	assert.Len(t, c.titles(t), 3, "only the three with a TMDB id")
}

func TestATitleNotOnTheServerIsStillInTheCatalog(t *testing.T) {
	c := catalogNew(t)
	wanted := known(movie("wanted", "u-wanted", 603), "plex://movie/ccc1", "The Matrix", 1999)
	require.NoError(t, c.client.Create(t.Context(), wanted))
	c.sections.by["plex://movie/ccc1"] = "Movies"
	require.NoError(t, c.pass.Once(t.Context()))
	require.Contains(t, c.titles(t), "movie.603")
	got := c.titles(t)["movie.603"]
	assert.Equal(t, "The Matrix", got.Title)
	assert.False(t, got.OnServer, "no file, so not on the server")
	assert.True(t, got.AddedAt.IsZero())
}

func TestTheCatalogPassSaysWhenTheNewestTitleArrived(t *testing.T) {
	c := catalogNew(t)
	assert.True(t, c.pass.Arrived().IsZero(), "unknown before a pass")
	require.NoError(t, c.pass.Once(t.Context()))
	var newest time.Time
	for _, title := range c.titles(t) {
		if title.OnServer && title.AddedAt.After(newest) {
			newest = title.AddedAt
		}
	}
	require.False(t, newest.IsZero())
	assert.True(t, newest.Equal(c.pass.Arrived()))
}

func TestTheCatalogPassReportsHowManyTitlesItHolds(t *testing.T) {
	c := catalogNew(t)
	require.NoError(t, c.pass.Once(t.Context()))
	assert.InDelta(t, 2, catalogValue(metrics.RecommendCatalogTitles.WithLabelValues(string(recommend.KindMovie))), 1e-9)
	assert.InDelta(t, 1, catalogValue(metrics.RecommendCatalogTitles.WithLabelValues(string(recommend.KindSeries))), 1e-9)
}

// catalogValue is a counter's or a gauge's present value.
func catalogValue(m prometheus.Metric) float64 {
	var out dto.Metric
	if err := m.Write(&out); err != nil {
		panic(err)
	}
	if out.Counter != nil {
		return out.GetCounter().GetValue()
	}
	return out.GetGauge().GetValue()
}

func TestTheCatalogIsReadyOnceAPassHasBeenThroughTheLibrary(t *testing.T) {
	c := catalogNew(t)
	assert.False(t, c.pass.Ready(), "a first start holds none of it")
	// A title Plex cannot place this pass does not hold every turn back.
	c.sections.fail[guidAnnihilation] = true
	require.Error(t, c.pass.Once(t.Context()))
	assert.True(t, c.pass.Ready())
}

// indexRig is a catalog pass over twelve more films beside the fixture's
// three, to say how few failures a pass that replaces the index allows.
func indexRig(t *testing.T) (*catalogRig, []string) {
	t.Helper()
	c := catalogNew(t)
	var guids []string
	for i := range 12 {
		name := fmt.Sprintf("x%d", i)
		guid := fmt.Sprintf("plex://movie/x%d", i)
		m := known(movie(name, types.UID("u-"+name), int64(5000+i)), guid, name, 2000)
		m.Status.HasFile = true
		require.NoError(t, c.client.Create(t.Context(), m))
		c.sections.by[guid] = "Movies"
		guids = append(guids, guid)
	}
	return c, guids
}

func placed(c *catalogRig, i int) bool {
	_, _, ok := c.pass.Place(recommend.TitleID(recommend.KindMovie, int64(5000+i)))
	return ok
}

// again lets the Placer ask Plex again, as it does after its TTL.
func (c *catalogRig) again() { c.clock.Advance(7 * time.Hour) }

func (c *catalogRig) drop(t *testing.T, i int) {
	t.Helper()
	var m catalogv1.Movie
	require.NoError(t, c.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: fmt.Sprintf("x%d", i)}, &m))
	require.NoError(t, c.client.Delete(t.Context(), &m))
}

func TestOneTitleThatFailsDoesNotHoldTheIndexBack(t *testing.T) {
	t.Run("with no index before it, the title is absent", func(t *testing.T) {
		c, guids := indexRig(t)
		c.sections.fail[guids[0]] = true
		require.Error(t, c.pass.Once(t.Context()))
		require.True(t, c.pass.Indexed(), "one in fifteen failed: the index is stored")
		assert.False(t, placed(c, 0), "and the one that failed is no evidence")
		assert.True(t, placed(c, 1))
	})
	t.Run("with one before it, the title keeps its entry and the rest is new", func(t *testing.T) {
		c, guids := indexRig(t)
		require.NoError(t, c.pass.Once(t.Context()))
		require.True(t, placed(c, 0))
		c.again()
		c.sections.fail[guids[0]] = true
		c.drop(t, 1)
		require.Error(t, c.pass.Once(t.Context()))
		assert.True(t, placed(c, 0), "carried over from the pass before")
		assert.False(t, placed(c, 1), "while a title the library lost is gone: this pass's index replaced the old")
	})
}

func TestAPassWithManyFailuresLeavesTheIndexItHad(t *testing.T) {
	c, guids := indexRig(t)
	require.NoError(t, c.pass.Once(t.Context()))
	c.again()
	for _, g := range guids[:5] { // more than 3, the most a pass of fifteen titles may fail
		c.sections.fail[g] = true
	}
	c.drop(t, 7)
	require.Error(t, c.pass.Once(t.Context()))
	assert.True(t, c.pass.Indexed())
	assert.True(t, placed(c, 7), "the previous index stands: Plex was down")
	assert.True(t, placed(c, 0))

	fresh, guids := indexRig(t)
	for _, g := range guids[:5] {
		fresh.sections.fail[g] = true
	}
	require.Error(t, fresh.pass.Once(t.Context()))
	assert.False(t, fresh.pass.Indexed(), "and with none before it, none is stored")
}

func TestAPassWhoseListingFailedStoresNoIndex(t *testing.T) {
	c, _ := indexRig(t)
	c.pass.Reader = interceptor.NewClient(c.client.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*catalogv1.SeriesList); ok {
				return errors.New("the apiserver is down")
			}
			return cl.List(ctx, list, opts...)
		},
	})
	require.Error(t, c.pass.Once(t.Context()))
	assert.False(t, c.pass.Indexed())
}
