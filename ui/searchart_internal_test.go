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

package ui

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// newTestSearchArt points a searchArt at a local TLS server, which stands
// in for the one allowlisted provider host.
func newTestSearchArt(t *testing.T, h http.Handler) (*searchArt, string) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	a := newSearchArt(nil)
	a.client = srv.Client()
	a.client.CheckRedirect = a.checkRedirect
	a.hosts = map[string]bool{u.Host: true}
	return a, srv.URL
}

func serveSearchArt(a *searchArt, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestSearchArtServesASignedAllowedImage(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nfake")
	hits := 0
	a, base := newTestSearchArt(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	target := a.URL(base + "/poster.png")
	require.True(t, strings.HasPrefix(target, "/art/search?src="), target)
	for range 2 {
		rec := serveSearchArt(a, target)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, png, rec.Body.Bytes())
		require.Equal(t, "image/png", rec.Header().Get("Content-Type"))
		require.Equal(t, "private, max-age=3600", rec.Header().Get("Cache-Control"))
	}
	require.Equal(t, 1, hits, "the second request is served from the cache")
}

func TestSearchArtRefusesWhatItMustNotFetch(t *testing.T) {
	big := bytes.Repeat([]byte("x"), searchArtMaxBytes+1)
	mux := http.NewServeMux()
	mux.HandleFunc("/html", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>"))
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(big)
	})
	// An off-allowlist host that is reachable, so only checkRedirect can
	// stop the fetch: a DNS failure would pass the test whether or not it
	// works (final review).
	offHits := 0
	off := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		offHits++
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG"))
	}))
	t.Cleanup(off.Close)
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, off.URL+"/x.png", http.StatusFound)
	})
	a, base := newTestSearchArt(t, mux)
	a.client.Transport = off.Client().Transport // trusts both test servers' certificates

	require.Empty(t, a.URL("https://example.invalid/x.jpg"), "a host off the allowlist is never signed")
	require.Empty(t, a.URL("http://"+strings.TrimPrefix(base, "https://")+"/p.jpg"), "plain http is never signed")
	require.Empty(t, a.URL(""), "no poster is no URL")

	signed := a.URL(base + "/html")
	for name, target := range map[string]string{
		"no signature":              "/art/search?src=" + url.QueryEscape(base+"/html"),
		"a tampered signature":      strings.Replace(signed, "sig=", "sig=00", 1),
		"a non-image body":          signed,
		"an oversized body":         a.URL(base + "/big"),
		"an off-allowlist redirect": a.URL(base + "/away"),
	} {
		rec := serveSearchArt(a, target)
		require.NotEqual(t, http.StatusOK, rec.Code, name)
		require.NotContains(t, rec.Body.String(), "<html>", name)
	}
	require.Zero(t, offHits, "the redirect's off-allowlist host is never fetched")
}

// TestSearchArtFollowsARedirectToTheArchive: Open Library author photos and
// every Cover Art Archive image redirect to archive.org's storage hosts
// (verified live, 2026-09-29), which a redirect may reach; a signed URL
// still never starts there.
func TestSearchArtFollowsARedirectToTheArchive(t *testing.T) {
	archive := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("jpeg"))
	}))
	t.Cleanup(archive.Close)
	archiveURL, err := url.Parse(archive.URL)
	require.NoError(t, err)
	a, base := newTestSearchArt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, archive.URL+"/m_covers/1-M.jpg", http.StatusFound)
	}))
	a.client.Transport = archive.Client().Transport
	a.redirectHost = func(host string) bool { return host == archiveURL.Host }
	rec := serveSearchArt(a, a.URL(base+"/a/olid/OL1A-M.jpg"))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "jpeg", rec.Body.String())
	require.Empty(t, a.URL(archive.URL+"/x.jpg"), "a redirect-only host is never signed")

	for host, want := range map[string]bool{
		"archive.org": true, "ia800100.us.archive.org": true,
		"archive.org.evil.example": false, "notarchive.org": false,
	} {
		require.Equal(t, want, archiveHost(host), host)
	}
}

// TestSearchArtIsRouted: the server serves /art/search, and refuses an
// unsigned request there rather than falling through to another route.
func TestSearchArtIsRouted(t *testing.T) {
	srv := NewServer(t.Context(), Options{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/art/search?src=https://image.tmdb.org/x.jpg", nil))
	require.Equal(t, http.StatusForbidden, rec.Code)
}

// TestSearchArtCacheIsBoundedInBytes: the cache fits the ui pod's memory
// limit however large the posters are, not merely by entry count.
func TestSearchArtCacheIsBoundedInBytes(t *testing.T) {
	fetched := map[string]int{}
	a, base := newTestSearchArt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched[r.URL.Path]++
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(bytes.Repeat([]byte("x"), 40))
	}))
	a.maxCacheBytes = 100
	for _, p := range []string{"/a.jpg", "/b.jpg", "/c.jpg", "/a.jpg"} {
		require.Equal(t, http.StatusOK, serveSearchArt(a, a.URL(base+p)).Code)
	}
	require.Equal(t, 2, fetched["/a.jpg"], "three 40-byte posters exceed 100 bytes, so the oldest was evicted")
	require.LessOrEqual(t, a.cachedBytes, int64(100))
}

