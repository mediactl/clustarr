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

package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const repo = "acme/model-GGUF"

var payload = []byte("0123456789abcdefghijklmnopqrstuvwxyz")

func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func file(path string) File {
	return File{Path: path, Size: int64(len(payload)), SHA256: sumOf(payload)}
}

func reply(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

// recorder is a hub that records each request's headers.
type recorder struct {
	*httptest.Server
	mu      sync.Mutex
	headers []http.Header
}

func serve(t *testing.T, h func(w http.ResponseWriter, r *http.Request, n int)) *recorder {
	t.Helper()
	rec := &recorder{}
	rec.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.headers = append(rec.headers, r.Header.Clone())
		n := len(rec.headers)
		rec.mu.Unlock()
		h(w, r, n)
	}))
	t.Cleanup(rec.Close)
	return rec
}

func (r *recorder) client() *Client {
	return &Client{Base: r.URL, Backoff: func(int) time.Duration { return 0 }}
}

// ranged answers a Range request the way the hub's CDN does.
func ranged(w http.ResponseWriter, r *http.Request, body []byte) {
	spec, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes=")
	if !ok {
		_, _ = w.Write(body)
		return
	}
	from, _ := strconv.Atoi(strings.TrimSuffix(spec, "-"))
	if from >= len(body) {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(body)-1, len(body)))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(body[from:])
}

func TestParseSource(t *testing.T) {
	tests := []struct {
		in, repo, tag string
		ok            bool
	}{
		{"hf://acme/model-GGUF", "acme/model-GGUF", "", true},
		{"hf://acme/model-GGUF:Q4_K_M", "acme/model-GGUF", "Q4_K_M", true},
		{"acme/model.v2:UD-IQ4_XS", "acme/model.v2", "UD-IQ4_XS", true},
		{"", "", "", false},
		{"hf://", "", "", false},
		{"hf://acme", "", "", false},
		{"hf://acme/", "", "", false},
		{"hf://acme/model/extra", "", "", false},
		{"hf://acme/model:", "", "", false},
		{"hf://acme/model:a/b", "", "", false},
		{"hf://../model", "", "", false},
		{"hf://acme/..", "", "", false},
		{"https://huggingface.co/acme/model", "", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			r, tag, err := ParseSource(tc.in)
			assert.Equal(t, tc.ok, err == nil, "err: %v", err)
			assert.Equal(t, tc.repo, r)
			assert.Equal(t, tc.tag, tag)
		})
	}
}

func TestResolveSingle(t *testing.T) {
	sum := sumOf(payload)
	srv := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		assert.Equal(t, "/v2/"+repo+"/manifests/latest", r.URL.Path)
		assert.Equal(t, "llama-cpp", r.Header.Get("User-Agent"))
		assert.Equal(t, "application/json", r.Header.Get("Accept"))
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		reply(w, `{"ggufFile":{"rfilename":"m-Q4.gguf","size":36,"lfs":{"sha256":%q,"size":36}},"mmprojFile":{"rfilename":"p.gguf"}}`, sum)
	})
	c := srv.client()
	c.Token = "tok"
	files, err := c.Resolve(t.Context(), repo, "")
	require.NoError(t, err)
	assert.Equal(t, []File{{Path: "m-Q4.gguf", Size: 36, SHA256: sum}}, files)
}

