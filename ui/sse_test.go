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

package ui_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui"
)

// openStream GETs path on srv as an event stream, for up to 10 s, and
// returns its reader.
func openStream(t *testing.T, srv *httptest.Server, path string) *bufio.Reader {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
	require.NoError(t, err)
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.True(t, strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream"))
	return bufio.NewReader(resp.Body)
}

// readArtEvent reads events until an "art" one and decodes its data.
func readArtEvent(t *testing.T, r *bufio.Reader) (key, digest string) {
	t.Helper()
	for {
		ev := readSSEEvent(t, r)
		if !strings.HasPrefix(strings.TrimSpace(ev), "event: art") {
			continue
		}
		var data struct{ Key, V string }
		for _, line := range strings.Split(ev, "\n") {
			if rest, ok := strings.CutPrefix(line, "data: "); ok {
				require.NoError(t, json.Unmarshal([]byte(rest), &data), "an art event's data is one JSON line")
			}
		}
		return data.Key, data.V
	}
}

// TestLibraryStreamCarriesArtEventsForItsPage: a library tab's stream
// carries the SSE art event for the kinds of its tab, and only those
// (W4.109): a changed cover of movie u1, a Movies card, arrives as `event:
// art` on the Movies stream; a changed cover of series u2, which is not of
// that tab, does not. u2 changes first, so had its event been relayed it
// would be read first. Adapted with the stateless ui design (2026-12-03):
// the stream holds no page of items any more, so an event is kept by its
// kind's tab, not by the item being on the page last sent.
func TestLibraryStreamCarriesArtEventsForItsPage(t *testing.T) {
	store := newArtStore(t)
	arrival := libMovie("default", "arrival", "Arrival", 0, nil)
	opts := libraryOpts(t, "default", arrival)
	opts.Artwork = store
	s := newArtServer(t, opts)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	r := openStream(t, srv, "/events/library/movies")
	require.Contains(t, readSSEEvent(t, r), "data: card-movie-default-arrival ", "the page's first manifest")

	putArt(t, store, posterKey(mediakind.Series, "u2", events.ArtworkVariantOriginal), "image/png", "not on the tab")
	u1 := putArt(t, store, posterKey(mediakind.Movie, "u1", events.ArtworkVariantOriginal), "image/png", "on the tab")
	key, v := readArtEvent(t, r)
	require.Equal(t, "movie/u1/poster", key, "only a kind of the tab gets an art event")
	require.Equal(t, u1.Digest, v)
}

// TestArtEventsStreamOnlyTheAskedKeys: GET /events/art streams the art
// events of the keys it names and no others (the item page's stream,
// W4.109); a malformed key, no key and more than 16 keys are 400.
func TestArtEventsStreamOnlyTheAskedKeys(t *testing.T) {
	store := newArtStore(t)
	s := newArtServer(t, ui.Options{Artwork: store})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	for name, query := range map[string]string{
		"no key":        "",
		"a bad kind":    "?key=film/u1/poster",
		"no uid":        "?key=movie//poster",
		"a bad type":    "?key=movie/u1/backdrop",
		"a variant too": "?key=movie/u1/poster/original",
		"17 keys":       "?key=" + strings.Repeat("movie/u1/poster&key=", 16) + "movie/u1/poster",
	} {
		resp, err := srv.Client().Get(srv.URL + "/events/art" + query)
		require.NoError(t, err, name)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, name)
	}

	r := openStream(t, srv, "/events/art?key="+url.QueryEscape("movie/u1/poster")+"&key=series/u9/fanart")
	putArt(t, store, posterKey(mediakind.Movie, "u2", events.ArtworkVariantOriginal), "image/png", "not asked")
	u1 := putArt(t, store, posterKey(mediakind.Movie, "u1", events.ArtworkVariantOriginal), "image/png", "asked")
	key, v := readArtEvent(t, r)
	require.Equal(t, "movie/u1/poster", key, "a key the stream did not ask for is not relayed")
	require.Equal(t, u1.Digest, v)
}

// TestEveryStreamWritesAKeepaliveComment: a stream idle for the interval
// writes a ": keepalive" comment and never resends the data frame it
// already sent (R4-carried-content-B2-copies (h)). The interval is set to
// 50 ms; the library, import-lists (the shared fragment stream) and art
// streams are each read until their keepalive, then once more.
func TestEveryStreamWritesAKeepaliveComment(t *testing.T) {
	t.Cleanup(ui.SetSSEKeepaliveForTest(50 * time.Millisecond))
	opts := libraryOpts(t, "default", libMovie("default", "arrival", "Arrival", 0, nil))
	opts.Artwork = newArtStore(t)
	srv := httptest.NewServer(newArtServer(t, opts).Handler())
	t.Cleanup(srv.Close)

	for _, tc := range []struct{ name, path string }{
		{"library", "/events/library/movies"},
		{"fragment", "/events/import-lists"},
		{"art", "/events/art?key=movie/u1/poster"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := openStream(t, srv, tc.path)
			frames := 0
			keepalives := 0
			for keepalives < 3 {
				ev := strings.TrimSpace(readSSEEvent(t, r))
				if ev == ": keepalive" {
					keepalives++
					continue
				}
				frames++
			}
			require.LessOrEqual(t, frames, 1, "a keepalive never resends a data frame")
		})
	}
}
