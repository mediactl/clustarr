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

package letterboxd_test

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/letterboxd"
)

// The fixtures are letterboxd.com's own pages (2026-12-15), cut to the
// markup this package reads: the first two films of "Top 250 Animated
// Films" page 1 with its pagination, the first film of its last page as
// page 2, and those three films' pages cut to <body> and the IMDb and
// TMDB links.
const (
	fixtures = "../../../test/data/importlist/letterboxd/"
	listPath = "/official/list/top-250-animated-films/"
	listURL  = "https://letterboxd.com" + listPath
)

// site serves the fixtures as letterboxd.com does, counting each path's
// requests. A path in tooMany answers 429 (Cloudflare's error 1015) its
// first n times.
type site struct {
	t       *testing.T
	mu      sync.Mutex
	hits    map[string]int
	tooMany map[string]int
	pages   map[string]string
}

func newSite(t *testing.T) (*site, *httptest.Server) {
	t.Helper()
	s := &site{t: t, hits: map[string]int{}, tooMany: map[string]int{}, pages: map[string]string{
		listPath:                          "list-page-1.html",
		listPath + "page/2/":              "list-page-2.html",
		"/film/grave-of-the-fireflies/":   "film-grave-of-the-fireflies.html",
		"/film/spirited-away/":            "film-spirited-away.html",
		"/film/alice-in-wonderland-1951/": "film-alice-in-wonderland-1951.html",
	}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, srv
}

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.hits[r.URL.Path]++
	limited := s.tooMany[r.URL.Path] > 0
	if limited {
		s.tooMany[r.URL.Path]--
	}
	s.mu.Unlock()
	if limited {
		w.Header().Set("Retry-After", "294")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("error code: 1015"))
		return
	}
	name, ok := s.pages[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	b, err := os.ReadFile(fixtures + name)
	if !assert.NoError(s.t, err) {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_, _ = w.Write(b)
}

func (s *site) filmHits() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for p, c := range s.hits {
		if strings.HasPrefix(p, "/film/") {
			n += c
		}
	}
	return n
}

// memStore is a letterboxd.Store in memory that keeps every write's
// slugs, and refuses a write on a context that is done, as the bus does.
type memStore struct {
	films  map[string]letterboxd.Film
	writes [][]string
}

func (m *memStore) Load(context.Context) (map[string]letterboxd.Film, error) {
	return maps.Clone(m.films), nil
}

func (m *memStore) Save(ctx context.Context, films map[string]letterboxd.Film) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.films = maps.Clone(films)
	m.writes = append(m.writes, sortedKeys(films))
	return nil
}

// countingLimiter counts the requests it paced.
type countingLimiter struct{ n int }

func (c *countingLimiter) Wait(context.Context) error { c.n++; return nil }

func newList(t *testing.T, srv *httptest.Server, opts ...letterboxd.Option) *letterboxd.List {
	t.Helper()
	l, err := letterboxd.New("top-250-animated-films", importlist.LetterboxdConfig{URL: listURL},
		append([]letterboxd.Option{letterboxd.WithBaseURL(srv.URL)}, opts...)...)
	require.NoError(t, err)
	return l
}

var wantItems = []importlist.Item{
	{Title: "Grave of the Fireflies", Year: 1988, ExternalIDs: importlist.ExternalIDs{TMDB: "12477", IMDb: "tt0095327"}},
	{Title: "Spirited Away", Year: 2001, ExternalIDs: importlist.ExternalIDs{TMDB: "129", IMDb: "tt0245429"}},
	{Title: "Alice in Wonderland", Year: 1951, ExternalIDs: importlist.ExternalIDs{TMDB: "12092", IMDb: "tt0043274"}},
}

