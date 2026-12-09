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

// Package libgen is a client of the Library Genesis catalogue as the
// libgen.li family of sites serves it (ADR-0031): a file search over the
// site's own search page and JSON interface, and the address of a file's
// download page on each mirror.
//
// # Mirrors
//
// The catalogue is one database behind several domains, and domains come
// and go: a client that knows one of them stops working the day it does.
// [DefaultMirrors] is every domain of the family known to answer, in the
// order to ask them (probed 2026-12-08):
//
//	libgen.li, libgen.bz   plain nginx, no challenge
//	libgen.la, libgen.gl   behind Cloudflare, answered a plain client
//	libgen.vg              listed as up by the mirror monitors
//	libgen.ac              answers a plain client with a challenge (libgen.mx redirects to it)
//
// A request goes to the mirror that answered last, then to each of the
// others in order: a timeout, a refusal, a challenge, a server error or a
// page that is not the site's own moves on to the next ([ErrUnavailable]
// when none is left).
//
// [RetiredDomains] are the domains this client must not be pointed at
// without thought, and never is by default: the older libgen.rs family
// (libgen.rs, libgen.is, libgen.st) and its download hosts, dead since
// December 2024, and the domains taken from the project since, which now
// answer for whoever holds them.
//
// # What it reads
//
// A search is one GET of /index.php (the page of up to 100 files) and one
// of /json.php for those files' exact size, extension, original file name
// and date; the second is an enrichment, and its failure leaves the page's
// own rounded figures. The catalogue's metadata is its contributors': an
// author cell may hold "Weir, Andy", "Andy Weir," or the title's words
// reshuffled, and this package reports it as found ([File.AuthorNames]
// puts the well-formed cases in reading order). Whether a file is the book
// someone wants is the caller's judgement.
//
// The caller owns rate limiting ([Client.Wait]) and the HTTP client; every
// body is read through a cap.
package libgen

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/redact"
)

// DefaultMirrors is every domain of the libgen.li family known to answer,
// in the order to ask them.
var DefaultMirrors = []string{
	"https://libgen.li",
	"https://libgen.bz",
	"https://libgen.la",
	"https://libgen.gl",
	"https://libgen.vg",
	"https://libgen.ac",
}

// RetiredDomains are the Library Genesis domains that no longer serve the
// catalogue: dead, parked, or taken from the project. None is in
// DefaultMirrors.
var RetiredDomains = []string{
	// The libgen.rs family and its download hosts: unreachable since
	// December 2024.
	"libgen.rs", "libgen.is", "libgen.st", "libgen.gs", "libgen.pm", "libgen.org",
	// Parked.
	"libgen.lc",
	// Taken from the project: they answer for whoever holds them now.
	"library.lol", "libgen.rocks", "libgen.fun", "books.ms",
}

// Topic is one collection of the catalogue.
type Topic string

// The catalogue's collections, by the letter its search form knows them by.
const (
	TopicSciTech    Topic = "l"
	TopicFiction    Topic = "f"
	TopicComics     Topic = "c"
	TopicMagazines  Topic = "m"
	TopicArticles   Topic = "a"
	TopicStandards  Topic = "s"
	TopicFictionRus Topic = "r"
)

// Topics is every collection, in the search form's order.
var Topics = []Topic{TopicSciTech, TopicFiction, TopicComics, TopicArticles, TopicMagazines, TopicFictionRus, TopicStandards}

// Valid reports a collection the catalogue has.
func (t Topic) Valid() bool {
	return slices.Contains(Topics, t)
}

// Errors.
var (
	// ErrUnavailable means no mirror answered the request: each is down,
	// refusing, challenging or answering with something that is not the
	// site. It may pass.
	ErrUnavailable = errors.New("libgen: no mirror answered")
	// ErrNotFound means the catalogue has no such file.
	ErrNotFound = errors.New("libgen: no such file")
	// ErrNoMirrors means the client was given no mirror to ask.
	ErrNoMirrors = errors.New("libgen: no mirror configured")
	// ErrTooLarge means a mirror's answer exceeded the cap it is read through.
	ErrTooLarge = errors.New("libgen: response exceeds the configured maximum")
)

const (
	// maxPageBytes caps a search page: 100 rows are about 350 KB.
	maxPageBytes = 8 << 20
	// maxJSONBytes caps a json.php answer: 100 files with every field are
	// about 120 KB.
	maxJSONBytes = 8 << 20
	// maxDrainBytes bounds what is discarded of a body before it is closed.
	maxDrainBytes = 64 << 10
	// DefaultTimeout bounds one request to one mirror.
	DefaultTimeout = 30 * time.Second
	// DefaultUserAgent is sent when the client has none: the mirrors serve
	// a browser and turn away a library's default.
	DefaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
)

