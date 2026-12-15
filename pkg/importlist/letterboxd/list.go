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

// Package letterboxd is a pkg/importlist provider for a public list or
// watchlist on letterboxd.com.
//
// Letterboxd's API is granted by request and to no personal project
// (docs/research/metadata.md §3.5), so this reads the pages a browser
// does. A list's page names each film by its Letterboxd slug and display
// name ("Spirited Away (2001)"), 100 a page for a list and 28 for a
// watchlist, and links the next page; a film's own page carries its TMDB
// id and type on <body> and its IMDb id in a link. So a sync reads every
// page of the list, then the page of each film it has not read before.
//
// What a film's page said is kept in a [Store] between syncs (the import
// agent keeps it in NATS KV), so after the first sync a list costs its own
// pages and one page per newly listed film. Every request waits on the
// caller's [Limiter]. Letterboxd's Cloudflare answers too many with 429
// (error 1015, Retry-After about five minutes): on talos, 2026-12-15, the
// first sync's tenth request did, 45 seconds in at one request each 5
// seconds. So a 429 is waited out, as long as its Retry-After asks and at
// most [MaxRetryAfter], and every later request of the sync waits longer
// besides: 15 seconds after the first, doubling after each, up to
// [MaxSlowdown]. A sync gives up at its [MaxRateLimitWaits]th 429 or after
// [MaxSyncDuration], keeping what the film pages already said (written
// every [SaveEvery] films too, so a sync cut short keeps it), so the next
// sync goes on from there; a sync still lists all of a list or fails, since
// a film listed without its ids would be keyed apart from the one its ids
// added.
package letterboxd

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	// DefaultBaseURL is letterboxd.com.
	DefaultBaseURL = "https://letterboxd.com"

	// MaxPageBytes caps one page's body. A list's page of 100 films is
	// about 280 KB, a film's page about 300 KB.
	MaxPageBytes = 4 << 20

	// MaxPages caps how many pages of one list are read: 50 pages is
	// 5,000 films of a list, 1,400 of a watchlist.
	MaxPages = 50

	// MaxRetryAfter caps how long a 429 is waited out.
	MaxRetryAfter = 15 * time.Minute

	// defaultRetryAfter is the wait for a 429 that names none.
	defaultRetryAfter = 5 * time.Minute

	// MaxRateLimitWaits is how many 429s one sync waits out: the next
	// fails it.
	MaxRateLimitWaits = 6

	// firstSlowdown is the extra wait before every request after a sync's
	// first 429; it doubles after each later one, up to MaxSlowdown.
	firstSlowdown = 15 * time.Second

	// MaxSlowdown caps that extra wait.
	MaxSlowdown = 2 * time.Minute

	// SaveEvery is how many films' pages a sync reads between writes of
	// what it read to its Store.
	SaveEvery = 10

	// saveTimeout bounds one write to the Store.
	saveTimeout = 10 * time.Second

	// MaxSyncDuration bounds one sync's reading: past it the sync fails,
	// keeping what it read, and the next goes on.
	MaxSyncDuration = 3 * time.Hour
)

var (
	// ErrRateLimited is Letterboxd answering 429 more often than one sync
	// waits out.
	ErrRateLimited = errors.New("importlist/letterboxd: letterboxd is rate limiting this address")

	// ErrOutOfTime is a sync that read for MaxSyncDuration and had films
	// left to read.
	ErrOutOfTime = errors.New("importlist/letterboxd: the sync ran out of time")

	// ErrChallenged is Cloudflare's browser check ("Just a moment...") in
	// place of a page: nothing a client without a browser can pass.
	ErrChallenged = errors.New("importlist/letterboxd: letterboxd answered with a browser check")

	// ErrNotAList is a first page that lists no film: not a list, an
	// empty one, or markup this package no longer reads. It fails the
	// fetch rather than reading as an empty list, which would remove
	// every film the list added.
	ErrNotAList = errors.New("importlist/letterboxd: the page lists no film")

	// ErrResponseTooLarge is a page whose body passes MaxPageBytes.
	ErrResponseTooLarge = errors.New("importlist/letterboxd: page is larger than the cap")
)

