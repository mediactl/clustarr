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

package mediuxsets_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/mediux"
	"github.com/mediactl/clustarr/pkg/metadata/clients/mediux/recorded"
	"github.com/mediactl/clustarr/pkg/metadata/mediuxcache"
	"github.com/mediactl/clustarr/pkg/metadata/mediuxsets"
)

var fixtures = filepath.Join("..", "..", "..", "test", "data", "metadata", "mediux")

// api is the client on MediUX's API as it answered on 2026-12-30 (the
// mediux client's fixtures), and the server, which lists what was asked.
func api(t *testing.T) (*mediux.Client, *recorded.Server) {
	t.Helper()
	srv := recorded.New(t, fixtures)
	return mediux.New(mediux.Config{HTTPClient: srv.Client(), BaseURL: srv.URL, Limiter: rate.NewLimiter(rate.Inf, 1)}), srv
}

// cached is a source as the metadata agent builds one: the client read
// through the clustarr-mediux bucket.
func cached(t *testing.T, c *mediux.Client, p mediux.Policy) *mediuxsets.Source {
	t.Helper()
	bus := membus.New(clockwork.NewFakeClockAt(time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)))
	require.NoError(t, bus.Ensure(context.Background(), events.Default().ForSingleNode()))
	return &mediuxsets.Source{Client: c, Lookup: &mediuxcache.Cache{KV: bus.KV(events.BucketMediux), Lookup: c}, Policy: p}
}

func TestASeriesIsComposedByItsTheTVDBIdThroughTheCache(t *testing.T) {
	c, srv := api(t)
	src := cached(t, c, mediux.Policy{Languages: []string{"en"}})
	q := metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, TVDBID: "384541", Seasons: []int32{1, 2}, Episodes: map[int32]int32{1: 10, 2: 10}}
	set, err := src.ImageSet(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, "mediux", set.Provider)
	assert.Equal(t, "41471", set.SetID, "sharivari's complete set anchors")
	assert.Equal(t, "sharivari", set.Creator)
	assert.Equal(t, "https://mediux.io/sets/41471", set.URL)
	assert.Contains(t, set.Reason, "2 of 2 season posters")
	assert.Len(t, set.Images, 24, "poster, backdrop, two season posters, twenty titlecards")
	assert.Equal(t, metadata.ImageSetImage{
		Type: "poster", Scope: metadata.ImageScopeItem, SetID: "41471",
		URL: "https://img.mediux.io/assets/jpg/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.jpg",
	}, set.Images[0], "its JPEG copy, where the image is served now")
	assert.Equal(t, metadata.ImageSetImage{Type: "fanart", Scope: metadata.ImageScopeItem, URL: set.Images[1].URL, SetID: "41471"}, set.Images[1])
	assert.Equal(t, metadata.ImageSetImage{Type: "poster", Scope: metadata.ImageScopeSeason, Season: 1, URL: set.Images[2].URL, SetID: "41471"}, set.Images[2])
	last := set.Images[23]
	assert.Equal(t, metadata.ImageSetImage{Type: "screenshot", Scope: metadata.ImageScopeEpisode, Season: 2, Episode: 10, URL: last.URL, SetID: "41471"}, last)
	assert.Equal(t, []metadata.ImageSetSource{{SetID: "41471", Title: set.Title, Creator: "sharivari", Kind: "show", URL: set.URL, Images: 24}}, set.Sets)
	asked := []string{
		"/shows/tvdb/384541", "/shows/105248", // the id mapping, kept for good
		"/shows/tmdb/105248", "/shows/105248", "/shows/105248/sets", "/shows/105248/assets",
		"/seasons/154580/assets", "/seasons/547653/assets",
	}
	assert.Equal(t, asked, srv.Paths())

	again, err := src.ImageSet(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, set, again)
	assert.Equal(t, asked, srv.Paths(), "every answer from the cache")

	artwork, seasons := mediuxsets.Overrides(set.Images)
	assert.Len(t, artwork, 2)
	assert.Len(t, seasons, 22)

	_, err = src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, TVDBID: "1"})
	require.ErrorIs(t, err, metadata.ErrNotFound, "a show MediUX cannot map")
	_, err = src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries})
	require.ErrorIs(t, err, metadata.ErrNotFound, "no id at all")
}