// A list is read page by page, following each page's next link, and each
// film's page gives its TMDB and IMDb ids; the list's order is kept.
func TestAListIsReadPageByPageWithEachFilmsIDs(t *testing.T) {
	s, srv := newSite(t)
	lim := &countingLimiter{}
	l := newList(t, srv, letterboxd.WithLimiter(lim))
	assert.Equal(t, "top-250-animated-films", l.Name())
	assert.Equal(t, commonv1.MediaKindMovie, l.Kind())

	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, wantItems, items)
	assert.Equal(t, 1, s.hits[listPath+"page/2/"], "the last page has no next link")
	assert.Equal(t, 5, lim.n, "every request is paced: two list pages and three films")
}

// A film's page is read once: a later sync with the same store reads only
// the list's own pages, and still lists each film with its ids.
func TestASecondSyncReadsOnlyTheListsPages(t *testing.T) {
	s, srv := newSite(t)
	store := &memStore{}

	_, err := newList(t, srv, letterboxd.WithStore(store)).Fetch(t.Context())
	require.NoError(t, err)
	require.Equal(t, 3, s.filmHits())
	require.Len(t, store.films, 3)

	items, err := newList(t, srv, letterboxd.WithStore(store)).Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, wantItems, items)
	assert.Equal(t, 3, s.filmHits(), "no film page was read again")
}

// The store keeps only the films the list names now: one that left the
// list is not carried forward.
func TestTheStoreKeepsOnlyTheListsFilms(t *testing.T) {
	_, srv := newSite(t)
	store := &memStore{films: map[string]letterboxd.Film{
		"weathering-with-you": {TMDB: "568160", TMDBType: "movie", IMDb: "tt9426210"},
	}}
	_, err := newList(t, srv, letterboxd.WithStore(store)).Fetch(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, store.films, "weathering-with-you")
	assert.Equal(t, letterboxd.Film{TMDB: "129", TMDBType: "movie", IMDb: "tt0245429"}, store.films["spirited-away"])
}

// A sync writes what it read every SaveEvery films, keeping the films the
// store had besides; only a sync that read every film's page drops the
// films no longer listed.
func TestASyncKeepsWhatItReadAsItGoes(t *testing.T) {
	_, srv := newSite(t)
	store := &memStore{films: map[string]letterboxd.Film{
		"weathering-with-you": {TMDB: "568160", TMDBType: "movie", IMDb: "tt9426210"},
	}}
	_, err := newList(t, srv, letterboxd.WithStore(store), letterboxd.WithSaveEvery(1)).Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, [][]string{
		{"grave-of-the-fireflies", "weathering-with-you"},
		{"grave-of-the-fireflies", "spirited-away", "weathering-with-you"},
		{"alice-in-wonderland-1951", "grave-of-the-fireflies", "spirited-away", "weathering-with-you"},
		{"alice-in-wonderland-1951", "grave-of-the-fireflies", "spirited-away"}, // the pass is complete
	}, store.writes)
}

// cancelAt is a Limiter that cancels the sync at its nth request, as a
// pod's stop does.
type cancelAt struct {
	n      int
	cancel context.CancelFunc
}

func (c *cancelAt) Wait(ctx context.Context) error {
	if c.n--; c.n == 0 {
		c.cancel()
	}
	return ctx.Err()
}

// A sync cut short (talos, 2026-12-15: a roll stopped the pod 53 minutes
// in) still keeps the films it read, and the ones the store had.
func TestASyncCutShortKeepsWhatItRead(t *testing.T) {
	_, srv := newSite(t)
	store := &memStore{films: map[string]letterboxd.Film{
		"weathering-with-you": {TMDB: "568160", TMDBType: "movie", IMDb: "tt9426210"},
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// two list pages and two films' pages, then the stop
	l := newList(t, srv, letterboxd.WithStore(store), letterboxd.WithLimiter(&cancelAt{n: 5, cancel: cancel}))

	items, err := l.Fetch(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, items)
	assert.Equal(t, [][]string{{"grave-of-the-fireflies", "spirited-away", "weathering-with-you"}}, store.writes)
}

// Letterboxd's 429 is waited out as long as its Retry-After asks, the
// page asked again, and every later request waits 15 s more.
func TestA429IsWaitedOutAndLaterRequestsSlowDown(t *testing.T) {
	s, srv := newSite(t)
	s.tooMany["/film/spirited-away/"] = 1
	var slept []time.Duration
	l := newList(t, srv, letterboxd.WithSleep(func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}))

	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, wantItems, items)
	assert.Equal(t, []time.Duration{
		294 * time.Second, 15 * time.Second, // spirited-away waited out, asked again
		15 * time.Second, // alice
	}, slept)
}

