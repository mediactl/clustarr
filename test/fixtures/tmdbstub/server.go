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

// Package tmdbstub serves TMDB's /movie/{id} and /find/{imdb_id} shapes
// (pkg/metadata/clients/tmdb/tmdb.go, verified against tmdb_test.go) from
// the recorded JSON under test/data/metadata/tmdb/. It never talks to the
// real TMDB API -- the e2e harness runs with no Internet access at all.
//
// Note that test/data/metadata/tmdb/movie_27205.json records *Inception*,
// not Fight Club: 27205 is Inception's TMDB id and tmdb_test.go asserts
// that title. Anything planting files for this id must name them Inception.
//
// It also answers /movie/603, The Matrix: the tmdb MetadataProvider's health
// probe looks that id up (app/catalog/controller/metadataprovider's
// probeTMDBMovieID), and without it config/e2e's tmdb provider read
// Ready=False ("metadata: not found") while every lookup it served worked
// (found by the smoke test, 2026-10-07).
package tmdbstub

import (
	_ "embed"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
)

//go:embed testdata/movie_603.json
var movie603 []byte

//go:embed testdata/movie_900100.json
var movie900100 []byte

//go:embed testdata/movie_900101.json
var movie900101 []byte

// ProbeMovieID is the TMDB id the tmdb MetadataProvider's health probe looks
// up: app/catalog/controller/metadataprovider's probeTMDBMovieID, The Matrix.
const ProbeMovieID = "603"

// NewHandler builds the stub. recordedDir holds TMDB's movie/find JSON
// copied verbatim from test/data/metadata/tmdb (images/Dockerfile.e2e-fixtures
// COPYs it there at image-build time; local `go run` callers point
// --recorded-dir at ../../testdata/metadata/tmdb instead).
func NewHandler(recordedDir string, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /movie/27205", serveUntimed(filepath.Join(recordedDir, "movie_27205.json"), logger))
	mux.HandleFunc("GET /find/tt1375666", serveFile(filepath.Join(recordedDir, "find_imdb_tt1375666.json"), logger))
	// Any other IMDb id resolves to the recorded empty result, which is how
	// the real API reports "no such id" -- pkg/metadata maps it to
	// metadata.ErrNotFound.
	mux.HandleFunc("GET /find/{imdb}", serveFile(filepath.Join(recordedDir, "find_imdb_notfound.json"), logger))
	// Add New's movie search (e2e scenario 19): every query answers the
	// recorded "inception" search, whose second hit (613092) no other
	// scenario owns.
	mux.HandleFunc("GET /search/movie", serveFile(filepath.Join(recordedDir, "search_movie_inception.json"), logger))
	// Fixture-owned movies: ids no recorded fixture uses, so a scenario can
	// own a Movie outright instead of sharing Inception with every other
	// scenario that plants tmdb-27205. They are embedded rather than read
	// from recordedDir because they are this package's own data, exactly as
	// tvdbstub's fixture-owned series 900001/900002 are.
	mux.HandleFunc("GET /movie/900100", serveBytes(movie900100))
	// A poster to fetch (ADR-0029 as amended 2026-12-02): the e2e cluster
	// reaches no image CDN, so a scenario points a Movie's spec.artwork at
	// this, and proves every stored size in S3.
	mux.HandleFunc("GET "+PosterPath, servePoster)
	// The provider's health probe (ProbeMovieID): The Matrix, in the shape
	// of the recorded movie_27205.json. Embedded, not read from
	// recordedDir: the stub, not the tmdb client's tests, needs it.
	mux.HandleFunc("GET /movie/"+ProbeMovieID, serveBytes(movie603))
	mux.HandleFunc("GET /movie/900101", serveBytes(movie900101))
	// The recommender's families (family.go) and the engine's movies
	// (crowd.go); any other id is unrecorded.
	mux.HandleFunc("GET /movie/{id}", serveFamily(serveCrowd(notFound(logger))))
	mux.HandleFunc("/", notFound(logger))
	return mux
}

// serveBytes answers with fixture bytes compiled into the binary.
// PosterPath is the stub's poster: a 1000x1500 JPEG, larger than a
// poster's stored box (500x750), so it is fitted and every width is cut.
const PosterPath = "/images/poster.jpg"

func servePoster(w http.ResponseWriter, _ *http.Request) {
	img := image.NewRGBA(image.Rect(0, 0, 1000, 1500))
	for y := range 1500 {
		for x := range 1000 {
			img.Set(x, y, color.RGBA{R: uint8(x / 4), G: uint8(y / 6), B: 0x80, A: 0xff})
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_ = jpeg.Encode(w, img, &jpeg.Options{Quality: 85})
}

func serveBytes(b []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
}

// serveFile returns the recorded JSON at path, or 404 when the image was
// built without it. It re-reads per request on purpose: the file is a few
// kilobytes, and a stub that picks up an edited fixture without a restart is
// easier to debug than one that caches.
func serveFile(path string, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(path)
		if err != nil {
			logger.Error("tmdbstub: recorded fixture missing", "path", path, "error", err)
			http.Error(w, "fixture not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
}

// serveUntimed is serveFile with the film's runtime set to 0, which is how TMDB
// says it is not known. The clip every download scenario imports runs seconds,
// and the importer refuses an automatic grab that runs under 65% of the film's
// runtime as a part of it (app/import/importplan); with none known it has
// nothing to hold the clip to.
func serveUntimed(path string, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(path)
		var film map[string]json.RawMessage
		if err == nil {
			err = json.Unmarshal(b, &film)
		}
		if err == nil {
			film["runtime"] = json.RawMessage("0")
			b, err = json.Marshal(film)
		}
		if err != nil {
			logger.ErrorContext(r.Context(), "tmdbstub: recorded fixture missing or not JSON", "path", path, "error", err)
			http.Error(w, "fixture not found", http.StatusNotFound)
			return
		}
		serveBytes(b)(w, r)
	}
}

// notFound logs every unrecognised route. A stub that answers 404 silently
// turns "the controller asked for an endpoint nobody recorded" into a
// mysterious timeout twenty minutes into an e2e run.
func notFound(logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		logger.Warn("tmdbstub: unrecorded route", "method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery)
		http.Error(w, "no recorded fixture for this route", http.StatusNotFound)
	}
}
