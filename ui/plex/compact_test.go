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

package plex_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/plex"
)

const webpUID = "66666666-6666-6666-6666-666666666666"

type compactPair struct {
	URL     string `json:"url"`
	Compact string `json:"compact"`
}

// compactHandler is a provider over objs whose compact twins are read, as
// the ui reads them, from the posters' own renditions.
func compactHandler(t *testing.T, objs ...client.Object) http.Handler {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objs...).Build()
	return plex.Handler(plex.Options{
		ExternalURL: "https://plex.example:443",
		Index:       indexOver(t, c, indexOptions{}),
		Compact:     compactOfRenditions,
		ArtContentType: func(_ mediakind.Kind, uid string, _ string) string {
			if uid == webpUID {
				return "image/webp"
			}
			return "image/jpeg"
		},
	})
}

// compactOfRenditions is ui.Server.compactArt's rule: the compact overlay of
// an overlaid poster, else the compact poster, named by the stored image the
// rendition's URL ends in.
func compactOfRenditions(p *pb.ItemPoster) (string, bool) {
	var rs []*pb.ArtworkRendition
	variant := "compact"
	if p.GetOverlay() != nil {
		rs, variant = p.GetOverlay().GetRenditions(), "overlay-compact"
	} else {
		for _, a := range p.GetArtwork() {
			if a.GetType() == "poster" {
				rs = a.GetRenditions()
			}
		}
	}
	for _, r := range rs {
		if r.GetVariant() == variant {
			return r.GetUrl()[strings.LastIndex(r.GetUrl(), "/")+1:], true
		}
	}
	return "", false
}

func compactPosters(t *testing.T, h http.Handler, header ...string) (*httptest.ResponseRecorder, []compactPair) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/plex/compact-posters", nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := doRequest(h, req)
	var out struct {
		Posters []compactPair `json:"posters"`
	}
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec, out.Posters
}

