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

package libgen

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixture is a page or answer saved from the live site (shelf.xa,
// 2026-12-08), its scripts and styles cut.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "test", "data", "libgen", name))
	require.NoError(t, err)
	return b
}

func TestParseSearchReadsTheSitesRows(t *testing.T) {
	files, err := parseSearch(fixture(t, "search-weir.html"))
	require.NoError(t, err)
	require.Len(t, files, 25)

	first := files[0]
	assert.Equal(t, "Project Hail Mary", first.Title)
	assert.Equal(t, []string{"Andy Weir"}, first.AuthorNames())
	assert.Equal(t, 2021, first.Year)
	assert.Equal(t, "English", first.Language)
	assert.Equal(t, "epub", first.Extension)
	assert.Equal(t, TopicFiction, first.Topic)
	assert.Regexp(t, `^[0-9a-f]{32}$`, first.MD5)
	assert.NotZero(t, first.ID)
	assert.Greater(t, first.SizeBytes, int64(8<<20), "the row says 9 MB")
	assert.False(t, first.SizeExact)
	assert.False(t, first.AddedAt.IsZero())

	seen := map[string]bool{}
	exts := map[string]int{}
	for _, f := range files {
		assert.False(t, seen[f.MD5], "one row a file")
		seen[f.MD5] = true
		exts[f.Extension]++
		assert.Equal(t, "Project Hail Mary", f.Title)
	}
	assert.Equal(t, map[string]int{"epub": 14, "mobi": 7, "pdf": 3, "lit": 1}, exts)
}

func TestParseSearchReadsBooksWithSeriesAndISBNs(t *testing.T) {
	files, err := parseSearch(fixture(t, "search-books.html"))
	require.NoError(t, err)
	require.Len(t, files, 12)
	f := files[0]
	assert.Equal(t, "Harry Potter & the Chamber of Secrets", f.Title)
	assert.Equal(t, "Pottermore", f.Publisher)
	assert.Equal(t, 2012, f.Year)
	assert.Equal(t, 69, f.Pages)
	assert.Equal(t, int64(101778735), f.ID)
	assert.Equal(t, "47371bbbb9ece871b54e745157d2ba1c", f.MD5)
	assert.Contains(t, f.ISBNs, "9781781100080")
	assert.Equal(t, "J.K. Rowling [Potter, Harry & Secrets, the Chamber of] - Harry Potter & the Chamber of Secrets (Pottermore)", f.Locator)
	// The catalogue's author cell is its contributor's: this one is the
	// title's words, and it is reported as found.
	assert.Equal(t, []string{"Potter, Harry & Secrets, the Chamber of"}, f.AuthorNames())
	assert.Equal(t, "Dutch", files[1].Language)
}

func TestParseSearchReadsComics(t *testing.T) {
	files, err := parseSearch(fixture(t, "search-comics.html"))
	require.NoError(t, err)
	require.Len(t, files, 4)
	f := files[0]
	assert.Equal(t, TopicComics, f.Topic)
	assert.Equal(t, "Marvel Saga: Official History of Marvel Universe 1", f.Series)
	assert.Equal(t, "#1 1985-dec", f.Issue)
	assert.Equal(t, "Saga begins", f.Title)
	assert.Equal(t, "Marvel", f.Publisher)
	assert.Equal(t, 1985, f.Year)
	assert.Equal(t, "cbz", f.Extension)
	assert.Equal(t, "754888d5e1954d9921c2004cecb8eff0", f.MD5, "a comic's row links get.php, not ads.php")
	assert.Equal(t, int64(1478182), f.ID)
	assert.Equal(t, "The Marvel Saga The Official History of the Marvel Universe 001 (1985) - the saga begins - december", f.Locator)
}