// Film is what a film's page says about it.
type Film struct {
	// TMDB is its TMDB id; TMDBType is "movie" or "tv", which TMDB
	// namespace the id is in (Letterboxd lists some TV films and
	// miniseries).
	TMDB     string `json:"tmdb,omitempty"`
	TMDBType string `json:"tmdbType,omitempty"`
	IMDb     string `json:"imdb,omitempty"`
}

// Store keeps what film pages said between syncs, by film slug.
type Store interface {
	Load(ctx context.Context) (map[string]Film, error)
	// Save is handed the films of the current list only, so the store
	// holds no more than the list does.
	Save(ctx context.Context, films map[string]Film) error
}

// Limiter paces requests; *rate.Limiter is one.
type Limiter interface {
	Wait(ctx context.Context) error
}

// List is an ImportList over one Letterboxd list or watchlist.
type List struct {
	name    string
	path    string
	base    string
	client  *http.Client
	store   Store
	limiter Limiter
	sleep   func(ctx context.Context, d time.Duration) error
	now     func() time.Time
	// saveEvery is SaveEvery unless a test sets it.
	saveEvery int
	// waits counts the 429s this fetch waited out, and slowdown is the
	// extra wait before each request since the last. A List serves one
	// fetch (the import agent builds one per sync).
	waits    int
	slowdown time.Duration
}

// Option configures a List.
type Option func(*List)

// WithHTTPClient sets the client pages are fetched with.
func WithHTTPClient(c *http.Client) Option { return func(l *List) { l.client = c } }

// WithBaseURL replaces https://letterboxd.com, for tests.
func WithBaseURL(u string) Option { return func(l *List) { l.base = strings.TrimSuffix(u, "/") } }

// WithStore keeps film pages' answers between syncs. Without one every
// sync reads every film's page.
func WithStore(s Store) Option { return func(l *List) { l.store = s } }

// WithLimiter paces every request. Without one requests are not paced.
func WithLimiter(lim Limiter) Option { return func(l *List) { l.limiter = lim } }

// WithSaveEvery writes to the store every n films' pages, for tests.
func WithSaveEvery(n int) Option { return func(l *List) { l.saveEvery = max(n, 1) } }

// WithClock replaces the clock MaxSyncDuration is measured on, for tests.
func WithClock(now func() time.Time) Option { return func(l *List) { l.now = now } }

// WithSleep replaces how a 429's Retry-After and the slowdown after it are
// waited out, for tests.
func WithSleep(f func(ctx context.Context, d time.Duration) error) Option {
	return func(l *List) { l.sleep = f }
}

// New returns a List for cfg.URL, a letterboxd.com list or watchlist
// address; only its path is kept.
func New(name string, cfg importlist.LetterboxdConfig, opts ...Option) (*List, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Path == "" || u.Path == "/" {
		return nil, fmt.Errorf("importlist/letterboxd: %q is not a list's address", cfg.URL)
	}
	l := &List{
		name: name, path: strings.TrimSuffix(u.Path, "/") + "/", base: DefaultBaseURL,
		client: http.DefaultClient, sleep: sleepCtx, now: time.Now, saveEvery: SaveEvery,
	}
	for _, o := range opts {
		o(l)
	}
	return l, nil
}

// Name implements importlist.ImportList.
func (l *List) Name() string { return l.name }

// Kind implements importlist.ImportList: Letterboxd lists films.
func (l *List) Kind() commonv1.MediaKind { return commonv1.MediaKindMovie }

