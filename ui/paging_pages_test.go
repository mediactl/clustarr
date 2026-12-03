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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/views"
)

// The list pages paginate (design 2026-09-23: 817 movies and 15,630
// episodes on one real library made each of them one unbounded response).
// ?page and ?per select a window, the default page is 50 rows, the pager
// links keep the size, and each page's SSE stream carries the same
// parameters so a live push redraws only the page in view. The fixtures
// are 120 rows so every page shows the default size, a middle page and a
// short last page.

// libraryFixture are n movies, "Movie 000" on, as their controllers leave
// them, for the data service to serve.
func libraryFixture(n int) []client.Object {
	out := make([]client.Object, n)
	for i := range out {
		out[i] = libMovie("default", fmt.Sprintf("m-%03d", i), fmt.Sprintf("Movie %03d", i), 0, nil)
	}
	return out
}

// unmatchedFixture is a scan of movies listing n files, "Unknown 000" the
// newest.
func unmatchedFixture(n int) client.Object {
	files := make([]catalogv1.UnmatchedFile, n)
	for i := range files {
		files[i] = catalogv1.UnmatchedFile{Path: fmt.Sprintf("Unknown %03d/file.mkv", i), Reason: "no_match"}
	}
	return unmatchedScan("default", "scan", "movies", files...)
}

func getPage(t *testing.T, srv *ui.Server, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, rec.Code, "GET %s", path)
	return rec.Body.String()
}

// TestListPagesShowOneWindowOfRows drives each page through the same
// table: the row attribute counted, the path, and which rows must and
// must not be on it.
func TestListPagesShowOneWindowOfRows(t *testing.T) {
	opts := libraryOpts(t, "default", append(libraryFixture(120), unmatchedFixture(120))...)
	srv := ui.NewServer(t.Context(), opts)

	for name, tc := range map[string]struct {
		path     string
		rowAttr  string
		wantRows int
		wantIn   []string
		wantOut  []string
		pager    []string
	}{
		"unmatched small pages": {
			path: "/unmatched?per=25&page=5", rowAttr: `data-path="`, wantRows: 20,
			wantIn: []string{`Unknown 119/file.mkv`}, wantOut: []string{`Unknown 099/file.mkv`},
			pager: []string{`data-page="5"`, `data-last="5"`, `href="/unmatched?page=4&amp;per=25"`},
		},
		// The library does not page at all (owner, 2026-11-10): every card,
		// whatever ?page says, and no pager or sentinel -- the first ones
		// rendered, the rest named in the manifest the page fills from.
		"library tab": {
			path: "/library/movies?page=2&pages=2", rowAttr: `data-ref="`, wantRows: views.LibraryFirstCards,
			wantIn:  []string{`data-ref="default/m-000"`, `card-movie-default-m-119 `},
			wantOut: []string{`data-pager`, `data-load-more`, `data-load-prev`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			body := getPage(t, srv, tc.path)
			require.Equal(t, tc.wantRows, strings.Count(body, tc.rowAttr), "rows on %s", tc.path)
			for _, s := range tc.wantIn {
				require.Contains(t, body, s)
			}
			for _, s := range tc.wantOut {
				require.NotContains(t, body, s)
			}
			for _, s := range tc.pager {
				require.Contains(t, body, s, "pager on %s", tc.path)
			}
		})
	}
}

// TestListPagesTellTheirStreamWhichPageToPush: the SSE connection each
// page opens carries the page's own ?page and ?per, or the first push
// would redraw page 1 over whatever page the reader is on.
func TestListPagesTellTheirStreamWhichPageToPush(t *testing.T) {
	opts := libraryOpts(t, "default", append(libraryFixture(120), unmatchedFixture(120))...)
	srv := ui.NewServer(t.Context(), opts)
	for path, want := range map[string]string{
		"/unmatched?per=25": `sse-connect="/events/unmatched?page=1&amp;per=25"`,
		// The library has no pages (2026-11-10): its stream carries the
		// view alone.
		"/library/movies?page=2&per=50": `sse-connect="/events/library/movies"`,
	} {
		require.Contains(t, getPage(t, srv, path), want, "GET %s", path)
	}
}

// TestListStreamsPushOnlyTheRequestedWindow: a stream opened with ?page
// and ?per slices every push to that window, so a 120-row list pushes 20
// rows to a reader on the last page, not 120.
func TestListStreamsPushOnlyTheRequestedWindow(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", unmatchedFixture(120)))
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	for name, tc := range map[string]struct {
		path    string
		rowAttr string
		want    int
		wantIn  string
		wantOut string
	}{
		"unmatched": {"/events/unmatched?page=5&per=25", `data-path="`, 20, `Unknown 100/`, `Unknown 099/`},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpSrv.URL+tc.path, nil)
			require.NoError(t, err)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			frame := readSSEEvent(t, bufio.NewReader(resp.Body))
			require.Equal(t, tc.want, strings.Count(frame, tc.rowAttr), "rows in the first frame of %s", tc.path)
			require.Contains(t, frame, tc.wantIn)
			require.NotContains(t, frame, tc.wantOut)
			require.Contains(t, frame, `data-pager`, "the pager rides the frame so its counts stay live")
		})
	}
}

// A page past the last is the last, as the paging's clamp has always made
// it, though the service pages by offset: the page asks again for the last.
func TestUnmatchedPagePastTheLastIsTheLast(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", unmatchedFixture(120)))

	body := getPage(t, srv, "/unmatched?per=25&page=99")
	require.Equal(t, 20, strings.Count(body, `data-path="`), "the last page's rows")
	require.Contains(t, body, `Unknown 119/file.mkv`)
	require.Contains(t, body, `data-page="5"`)
}

// The Library root's Unmatched row counts what the service lists.
func TestTheLibraryRootCountsTheUnmatchedFiles(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", unmatchedFixture(3)))

	body := getPage(t, srv, "/library")
	row := body[strings.Index(body, `data-root-row="Unmatched"`):]
	row = row[:strings.Index(row, "</a>")]
	require.Regexp(t, `>3</span>`, row)
}
