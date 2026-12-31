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

package tmdbstub_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/metadataprovider"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/tmdb"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

func newStub(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(tmdbstub.NewHandler("../../data/metadata/tmdb", slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(srv.Close)
	return srv.URL
}

// The tmdb MetadataProvider's real health probe -- the prober the manager's
// MetadataProvider controller builds from config/e2e's spec -- answers
// against the stub, so the provider reads Ready. It asked for /movie/603,
// which the stub did not serve, and config/e2e's tmdb provider read
// Ready=False (found by the smoke test, 2026-10-07).
func TestTheTMDBProvidersHealthProbeAnswers(t *testing.T) {
	base := newStub(t)
	p, err := metadataprovider.NewProber(catalogv1alpha1.MetadataProviderSpec{
		Type:    catalogv1alpha1.MetadataProviderTMDB,
		BaseURL: &base,
	}, map[string][]byte{"apiKey": []byte("e2e-fixture-key")}, nil)
	require.NoError(t, err)
	_, err = p.Probe(context.Background())
	require.NoError(t, err, "the tmdb provider's health probe fails against the stub")
}

// Every movie the stub serves decodes through the real client as the movie
// it names: the probe's The Matrix in the recorded shape, and the recorded
// Inception every e2e scenario adds.
func TestTheStubsMoviesDecodeThroughTheRealClient(t *testing.T) {
	c, err := tmdb.New("e2e-fixture-key", nil, newStub(t), metadata.NewLimiter(rate.Inf, 1))
	require.NoError(t, err)
	for id, want := range map[string]struct {
		title string
		year  int32
		imdb  string
	}{
		tmdbstub.ProbeMovieID: {"The Matrix", 1999, "tt0133093"},
		"27205":               {"Inception", 2010, "tt1375666"},
	} {
		m, err := c.Movie(context.Background(), id, "")
		require.NoError(t, err, id)
		assert.Equal(t, want.title, m.Title, id)
		assert.Equal(t, want.year, m.Year, id)
		assert.Equal(t, want.imdb, m.IDs[metadata.KeyIMDb], id)
		if id == "27205" {
			assert.Zero(t, m.Runtime, "the clip that is imported as it runs seconds")
		}
	}
}

// A family movie decodes through the real client with what likeness reads
// of it: its keywords, genres, director and cast, shared with its family
// and not with the other.
func TestAFamilyMovieDecodesWithItsKeywordsAndPeople(t *testing.T) {
	c, err := tmdb.New("e2e-fixture-key", nil, newStub(t), metadata.NewLimiter(rate.Inf, 1))
	require.NoError(t, err)
	get := func(id int64) *metadata.Movie {
		m, err := c.Movie(context.Background(), strconv.FormatInt(id, 10), "")
		require.NoError(t, err, id)
		require.Equal(t, tmdbstub.FamilyTitle(id), m.Title)
		return m
	}
	director := func(m *metadata.Movie) string {
		for _, p := range m.People {
			if p.Kind == metadata.PersonDirector {
				return p.Name
			}
		}
		return ""
	}
	a, b := get(tmdbstub.FamilyFirst), get(tmdbstub.FamilyFirst+1)
	other := get(tmdbstub.FamilyFirst + tmdbstub.FamilySize)
	assert.Equal(t, "Orbit Fixture 01", a.Title)
	assert.EqualValues(t, 2001, a.Year)
	assert.Equal(t, []string{"Science Fiction", "Thriller"}, a.Genres)
	assert.Contains(t, a.Keywords, "space station")
	assert.Contains(t, b.Keywords, "space station")
	assert.NotContains(t, other.Keywords, "space station")
	assert.Contains(t, a.Keywords, tmdbstub.FamilyTrait(tmdbstub.FamilyFirst))
	assert.NotEqual(t, a.Keywords, b.Keywords, "neighbours differ by a keyword")
	assert.Equal(t, a.Keywords, get(tmdbstub.FamilyFirst+tmdbstub.FamilyTraits).Keywords, "and a few members share it")
	assert.Equal(t, "Ada Fixture", director(a))
	assert.Equal(t, director(a), director(b))
	assert.NotEqual(t, director(a), director(other))
	assert.NotEqual(t, a.IDs[metadata.KeyIMDb], b.IDs[metadata.KeyIMDb])

	_, err = c.Movie(context.Background(), strconv.FormatInt(tmdbstub.FamilyLast+1, 10), "")
	require.Error(t, err, "an id past the families is unrecorded")
}

// A family's first movie has its last two listed beside it, which the real
// client reads as its similar titles; no other movie has a list. The
// recommender finds a person's wants among what is listed beside what they
// watched.
func TestAFamilysFirstMovieListsItsLastTwoBesideIt(t *testing.T) {
	c, err := tmdb.New("e2e-fixture-key", nil, newStub(t), metadata.NewLimiter(rate.Inf, 1))
	require.NoError(t, err)
	listed := func(id int64) []string {
		m, err := c.Movie(context.Background(), strconv.FormatInt(id, 10), "")
		require.NoError(t, err, id)
		var out []string
		for _, s := range m.Similar {
			out = append(out, s.IDs[metadata.KeyTMDB]+" "+s.Title)
		}
		return out
	}
	for _, first := range []int64{tmdbstub.FamilyFirst, tmdbstub.FamilyFirst + tmdbstub.FamilySize} {
		want := tmdbstub.FamilyListed(first)
		require.Equal(t, []int64{first + tmdbstub.FamilySize - 2, first + tmdbstub.FamilySize - 1}, want)
		var said []string
		for _, id := range want {
			said = append(said, strconv.FormatInt(id, 10)+" "+tmdbstub.FamilyTitle(id))
		}
		assert.Equal(t, said, listed(first))
		assert.Empty(t, listed(first+1), "one movie of a family has a list")
		assert.Empty(t, listed(want[0]), "a listed movie lists none")
	}
	assert.Empty(t, tmdbstub.FamilyListed(tmdbstub.FamilyLast+1))
}

// The engine's movies decode through the real client with the votes, rating
// and year the end-to-end scenarios count on.
func TestACrowdMovieDecodesWithItsVotesAndYear(t *testing.T) {
	c, err := tmdb.New("e2e-fixture-key", nil, newStub(t), metadata.NewLimiter(rate.Inf, 1))
	require.NoError(t, err)
	get := func(id int64) *metadata.Movie {
		m, err := c.Movie(context.Background(), strconv.FormatInt(id, 10), "")
		require.NoError(t, err, id)
		require.Equal(t, tmdbstub.CrowdTitle(id), m.Title)
		require.EqualValues(t, tmdbstub.CrowdYear(id), m.Year)
		return m
	}
	votes := func(m *metadata.Movie) (int, int) {
		require.Contains(t, m.Ratings, "tmdb")
		return int(m.Ratings["tmdb"].ValueCentis), int(m.Ratings["tmdb"].Votes)
	}
	for id, want := range map[int64][2]int{
		tmdbstub.CrowdPoor: {590, 5000}, tmdbstub.CrowdUnvoted: {950, 40}, tmdbstub.CrowdGood: {800, 5000},
		tmdbstub.CrowdNewer: {700, 3},
	} {
		value, n := votes(get(id))
		assert.Equal(t, want, [2]int{value, n}, id)
	}
	assert.Equal(t, tmdbstub.CrowdNewerYear, tmdbstub.CrowdYear(tmdbstub.CrowdNewer))
	assert.Contains(t, get(tmdbstub.CrowdNewer).Keywords, "space station")
	assert.NotContains(t, get(tmdbstub.CrowdGood).Keywords, "space station")
}
