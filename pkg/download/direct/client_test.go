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

package direct

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the manifest's checksum
	"encoding/hex"
	"encoding/json"
	"fmt"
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

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/download"
	"github.com/mediactl/clustarr/pkg/download/direct/manifest"
)

// book is a file's bytes: an epub's opening and enough after it to span
// several reads.
func book(n int) []byte {
	b := bytes.Repeat([]byte("clustarr direct engine test payload. "), n/37+1)[:n]
	copy(b, "PK\x03\x04")
	return b
}

func sum(b []byte) string {
	s := md5.Sum(b) //nolint:gosec // the manifest's checksum
	return hex.EncodeToString(s[:])
}

func newClient(t *testing.T, mutate func(*Config)) (*Client, Config) {
	t.Helper()
	root := t.TempDir()
	cfg := Config{
		ScratchDir:    filepath.Join(root, "scratch"),
		PublishDir:    filepath.Join(root, "publish"),
		SourceTimeout: 2 * time.Second,
		RetryWait:     func(int) time.Duration { return 20 * time.Millisecond },
		// Every mirror of these tests is a loopback server.
		AllowPrivate: true,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	c, err := New(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c, cfg
}

func payload(t *testing.T, m manifest.Manifest) []byte {
	t.Helper()
	b, err := manifest.Encode(m)
	require.NoError(t, err)
	return b
}

// await polls the transfer until ok says so.
func await(t *testing.T, c *Client, id string, ok func(download.Item) bool) download.Item {
	t.Helper()
	var it download.Item
	require.Eventually(t, func() bool {
		var err error
		it, err = c.Get(context.Background(), id)
		return err == nil && ok(it)
	}, 10*time.Second, 10*time.Millisecond, "last seen: %+v", it)
	return it
}

func completed(it download.Item) bool { return it.Status == download.StatusCompleted }
func failed(it download.Item) bool    { return it.Status == download.StatusFailed }

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func file(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	}
}

func TestFetchesVerifiesAndPublishes(t *testing.T) {
	body := book(3 << 20)
	var agent, referer atomic.Value
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		agent.Store(r.UserAgent())
		referer.Store(r.Referer())
		file(body)(w, r)
	})
	var paced []string
	var mu sync.Mutex
	c, cfg := newClient(t, func(cfg *Config) {
		cfg.Pace = func(_ context.Context, host string) error {
			mu.Lock()
			paced = append(paced, host)
			mu.Unlock()
			return nil
		}
	})

	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-1", Title: "Andy Weir - Project Hail Mary (2021) [EPUB]", Category: "book",
		Payload: payload(t, manifest.Manifest{
			Name: "Andy Weir - Project Hail Mary (2021).epub", SizeBytes: int64(len(body)), MD5: sum(body),
			Sources: []manifest.Source{{URL: srv.URL + "/get", Referer: "https://example.test/page"}},
		}),
	})
	require.NoError(t, err)
	assert.Equal(t, "entry-1", id)

	it := await(t, c, id, completed)
	want := filepath.Join(cfg.PublishDir, "book", "entry-1")
	assert.Equal(t, want, it.OutputPath)
	assert.Equal(t, want, it.ContentRoot)
	assert.Equal(t, []download.File{{Path: "Andy Weir - Project Hail Mary (2021).epub", SizeBytes: int64(len(body))}}, it.Files)
	assert.Equal(t, commonv1alpha1.DownloadStageDone, it.Stage)
	assert.Equal(t, int32(100), it.ProgressPercent)
	assert.True(t, it.CanMoveFiles)
	assert.False(t, it.CanBeRemoved, "not until it is imported")
	got, err := os.ReadFile(filepath.Join(want, "Andy Weir - Project Hail Mary (2021).epub"))
	require.NoError(t, err)
	assert.Equal(t, body, got)
	assert.Equal(t, DefaultUserAgent, agent.Load())
	assert.Equal(t, "https://example.test/page", referer.Load())
	assert.Equal(t, int64(len(body)), c.WireBytes(), "the engine record's rate is read off this count")
	mu.Lock()
	assert.NotEmpty(t, paced, "the caller's limiter is asked")
	mu.Unlock()

	// Adding it again is the same transfer; importing it frees it.
	again, err := c.Add(context.Background(), download.AddRequest{Name: "entry-1", Payload: []byte("not read")})
	require.NoError(t, err)
	assert.Equal(t, id, again)
	require.NoError(t, c.MarkImported(context.Background(), id))
	it, err = c.Get(context.Background(), id)
	require.NoError(t, err)
	assert.True(t, it.CanBeRemoved)

	info, err := c.Info(context.Background())
	require.NoError(t, err)
	assert.Equal(t, commonv1alpha1.ProtocolDirect, info.Protocol)

	// Removing it with its data takes the published copy and the state.
	require.NoError(t, c.Remove(context.Background(), id, true))
	assert.NoDirExists(t, want)
	assert.NoDirExists(t, filepath.Join(cfg.ScratchDir, "entry-1"))
	_, err = c.Get(context.Background(), id)
	require.ErrorIs(t, err, download.ErrNotFound)
	assert.ErrorIs(t, c.Remove(context.Background(), id, true), download.ErrNotFound)
}