// A preferred creator's set anchors and the others fill what it lacks; the
// answer names every set that supplied an image.
func TestASeriesTakesWhatItsAnchorLacksFromOtherSets(t *testing.T) {
	c, _ := api(t)
	src := &mediuxsets.Source{Client: c, Lookup: mediuxsets.Direct{Client: c}, Policy: mediux.Policy{Languages: []string{"English"}, PreferredCreators: []string{"Praythea"}}}
	set, err := src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, TMDBID: "105248", Seasons: []int32{1, 2}, Episodes: map[int32]int32{1: 10, 2: 10}})
	require.NoError(t, err)
	assert.Equal(t, "8776", set.SetID)
	require.Len(t, set.Sets, 2)
	assert.Equal(t, metadata.ImageSetSource{SetID: "41471", Title: set.Sets[1].Title, Creator: "sharivari", Kind: "show", URL: "https://mediux.io/sets/41471", Images: 11}, set.Sets[1])
	bySet := map[string]int{}
	for _, img := range set.Images {
		bySet[img.SetID]++
	}
	assert.Equal(t, map[string]int{"8776": 13, "41471": 11}, bySet)
}

func TestAMovieIsComposedDirectly(t *testing.T) {
	c, srv := api(t)
	src := &mediuxsets.Source{Client: c, Lookup: mediuxsets.Direct{Client: c}}
	set, err := src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindMovie, TMDBID: "328387"})
	require.NoError(t, err)
	assert.Equal(t, "59100", set.SetID, "sexten's: of the two with a backdrop, the one taken more often")
	assert.Len(t, srv.Paths(), 4, "a film in no collection has no collection's list to ask for")
	require.Len(t, set.Images, 2)
	assert.Equal(t, "poster", set.Images[0].Type)
	assert.Equal(t, "fanart", set.Images[1].Type)
	assert.Equal(t, "https://mediux.io/sets/59100", set.URL)
	_, err = src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindMovie})
	require.ErrorIs(t, err, metadata.ErrNotFound)
	_, err = src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindAlbum, TMDBID: "1"})
	require.ErrorIs(t, err, metadata.ErrNotFound)
}

func TestEpisodesOfReadsTheRecordsKeys(t *testing.T) {
	assert.Equal(t, map[int32]int32{1: 10, 2: 12}, mediuxsets.EpisodesOf(map[string]int32{"1": 10, "2": 12, "x": 1}))
	assert.Nil(t, mediuxsets.EpisodesOf(nil))
}

// A pinned set (spec.imageSetID) anchors whatever the policy prefers; with
// no id to list the item's other sets it is taken as it is, one request.
func TestAPinnedSetIsTakenAsItIs(t *testing.T) {
	c, srv := api(t)
	src := &mediuxsets.Source{Client: c, Lookup: mediuxsets.Direct{Client: c}, Policy: mediux.Policy{PreferredCreators: []string{"RandalPink87"}}}
	set, err := src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, SetID: "41471"})
	require.NoError(t, err)
	assert.Equal(t, "41471", set.SetID)
	assert.Equal(t, "sharivari", set.Creator)
	assert.Contains(t, set.Reason, "pinned")
	assert.Len(t, set.Images, 24)
	assert.Equal(t, []string{"/show-set/41471"}, srv.Paths(), "one request, the set itself")
}

// With the item's ids, a pinned set anchors among the item's sets, which
// fill what it lacks: artificial_grey's set is season 1's titlecards alone.
func TestAPinnedSetsGapsAreFilledFromTheItemsSets(t *testing.T) {
	c, _ := api(t)
	src := &mediuxsets.Source{Client: c, Lookup: mediuxsets.Direct{Client: c}, Policy: mediux.Policy{Languages: []string{"English"}}}
	set, err := src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, TMDBID: "105248", SetID: "22523", Seasons: []int32{1, 2}, Episodes: map[int32]int32{1: 10, 2: 10}})
	require.NoError(t, err)
	assert.Equal(t, "22523", set.SetID)
	assert.Equal(t, "artificial_grey", set.Creator)
	assert.Len(t, set.Images, 24)
	assert.Equal(t, "41471", set.Images[0].SetID, "the show poster from the set that has one")
}

// A pin MediUX no longer has (or a collection set's, which no movie-set
// lookup finds) is passed over, said so, and the item's sets composed as
// if unpinned: never a NotFound that clears the item's images.
func TestAPinMediUXCannotFindIsPassedOver(t *testing.T) {
	c, _ := api(t)
	src := &mediuxsets.Source{Client: c, Lookup: mediuxsets.Direct{Client: c}, Policy: mediux.Policy{Languages: []string{"English"}}}
	set, err := src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, TMDBID: "105248", SetID: "999", Seasons: []int32{1, 2}, Episodes: map[int32]int32{1: 10, 2: 10}})
	require.NoError(t, err)
	assert.Equal(t, "41471", set.SetID)
	assert.Contains(t, set.Reason, "pinned set 999 not found")

	movie, err := src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindMovie, TMDBID: "328387", SetID: "2133"})
	require.NoError(t, err)
	assert.Equal(t, "59100", movie.SetID)
	assert.Contains(t, movie.Reason, "pinned set 2133 not found")

	_, err = src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, SetID: "999"})
	require.ErrorIs(t, err, metadata.ErrNotFound, "a lost pin with no ids to compose from is nothing")
}

