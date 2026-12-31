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
	"bytes"
	"image"
	"image/png"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
)

// imagesFixture is a film and a show with a season of two episodes, served
// with an artwork store the data service writes and the ui reads.
func imagesFixture(t *testing.T) (*ui.Server, client.Client) {
	t.Helper()
	episode := func(name string, n int32) *catalogv1.Episode {
		return &catalogv1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec:       catalogv1.EpisodeSpec{SeriesRef: "andor", SeasonNumber: 1, EpisodeNumber: n},
			Status: catalogv1.EpisodeStatus{Title: "Episode " + name, Images: []catalogv1.Image{
				{Type: catalogv1.ImageTypeScreenshot, URL: "https://artworks.thetvdb.com/" + name + ".jpg"},
			}},
		}
	}
	c := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(
		&catalogv1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "nerve", Namespace: "default", UID: "nerve-uid"},
			Spec:       catalogv1.MovieSpec{TmdbID: 328387},
			Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: "Nerve"}},
		},
		&catalogv1.Series{
			ObjectMeta: metav1.ObjectMeta{Name: "andor", Namespace: "default", UID: "andor-uid"},
			Spec:       catalogv1.SeriesSpec{TvdbID: 393189},
			Status: catalogv1.SeriesStatus{
				Metadata: &catalogv1.SeriesMetadata{Title: "Andor"},
				Seasons:  []catalogv1.SeasonStatus{{Number: 1, EpisodeCount: 2}},
			},
		},
		episode("one", 1), episode("two", 2),
	).WithIndex(&catalogv1.Episode{}, ui.EpisodeSeriesRefField, ui.IndexEpisodeBySeriesRef).Build()
	store := newArtStore(t)
	data := datatest.Serve(t, c, datatest.Options{Namespace: "default", Artwork: &dataserver.Artwork{Store: store}})
	return ui.NewServer(t.Context(), ui.Options{Artwork: store, Data: data, Actions: actions.New(actions.DataOf(data))}), c
}

// postImages posts the sheet as a browser does: its fields, then its files.
func postImages(t *testing.T, srv *ui.Server, path string, fields map[string]string, files map[string][]byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for name, v := range fields {
		require.NoError(t, form.WriteField(name, v))
	}
	for name, b := range files {
		part, err := form.CreateFormFile(name, "chosen.png")
		require.NoError(t, err)
		_, err = part.Write(b)
		require.NoError(t, err)
	}
	require.NoError(t, form.Close())
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))))
	return b.Bytes()
}

func artworkOf(t *testing.T, c client.Client) map[catalogv1.ImageType]catalogv1.ArtworkOverride {
	t.Helper()
	var m catalogv1.Movie
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "default", Name: "nerve"}, &m))
	out := map[catalogv1.ImageType]catalogv1.ArtworkOverride{}
	for _, o := range m.Spec.Artwork {
		out[o.Type] = o
	}
	return out
}