func TestFollowsAPageToTheFileAndFailsOverAcrossSources(t *testing.T) {
	body := book(256 << 10)
	const key = "YM5NWJ0I3EZ6LB29"
	var gotKey, gotReferer atomic.Value
	var missingHits, wrongHits atomic.Int32
	missing := serve(t, func(w http.ResponseWriter, r *http.Request) {
		missingHits.Add(1)
		http.NotFound(w, r)
	})
	wrong := serve(t, func(w http.ResponseWriter, r *http.Request) {
		wrongHits.Add(1)
		file(book(100<<10))(w, r) // another file altogether
	})
	var mirror *httptest.Server
	mirror = serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ads.php":
			_, _ = fmt.Fprintf(w, `<html><td><a href="get.php?md5=%s&amp;key=%s"><h2>GET</h2></a></td></html>`, r.URL.Query().Get("md5"), key)
		case "/get.php":
			gotKey.Store(r.URL.Query().Get("key"))
			gotReferer.Store(r.Referer())
			// As the site does: the keyed address answers with another host's.
			http.Redirect(w, r, mirror.URL+"/cdn/file", http.StatusTemporaryRedirect)
		case "/cdn/file":
			w.Header().Set("Content-Disposition", `attachment; filename="whatever the site calls it.epub"`)
			file(body)(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	link := `href="(/?get\.php\?md5=` + sum(body) + `&(?:amp;)?key=[A-Za-z0-9]+)"`
	c, cfg := newClient(t, nil)
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-2", Category: "book",
		Payload: payload(t, manifest.Manifest{
			Name: "book.epub", MD5: sum(body),
			Sources: []manifest.Source{
				{URL: missing.URL + "/ads.php?md5=" + sum(body), Link: link},
				{URL: wrong.URL + "/file"},
				{URL: mirror.URL + "/ads.php?md5=" + sum(body), Link: link},
			},
		}),
	})
	require.NoError(t, err)
	it := await(t, c, id, completed)
	got, err := os.ReadFile(filepath.Join(cfg.PublishDir, "book", "entry-2", "book.epub"))
	require.NoError(t, err)
	assert.Equal(t, body, got, "published under the manifest's name, not the site's")
	assert.Equal(t, int64(len(body)), it.TotalBytes)
	assert.Equal(t, key, gotKey.Load())
	assert.Equal(t, mirror.URL+"/ads.php?md5="+sum(body), gotReferer.Load(), "the page is the file request's referer")
	assert.Equal(t, int32(1), missingHits.Load())
	assert.Equal(t, int32(1), wrongHits.Load())
}

func TestEverySourceWithoutTheFileIsPayloadUnavailable(t *testing.T) {
	body := book(64 << 10)
	gone := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "gone", http.StatusGone) })
	nolink := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>no such file</html>")) })
	page := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!DOCTYPE html><html>log in to download</html>"))
	})
	other := serve(t, file(book(64<<10+1)))
	c, cfg := newClient(t, nil)
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-3", Category: "book",
		Payload: payload(t, manifest.Manifest{
			Name: "book.epub", SizeBytes: int64(len(body)), MD5: sum(body),
			Sources: []manifest.Source{
				{URL: gone.URL + "/a"},
				{URL: nolink.URL + "/ads.php", Link: `href="(get\.php[^"]+)"`},
				{URL: page.URL + "/b"},
				{URL: other.URL + "/c"},
			},
		}),
	})
	require.NoError(t, err)
	it := await(t, c, id, failed)
	assert.Equal(t, commonv1alpha1.DownloadFailurePayloadUnavailable, it.FailureReason)
	assert.Contains(t, it.Message, "status 410")
	assert.Contains(t, it.Message, "names no file")
	assert.Contains(t, it.Message, "a page where the file should be")
	assert.Contains(t, it.Message, "bytes where the file is")
	assert.NoDirExists(t, filepath.Join(cfg.PublishDir, "book", "entry-3"))
	entries, err := os.ReadDir(filepath.Join(cfg.ScratchDir, "entry-3"))
	require.NoError(t, err)
	for _, e := range entries {
		// Not any ".part": the state document's own write, state.json.partial,
		// may still be under way.
		assert.NotEqual(t, ".part", filepath.Ext(e.Name()), "a failed transfer keeps no part")
	}
}

