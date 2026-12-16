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

package audnexus_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/audnexus"
)

// GET /authors/{asin}?region= (api.audnex.us, recorded 2026-11-10) maps
// into an Author for Add New's author link (2026-11-10 design D11, §5.4;
// plan W2b.3 leftover): the ASIN as its id, the biography, the photo as its
// poster and the genres, and the authors Audible lists as similar as
// Similar, each by ASIN.
func TestAudiobookAuthorMapsTheAuthorRecord(t *testing.T) {
	body, err := os.ReadFile("../../../../test/data/metadata/audnexus/author_B000AP9A6K.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/authors/B000AP9A6K", r.URL.Path)
		require.Equal(t, "uk", r.URL.Query().Get("region"), "the region is part of the request, as an audiobook's is")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c := audnexus.New(srv.Client(), srv.URL, metadata.NewLimiter(rate.Inf, 1))

	var provider metadata.AudiobookAuthorProvider = c
	a, err := provider.AudiobookAuthor(context.Background(), "B000AP9A6K", "uk")

	require.NoError(t, err)
	require.Equal(t, "J.K. Rowling", a.Name)
	require.Equal(t, metadata.ExternalIDs{metadata.KeyASIN: "B000AP9A6K"}, a.IDs)
	require.True(t, strings.HasPrefix(a.Overview, "Rowling is the author of the enduringly popular"), a.Overview)
	require.Equal(t, []string{"Children's Audiobooks"}, a.Genres)
	require.Equal(t, []metadata.Image{{
		Type: metadata.ImageTypePoster,
		URL:  "https://images-na.ssl-images-amazon.com/images/S/amzn-author-media-prod/8cigckin175jtpsk3gs361r4ss.jpg",
	}}, a.Images)
	require.Nil(t, a.Born)
	require.Empty(t, a.Links)
	require.Len(t, a.Similar, 8)
	require.Equal(t, metadata.SimilarRef{Title: "C.S. Lewis", IDs: metadata.ExternalIDs{metadata.KeyASIN: "B000APXBPG"}}, a.Similar[0])
}