// The Images sheet sets each image by its address or a file, says nothing
// of one left alone, and gives one back to its default; an image set is an
// import beside them, which a row changed in the same save beats.
func TestTheImagesSheetSetsEachImage(t *testing.T) {
	srv, c := imagesFixture(t)
	const path = "/library/default/movie/nerve"
	dlg := section(t, detailPage(t, srv, path), `data-imageset-dialog="nerve"`)
	for _, slot := range []string{"poster", "logo", "fanart", "squareart"} {
		requireTag(t, dlg, `name="url.`+slot+`"`)
		requireTag(t, dlg, `name="file.`+slot+`"`, `type="file"`)
		assert.NotContains(t, dlg, `name="clear.`+slot+`"`, "the default needs no way back")
	}
	requireTag(t, dlg, `data-imageset-form`, `hx-encoding="multipart/form-data"`, `enctype="multipart/form-data"`)
	assert.Less(t, strings.Index(dlg, `name="url.poster"`), strings.Index(dlg, `name="yaml"`), "the import comes after")

	// A poster uploaded, with the logo to draw on it given by its address.
	blank := map[string]string{"return": path, "was.poster": "", "was.logo": "", "was.fanart": "", "was.squareart": "", "url.fanart": ""}
	with := func(more map[string]string) map[string]string {
		out := map[string]string{}
		for _, m := range []map[string]string{blank, more} {
			maps.Copy(out, m)
		}
		return out
	}
	rec := postImages(t, srv, path+"/images", with(map[string]string{"url.logo": "https://img.example/logo.png", "drawLogo": "true"}),
		map[string][]byte{"file.poster": pngOf(t, 20, 30), "file.fanart": nil})
	require.Equal(t, path, rec.Header().Get("HX-Redirect"), rec.Body.String())
	got := artworkOf(t, c)
	require.Len(t, got, 2)
	poster := got[catalogv1.ImageTypePoster]
	key, ok := events.ParseArtworkUpload(poster.URL)
	require.True(t, ok, poster.URL)
	assert.True(t, poster.DrawLogo)
	assert.Equal(t, "https://img.example/logo.png", got[catalogv1.ImageTypeLogo].URL)

	// The page shows it, from the route Plex reads one at too.
	dlg = section(t, detailPage(t, srv, path), `data-imageset-dialog="nerve"`)
	upload := "/art/upload/" + strings.TrimSuffix(key, "/upload")
	requireTag(t, dlg, `src="`+upload+`"`)
	requireTag(t, dlg, `name="was.poster"`, `value="`+poster.URL+`"`)
	requireTag(t, dlg, `name="clear.poster"`)
	art := fetchArt(srv, upload, "")
	require.Equal(t, http.StatusOK, art.Code)
	assert.Equal(t, "image/png", art.Header().Get("Content-Type"))
	assert.Equal(t, pngOf(t, 20, 30), art.Body.Bytes())
	assert.Contains(t, art.Header().Get("Cache-Control"), "immutable")
	assert.Equal(t, http.StatusNotFound, fetchArt(srv, "/art/upload/movie/nerve-uid/"+strings.Repeat("0", 64), "").Code)
	assert.Equal(t, http.StatusNotFound, fetchArt(srv, "/art/upload/movie/nerve-uid/poster", "").Code)

	// The switch turned off alone redraws the same poster.
	kept := with(map[string]string{"was.poster": poster.URL, "drew": "true", "was.logo": "https://img.example/logo.png", "url.logo": "https://img.example/logo.png"})
	rec = postImages(t, srv, path+"/images", kept, nil)
	require.NotEmpty(t, rec.Header().Get("HX-Redirect"), rec.Body.String())
	assert.Equal(t, catalogv1.ArtworkOverride{Type: catalogv1.ImageTypePoster, URL: poster.URL}, artworkOf(t, c)[catalogv1.ImageTypePoster])
	assert.Len(t, artworkOf(t, c), 2, "the logo was left alone")

	// A WebP is stored as something Plex decodes.
	webp, err := os.ReadFile("../test/data/artwork/fanart-8x4.webp")
	require.NoError(t, err)
	rec = postImages(t, srv, path+"/images", blank, map[string][]byte{"file.fanart": webp})
	require.NotEmpty(t, rec.Header().Get("HX-Redirect"), rec.Body.String())
	key, ok = events.ParseArtworkUpload(artworkOf(t, c)[catalogv1.ImageTypeFanart].URL)
	require.True(t, ok)
	assert.Contains(t, []string{"image/jpeg", "image/png"}, fetchArt(srv, "/art/upload/"+strings.TrimSuffix(key, "/upload"), "").Header().Get("Content-Type"))

	// The poster's default asked for, the logo's address emptied, and a set
	// imported with a background a row names as well.
	rec = postImages(t, srv, path+"/images", with(map[string]string{
		"was.poster": poster.URL, "clear.poster": "true", "was.logo": "https://img.example/logo.png", "url.logo": "",
		"url.fanart": "https://img.example/mine.jpg",
		"yaml":       "328387:\n  url_background: https://img.example/set.jpg\n  url_square_art: https://img.example/square.jpg\n",
	}), nil)
	require.NotEmpty(t, rec.Header().Get("HX-Redirect"), rec.Body.String())
	assert.Equal(t, map[catalogv1.ImageType]catalogv1.ArtworkOverride{
		catalogv1.ImageTypeFanart:    {Type: catalogv1.ImageTypeFanart, URL: "https://img.example/mine.jpg"},
		catalogv1.ImageTypeSquareArt: {Type: catalogv1.ImageTypeSquareArt, URL: "https://img.example/square.jpg"},
	}, artworkOf(t, c))

	// What is no image, or no address, is said in the sheet and changes
	// nothing.
	before := artworkOf(t, c)
	for name, tc := range map[string]struct {
		fields map[string]string
		files  map[string][]byte
		says   string
	}{
		"a page":          {blank, map[string][]byte{"file.poster": []byte("<html></html>")}, "not a JPEG, a PNG or a WebP"},
		"too many bytes":  {blank, map[string][]byte{"file.poster": append(pngOf(t, 1, 1), make([]byte, 12<<20)...)}, "larger than the 12 MB"},
		"a path":          {with(map[string]string{"url.poster": "/etc/passwd"}), nil, "it starts with http"},
		"nothing":         {blank, nil, "nothing was changed"},
		"no slot":         {with(map[string]string{"was.../x": "", "url.../x": "https://img.example/x.jpg"}), nil, "is no image"},
		"a film's season": {with(map[string]string{"was.s1.poster": "", "url.s1.poster": "https://img.example/x.jpg"}), nil, "only a series"},
	} {
		rec := postImages(t, srv, path+"/images", tc.fields, tc.files)
		assert.Equal(t, http.StatusOK, rec.Code, name)
		assert.Equal(t, "previous [data-sheet-error]", rec.Header().Get("HX-Retarget"), name)
		assert.Contains(t, rec.Body.String(), tc.says, name)
		assert.Equal(t, before, artworkOf(t, c), name)
	}
}