// A transfer's fetch and its callers change its state at once: no write
// fails for another's, and the document on disk is the last state.
func TestConcurrentChangesAllPersist(t *testing.T) {
	release := make(chan struct{})
	slow := serve(t, func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	c, cfg := newClient(t, nil)
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-busy", Category: "book",
		Payload: payload(t, manifest.Manifest{
			Name: "book.epub", SizeBytes: 1, MD5: sum([]byte("x")),
			Sources: []manifest.Source{{URL: slow.URL + "/a"}},
		}),
	})
	require.NoError(t, err)
	// The calls hold the client's lock; the fetch's own changes do not.
	c.mu.Lock()
	j := c.jobs[id]
	c.mu.Unlock()
	var wg sync.WaitGroup
	for n := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				assert.NoError(t, j.update(func(st *state) { st.Journal = fmt.Appendf(nil, `{"n":%d,"i":%d}`, n, i) }))
			}
		}()
	}
	wg.Wait()
	want, err := c.Journal(context.Background(), id)
	require.NoError(t, err)
	b, err := os.ReadFile(filepath.Join(cfg.ScratchDir, id, "state.json"))
	require.NoError(t, err)
	var got struct {
		Journal json.RawMessage `json:"journal"`
	}
	require.NoError(t, json.Unmarshal(b, &got))
	assert.JSONEq(t, string(want), string(got.Journal), "the document is not the last state")
}

// A source's page names the address the file is fetched from, so a mirror
// that is hostile, or whose domain changed hands, could send the engine to
// an address inside the cluster. The client's own HTTP client connects to
// public addresses only: a source that names another is one that does not
// have the file, and nothing behind it is ever asked.
func TestASourceNamingAPrivateAddressIsNotAsked(t *testing.T) {
	body := book(64 << 10)
	var asked atomic.Int32
	inside := serve(t, func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		file(body)(w, r)
	})
	c, _ := newClient(t, func(cfg *Config) { cfg.AllowPrivate = false })
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-ssrf", Category: "book",
		Payload: payload(t, manifest.Manifest{
			Name: "book.epub", SizeBytes: int64(len(body)), MD5: sum(body),
			Sources: []manifest.Source{{URL: inside.URL + "/get.php"}},
		}),
	})
	require.NoError(t, err)
	it := await(t, c, id, failed)
	assert.Equal(t, commonv1alpha1.DownloadFailurePayloadUnavailable, it.FailureReason)
	assert.Contains(t, it.Message, "not a public one")
	assert.Zero(t, asked.Load(), "the loopback server was connected to")

	for address, public := range map[string]bool{
		"127.0.0.1:80": false, "10.96.0.1:443": false, "192.168.1.10:80": false, "172.16.4.2:80": false,
		"169.254.169.254:80": false, "100.64.0.9:80": false, "0.0.0.0:80": false, "224.0.0.1:80": false,
		"[::1]:80": false, "[fe80::1%eth0]:80": false, "[fd00::1]:80": false, "[::ffff:10.0.0.1]:80": false,
		"93.184.216.34:443": true, "[2606:4700::6810:84e5]:443": true,
		"not-an-address": false,
	} {
		err := publicOnly("tcp", address, nil)
		if public {
			assert.NoError(t, err, address)
		} else {
			assert.ErrorIs(t, err, errNotPublic, address)
		}
	}
}

func TestAPassingFailureIsAskedAgainNotFailed(t *testing.T) {
	body := book(64 << 10)
	var hits atomic.Int32
	flaky := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) <= 2 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		file(body)(w, r)
	})
	gone := serve(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	c, _ := newClient(t, nil)
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-4", Category: "book",
		Payload: payload(t, manifest.Manifest{
			Name: "book.epub", MD5: sum(body),
			Sources: []manifest.Source{{URL: gone.URL + "/x"}, {URL: flaky.URL + "/y"}},
		}),
	})
	require.NoError(t, err)
	await(t, c, id, completed)
	assert.Equal(t, int32(3), hits.Load(), "two rounds were turned away, the third served it")
}