// Fetch implements importlist.ImportList.
func (l *List) Fetch(ctx context.Context) ([]importlist.Item, error) {
	ctx, span := tracing.Start(ctx, "importlist.letterboxd.fetch")
	defer span.End()
	deadline := l.now().Add(MaxSyncDuration)

	entries, err := l.entries(ctx)
	if err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}

	known := map[string]Film{}
	if l.store != nil {
		if known, err = l.store.Load(ctx); err != nil {
			tracing.RecordError(span, err)
			return nil, fmt.Errorf("importlist/letterboxd: load the films already read: %w", err)
		}
		if known == nil {
			known = map[string]Film{}
		}
	}
	films := make(map[string]Film, len(entries))
	// keep writes what is known to the store. Until a sync has read every
	// film's page it keeps the films it had besides (an interrupted pass
	// shrinks nothing); a complete one keeps the list's films only. It
	// writes on a context of its own, so a sync cut short by its pod's
	// stop (talos, 2026-12-15 10:45Z: 53 minutes read, then lost) still
	// keeps what it read.
	keep := func(complete bool) {
		if l.store == nil {
			return
		}
		all := films
		if !complete {
			all = maps.Clone(known)
			maps.Copy(all, films)
		}
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
		defer cancel()
		if err := l.store.Save(sctx, all); err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "importlist/letterboxd: could not keep the films read; the next sync reads them again",
				"err", err)
		}
	}
	var fetchErr error
	read := 0
	for _, e := range entries {
		if f, ok := known[e.slug]; ok {
			films[e.slug] = f
			continue
		}
		if l.now().After(deadline) {
			fetchErr = fmt.Errorf("%w: read %d films' pages, %d left for the next sync",
				ErrOutOfTime, read, len(entries)-len(films))
			break
		}
		f, found, err := l.film(ctx, e.slug)
		if err != nil {
			fetchErr = fmt.Errorf("%w (read %d films' pages; the next sync goes on from there)", err, read)
			break
		}
		read++
		if found {
			films[e.slug] = f
		}
		if read%l.saveEvery == 0 {
			keep(false)
		}
	}
	// What was read is kept even when a later page failed: the next sync
	// goes on from there.
	if read > 0 {
		keep(fetchErr == nil)
	}
	if fetchErr != nil {
		tracing.RecordError(span, fetchErr)
		return nil, fetchErr
	}

	items := make([]importlist.Item, 0, len(entries))
	for _, e := range entries {
		f := films[e.slug]
		if f.TMDBType != "" && f.TMDBType != "movie" {
			logging.FromContext(ctx).DebugContext(ctx, "importlist/letterboxd: skipping a film TMDB files as TV",
				"slug", e.slug, "tmdbType", f.TMDBType)
			continue
		}
		items = append(items, importlist.Item{
			Title: e.title, Year: e.year, ExternalIDs: importlist.ExternalIDs{TMDB: f.TMDB, IMDb: f.IMDb},
		})
	}
	return items, nil
}

// entry is one film a list's page names.
type entry struct {
	slug  string
	title string
	year  int32
}

var (
	// posterTag is the opening tag of one film on a list's page:
	// <div class="react-component" data-component-class="LazyPoster" ...
	// data-item-name="Spirited Away (2001)" data-item-slug="spirited-away" ...>.
	posterTag = regexp.MustCompile(`<div\b[^>]*\bdata-item-slug="[^"]*"[^>]*>`)
	// nextLink is the page's link to the next page; the last page has a
	// <span class="next"> instead.
	nextLink   = regexp.MustCompile(`<a class="next" href="([^"]+)"`)
	nameYear   = regexp.MustCompile(`^(.*\S)\s+\((\d{4})\)$`)
	bodyTag    = regexp.MustCompile(`<body\b[^>]*>`)
	imdbTitle  = regexp.MustCompile(`imdb\.com/title/(tt\d+)`)
	attrValues = map[string]*regexp.Regexp{}
)

// attr is the value of the attribute name in tag, unescaped.
func attr(tag, name string) string {
	re, ok := attrValues[name]
	if !ok {
		return ""
	}
	m := re.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1])
}

func init() {
	for _, n := range []string{"data-item-slug", "data-item-name", "data-tmdb-id", "data-tmdb-type"} {
		attrValues[n] = regexp.MustCompile(`\b` + n + `="([^"]*)"`)
	}
}