// Client asks the catalogue's mirrors. The zero value asks DefaultMirrors
// with http.DefaultClient; it is safe for concurrent use.
type Client struct {
	// Mirrors are the sites to ask, in order, each an origin such as
	// "https://libgen.li". Empty means DefaultMirrors.
	Mirrors []string

	// HTTP is the client every request goes through; nil means
	// http.DefaultClient.
	HTTP *http.Client

	// UserAgent is sent on every request; "" means DefaultUserAgent.
	UserAgent string

	// Timeout bounds one request to one mirror; 0 means DefaultTimeout.
	Timeout time.Duration

	// Wait is the caller's rate limit: it is called with a mirror's host
	// before each request to it and returns when the request may go. nil
	// paces nothing.
	Wait func(ctx context.Context, host string) error

	mu        sync.Mutex
	preferred string
}

// MirrorList is the mirrors the client asks, normalised, in its configured
// order.
func (c *Client) MirrorList() []string {
	list := c.Mirrors
	if len(list) == 0 {
		list = DefaultMirrors
	}
	out := make([]string, 0, len(list))
	for _, m := range list {
		origin, err := NormalizeMirror(m)
		if err != nil || contains(out, origin) {
			continue
		}
		out = append(out, origin)
	}
	return out
}

// mirrors is MirrorList with the mirror that answered last first.
func (c *Client) mirrors() ([]string, error) {
	out := c.MirrorList()
	if len(out) == 0 {
		return nil, ErrNoMirrors
	}
	c.mu.Lock()
	pref := c.preferred
	c.mu.Unlock()
	if pref == "" || out[0] == pref || !contains(out, pref) {
		return out, nil
	}
	ordered := make([]string, 0, len(out))
	ordered = append(ordered, pref)
	for _, m := range out {
		if m != pref {
			ordered = append(ordered, m)
		}
	}
	return ordered, nil
}

func contains(list []string, s string) bool {
	return slices.Contains(list, s)
}

// NormalizeMirror reads a mirror as its origin: "libgen.li",
// "https://libgen.li/" and "https://libgen.li/index.php" are all
// "https://libgen.li". A bare host is https.
func NormalizeMirror(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("libgen: empty mirror")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("libgen: mirror %q is not an address", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("libgen: mirror %q is not http or https", raw)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// Retired reports whether mirror's host is one of RetiredDomains or under
// one.
func Retired(mirror string) bool {
	origin, err := NormalizeMirror(mirror)
	if err != nil {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := u.Hostname()
	for _, d := range RetiredDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// each asks every mirror in turn for path (with its query) and hands the
// first body accept takes to it; a mirror whose body accept refuses is as
// good as down. It returns the mirror that answered.
func (c *Client) each(ctx context.Context, path string, limit int64, accept func(mirror string, body []byte) error) (string, error) {
	mirrors, err := c.mirrors()
	if err != nil {
		return "", err
	}
	var failures []string
	for _, m := range mirrors {
		body, err := c.get(ctx, m+path, limit)
		if err == nil {
			err = accept(m, body)
		}
		if err == nil {
			c.mu.Lock()
			c.preferred = m
			c.mu.Unlock()
			return m, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, ErrNotFound) {
			// The site answered, and its answer is that there is none:
			// every mirror reads the same database.
			c.mu.Lock()
			c.preferred = m
			c.mu.Unlock()
			return m, err
		}
		failures = append(failures, redact.Host(m)+": "+err.Error())
	}
	return "", fmt.Errorf("%w: %s", ErrUnavailable, strings.Join(failures, "; "))
}

// get reads one address through the cap.
func (c *Client) get(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	host := redact.Host(rawURL)
	if c.Wait != nil {
		if err := c.Wait(ctx, host); err != nil {
			return nil, err
		}
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("the address does not make a request")
	}
	ua := c.UserAgent
	if ua == "" {
		ua = DefaultUserAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.7")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("no answer in %s", timeout)
		}
		return nil, redact.ErrHost(err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBytes))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("no whole answer in %s", timeout)
		}
		return nil, fmt.Errorf("read: %w", redact.ErrHost(err))
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%w (%d bytes)", ErrTooLarge, limit)
	}
	return body, nil
}

// Probe asks the mirrors for the site's search page and returns the one
// that served it: the client's reachability check.
func (c *Client) Probe(ctx context.Context) (string, error) {
	return c.each(ctx, "/index.php", maxPageBytes, func(_ string, body []byte) error {
		if !isSitePage(body) {
			return errNotTheSite
		}
		return nil
	})
}

// DownloadPage is the address of a file's download page on a mirror: the
// page that names the file's own address with a key good for a short time.
func DownloadPage(mirror, md5 string) string {
	return mirror + "/ads.php?md5=" + url.QueryEscape(strings.ToLower(md5))
}

// DownloadLinkPattern is a regular expression that finds the file's address
// on its download page (DownloadPage): its first submatch is the address,
// relative to the page.
func DownloadLinkPattern(md5 string) string {
	return `href="(/?get\.php\?md5=` + strings.ToLower(md5) + `&(?:amp;)?key=[A-Za-z0-9]+)"`
}

// InfoPage is the address of a file's page on a mirror, for a person.
func InfoPage(mirror string, fileID int64) string {
	return fmt.Sprintf("%s/file.php?id=%d", mirror, fileID)
}
