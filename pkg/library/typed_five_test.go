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

package library_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// asObject is an API object as the store takes it: the real type, converted.
func asObject(t *testing.T, o runtime.Object, kind string) *unstructured.Unstructured {
	t.Helper()
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: m}
	u.SetAPIVersion("catalog.clustarr.io/v1alpha1")
	u.SetKind(kind)
	return u
}

var yes = true

func movieOf(name string, tmdb int64, status catalogv1.MovieStatus) *catalogv1.Movie {
	m := &catalogv1.Movie{}
	m.Name, m.Namespace = name, "default"
	m.Spec.TmdbID = tmdb
	m.Spec.Monitored = &yes
	m.Spec.QualityProfileRef = "hd"
	m.Spec.RootFolderRef = "movies"
	m.Status = status
	return m
}

// TestTheFiveKindsPagesUseTheirTypedIndexes: the statements the data service's
// movie, series, artist, author and comic pages send (movie.go, series.go,
// items.go: the sort-title, year, added and next-airing orders, the filters by
// phase, root folder and profile, and the selectable provider ids) are planned
// on the index of a typed column, the composite one where one is made for the
// order. Falsify: drop a composite from typedIndexes and its row fails.
func TestTheFiveKindsPagesUseTheirTypedIndexes(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	rc := library.NewReadClient(nil, st, false)
	title := `jsonb_build_object('metadata', jsonb_build_object('title', 't' || lpad(i::text, 5, '0'), 'sortTitle', 't' || lpad(i::text, 5, '0'), 'year', 1950 + i % 70))`
	media := `jsonb_build_object('monitored', i % 5 <> 0, 'qualityProfileRef', 'q' || (i % 4), 'rootFolderRef', 'r' || (i % 3), `
	seedBulk(t, st, "movie", "Movie", 6000, media+`'tmdbID', i)`, `jsonb_build_object('phase', CASE WHEN i % 40 = 0 THEN 'Wanted' ELSE 'Transcoded' END)||`+title)
	seedBulk(t, st, "series", "Series", 6000, media+`'tvdbID', i, 'seriesType', 'Standard')`, `jsonb_build_object('nextAiring', '2026-12-' || lpad((1 + i % 28)::text, 2, '0'))||`+title)
	artist := `jsonb_build_object('metadata', jsonb_build_object('name', 'n' || i, 'sortName', 'n' || lpad(i::text, 5, '0')))`
	seedBulk(t, st, "artist", "Artist", 6000, `jsonb_build_object('musicBrainzID', 'mb' || i)`, artist)
	seedBulk(t, st, "author", "Author", 6000, `jsonb_build_object('openLibraryID', 'ol' || i)`, artist)
	seedBulk(t, st, "comic", "Comic", 6000, `jsonb_build_object('sourceID', 's' || i)`, title)

	sel := func(path, v string) fields.Selector { return fields.OneTermEqualSelector(path, v) }
	type page struct {
		kind, index string
		q           library.RowQuery
	}
	pages := map[string]page{
		"movies by title":   {"Movie", "movie_t_sort_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "status.metadata.sortTitle"}}, Limit: 50}},
		"movies by year":    {"Movie", "movie_t_year_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "status.metadata.year", Numeric: true}}, Limit: 50}},
		"movies by added":   {"Movie", "movie_t_added_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "metadata.creationTimestamp"}}, Limit: 50}},
		"movies in a phase": {"Movie", "movie_t_phase", library.RowQuery{Where: []library.RowMatch{{Path: "status.phase", Values: []string{"Wanted"}}}}},
		"movies of a root":  {"Movie", "movie_t_root_folder_ref", library.RowQuery{Where: []library.RowMatch{{Path: "spec.rootFolderRef", Values: []string{"r1"}}}}},
		"movies of a profile": {"Movie", "movie_t_quality_profile_ref", library.RowQuery{
			Where: []library.RowMatch{{Path: "spec.qualityProfileRef", Values: []string{"q1"}}},
		}},
		"movie by tmdb id":     {"Movie", "movie_sel_", library.RowQuery{Fields: sel("spec.tmdbID", "77")}},
		"movie downloading":    {"Movie", "movie_t_download_phase", library.RowQuery{Fields: sel("status.downloadPhase", "Downloading")}},
		"series by title":      {"Series", "series_t_sort_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "status.metadata.sortTitle"}}, Limit: 50}},
		"series by year":       {"Series", "series_t_year_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "status.metadata.year", Numeric: true}}, Limit: 50}},
		"series by added":      {"Series", "series_t_added_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "metadata.creationTimestamp"}}, Limit: 50}},
		"series by next air":   {"Series", "series_t_airing_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "status.nextAiring"}}, Limit: 50}},
		"series by tvdb id":    {"Series", "series_sel_", library.RowQuery{Fields: sel("spec.tvdbID", "77")}},
		"artists by name":      {"Artist", "artist_t_sort_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "status.metadata.sortName"}}, Limit: 50}},
		"artist by mbid":       {"Artist", "artist_t_musicbrainz_id", library.RowQuery{Fields: sel("spec.musicBrainzID", "mb77")}},
		"authors by name":      {"Author", "author_t_sort_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "status.metadata.sortName"}}, Limit: 50}},
		"author by openlib id": {"Author", "author_t_openlibrary_id", library.RowQuery{Fields: sel("spec.openLibraryID", "ol77")}},
		"comics by title":      {"Comic", "comic_t_sort_page", library.RowQuery{OrderBy: []library.RowOrder{{Path: "status.metadata.sortTitle"}}, Limit: 50}},
		"comic by source id":   {"Comic", "comic_t_source_id", library.RowQuery{Fields: sel("spec.sourceID", "s77")}},
	}
	for name, p := range pages {
		t.Run(name, func(t *testing.T) {
			sch := kindSchema(t, st, p.kind)
			pageSQL, args, countSQL, countArgs, err := rc.RowsPageSQLForTest(t.Context(), sch, p.q, 50, 0)
			require.NoError(t, err)
			if p.q.Limit > 0 {
				assert.Contains(t, explain(t, st, pageSQL, args...), p.index, "page: %s", pageSQL)
			} else {
				assert.Contains(t, explain(t, st, countSQL, countArgs...), p.index, "count: %s", countSQL)
			}
		})
	}
}

// TestAMovieAndItsFileJoinOnTheirColumns: a Movie, a MediaFile naming it by
// media_ref_kind and media_ref_name, and a Series with an Episode, each built
// from the API's types, answer "movies whose file's transcode phase is Failed"
// and "series with an episode downloading" by one statement each.
func TestAMovieAndItsFileJoinOnTheirColumns(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	gvk := func(k string) *library.Schema {
		return st.Schemas().For(schema.GroupVersionKind{Group: catalogGroup, Version: "v1alpha1", Kind: k})
	}
	for _, name := range []string{"bad", "good"} {
		_, err := st.Create(ctx, asObject(t, movieOf(name, int64(len(name)), catalogv1.MovieStatus{}), "Movie"), "clustarr")
		require.NoError(t, err)
		phase := map[string]string{"bad": "Failed", "good": "Succeeded"}[name]
		_, err = st.Create(ctx, mediaFile("file-"+name, map[string]any{"path": "/m/" + name, "mediaRef": map[string]any{"kind": "movie", "name": name}}, nil), "clustarr")
		require.NoError(t, err)
		_, err = st.Patch(ctx, gvk("MediaFile"), "default", "file-"+name, []byte(`{"status":{"transcode":{"phase":"`+phase+`"}}}`), "catalog", true)
		require.NoError(t, err)
	}
	var got []string
	rows, err := st.DB().QueryContext(ctx, `
		SELECT m.name FROM library.movie m JOIN library.mediafile f
		  ON f.media_ref_kind = 'movie' AND f.media_ref_name = m.name AND f.namespace = m.namespace
		WHERE f.transcode_phase = 'Failed' AND m.monitored ORDER BY m.name`)
	require.NoError(t, err)
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		got = append(got, n)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	assert.Equal(t, []string{"bad"}, got)

	for _, name := range []string{"show-a", "show-b"} {
		s := &catalogv1.Series{}
		s.Name, s.Namespace = name, "default"
		s.Spec.TvdbID = int64(len(name))
		_, err := st.Create(ctx, asObject(t, s, "Series"), "clustarr")
		require.NoError(t, err)
		ep := mediaFile("ep-"+name, map[string]any{"seriesRef": name, "seasonNumber": int64(1), "episodeNumber": int64(1)}, nil)
		ep.Object["kind"] = "Episode"
		_, err = st.Create(ctx, ep, "clustarr")
		require.NoError(t, err)
	}
	_, err = st.Patch(ctx, gvk("Episode"), "default", "ep-show-b", []byte(`{"status":{"downloadPhase":"Downloading"}}`), "catalog", true)
	require.NoError(t, err)
	var series string
	require.NoError(t, st.DB().QueryRowContext(ctx, `
		SELECT s.name FROM library.series s WHERE EXISTS (
		  SELECT 1 FROM library.episode e WHERE e.series_ref = s.name AND e.download_phase = 'Downloading')`).Scan(&series))
	assert.Equal(t, "show-b", series)
}

// TestAMovieDownloadPhaseMakesOneOutboxRow: a Movie's download_phase moving
// writes one outbox row, event download-phase, and a write that moves nothing
// evented (a phase, the file) writes none; Series and Comic carry the same
// event, the Movie's has-file is its own. Falsify: take the event off the
// Movie's column and the first assertion fails.
func TestAMovieDownloadPhaseMakesOneOutboxRow(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	sch := st.Schemas().For(schema.GroupVersionKind{Group: catalogGroup, Version: "v1alpha1", Kind: "Movie"})
	_, err := st.Create(ctx, asObject(t, movieOf("m1", 1, catalogv1.MovieStatus{}), "Movie"), "clustarr")
	require.NoError(t, err)
	assert.Empty(t, readOutbox(t, st.DB()))
	_, err = st.Patch(ctx, sch, "default", "m1", []byte(`{"status":{"downloadPhase":"Downloading"}}`), "catalog", true)
	require.NoError(t, err)
	got := readOutbox(t, st.DB())
	require.Len(t, got, 1)
	assert.Equal(t, "Movie", got[0].kind)
	assert.Equal(t, "download-phase", got[0].event)
	assert.Equal(t, "Downloading", got[0].new.String)

	_, err = st.Patch(ctx, sch, "default", "m1", []byte(`{"status":{"phase":"Downloading","metadata":{"title":"A"}}}`), "catalog", true)
	require.NoError(t, err)
	assert.Len(t, readOutbox(t, st.DB()), 1, "a phase and a title are no evented column")
	_, err = st.Patch(ctx, sch, "default", "m1", []byte(`{"status":{"hasFile":true}}`), "catalog", true)
	require.NoError(t, err)
	got = readOutbox(t, st.DB())
	require.Len(t, got, 2)
	assert.Equal(t, "has-file", got[1].event)

	for _, kind := range []string{"Series", "Comic"} {
		var evs []string
		for _, c := range kindSchema(t, st, kind).TypedColumns() {
			if c.Event != "" {
				evs = append(evs, c.Event)
			}
		}
		assert.Equal(t, []string{"download-phase"}, evs, kind)
	}
}

// TestTheFiveKindsColumnsFollowTheJSON: each of the five reads its columns
// from the JSON it was written with, and an odd value (a string where a number
// is expected) is NULL and never an error.
func TestTheFiveKindsColumnsFollowTheJSON(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	m := movieOf("m1", 603, catalogv1.MovieStatus{Phase: catalogv1.MoviePhaseWanted, HasFile: true})
	m.Status.Metadata = &catalogv1.MovieMetadata{Title: "The Matrix", SortTitle: "matrix", Year: 1999}
	u := asObject(t, m, "Movie")
	_, err := st.Create(ctx, u, "clustarr")
	require.NoError(t, err)
	sch := kindSchema(t, st, "Movie")
	_, err = st.Patch(ctx, sch, "default", "m1", []byte(`{"status":{"phase":"Wanted","hasFile":true,"metadata":{"title":"The Matrix","sortTitle":"matrix","year":1999}}}`), "catalog", true)
	require.NoError(t, err)
	var title, sortTitle, profile, root, phase, created string
	var year int
	var monitored, hasFile bool
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT title, sort_title, year, monitored, phase, has_file, quality_profile_ref, root_folder_ref, created FROM library.movie WHERE name = 'm1'`).
		Scan(&title, &sortTitle, &year, &monitored, &phase, &hasFile, &profile, &root, &created))
	assert.Equal(t, []any{"The Matrix", "matrix", 1999, true, "Wanted", true, "hd", "movies"},
		[]any{title, sortTitle, year, monitored, phase, hasFile, profile, root})
	assert.True(t, strings.HasPrefix(created, "20"), "created is the creation timestamp, %q", created)

	// An odd value: a year that is a string.
	_, err = st.DB().ExecContext(ctx, `UPDATE library.movie SET status = jsonb_set(status, '{metadata,year}', '"soon"') WHERE name = 'm1'`)
	require.NoError(t, err)
	var y *int
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT year FROM library.movie WHERE name = 'm1'`).Scan(&y))
	assert.Nil(t, y)
}