func TestResolveSplits(t *testing.T) {
	a, b := sumOf([]byte("a")), sumOf([]byte("b"))
	entry := func(p string, size int, oid string) string {
		return fmt.Sprintf(`{"type":"file","path":%q,"oid":"gitsha","size":%d,"lfs":{"oid":%q,"size":%d}}`, p, size, oid, size)
	}
	tests := []struct {
		name, dir, treePath string
		second              bool // the listing holds the second split
		paged               bool
	}{
		{name: "in a directory", dir: "Q4/", treePath: "/tree/main/Q4", second: true},
		{name: "at the root", treePath: "/tree/main", second: true},
		{name: "over two pages", dir: "Q4/", treePath: "/tree/main/Q4", second: true, paged: true},
		{name: "a split is missing", dir: "Q4/", treePath: "/tree/main/Q4"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			one, two := tc.dir+"m-00001-of-00002.gguf", tc.dir+"m-00002-of-00002.gguf"
			srv := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) {
				if strings.HasPrefix(r.URL.Path, "/v2/") {
					reply(w, `{"ggufFile":{"rfilename":%q,"size":10}}`, one)
					return
				}
				assert.Equal(t, "/api/models/"+repo+tc.treePath, r.URL.Path)
				switch {
				case tc.paged && r.URL.Query().Get("cursor") == "":
					w.Header().Set("Link", `<`+r.URL.Path+`?cursor=2>; rel="next"`)
					reply(w, `[%s]`, entry(one, 10, a))
				case tc.second:
					reply(w, `[%s,%s]`, entry(one, 10, a), entry(two, 20, b))
				default:
					reply(w, `[%s]`, entry(one, 10, a))
				}
			})
			files, err := srv.client().Resolve(t.Context(), repo, "Q4")
			if !tc.second {
				require.ErrorIs(t, err, ErrNoGGUF)
				assert.Contains(t, err.Error(), two)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []File{{Path: one, Size: 10, SHA256: a}, {Path: two, Size: 20, SHA256: b}}, files)
		})
	}
}

func TestResolveErrors(t *testing.T) {
	tests := []struct {
		name, token, body string
		status            int
		want              error
		says              string
	}{
		{name: "no ggufFile", status: 200, body: `{"layers":[]}`, want: ErrNoGGUF, says: repo + ":Q4"},
		{name: "gated", status: 401, want: ErrAuth, says: "needs a token"},
		{name: "token refused", token: "bad", status: 403, want: ErrAuth, says: "was refused"},
		{name: "missing", status: 404, want: ErrNotFound, says: repo + ":Q4"},
		{name: "oversized", status: 200, body: `{"x":"` + strings.Repeat("a", maxManifestBytes) + `"}`, want: ErrResponseTooLarge},
		{name: "escaping file", status: 200, body: `{"ggufFile":{"rfilename":"../x.gguf","size":1}}`, want: ErrUnsafePath},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			c := srv.client()
			c.Token = tc.token
			_, err := c.Resolve(t.Context(), repo, "Q4")
			require.ErrorIs(t, err, tc.want)
			assert.Contains(t, err.Error(), tc.says)
		})
	}
}