func TestResumesAPartUnderAChecksum(t *testing.T) {
	body := book(1 << 20)
	var ranges []string
	var mu sync.Mutex
	// The first request is cut after 300 KB; the second must ask for the rest.
	var hits atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = w.Write(body[:300<<10])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			// Cut the connection mid-body. A handler runs on its own
			// goroutine, so it reports and returns; it never ends the test.
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("the test server's writer cannot be hijacked")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		file(body)(w, r)
	})
	c, cfg := newClient(t, nil)
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-5", Category: "book",
		Payload: payload(t, manifest.Manifest{
			Name: "book.epub", SizeBytes: int64(len(body)), MD5: sum(body),
			Sources: []manifest.Source{{URL: srv.URL + "/f"}},
		}),
	})
	require.NoError(t, err)
	await(t, c, id, completed)
	got, err := os.ReadFile(filepath.Join(cfg.PublishDir, "book", "entry-5", "book.epub"))
	require.NoError(t, err)
	assert.Equal(t, body, got)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, ranges, 2)
	assert.Empty(t, ranges[0])
	assert.Regexp(t, `^bytes=\d+-$`, ranges[1])
	assert.NotEqual(t, "bytes=0-", ranges[1])
}

func TestAStalledSourceIsLeftForTheNext(t *testing.T) {
	body := book(64 << 10)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	stuck := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body[:1024])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	good := serve(t, file(body))
	c, _ := newClient(t, func(cfg *Config) { cfg.SourceTimeout = 300 * time.Millisecond })
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-6", Category: "book",
		// No checksum: the stuck source's kilobyte must not be kept.
		Payload: payload(t, manifest.Manifest{
			Name: "book.epub", SizeBytes: int64(len(body)),
			Sources: []manifest.Source{{URL: stuck.URL + "/s"}, {URL: good.URL + "/g"}},
		}),
	})
	require.NoError(t, err)
	it := await(t, c, id, completed)
	assert.Equal(t, int64(len(body)), it.TotalBytes)
}

func TestPauseResumeAndTheQueue(t *testing.T) {
	body := book(64 << 10)
	gate := make(chan struct{})
	var started atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		started.Add(1)
		select {
		case <-gate:
			file(body)(w, r)
		case <-r.Context().Done():
		}
	})
	c, _ := newClient(t, func(cfg *Config) { cfg.MaxActive = 1; cfg.SourceTimeout = 30 * time.Second })
	add := func(name string, prio commonv1alpha1.DownloadPriority, paused bool) {
		_, err := c.Add(context.Background(), download.AddRequest{
			Name: name, Category: "book", Priority: prio, Paused: paused,
			Payload: payload(t, manifest.Manifest{Name: "book.epub", MD5: sum(body), Sources: []manifest.Source{{URL: srv.URL + "/" + name}}}),
		})
		require.NoError(t, err)
	}
	add("first", commonv1alpha1.DownloadPriorityNormal, false)
	await(t, c, "first", func(it download.Item) bool { return it.Status == download.StatusDownloading })
	add("second", commonv1alpha1.DownloadPriorityNormal, false)
	add("held", commonv1alpha1.DownloadPriorityHigh, true)

	second, err := c.Get(context.Background(), "second")
	require.NoError(t, err)
	assert.Equal(t, download.StatusQueued, second.Status)
	assert.True(t, second.WaitingTurn, "waiting for a slot is not the release's doing")
	assert.Equal(t, commonv1alpha1.DownloadStageFetchingMetadata, second.Stage)
	held, err := c.Get(context.Background(), "held")
	require.NoError(t, err)
	assert.Equal(t, download.StatusPaused, held.Status)

	// Pausing the running one frees the slot for the next in line.
	require.NoError(t, c.Pause(context.Background(), "first"))
	first, err := c.Get(context.Background(), "first")
	require.NoError(t, err)
	assert.Equal(t, download.StatusPaused, first.Status)
	await(t, c, "second", func(it download.Item) bool { return it.Status == download.StatusDownloading })

	close(gate)
	await(t, c, "second", completed)
	require.NoError(t, c.Resume(context.Background(), "first"))
	require.NoError(t, c.Resume(context.Background(), "held"))
	await(t, c, "first", completed)
	await(t, c, "held", completed)
	assert.ErrorIs(t, c.Pause(context.Background(), "nope"), download.ErrNotFound)
}