// coverPoster is the poster URL the provider hands Plex in an item's
// metadata: the URL whose SHA-1 names the poster Plex stores.
func coverPoster(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := doRequest(h, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	m := regexp.MustCompile(`"type":"coverPoster","url":"([^"]+)"`).FindSubmatch(rec.Body.Bytes())
	require.NotNil(t, m, "no coverPoster in %s", rec.Body.String())
	var u string
	require.NoError(t, json.Unmarshal([]byte(`"`+string(m[1])+`"`), &u))
	return u
}

// The pairing list (the compact-posters design, 2026-11-27) is what the
// proxy in the Plex pod maps a poster Plex holds to its compact twin by:
// for each movie and series with a compact rendition, the poster URL the
// provider hands Plex for it, exactly as handed (Plex names its stored
// poster by that URL's SHA-1), and the path of the twin under /art. It
// names no title and nothing but a movie or a series.
func TestCompactPostersPairsThePosterPlexWasHandedWithItsTwin(t *testing.T) {
	const s3 = "https://s3.example/clustarr-artwork/"
	rendition := func(variant, name string) catalogv1.ArtworkRendition {
		return catalogv1.ArtworkRendition{Variant: variant, Width: 300, Height: 450, URL: s3 + "x/" + variant + "/" + name}
	}
	movie := fixtureMovie() // has status.overlay
	movie.Status.Overlay.Renditions = []catalogv1.ArtworkRendition{rendition("overlay-compact", "300x450-cmpmovie.jpg")}
	series, episodes := fixtureSeriesAndEpisodes()
	series.Status.Overlay = nil
	for i := range series.Status.Artwork {
		if series.Status.Artwork[i].Type == catalogv1.ImageTypePoster {
			series.Status.Artwork[i].Renditions = []catalogv1.ArtworkRendition{rendition("compact", "300x450-cmpseries.jpg")}
		}
	}
	webp := fixtureMovie()
	webp.Name, webp.UID = "stored-as-webp", webpUID
	webp.Status.Overlay.Renditions = []catalogv1.ArtworkRendition{rendition("overlay-compact", "300x450-cmpwebp.jpg")}
	bare := fixtureMovie()
	bare.Name, bare.UID = "no-twin", "55555555-5555-5555-5555-555555555555"
	bare.Status.Overlay.Renditions = nil
	objs := []client.Object{movie, series, webp, bare}
	for _, e := range episodes {
		objs = append(objs, e)
	}
	h := compactHandler(t, objs...)

	rec, pairs := compactPosters(t, h)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
	require.Len(t, pairs, 3, "%s", rec.Body.String())
	byCompact := map[string]string{}
	uids := make([]string, len(pairs))
	for i, p := range pairs {
		byCompact[p.Compact] = p.URL
		uids[i] = strings.Split(p.Compact, "/")[3]
	}
	assert.IsIncreasing(t, uids, "in the data service's order, by uid: written as read, never sorted by url")

	movieURL := coverPoster(t, h, "/plex/movies/library/metadata/"+string(movie.UID))
	assert.Equal(t, movieURL, byCompact["/art/movie/"+string(movie.UID)+"/poster?size=compact&v=300x450-cmpmovie.jpg"],
		"the URL is the one the metadata response carries")
	assert.Contains(t, movieURL, "v=overlaydigest1", "an overlaid poster is named by its overlay")

	seriesURL := coverPoster(t, h, "/plex/tv/library/metadata/"+string(series.UID))
	assert.Equal(t, seriesURL, byCompact["/art/series/"+string(series.UID)+"/poster?size=compact&v=300x450-cmpseries.jpg"])
	assert.NotContains(t, seriesURL, "overlaydigest", "a titled poster no profile selects is named by its original")

	webpURL := coverPoster(t, h, "/plex/movies/library/metadata/"+webpUID)
	assert.Equal(t, webpURL, byCompact["/art/movie/"+webpUID+"/poster?size=compact&v=300x450-cmpwebp.jpg"])
	assert.Regexp(t, `&nowebp=1$`, webpURL, "a WebP poster's URL asks for it converted, and the list carries that URL")

	assert.NotContains(t, rec.Body.String(), "Skyfall", "no title")
	assert.NotContains(t, rec.Body.String(), string(bare.UID), "an item with no compact rendition is not listed")

	// The same list is the same bytes and the same ETag; a matching
	// If-None-Match answers 304 with no body.
	etag := rec.Header().Get("ETag")
	require.Regexp(t, `^"[0-9a-f]{64}"$`, etag)
	again, _ := compactPosters(t, h)
	assert.Equal(t, rec.Body.String(), again.Body.String())
	assert.Equal(t, etag, again.Header().Get("ETag"))
	cond, _ := compactPosters(t, h, "If-None-Match", etag)
	assert.Equal(t, http.StatusNotModified, cond.Code)
	assert.Empty(t, cond.Body.String())
	assert.Equal(t, etag, cond.Header().Get("ETag"))
}

// A poster is paired with the twin of its own kind: the overlay Plex holds
// with the compact overlay, an original with the compact poster. An
// overlaid poster whose compact overlay is not drawn yet (the first roll,
// or a base that cannot be drawn on) is not listed, since its compact
// poster alone would show a phone the poster without its rating badge.
func TestCompactPostersNeverPairsABadgedPosterWithABadgelessTwin(t *testing.T) {
	movie := fixtureMovie() // has status.overlay, which has no compact rendition
	for i := range movie.Status.Artwork {
		if movie.Status.Artwork[i].Type == catalogv1.ImageTypePoster {
			movie.Status.Artwork[i].Renditions = []catalogv1.ArtworkRendition{
				{Variant: "compact", Width: 300, Height: 450, URL: "https://s3.example/clustarr-artwork/x/compact/300x450-titled.jpg"},
			}
		}
	}
	h := compactHandler(t, movie)
	rec, pairs := compactPosters(t, h)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, pairs, "%s", rec.Body.String())
}

// With no public URL the manager puts no renditions in status, so the list
// pairs nothing: not an error.
func TestCompactPostersPairsNothingWithoutRenditions(t *testing.T) {
	rec, pairs := compactPosters(t, compactHandler(t, fixtureMovie()))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, pairs)
}

// With no compact lookup (a ui with no artwork store) or no external URL
// the list is empty, not an error: the proxy then pairs nothing.
func TestCompactPostersIsEmptyWithoutALookupOrAnExternalURL(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(fixtureMovie()).Build()
	index := indexOver(t, c, indexOptions{})
	always := func(*pb.ItemPoster) (string, bool) { return "d", true }
	for name, opts := range map[string]plex.Options{
		"no lookup":       {ExternalURL: "https://plex.example", Index: index},
		"no external URL": {Index: index, Compact: always},
	} {
		t.Run(name, func(t *testing.T) {
			rec, pairs := compactPosters(t, plex.Handler(opts))
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Empty(t, pairs)
			assert.JSONEq(t, `{"posters":[]}`, rec.Body.String())
		})
	}
}