// A sync waits out a run of 429s, slowing down after each: 15 s before
// every later request after the first, doubling. The one past
// MaxRateLimitWaits fails it, and the films already read are kept for the
// next.
func TestTooMany429sFailTheSyncAndKeepWhatWasRead(t *testing.T) {
	s, srv := newSite(t)
	s.tooMany["/film/spirited-away/"] = 2
	s.tooMany["/film/alice-in-wonderland-1951/"] = letterboxd.MaxRateLimitWaits
	store := &memStore{}
	var slept []time.Duration
	l := newList(t, srv, letterboxd.WithStore(store),
		letterboxd.WithSleep(func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }))

	items, err := l.Fetch(t.Context())
	require.ErrorIs(t, err, letterboxd.ErrRateLimited)
	assert.Nil(t, items, "a failed sync lists nothing, so nothing reads as removed")
	assert.Contains(t, err.Error(), "read 2 films' pages")
	assert.Equal(t, []string{"grave-of-the-fireflies", "spirited-away"}, sortedKeys(store.films))
	assert.Equal(t, []time.Duration{
		294 * time.Second,                   // spirited-away's first 429
		15 * time.Second, 294 * time.Second, // asked again 15 s slower: its second
		30 * time.Second,                    // its third ask answers
		30 * time.Second, 294 * time.Second, // alice's first ask: 429, the slowdown doubles
		60 * time.Second, 294 * time.Second,
		120 * time.Second, 294 * time.Second, // capped at 2 minutes
		120 * time.Second, 294 * time.Second, // the sixth waited out
		120 * time.Second, // the seventh 429 fails the sync
	}, slept)
}

// A sync that has read for MaxSyncDuration stops, keeping what it read.
func TestASyncThatRunsOutOfTimeKeepsWhatItRead(t *testing.T) {
	_, srv := newSite(t)
	store := &memStore{}
	start := time.Date(2026, 12, 15, 9, 33, 40, 0, time.UTC)
	calls := 0
	clock := func() time.Time {
		calls++
		if calls > 3 { // the start, then before the first two films
			return start.Add(letterboxd.MaxSyncDuration + time.Second)
		}
		return start
	}
	items, err := newList(t, srv, letterboxd.WithStore(store), letterboxd.WithClock(clock)).Fetch(t.Context())
	require.ErrorIs(t, err, letterboxd.ErrOutOfTime)
	assert.Nil(t, items)
	assert.Contains(t, err.Error(), "read 2 films' pages, 1 left")
	assert.Len(t, store.films, 2)
}

// A page that names no film is not an empty list: reading it as one would
// remove every film the list added.
func TestAPageWithNoFilmIsNotAList(t *testing.T) {
	s, srv := newSite(t)
	s.pages[listPath] = "film-spirited-away.html"
	_, err := newList(t, srv).Fetch(t.Context())
	require.ErrorIs(t, err, letterboxd.ErrNotAList)
}

// A list that answers anything but 200 fails the sync.
func TestAListThatIsGoneFailsTheSync(t *testing.T) {
	s, srv := newSite(t)
	delete(s.pages, listPath)
	_, err := newList(t, srv).Fetch(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "answered 404")
}

// A film whose page is gone is still listed, by its name and year alone.
func TestAFilmWhosePageIsGoneIsListedWithoutIDs(t *testing.T) {
	s, srv := newSite(t)
	delete(s.pages, "/film/spirited-away/")
	items, err := newList(t, srv).Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, importlist.Item{Title: "Spirited Away", Year: 2001}, items[1])
}

func sortedKeys(m map[string]letterboxd.Film) []string { return slices.Sorted(maps.Keys(m)) }