// Plex stores the photo URLs the provider hands it and loads them later, so
// a URL signed before a restart, or by another replica, must still verify:
// with ArtSigningKey set, every server signs alike. A per-process key made
// every stored cast photo, season poster and episode still a 403 after each
// deploy.
func TestSearchArtURLsSurviveARestartWithAConfiguredKey(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	src := "https://image.tmdb.org/t/p/w185/person.jpg"
	before := NewServer(t.Context(), Options{ArtSigningKey: key}).searchArt
	after := NewServer(t.Context(), Options{ArtSigningKey: key}).searchArt

	target := before.URL(src)
	require.NotEmpty(t, target)
	require.Equal(t, target, after.URL(src), "a restarted server signs the same URL alike")
	require.NotEqual(t, target, NewServer(t.Context(), Options{}).searchArt.URL(src),
		"without a configured key the server keeps its own per-process key")
}

// The Plex provider's photo URLs are the images' own public URLs, never the
// ui's /art/search proxy: PMS 1.43 (11029) fetches every image URL through
// images.plex.tv or itself and refuses a cluster address (2026-10-26). Only
// a host the proxy would fetch from is handed out.
func TestPlexPhotoURLIsThePublicSourceOnAnAllowedHost(t *testing.T) {
	a := newSearchArt([]byte(strings.Repeat("k", 32)))
	photo := plexPhotoURL(a)

	for _, src := range []string{
		"https://image.tmdb.org/t/p/w185/person.jpg",
		"https://artworks.thetvdb.com/banners/seasons/75299-1-2.jpg",
		"https://api.mediux.pro/assets/abc",
	} {
		got := photo(src)
		require.Equal(t, src, got)
		require.NotContains(t, got, "/art/search", "PMS cannot reach the proxy")
	}
	require.Empty(t, photo("https://evil.example/x.jpg"), "a host the proxy does not fetch from")
	require.Empty(t, photo("http://image.tmdb.org/t/p/w185/person.jpg"), "not https")
	require.Empty(t, photo(""))
}

// TMDB's logos are often SVG, and an SVG can carry script. The proxy serves
// provider images from the ui's own origin, so a proxied SVG opened directly
// would run in it. Every proxied image is sandboxed and never sniffed: in an
// <img> it renders as before, and on its own it runs nothing.
func TestSearchArtSandboxesWhatItServes(t *testing.T) {
	a, base := newTestSearchArt(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	}))
	rec := serveSearchArt(a, a.URL(base+"/logo.svg"))
	require.Equal(t, http.StatusOK, rec.Code)
	csp := rec.Header().Get("Content-Security-Policy")
	require.Contains(t, csp, "sandbox")
	require.Contains(t, csp, "default-src 'none'")
	require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A season's poster from a MediUX set is fetched when Plex asks for it,
// from the URL the provider signed and Plex stored. MediUX moved to
// mediux.io on new addresses (2026-12-30): a URL signed for a host it
// retired still answers, with the image from the host that serves it now.
func TestSearchArtServesAMediUXImageSignedBeforeItsMove(t *testing.T) {
	jpg := []byte("\xff\xd8\xff\xe0fake")
	var asked []string
	a := newSearchArt(nil)
	a.client = &http.Client{CheckRedirect: a.checkRedirect, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.String())
		if r.URL.Host != "img.mediux.io" {
			return nil, errors.New("no such host")
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/jpeg"}},
			Body: io.NopCloser(bytes.NewReader(jpg)), Request: r,
		}, nil
	})}
	const now = "https://img.mediux.io/assets/jpg/aac49b70-9c8e-4eab-838b-4e6e1ead8cc3.jpg"
	for _, signed := range []string{
		"https://images.mediux.io/assets/aac49b70-9c8e-4eab-838b-4e6e1ead8cc3?v=20261016195509&key=jpg",
		"https://api.mediux.pro/assets/aac49b70-9c8e-4eab-838b-4e6e1ead8cc3",
		now,
	} {
		asked = nil
		rec := serveSearchArt(a, a.URL(signed))
		require.Equal(t, http.StatusOK, rec.Code, signed)
		require.Equal(t, jpg, rec.Body.Bytes(), signed)
		require.Equal(t, []string{now}, asked, signed)
	}
}

// TestSearchArtFetchesAPlexProfileImage: a Plex account's image is at
// plex.tv, which redirects to a drawn initial of its own or to the image
// the account set, at assets.plex.tv (seen 2026-12-30). The Users page and
// the account page sign the first; the hop to either is followed, over
// https, and to nowhere else.
func TestSearchArtFetchesAPlexProfileImage(t *testing.T) {
	a := newSearchArt(nil)
	require.NotEmpty(t, a.URL("https://plex.tv/users/abc/avatar?c=1798640724"))
	require.Empty(t, a.URL("https://app.plex.tv/users/abc/avatar"), "plex.tv, not every host under it")
	hop := func(to string) error {
		u, err := url.Parse(to)
		require.NoError(t, err)
		return a.checkRedirect(&http.Request{URL: u}, []*http.Request{{}})
	}
	require.NoError(t, hop("https://plex.tv/avatars/8C8165/43/3"))
	require.NoError(t, hop("https://assets.plex.tv/avatars/1234.?1792586235"))
	require.ErrorIs(t, hop("http://assets.plex.tv/avatars/1234"), errSearchArtRefused)
	require.ErrorIs(t, hop("https://example.com/avatar.png"), errSearchArtRefused)
}
