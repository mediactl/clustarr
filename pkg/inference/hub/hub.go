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

// Package hub turns "hf://owner/repo[:tag]" into GGUF files on disk: it asks
// a Hugging Face hub which file a tag names and downloads it, with its other
// splits, resuming what an earlier run left behind (ADR-0035).
//
// The files go to a model cache on a volume of its own, never the media
// library, so they are written here rather than through pkg/fsops. One
// process at a time writes a given directory.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	// DefaultBase is the hub a Client with no Base asks.
	DefaultBase = "https://huggingface.co"

	// manifestUserAgent is what the manifest route answers with a ggufFile to.
	manifestUserAgent = "llama-cpp"
	userAgent         = "clustarr"

	maxManifestBytes = 4 << 20
	maxTreeBytes     = 16 << 20
	maxTreePages     = 100
	maxSplits        = 1000

	headerTimeout = 30 * time.Second
	maxRedirects  = 10
)

var (
	// ErrAuth is a 401 or 403: the repository is gated or private.
	ErrAuth = errors.New("hub: not authorised")
	// ErrNotFound is a 404.
	ErrNotFound = errors.New("hub: not found")
	// ErrNoGGUF is a manifest or listing without the GGUF file asked for.
	ErrNoGGUF = errors.New("hub: no GGUF file")
	// ErrResponseTooLarge is an answer over its cap.
	ErrResponseTooLarge = errors.New("hub: response body exceeds size limit")
	// ErrChecksum is a file whose SHA-256 is not the hub's. It was deleted.
	ErrChecksum = errors.New("hub: checksum mismatch")
	// ErrUnsafePath is a repository or file path that is malformed or would
	// leave the download directory.
	ErrUnsafePath = errors.New("hub: unsafe path")
)

// File is one file of a model as the hub lists it.
type File struct {
	Path   string // within the repository: "UD-IQ4_XS/Model-UD-IQ4_XS-00001-of-00002.gguf"
	Size   int64
	SHA256 string // lower-case hex; empty if the hub gave none
}

// Client talks to one hub. The zero value asks DefaultBase anonymously.
type Client struct {
	HTTP  *http.Client // nil: a client with sane timeouts for headers, none for the body
	Base  string       // "" means https://huggingface.co
	Token string       // a gated repository's token; sent as "Authorization: Bearer"
	// Limiter, when set, is waited on before each request. The caller owns
	// rate limiting: nil means none.
	Limiter *rate.Limiter
	// Backoff is the wait before retry n (0 for the first) of a download;
	// nil means 1s, 2s, 4s and so on.
	Backoff func(n int) time.Duration
}

var namePart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func validName(s string) bool { return namePart.MatchString(s) && s != "." && s != ".." }

func validRepo(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	return ok && validName(owner) && validName(name)
}

// validPath reports whether p is a clean, relative, slash-separated path that
// stays below where it is joined.
func validPath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") {
		return false
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// ParseSource splits "hf://owner/repo[:tag]" (also accepts it without the
// scheme). The tag is empty when the source names none.
func ParseSource(s string) (repo, tag string, err error) {
	rest := strings.TrimPrefix(s, "hf://")
	repo, tag, tagged := strings.Cut(rest, ":")
	if !validRepo(repo) || (tagged && !validName(tag)) {
		return "", "", fmt.Errorf("hub: source %q: want hf://owner/repo[:tag]", s)
	}
	return repo, tag, nil
}

type lfs struct {
	SHA256 string `json:"sha256"` // the manifest's name for it
	OID    string `json:"oid"`    // the tree listing's
	Size   int64  `json:"size"`
}

type manifest struct {
	GGUFFile *struct {
		Name string `json:"rfilename"`
		Size int64  `json:"size"`
		LFS  *lfs   `json:"lfs"`
	} `json:"ggufFile"`
}

type treeEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *lfs   `json:"lfs"`
}

var splitName = regexp.MustCompile(`-(\d{5})-of-(\d{5})\.gguf$`)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func newFile(p string, size int64, sum string) (File, error) {
	if !validPath(p) {
		return File{}, fmt.Errorf("%w: file %q", ErrUnsafePath, p)
	}
	if size <= 0 {
		return File{}, fmt.Errorf("hub: file %s: the hub gave no size", p)
	}
	sum = strings.ToLower(sum)
	if sum != "" && !sha256Hex.MatchString(sum) {
		return File{}, fmt.Errorf("hub: file %s: the hub's checksum %q is not a SHA-256", p, sum)
	}
	return File{Path: p, Size: size, SHA256: sum}, nil
}

// Resolve asks the hub which GGUF file a tag of a repository names, and
// returns it with its other splits, first split first. An empty tag is
// "latest".
func (c *Client) Resolve(ctx context.Context, repo, tag string) ([]File, error) {
	ctx, span := tracing.Start(ctx, "hub.resolve")
	defer span.End()
	files, err := c.resolve(ctx, repo, tag)
	if err != nil {
		tracing.RecordError(span, err)
		return nil, fmt.Errorf("hub: resolve %s:%s: %w", repo, tagOrLatest(tag), err)
	}
	return files, nil
}

func tagOrLatest(tag string) string {
	if tag == "" {
		return "latest"
	}
	return tag
}