// An entry with no ASIN, and the author itself, are no similar author.
func TestAudiobookAuthorSkipsSimilarEntriesItCannotKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"asin":"B1","name":"Me","similar":[{"asin":"","name":"No ASIN"},{"asin":"B1","name":"Me"},{"asin":"B2","name":" You "}]}`))
	}))
	defer srv.Close()
	c := audnexus.New(srv.Client(), srv.URL, metadata.NewLimiter(rate.Inf, 1))

	a, err := c.AudiobookAuthor(context.Background(), "B1", "us")

	require.NoError(t, err)
	require.Equal(t, []metadata.SimilarRef{{Title: "You", IDs: metadata.ExternalIDs{metadata.KeyASIN: "B2"}}}, a.Similar)
}

// GET /authors?name=&region= (recorded 2026-12-16 for Brandon Sanderson)
// answers the author once per name variant and others whose names merely
// contain the query: FindAuthor takes the first whose name is the one asked,
// ignoring case and spacing, and nothing near it.
func TestFindAuthorTakesTheExactNameOnly(t *testing.T) {
	body, err := os.ReadFile("../../../../test/data/metadata/audnexus/authors_search_brandon_sanderson.json")
	require.NoError(t, err)
	var query url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/authors", r.URL.Path)
		query = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c := audnexus.New(srv.Client(), srv.URL, metadata.NewLimiter(rate.Inf, 1))

	tests := []struct {
		name, ask, want string
	}{
		{"exact", "Brandon Sanderson", "B001IGFHW6"},
		{"case and spacing", "  brandon   SANDERSON ", "B001IGFHW6"},
		{"a near name is another author", "Brandon Sander", ""},
		{"an author the answer lacks", "Nobody Atall", ""},
		{"no name asks nothing", " ", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query = nil
			got, err := c.FindAuthor(context.Background(), tt.ask, "us")
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			if strings.TrimSpace(tt.ask) != "" {
				assert.Equal(t, "us", query.Get("region"))
				assert.Equal(t, strings.TrimSpace(tt.ask), query.Get("name"))
			} else {
				assert.Nil(t, query, "no request for an empty name")
			}
		})
	}
}

func TestFindAuthorMapsAFailureOntoTheSentinels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }))
	defer srv.Close()
	c := audnexus.New(srv.Client(), srv.URL, metadata.NewLimiter(rate.Inf, 1))
	_, err := c.FindAuthor(context.Background(), "Brandon Sanderson", "us")
	var rl *metadata.RateLimitedError
	require.ErrorAs(t, err, &rl)
}

// booksOnly is a book provider that answers every author as its own: the
// one an author with an Open Library key is asked of.
type booksOnly struct{ asked []metadata.ExternalIDs }

func (*booksOnly) Name() string                        { return "books" }
func (*booksOnly) Capabilities() metadata.Capabilities { return metadata.Capabilities{} }
func (*booksOnly) SearchBooks(context.Context, string) ([]metadata.SearchHit, error) {
	return nil, nil
}

func (b *booksOnly) Author(_ context.Context, ids metadata.ExternalIDs) (*metadata.Author, error) {
	b.asked = append(b.asked, ids)
	return &metadata.Author{Name: "the book provider's"}, nil
}
func (*booksOnly) Books(context.Context, string) ([]metadata.Book, error) { return nil, nil }
func (*booksOnly) Book(context.Context, metadata.ExternalIDs) (*metadata.Book, error) {
	return nil, metadata.ErrNotFound
}

func (*booksOnly) Edition(context.Context, metadata.ExternalIDs) (*metadata.Edition, error) {
	return nil, metadata.ErrNotFound
}

// An Author known by an Audible ASIN alone (metadata.AuthorIDs; owner,
// 2026-12-13: "Our audio book library should include author images and
// metadata like the music library for artist") is looked up as every item
// is, through Registry.Lookup, and is the audiobook provider's: its name,
// biography and photo come from the author page, in the Author's region
// (us when it names none), and no book provider is asked for a key it does
// not know. An Author with an Open Library key stays the book providers',
// whatever else its ids carry.
func TestAnAuthorKnownByItsASINIsTheAudiobookProviders(t *testing.T) {
	body, err := os.ReadFile("../../../../test/data/metadata/audnexus/author_B000AP9A6K.json")
	require.NoError(t, err)
	var regions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/authors/B000AP9A6K", r.URL.Path)
		regions = append(regions, r.URL.Query().Get("region"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	books := &booksOnly{}
	reg := &metadata.Registry{
		AudiobookAuthors: []metadata.AudiobookAuthorProvider{audnexus.New(srv.Client(), srv.URL, metadata.NewLimiter(rate.Inf, 1))},
		Books:            []metadata.BookProvider{books},
	}

	got, err := reg.Lookup(context.Background(), commonv1.MediaKindAuthor, metadata.AuthorIDs("", "B000AP9A6K", "uk"))
	require.NoError(t, err)
	a, ok := got.(*metadata.Author)
	require.True(t, ok, "%T", got)
	require.Equal(t, "J.K. Rowling", a.Name)
	require.True(t, strings.HasPrefix(a.Overview, "Rowling is the author of the enduringly popular"), a.Overview)
	require.Len(t, a.Images, 1, "the photo is the author's poster")
	require.Equal(t, metadata.ImageTypePoster, a.Images[0].Type)

	_, err = reg.Lookup(context.Background(), commonv1.MediaKindAuthor, metadata.AuthorIDs("", "B000AP9A6K", ""))
	require.NoError(t, err)
	require.Equal(t, []string{"uk", "us"}, regions, "the Author's region, us when it names none")
	require.Empty(t, books.asked, "no book provider knows an ASIN")

	got, err = reg.Lookup(context.Background(), commonv1.MediaKindAuthor, metadata.AuthorIDs("OL23919A", "B000AP9A6K", "uk"))
	require.NoError(t, err)
	require.Equal(t, "the book provider's", got.(*metadata.Author).Name)
	require.Equal(t, []metadata.ExternalIDs{{metadata.KeyOpenLibraryAuthor: "OL23919A"}}, books.asked,
		"an Open Library key is the identity: the ASIN is not sent beside it")
	require.Len(t, regions, 2)
}

// Audnexus answers an author whose Audible page is gone with a 404 (its
// UPSTREAM_GONE body), which is ErrNotFound as every other 404 is.
func TestAudiobookAuthorMapsA404ToErrNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"UPSTREAM_GONE","message":"Upstream page gone (redirected to search)"}}`))
	}))
	defer srv.Close()
	c := audnexus.New(srv.Client(), srv.URL, metadata.NewLimiter(rate.Inf, 1))

	_, err := c.AudiobookAuthor(context.Background(), "B000AQ1S22", "us")

	require.ErrorIs(t, err, metadata.ErrNotFound)
}

func TestAudiobookAuthorRejectsAMalformedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"asin":"B000AP9A6K","name":`))
	}))
	defer srv.Close()
	c := audnexus.New(srv.Client(), srv.URL, metadata.NewLimiter(rate.Inf, 1))

	a, err := c.AudiobookAuthor(context.Background(), "B000AP9A6K", "us")

	require.Nil(t, a)
	require.ErrorIs(t, err, metadata.ErrDecode)
}