// A season's rows load as it is opened: its poster, background and square
// art, and its episodes' stills, posted with the sheet.
func TestTheImagesSheetSetsSeasonsAndEpisodes(t *testing.T) {
	srv, c := imagesFixture(t)
	const path = "/library/default/series/andor"
	dlg := section(t, detailPage(t, srv, path), `data-imageset-dialog="andor"`)
	requireTag(t, dlg, `data-image-season="1"`, `hx-get="`+path+`/seasons/1/images"`)
	assert.NotContains(t, dlg, `name="url.s1.poster"`, "not before it is opened")

	rec := getPath(t, srv, path+"/seasons/1/images", true)
	require.Equal(t, http.StatusOK, rec.Code)
	rows := rec.Body.String()
	for _, slot := range []string{"s1.poster", "s1.fanart", "s1.squareart", "s1e1.screenshot", "s1e2.screenshot"} {
		requireTag(t, rows, `name="url.`+slot+`"`)
		requireTag(t, rows, `name="file.`+slot+`"`)
	}
	assert.Contains(t, rows, "1. Episode one")
	assert.Contains(t, rows, "/art/search?src=https%3A%2F%2Fartworks.thetvdb.com%2Fone.jpg", "the still as it is")
	assert.NotContains(t, rows, "<html")

	rec = postImages(t, srv, path+"/images", map[string]string{
		"return": path, "was.s1.poster": "", "url.s1.poster": "https://img.example/s1.jpg", "was.s1e1.screenshot": "", "was.s1e2.screenshot": "",
	}, map[string][]byte{"file.s1e2.screenshot": pngOf(t, 16, 9)})
	require.Equal(t, path, rec.Header().Get("HX-Redirect"), rec.Body.String())
	var sr catalogv1.Series
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "default", Name: "andor"}, &sr))
	require.Len(t, sr.Spec.SeasonArtwork, 2)
	for _, o := range sr.Spec.SeasonArtwork {
		if o.Episode == nil {
			assert.Equal(t, catalogv1.SeasonArtworkOverride{Season: 1, Type: catalogv1.ImageTypePoster, URL: "https://img.example/s1.jpg"}, o)
			continue
		}
		assert.Equal(t, int32(2), *o.Episode)
		assert.True(t, strings.HasPrefix(o.URL, "upload:series/andor-uid/"), o.URL)
	}
}