func (c *Client) resolve(ctx context.Context, repo, tag string) ([]File, error) {
	tag = tagOrLatest(tag)
	if !validRepo(repo) || !validName(tag) {
		return nil, fmt.Errorf("%w: repository or tag", ErrUnsafePath)
	}
	hc, done := c.httpClient()
	defer done()

	var m manifest
	header := http.Header{"User-Agent": {manifestUserAgent}, "Accept": {"application/json"}}
	if _, err := c.getJSON(ctx, hc, c.base()+"/v2/"+repo+"/manifests/"+tag, header, maxManifestBytes, &m); err != nil {
		return nil, err
	}
	g := m.GGUFFile
	if g == nil || g.Name == "" {
		return nil, fmt.Errorf("%w: the manifest names none", ErrNoGGUF)
	}

	split := splitName.FindStringSubmatchIndex(g.Name)
	if split == nil {
		size, sum := g.Size, ""
		if g.LFS != nil {
			sum = g.LFS.SHA256
			if size == 0 {
				size = g.LFS.Size
			}
		}
		f, err := newFile(g.Name, size, sum)
		if err != nil {
			return nil, err
		}
		return []File{f}, nil
	}
	return c.splits(ctx, hc, repo, g.Name, split)
}

// splits lists every part of the split model name is one of, split being
// splitName's match in it.
func (c *Client) splits(ctx context.Context, hc *http.Client, repo, name string, split []int) ([]File, error) {
	if !validPath(name) {
		return nil, fmt.Errorf("%w: file %q", ErrUnsafePath, name)
	}
	count, err := strconv.Atoi(name[split[4]:split[5]])
	if err != nil || count < 1 || count > maxSplits {
		return nil, fmt.Errorf("hub: file %s: bad split count", name)
	}

	next := c.base() + "/api/models/" + repo + "/tree/main"
	if dir := path.Dir(name); dir != "." {
		next += "/" + escapePath(dir)
	}
	listed := map[string]treeEntry{}
	for page := 0; next != ""; page++ {
		if page == maxTreePages {
			return nil, fmt.Errorf("hub: file listing runs past %d pages", maxTreePages)
		}
		var entries []treeEntry
		header := http.Header{"User-Agent": {userAgent}, "Accept": {"application/json"}}
		h, err := c.getJSON(ctx, hc, next, header, maxTreeBytes, &entries)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.Type == "file" {
				listed[e.Path] = e
			}
		}
		if next, err = c.nextPage(h.Get("Link")); err != nil {
			return nil, err
		}
	}

	files := make([]File, 0, count)
	for i := 1; i <= count; i++ {
		p := name[:split[2]] + fmt.Sprintf("%05d", i) + name[split[3]:]
		e, ok := listed[p]
		if !ok {
			return nil, fmt.Errorf("%w: split %s is not in the repository", ErrNoGGUF, p)
		}
		size, sum := e.Size, ""
		if e.LFS != nil {
			sum = e.LFS.OID
			if e.LFS.Size > 0 {
				size = e.LFS.Size
			}
		}
		f, err := newFile(p, size, sum)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

var nextLink = regexp.MustCompile(`<([^>]*)>\s*;\s*rel="next"`)

// nextPage is the listing's next page from a Link header, or "". It must be
// on the hub: the token goes with it.
func (c *Client) nextPage(link string) (string, error) {
	m := nextLink.FindStringSubmatch(link)
	if m == nil {
		return "", nil
	}
	base, err := url.Parse(c.base() + "/")
	if err != nil {
		return "", fmt.Errorf("hub: base URL: %w", err)
	}
	u, err := base.Parse(m[1])
	if err != nil || u.Scheme != base.Scheme || u.Host != base.Host {
		return "", errors.New("hub: the file listing's next page is not on the hub")
	}
	return u.String(), nil
}

func (c *Client) base() string {
	if c.Base == "" {
		return DefaultBase
	}
	return strings.TrimRight(c.Base, "/")
}

func escapePath(p string) string {
	segs := strings.Split(p, "/")
	for i := range segs {
		segs[i] = url.PathEscape(segs[i])
	}
	return strings.Join(segs, "/")
}

// httpClient is the client one operation uses, and what releases it. It drops
// the token on a redirect to any other host: net/http alone keeps it for a
// subdomain and for another port.
func (c *Client) httpClient() (*http.Client, func()) {
	var hc http.Client
	done := func() {}
	if c.HTTP != nil {
		hc = *c.HTTP
	} else if t, ok := http.DefaultTransport.(*http.Transport); ok {
		own := t.Clone()
		own.ResponseHeaderTimeout = headerTimeout
		hc.Transport = own
		done = own.CloseIdleConnections
	}
	check := hc.CheckRedirect
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
			req.Header.Del("Authorization")
		}
		if check != nil {
			return check(req, via)
		}
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		return nil
	}
	return &hc, done
}

// do waits on the limiter and sends one GET. Its error names rawURL without
// the query, and never a redirect target, whose query is a signed credential.
func (c *Client) do(ctx context.Context, hc *http.Client, rawURL string, header http.Header) (*http.Response, error) {
	if c.Limiter != nil {
		if err := c.Limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("wait for rate limiter: %w", err)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header = header
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		bare, _, _ := strings.Cut(rawURL, "?")
		return nil, fmt.Errorf("GET %s: %w", bare, err)
	}
	return resp, nil
}

func (c *Client) statusError(code int) error {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		if c.Token == "" {
			return fmt.Errorf("%w: status %d: the repository needs a token", ErrAuth, code)
		}
		return fmt.Errorf("%w: status %d: the token was refused", ErrAuth, code)
	case http.StatusNotFound:
		return fmt.Errorf("%w: status %d: no such repository, tag or file", ErrNotFound, code)
	default:
		return fmt.Errorf("unexpected status %d", code)
	}
}

func (c *Client) getJSON(ctx context.Context, hc *http.Client, rawURL string, header http.Header, limit int64, out any) (http.Header, error) {
	resp, err := c.do(ctx, hc, rawURL, header)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, c.statusError(resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read answer: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%w: over %d bytes", ErrResponseTooLarge, limit)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return nil, fmt.Errorf("decode answer: %w", err)
	}
	return resp.Header, nil
}