func TestParseSearchOfNothingFound(t *testing.T) {
	body := fixture(t, "search-empty.html")
	require.True(t, isSitePage(body))
	files, err := parseSearch(body)
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestParseFiles(t *testing.T) {
	details, err := parseFiles(fixture(t, "files.json"))
	require.NoError(t, err)
	require.Len(t, details, 3)
	f := File{ID: 6087222, SizeBytes: 799 << 10}
	applyDetail(&f, details[6087222])
	assert.Equal(t, int64(817831), f.SizeBytes)
	assert.True(t, f.SizeExact)
	assert.Equal(t, "epub", f.Extension)
	assert.Equal(t, "Sisterhood of Dune_001.epub", f.Locator, "the contributor's folders are cut, whichever separator")
	assert.Equal(t, time.Date(2021, 6, 18, 15, 15, 37, 0, time.UTC), f.AddedAt)

	none, err := parseFiles([]byte("[]"))
	require.NoError(t, err)
	assert.Empty(t, none)
	_, err = parseFiles([]byte("<html>Just a moment...</html>"))
	assert.Error(t, err)
}

func TestPersonName(t *testing.T) {
	for in, want := range map[string]string{
		"Weir, Andy":            "Andy Weir",
		"Andy Weir,":            "Andy Weir",
		"Anderson, Kevin J":     "Kevin J Anderson",
		"Rowling, J.K.":         "J.K. Rowling",
		"Andy Weir":             "Andy Weir",
		"Potter, Harry, Junior": "Potter, Harry, Junior",
		// Two people in one cell, and a surname of several words: turned,
		// neither would be a name.
		"J.K. Rowling, Stephen Fry": "J.K. Rowling, Stephen Fry",
		"Le Guin, Ursula K.":        "Le Guin, Ursula K.",
		"  ":                        "",
	} {
		assert.Equal(t, want, PersonName(in), in)
	}
}

func TestDownloadLinkPatternFindsTheKeyedAddress(t *testing.T) {
	const md5 = "b11d1e075f7fcecbdc2874254c79ac72"
	re := regexp.MustCompile(DownloadLinkPattern(md5))
	m := re.FindSubmatch(fixture(t, "download-page.html"))
	require.NotNil(t, m)
	assert.Regexp(t, `^get\.php\?md5=`+md5+`&key=[A-Z0-9]{16}$`, string(m[1]))
	assert.Nil(t, re.FindSubmatch(fixture(t, "download-page-missing.html")), "an unknown checksum's page names no file")
	assert.Equal(t, "https://shelf.xa/ads.php?md5="+md5, DownloadPage("https://shelf.xa", strings.ToUpper(md5)))
}

func TestNormalizeMirror(t *testing.T) {
	for in, want := range map[string]string{
		"shelf.xa":                    "https://shelf.xa",
		"https://shelf.xc/":           "https://shelf.xc",
		"http://localhost:8080/x.php": "http://localhost:8080",
		" https://shelf.xb/index.php": "https://shelf.xb", //nolint:gocritic // the leading space is the case: a pasted address is trimmed
	} {
		got, err := NormalizeMirror(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	_, err := NormalizeMirror("ftp://shelf.xa")
	require.Error(t, err)
}

// site serves the fixtures as a mirror does.
func site(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		switch r.URL.Path {
		case "/index.php":
			if r.URL.Query().Get("req") == "" {
				_, _ = w.Write(fixture(t, "home.html"))
				return
			}
			_, _ = w.Write(fixture(t, "search-books.html"))
		case "/json.php":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("md5") == strings.Repeat("0", 32) {
				_, _ = w.Write([]byte("[]"))
				return
			}
			_, _ = w.Write(fixture(t, "files.json"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSearchFailsOverToTheNextMirrorAndStaysThere(t *testing.T) {
	var deadHits, challengeHits, goodHits atomic.Int32
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		deadHits.Add(1)
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	t.Cleanup(dead.Close)
	// A challenge answers 200 with a page that is not the catalogue's.
	challenge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		challengeHits.Add(1)
		_, _ = w.Write([]byte("<html><title>Just a moment...</title></html>"))
	}))
	t.Cleanup(challenge.Close)
	good := site(t, &goodHits)

	var waited []string
	c := &Client{
		Mirrors: []string{dead.URL, challenge.URL, good.URL},
		Wait: func(_ context.Context, host string) error {
			waited = append(waited, host)
			return nil
		},
	}
	files, err := c.Search(context.Background(), Query{Text: "Harry Potter Chamber of Secrets"})
	require.NoError(t, err)
	require.Len(t, files, 12)
	assert.Equal(t, int32(1), deadHits.Load())
	assert.Equal(t, int32(1), challengeHits.Load())
	assert.Equal(t, int32(2), goodHits.Load(), "the page, then the files' details")
	assert.Len(t, waited, 4, "the caller's limiter is asked before every request")

	// The mirror that answered is asked first from then on.
	_, err = c.Search(context.Background(), Query{Text: "again"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), deadHits.Load())
	assert.Equal(t, int32(1), challengeHits.Load())
	assert.Equal(t, []string{dead.URL, challenge.URL, good.URL}, c.MirrorList(), "the configured order is kept")
}

func TestSearchWithNoMirrorLeftIsUnavailable(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	t.Cleanup(dead.Close)
	c := &Client{Mirrors: []string{dead.URL}}
	_, err := c.Search(context.Background(), Query{Text: "anything"})
	require.ErrorIs(t, err, ErrUnavailable)
	assert.Contains(t, err.Error(), "status 403")

	_, err = (&Client{Mirrors: []string{"ftp://nope"}}).Search(context.Background(), Query{Text: "x"})
	assert.ErrorIs(t, err, ErrNoMirrors)
}

func TestSearchAsksNothingForAnEmptyQuery(t *testing.T) {
	var hits atomic.Int32
	c := &Client{Mirrors: []string{site(t, &hits).URL}}
	files, err := c.Search(context.Background(), Query{Text: "  "})
	require.NoError(t, err)
	assert.Empty(t, files)
	assert.Zero(t, hits.Load())
}

func TestSearchKeepsThePageWhenTheDetailsFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.php" {
			_, _ = w.Write(fixture(t, "search-books.html"))
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	files, err := (&Client{Mirrors: []string{srv.URL}}).Search(context.Background(), Query{Text: "potter"})
	require.NoError(t, err)
	require.Len(t, files, 12)
	assert.False(t, files[0].SizeExact)
	assert.Equal(t, int64(2<<20), files[0].SizeBytes)
}

func TestSearchPath(t *testing.T) {
	p := searchPath(Query{Text: " Andy Weir  Project Hail Mary ", Topics: []Topic{TopicFiction, "zz", TopicComics}, PerPage: 7}, 3)
	assert.Equal(t, "/index.php?columns%5B%5D=t&columns%5B%5D=a&columns%5B%5D=s&columns%5B%5D=i&filesuns=all&objects%5B%5D=f&page=3&req=Andy+Weir++Project+Hail+Mary&res=25&topics%5B%5D=f&topics%5B%5D=c", p)
	first := searchPath(Query{Text: "x"}, 1)
	assert.Contains(t, first, "topics%5B%5D=l&topics%5B%5D=f")
	assert.NotContains(t, first, "page=")
}

// paged serves the three pages the site listed for one query on 2026-12-30
// (shelf.xb: 25, 25 and 24 files of 74), each under its page number, and
// counts the requests for each. broken, when set, answers for a page first.
func paged(t *testing.T, pages *[5]atomic.Int32, details *atomic.Int32, broken func(page int, w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.php":
			n := 1
			if p := r.URL.Query().Get("page"); p != "" {
				n, _ = strconv.Atoi(p)
			}
			if n < 1 || n > 3 {
				t.Errorf("asked for page %d of 3", n)
				http.NotFound(w, r)
				return
			}
			pages[n].Add(1)
			if broken != nil && broken(n, w, r) {
				return
			}
			_, _ = w.Write(fixture(t, "search-pages-"+strconv.Itoa(n)+".html"))
		case "/json.php":
			if details != nil {
				details.Add(1)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("[]"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestParsePageReadsTheSitesCountOfItsPages(t *testing.T) {
	for n, rows := range map[int]int{1: 25, 2: 25, 3: 24} {
		pg, err := parsePage(fixture(t, "search-pages-"+strconv.Itoa(n)+".html"))
		require.NoError(t, err)
		assert.Equal(t, rows, pg.rows, "page %d", n)
		assert.Len(t, pg.files, rows, "page %d", n)
		assert.Equal(t, 3, pg.pages, "page %d", n)
	}
	empty, err := parsePage(fixture(t, "search-empty.html"))
	require.NoError(t, err)
	assert.Zero(t, empty.rows)
	assert.Zero(t, empty.pages)
}

// The site serves 25 files a page whatever is asked, so a search for 100
// reads the pages that hold them and stops at the site's last.
func TestSearchReadsTheSitesPagesToItsLast(t *testing.T) {
	var pages [5]atomic.Int32
	var details atomic.Int32
	c := &Client{Mirrors: []string{paged(t, &pages, &details, nil).URL}}
	files, err := c.Search(context.Background(), Query{Text: "Fyodor Dostoyevsky The Idiot"})
	require.NoError(t, err)
	require.Len(t, files, 74)
	ids := map[int64]bool{}
	for _, f := range files {
		ids[f.ID] = true
	}
	assert.Len(t, ids, 74, "every file once")
	for n := 1; n <= 3; n++ {
		assert.Equal(t, int32(1), pages[n].Load(), "page %d", n)
	}
	assert.Equal(t, int32(1), details.Load(), "the details are asked once, for every page's files")

	// The first page's files come first, as the site orders them.
	one, err := parsePage(fixture(t, "search-pages-1.html"))
	require.NoError(t, err)
	assert.Equal(t, one.files[0].MD5, files[0].MD5)
	assert.Equal(t, one.files[24].MD5, files[24].MD5)
}

func TestSearchReadsOnlyThePagesAskedFor(t *testing.T) {
	var pages [5]atomic.Int32
	c := &Client{Mirrors: []string{paged(t, &pages, nil, nil).URL}}

	files, err := c.Search(context.Background(), Query{Text: "idiot", PerPage: 50})
	require.NoError(t, err)
	assert.Len(t, files, 50)
	assert.Equal(t, []int32{1, 1, 0}, []int32{pages[1].Load(), pages[2].Load(), pages[3].Load()})

	// The second page of 50 is the site's third and fourth; it has three.
	files, err = c.Search(context.Background(), Query{Text: "idiot", PerPage: 50, Page: 2})
	require.NoError(t, err)
	assert.Len(t, files, 24)
	assert.Equal(t, []int32{1, 1, 1}, []int32{pages[1].Load(), pages[2].Load(), pages[3].Load()})

	files, err = c.Search(context.Background(), Query{Text: "idiot", PerPage: 25, Page: 2})
	require.NoError(t, err)
	assert.Len(t, files, 25)
	assert.Equal(t, []int32{1, 2, 1}, []int32{pages[1].Load(), pages[2].Load(), pages[3].Load()})
}

func TestSearchKeepsThePagesReadWhenALaterOneFails(t *testing.T) {
	var pages [5]atomic.Int32
	srv := paged(t, &pages, nil, func(page int, w http.ResponseWriter, _ *http.Request) bool {
		if page < 2 {
			return false
		}
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return true
	})
	files, err := (&Client{Mirrors: []string{srv.URL}}).Search(context.Background(), Query{Text: "idiot"})
	require.NoError(t, err)
	assert.Len(t, files, 25)
	assert.Equal(t, int32(1), pages[2].Load())
	assert.Zero(t, pages[3].Load(), "nothing is asked past the page that did not come")
}

// A page that hangs until the caller's deadline costs the pages after it,
// not the ones read: before, the deadline was the whole search's error.
func TestSearchKeepsThePagesReadWhenTheDeadlinePasses(t *testing.T) {
	var pages [5]atomic.Int32
	var details atomic.Int32
	srv := paged(t, &pages, &details, func(page int, _ http.ResponseWriter, r *http.Request) bool {
		if page < 2 {
			return false
		}
		<-r.Context().Done()
		return true
	})
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	files, err := (&Client{Mirrors: []string{srv.URL}}).Search(ctx, Query{Text: "idiot"})
	require.NoError(t, err)
	assert.Len(t, files, 25)
	assert.False(t, files[0].SizeExact)
	assert.Zero(t, details.Load(), "no request is sent once the deadline has passed")

	// A caller that went away is told so, whatever was read.
	ctx2, cancel2 := context.WithCancel(context.Background())
	srv2 := paged(t, &pages, nil, func(page int, _ http.ResponseWriter, r *http.Request) bool {
		if page < 2 {
			return false
		}
		cancel2()
		<-r.Context().Done()
		return true
	})
	_, err = (&Client{Mirrors: []string{srv2.URL}}).Search(ctx2, Query{Text: "idiot"})
	require.ErrorIs(t, err, context.Canceled)
}

// With a deadline too near for another page and the details after it, the
// search stops at what it has and still reads the details.
func TestSearchStopsPagingWhenTheDeadlineLeavesNoTime(t *testing.T) {
	var pages [5]atomic.Int32
	var details atomic.Int32
	srv := paged(t, &pages, &details, func(int, http.ResponseWriter, *http.Request) bool {
		time.Sleep(250 * time.Millisecond)
		return false
	})
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	files, err := (&Client{Mirrors: []string{srv.URL}}).Search(ctx, Query{Text: "idiot"})
	require.NoError(t, err)
	assert.Len(t, files, 50, "two pages of 250 ms fit; a third and the details would not")
	assert.Zero(t, pages[3].Load())
	assert.Equal(t, int32(1), details.Load())
}

// The first mirror hangs. The caller's deadline is the client's own timeout
// (as the search fan-out's is), and the next mirror still gets its turn.
func TestSearchFailsOverFromAMirrorThatHangsInsideTheDeadline(t *testing.T) {
	var hungHits atomic.Int32
	hung := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		hungHits.Add(1)
		<-r.Context().Done()
	}))
	t.Cleanup(hung.Close)
	var goodHits atomic.Int32
	good := site(t, &goodHits)

	c := &Client{Mirrors: []string{hung.URL, good.URL}, Timeout: 2 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	files, err := c.Search(ctx, Query{Text: "Harry Potter Chamber of Secrets"})
	require.NoError(t, err)
	require.Len(t, files, 12)
	assert.Equal(t, int32(1), hungHits.Load())
	assert.Equal(t, int32(2), goodHits.Load(), "the page, and the details after it")

	// The mirror that answered is asked first from then on.
	_, err = c.Search(context.Background(), Query{Text: "again"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), hungHits.Load())
}

func TestLookup(t *testing.T) {
	c := &Client{Mirrors: []string{site(t, nil).URL}}
	f, err := c.Lookup(context.Background(), "B11D1E075F7FCECBDC2874254C79AC72")
	require.NoError(t, err)
	assert.Equal(t, int64(6087222), f.ID)
	assert.Equal(t, int64(817831), f.SizeBytes)
	_, err = c.Lookup(context.Background(), strings.Repeat("0", 32))
	require.ErrorIs(t, err, ErrNotFound)
	_, err = c.Lookup(context.Background(), "not-a-checksum")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestProbe(t *testing.T) {
	good := site(t, nil)
	m, found, err := (&Client{Mirrors: []string{"http://127.0.0.1:1", good.URL}, Timeout: 2 * time.Second}).Probe(context.Background())
	require.NoError(t, err)
	assert.Equal(t, good.URL, m)
	assert.Empty(t, found, "a mirror asked by its address has no name another domain could share")
}