// withoutItsOwnSet is The Matrix's recorded images with its one set's and
// every backdrop taken out, so each of the fifteen collection sets is a
// poster and nothing but how often it was taken tells the English ones
// apart.
func withoutItsOwnSet(t *testing.T) func([]byte) []byte {
	t.Helper()
	return func(b []byte) []byte {
		var body struct {
			Data map[string][]map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(b, &body))
		var posters []map[string]any
		for _, p := range body.Data["posters"] {
			if set, _ := p["set"].(map[string]any); set != nil && set["kind"] == "collectionSet" {
				posters = append(posters, p)
			}
		}
		require.Len(t, posters, 15)
		body.Data["posters"], body.Data["backdrops"] = posters, nil
		out, err := json.Marshal(body)
		require.NoError(t, err)
		return out
	}
}

// A film's images in its collection's sets are ranked by the collection's
// own list: the film's routes say whose each is, and the list how often
// each set was taken. tallinex's (802 downloads) anchors; ranked by what
// the film's routes alone say it would be willtong93's, the last changed.
// The list is one request for every film of the collection.
func TestAFilmsCollectionSetsAreRankedByTheCollectionsList(t *testing.T) {
	c, srv := api(t)
	srv.Change("/movies/603/sets", func([]byte) []byte { return []byte(`{"data":[]}`) })
	srv.Change("/movies/603/assets", withoutItsOwnSet(t))
	src := cached(t, c, mediux.Policy{Languages: []string{"en"}})
	q := metadata.ImageSetQuery{Kind: commonv1.MediaKindMovie, TMDBID: "603"}
	set, err := src.ImageSet(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, "14690", set.SetID)
	assert.Equal(t, "tallinex", set.Creator)
	assert.Equal(t, "The Matrix Set", set.Title, "the list names the set")
	assert.Contains(t, set.Reason, "802 downloads")
	require.Len(t, set.Sets, 1)
	assert.Equal(t, "collection", set.Sets[0].Kind)
	asked := []string{"/movies/tmdb/603", "/movies/603", "/movies/603/sets", "/movies/603/assets", "/collections/2344/sets"}
	assert.Equal(t, asked, srv.Paths())
	_, err = src.ImageSet(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, asked, srv.Paths(), "the film and the collection's list from the cache")

	// A collection MediUX has no list for leaves the sets as the film's
	// routes described them, and the film still has its images.
	c, srv = api(t)
	srv.Change("/movies/603/sets", func([]byte) []byte { return []byte(`{"data":[]}`) })
	srv.Change("/movies/603/assets", withoutItsOwnSet(t))
	srv.Change("/movies/603", func(b []byte) []byte {
		var body struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(b, &body))
		body.Data["collection"] = map[string]any{"id": 999}
		out, err := json.Marshal(body)
		require.NoError(t, err)
		return out
	})
	set, err = cached(t, c, mediux.Policy{Languages: []string{"en"}}).ImageSet(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, "53527", set.SetID, "unranked, the set last changed")
	assert.Contains(t, set.Reason, "0 downloads")
	assert.Contains(t, srv.Paths(), "/collections/999/sets")
}

// A set's logo is the item's logo, fetched as the file its creator
// uploaded: MediUX makes no JPEG copy of a logo.
func TestASetsLogoIsTheItemsLogoAtItsOriginalsAddress(t *testing.T) {
	c, srv := api(t)
	srv.Change("/show-set/41471", func(b []byte) []byte {
		var body struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(b, &body))
		show := body.Data["show"].(map[string]any)
		require.Nil(t, show["logo"], "the recorded set has no logo")
		// The one logo MediUX answered that day (the fixtures' README).
		show["logo"] = map[string]any{"id": "a779f288-996c-4ef7-ae00-de6b8437c428", "extension": "png", "language": "en", "updatedAt": "2026-12-28T18:13:02.493Z"}
		out, err := json.Marshal(body)
		require.NoError(t, err)
		return out
	})
	src := &mediuxsets.Source{Client: c, Lookup: mediuxsets.Direct{Client: c}}
	set, err := src.ImageSet(context.Background(), metadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, SetID: "41471"})
	require.NoError(t, err)
	require.Len(t, set.Images, 25)
	assert.Equal(t, metadata.ImageSetImage{
		Type: "logo", Scope: metadata.ImageScopeItem, SetID: "41471",
		URL: "https://img.mediux.io/assets/original/a779f288-996c-4ef7-ae00-de6b8437c428.png",
	}, set.Images[2], "after the poster and the background")
	artwork, _ := mediuxsets.Overrides(set.Images)
	require.Len(t, artwork, 3)
	assert.Equal(t, "logo", string(artwork[2].Type))
}