func TestFetch(t *testing.T) {
	size := len(payload)
	full := func(w http.ResponseWriter, r *http.Request, _ int) { ranged(w, r, payload) }
	short := func(w http.ResponseWriter, r *http.Request, n int) {
		if n == 1 { // promises everything, hangs up after ten bytes
			w.Header().Set("Content-Length", strconv.Itoa(size))
			_, _ = w.Write(payload[:10])
			return
		}
		ranged(w, r, payload)
	}
	status := func(code, times int) func(http.ResponseWriter, *http.Request, int) {
		return func(w http.ResponseWriter, r *http.Request, n int) {
			if n <= times {
				w.WriteHeader(code)
				return
			}
			ranged(w, r, payload)
		}
	}
	bad := []byte(strings.Repeat("x", size))

	tests := []struct {
		name            string
		final, partial  []byte
		verify          bool
		handler         func(http.ResponseWriter, *http.Request, int)
		ranges          []string // the Range of each request, in order
		want            error
		fails           bool
		leftPartialSize int
	}{
		{name: "fresh", verify: true, handler: full, ranges: []string{""}},
		{name: "already present", final: payload, verify: true, handler: full, ranges: []string{}},
		{name: "present and wrong, unverified", final: bad, handler: full, ranges: []string{}},
		{name: "present and wrong, verified", final: bad, verify: true, handler: full, ranges: []string{}, want: ErrChecksum, fails: true},
		{name: "wrong size is fetched again", final: payload[:5], handler: full, ranges: []string{""}},
		{name: "resume", partial: payload[:12], verify: true, handler: full, ranges: []string{"bytes=12-"}},
		{name: "resume of a bad partial", partial: bad[:12], verify: true, handler: full, ranges: []string{"bytes=12-"}, want: ErrChecksum, fails: true},
		{name: "complete partial", partial: payload, verify: true, handler: full, ranges: []string{"bytes=36-"}},
		{name: "oversized partial restarts", partial: append(append([]byte{}, payload...), 'x'), handler: full, ranges: []string{""}},
		{
			name: "range ignored", partial: bad[:12], verify: true, ranges: []string{"bytes=12-"},
			handler: func(w http.ResponseWriter, _ *http.Request, _ int) { _, _ = w.Write(payload) },
		},
		{name: "short body then success", verify: true, handler: short, ranges: []string{"", "bytes=10-"}},
		{name: "503 then success", handler: status(503, 2), ranges: []string{"", "", ""}},
		{name: "429 then success", handler: status(429, 1), ranges: []string{"", ""}},
		{name: "retries run out", handler: status(502, 100), ranges: []string{"", "", "", "", "", ""}, fails: true},
		{name: "404 is not retried", handler: status(404, 100), ranges: []string{""}, want: ErrNotFound, fails: true},
		{
			name: "body over the size is not read", ranges: []string{""},
			handler: func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.(http.Flusher).Flush() // chunked: no Content-Length to refuse
				_, _ = w.Write(payload)
				_, _ = w.Write([]byte("overrun"))
			},
		},
		{
			name: "declared larger file is refused", ranges: []string{""}, fails: true,
			handler: func(w http.ResponseWriter, _ *http.Request, _ int) { _, _ = w.Write(append([]byte("x"), payload...)) },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			final := filepath.Join(dir, "acme", "model-GGUF", "Q4", "m.gguf")
			require.NoError(t, os.MkdirAll(filepath.Dir(final), 0o755))
			if tc.final != nil {
				require.NoError(t, os.WriteFile(final, tc.final, 0o644))
			}
			if tc.partial != nil {
				require.NoError(t, os.WriteFile(final+partialSuffix, tc.partial, 0o644))
			}
			srv := serve(t, tc.handler)

			got, err := srv.client().Fetch(t.Context(), dir, repo, []File{file("Q4/m.gguf")}, tc.verify, nil)

			ranges := []string{}
			for _, h := range srv.headers {
				ranges = append(ranges, h.Get("Range"))
			}
			assert.Equal(t, tc.ranges, ranges)
			if tc.fails {
				require.Error(t, err)
				if tc.want != nil {
					require.ErrorIs(t, err, tc.want)
				}
				if errors.Is(tc.want, ErrChecksum) {
					assert.NoFileExists(t, final)
					assert.NoFileExists(t, final+partialSuffix)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, final, got)
			assert.NoFileExists(t, final+partialSuffix)
			b, err := os.ReadFile(final)
			require.NoError(t, err)
			if tc.final != nil && len(tc.final) == size {
				assert.Equal(t, tc.final, b)
			} else {
				assert.Equal(t, payload, b)
			}
		})
	}
}

func TestFetchProgress(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) { ranged(w, r, payload) })
	dir := t.TempDir()
	var calls [][2]int64
	first, err := srv.client().Fetch(t.Context(), dir, repo,
		[]File{file("m-00001-of-00002.gguf"), file("m-00002-of-00002.gguf")}, true,
		func(done, total int64) { calls = append(calls, [2]int64{done, total}) })
	require.NoError(t, err)
	assert.Equal(t, "m-00001-of-00002.gguf", filepath.Base(first))
	require.NotEmpty(t, calls)
	assert.LessOrEqual(t, len(calls), 3, "throttled to about once a second")
	assert.Equal(t, [2]int64{72, 72}, calls[len(calls)-1])
}

func TestFetchRefusesEscapes(t *testing.T) {
	tests := []struct{ name, repo, path string }{
		{"parent", repo, "../../../x.gguf"},
		{"inner parent", repo, "a/../../x.gguf"},
		{"absolute", repo, "/etc/x.gguf"},
		{"backslash", repo, `a\..\x.gguf`},
		{"empty", repo, ""},
		{"parent owner", "../x", "x.gguf"},
		{"repo depth", "a/b/c", "x.gguf"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) { ranged(w, r, payload) })
			dir := t.TempDir()
			_, err := srv.client().Fetch(t.Context(), dir, tc.repo, []File{file("ok.gguf"), file(tc.path)}, false, nil)
			require.ErrorIs(t, err, ErrUnsafePath)
			assert.Empty(t, srv.headers)
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}