func TestReattachesAfterARestart(t *testing.T) {
	body := book(64 << 10)
	gate := make(chan struct{})
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-gate:
			file(body)(w, r)
		case <-r.Context().Done():
		}
	})
	c, cfg := newClient(t, func(cfg *Config) { cfg.SourceTimeout = 30 * time.Second })
	added := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	_, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-7", Category: "audiobook", AddedAt: added,
		Payload: payload(t, manifest.Manifest{Name: "book.epub", MD5: sum(body), Sources: []manifest.Source{{URL: srv.URL + "/f"}}}),
	})
	require.NoError(t, err)
	require.NoError(t, c.SetJournal(context.Background(), "entry-7", []byte(`{"entryUID":"u1","seq":4}`)))
	await(t, c, "entry-7", func(it download.Item) bool { return it.Status == download.StatusDownloading })
	require.NoError(t, c.Close())

	close(gate)
	again, err := New(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = again.Close() })
	j, err := again.Journal(context.Background(), "entry-7")
	require.NoError(t, err)
	assert.JSONEq(t, `{"entryUID":"u1","seq":4}`, string(j))
	it := await(t, again, "entry-7", completed)
	assert.True(t, it.AddedAt.Equal(added), "the transfer's age survives the restart")
	assert.Equal(t, filepath.Join(cfg.PublishDir, "audiobook", "entry-7"), it.OutputPath)

	// And a finished one comes back finished, nothing fetched.
	require.NoError(t, again.Close())
	third, err := New(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	it, err = third.Get(context.Background(), "entry-7")
	require.NoError(t, err)
	assert.Equal(t, download.StatusCompleted, it.Status)
	list, err := third.List(context.Background())
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func TestAddRefusesWhatIsNoManifest(t *testing.T) {
	c, _ := newClient(t, func(cfg *Config) { cfg.MaxFileBytes = 1 << 20 })
	_, err := c.Add(context.Background(), download.AddRequest{Name: "e", Payload: []byte("<nzb/>")})
	require.ErrorIs(t, err, ErrInvalidManifest)
	_, err = c.Add(context.Background(), download.AddRequest{Name: "e", Payload: payload(t, manifest.Manifest{
		Name: "big.zip", SizeBytes: 2 << 20, Sources: []manifest.Source{{URL: "https://example.test/f"}},
	})})
	require.ErrorIs(t, err, ErrInvalidManifest, "a file over the client's cap never starts")
	_, err = c.Add(context.Background(), download.AddRequest{Name: "../e", Payload: []byte("{}")})
	require.Error(t, err)
	list, err := c.List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestABodyOverTheCapIsNotFetched(t *testing.T) {
	body := book(2 << 20)
	// No Content-Length: the cap is met in the body.
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Transfer-Encoding", "chunked")
		for i := 0; i < len(body); i += 64 << 10 {
			_, _ = w.Write(body[i:min(i+64<<10, len(body))])
		}
	})
	c, _ := newClient(t, func(cfg *Config) { cfg.MaxFileBytes = 1 << 20 })
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-8", Category: "book",
		Payload: payload(t, manifest.Manifest{Name: "book.epub", Sources: []manifest.Source{{URL: srv.URL + "/f"}}}),
	})
	require.NoError(t, err)
	it := await(t, c, id, failed)
	assert.Equal(t, commonv1alpha1.DownloadFailurePayloadUnavailable, it.FailureReason)
	assert.Contains(t, it.Message, "more than the client's")
}

func TestMessagesNameNoMoreOfAnAddressThanItsHost(t *testing.T) {
	gone := serve(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	c, _ := newClient(t, nil)
	id, err := c.Add(context.Background(), download.AddRequest{
		Name: "entry-9", Category: "book",
		Payload: payload(t, manifest.Manifest{Name: "book.epub", Sources: []manifest.Source{{URL: gone.URL + "/get.php?md5=abc&key=SECRETKEY"}}}),
	})
	require.NoError(t, err)
	it := await(t, c, id, failed)
	assert.NotContains(t, it.Message, "SECRETKEY")
	assert.Contains(t, it.Message, strings.TrimPrefix(gone.URL, "http://"))
}