// entries reads every page of the list, in its order.
func (l *List) entries(ctx context.Context) ([]entry, error) {
	var out []entry
	seen := map[string]bool{}
	next := l.path
	for page := 1; next != ""; page++ {
		if page > MaxPages {
			logging.FromContext(ctx).WarnContext(ctx, "importlist/letterboxd: the list is longer than the page cap; reading its first pages only",
				"pages", MaxPages)
			break
		}
		body, status, err := l.get(ctx, next)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("importlist/letterboxd: %s answered %d", next, status)
		}
		n := 0
		for _, tag := range posterTag.FindAllString(body, -1) {
			slug := attr(tag, "data-item-slug")
			if slug == "" || seen[slug] {
				continue
			}
			seen[slug] = true
			n++
			e := entry{slug: slug, title: attr(tag, "data-item-name")}
			if m := nameYear.FindStringSubmatch(e.title); m != nil {
				y, _ := strconv.Atoi(m[2])
				e.title, e.year = m[1], int32(y)
			}
			out = append(out, e)
		}
		if page == 1 && n == 0 {
			return nil, ErrNotAList
		}
		next = ""
		if m := nextLink.FindStringSubmatch(body); m != nil {
			href := html.UnescapeString(m[1])
			// Only a later page of this same list is followed.
			if strings.HasPrefix(href, l.path+"page/") {
				next = href
			}
		}
	}
	return out, nil
}

// film reads one film's page. found is false for a film whose page is gone.
func (l *List) film(ctx context.Context, slug string) (f Film, found bool, err error) {
	path := "/film/" + url.PathEscape(slug) + "/"
	body, status, err := l.get(ctx, path)
	if err != nil {
		return Film{}, false, err
	}
	if status == http.StatusNotFound {
		return Film{}, false, nil
	}
	if status != http.StatusOK {
		return Film{}, false, fmt.Errorf("importlist/letterboxd: %s answered %d", path, status)
	}
	tag := bodyTag.FindString(body)
	f = Film{TMDB: attr(tag, "data-tmdb-id"), TMDBType: attr(tag, "data-tmdb-type")}
	if m := imdbTitle.FindStringSubmatch(body); m != nil {
		f.IMDb = m[1]
	}
	return f, true, nil
}

// get fetches path on the base URL, paced, waiting out a 429 up to
// MaxRateLimitWaits times a fetch.
func (l *List) get(ctx context.Context, path string) (string, int, error) {
	for {
		if l.limiter != nil {
			if err := l.limiter.Wait(ctx); err != nil {
				return "", 0, err
			}
		}
		if l.slowdown > 0 {
			if err := l.sleep(ctx, l.slowdown); err != nil {
				return "", 0, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.base+path, nil)
		if err != nil {
			return "", 0, err
		}
		req.Header.Set("Accept", "text/html")
		resp, err := l.client.Do(req)
		if err != nil {
			return "", 0, err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxPageBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			return "", 0, fmt.Errorf("importlist/letterboxd: read %s: %w", path, readErr)
		}
		if len(body) > MaxPageBytes {
			return "", 0, ErrResponseTooLarge
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			wait := retryAfter(resp.Header.Get("Retry-After"))
			if l.waits >= MaxRateLimitWaits {
				return "", 0, fmt.Errorf("%w: %d answers of 429, retry after %s", ErrRateLimited, l.waits+1, wait)
			}
			l.waits++
			l.slowdown = min(max(2*l.slowdown, firstSlowdown), MaxSlowdown)
			logging.FromContext(ctx).InfoContext(ctx, "importlist/letterboxd: rate limited; waiting it out, then slower",
				"path", path, "wait", wait, "waits", l.waits, "slowdown", l.slowdown)
			if err := l.sleep(ctx, wait); err != nil {
				return "", 0, err
			}
			continue
		}
		page := string(body)
		if strings.Contains(page, "<title>Just a moment...</title>") {
			return "", 0, ErrChallenged
		}
		return page, resp.StatusCode, nil
	}
}

// retryAfter reads a Retry-After of seconds, capped at MaxRetryAfter.
func retryAfter(v string) time.Duration {
	s, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || s <= 0 {
		return defaultRetryAfter
	}
	return min(time.Duration(s)*time.Second, MaxRetryAfter)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