func TestFetchCancelLeavesPartial(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload[:10])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	dir := t.TempDir()
	part := filepath.Join(dir, "acme", "model-GGUF", "m.gguf"+partialSuffix)
	_, err := srv.client().Fetch(ctx, dir, repo, []File{file("m.gguf")}, true,
		func(int64, int64) { cancel() }) // the first bytes have arrived
	require.ErrorIs(t, err, context.Canceled)
	b, err := os.ReadFile(part)
	require.NoError(t, err)
	assert.Equal(t, payload[:10], b)
	assert.NoFileExists(t, strings.TrimSuffix(part, partialSuffix))
	assert.Len(t, srv.headers, 1)
}

func TestTokenStaysOnTheHub(t *testing.T) {
	tests := []struct {
		name      string
		elsewhere bool
		subHost   string
	}{
		{name: "same host"},
		{name: "another port", elsewhere: true, subHost: "127.0.0.1"},
		{name: "another name", elsewhere: true, subHost: "localhost"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cdn := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) { ranged(w, r, payload) })
			target := strings.Replace(cdn.URL, "127.0.0.1", tc.subHost, 1) + "/blob"
			hub := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) {
				switch {
				case r.URL.Path == "/blob":
					ranged(w, r, payload)
				case tc.elsewhere:
					http.Redirect(w, r, target, http.StatusFound)
				default:
					http.Redirect(w, r, "/blob", http.StatusFound)
				}
			})
			c := hub.client()
			c.Token = "tok"
			dir := t.TempDir()
			part := filepath.Join(dir, "acme", "model-GGUF", "m.gguf"+partialSuffix)
			require.NoError(t, os.MkdirAll(filepath.Dir(part), 0o755))
			require.NoError(t, os.WriteFile(part, payload[:4], 0o644))
			_, err := c.Fetch(t.Context(), dir, repo, []File{file("m.gguf")}, true, nil)
			require.NoError(t, err)
			assert.Equal(t, "Bearer tok", hub.headers[0].Get("Authorization"))
			last := hub.headers[len(hub.headers)-1]
			if tc.elsewhere {
				require.Len(t, cdn.headers, 1)
				last = cdn.headers[0]
				assert.Empty(t, last.Get("Authorization"))
			} else {
				assert.Equal(t, "Bearer tok", last.Get("Authorization"))
			}
			assert.Equal(t, "bytes=4-", last.Get("Range"), "the redirect keeps the range")
		})
	}
}

// A second start with the hub out of reach runs on what the first
// downloaded; a hub that answers no is still a no.
func TestEnsureRunsOnWhatIsThereWhenTheHubIsNot(t *testing.T) {
	var down, gone atomic.Bool
	srv := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		switch {
		case gone.Load():
			w.WriteHeader(http.StatusNotFound)
		case down.Load():
			w.WriteHeader(http.StatusBadGateway)
		case strings.HasPrefix(r.URL.Path, "/v2/"):
			reply(w, `{"ggufFile":{"rfilename":"q/m-Q4.gguf","size":%d,"lfs":{"sha256":%q}}}`, len(payload), sumOf(payload))
		default:
			ranged(w, r, payload)
		}
	})
	dir := t.TempDir()
	c := srv.client()
	want := filepath.Join(dir, "acme", "model-GGUF", "q", "m-Q4.gguf")

	down.Store(true)
	_, _, err := c.Ensure(t.Context(), dir, repo, "Q4", nil)
	require.Error(t, err, "nothing is there yet")

	down.Store(false)
	path, stale, err := c.Ensure(t.Context(), dir, repo, "Q4", nil)
	require.NoError(t, err)
	assert.False(t, stale)
	assert.Equal(t, want, path)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, payload, got)

	down.Store(true)
	path, stale, err = c.Ensure(t.Context(), dir, repo, "Q4", nil)
	require.NoError(t, err)
	assert.True(t, stale)
	assert.Equal(t, want, path)

	_, _, err = c.Ensure(t.Context(), dir, repo, "Q8", nil)
	require.Error(t, err, "another tag was never downloaded")

	require.NoError(t, os.Truncate(want, 5))
	_, _, err = c.Ensure(t.Context(), dir, repo, "Q4", nil)
	require.Error(t, err, "a file that is not whole is not run")

	gone.Store(true)
	_, _, err = c.Ensure(t.Context(), dir, repo, "Q4", nil)
	require.ErrorIs(t, err, ErrNotFound)
}
