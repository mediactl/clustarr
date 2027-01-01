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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
)

// importList is an ImportList as its controller leaves it, in namespace ns:
// enabled and following a Trakt watchlist unless edit changes it.
func importList(ns, name string, edit func(*catalogv1.ImportList)) *catalogv1.ImportList {
	l := &catalogv1.ImportList{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: catalogv1.ImportListSpec{
			Kinds: []string{"movie"}, Trakt: &catalogv1.TraktList{ListType: catalogv1.TraktListTypeWatchlist},
			Defaults: catalogv1.ListDefaults{QualityProfileRef: "hd-1080p", RootFolderRef: "movies"},
		},
	}
	if edit != nil {
		edit(l)
	}
	return l
}

// importListsServer serves lists through the data service.
func importListsServer(t *testing.T, ns string, lists ...client.Object) *ui.Server {
	t.Helper()
	return ui.NewServer(t.Context(), withData(t, ui.Options{Namespace: ns}, libraryClient(t, lists...), ns))
}

// TestImportListsPageRendersWithoutACluster proves GET /import-lists
// survives Options.ImportLists being nil (no cluster configured at all),
// mirroring ui/unmatched_test.go's TestUnmatchedPageRendersWithoutACluster.
func TestImportListsPageRendersWithoutACluster(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/import-lists", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "No import lists configured.")
}

// TestImportListsPageRendersEntriesWithDataAttributes proves the handler
// wiring end to end: a fixture ImportListEntry, including a pending
// device-code flow, shows up in the rendered page with the data-list,
// data-enabled, data-source, data-sync-level and data-auth-state attributes
// ruling R8 requires tests to assert against, plus the user code and
// verification URL this task's own instruction calls out ("Show the code
// and URL clearly while authorization is pending").
func TestImportListsPageRendersEntriesWithDataAttributes(t *testing.T) {
	srv := importListsServer(t, "default", importList("default", "trakt-watchlist", func(l *catalogv1.ImportList) {
		l.Spec.Kinds = []string{"movie", "series"}
		l.Spec.Enabled = ptr.To(true)
		l.Spec.SyncLevel = catalogv1.SyncLevelLogOnly
		l.Status.ItemCount = 10
		l.Status.Auth = &catalogv1.DeviceAuth{State: catalogv1.DeviceAuthStatePending, UserCode: "AB12-CD34", VerificationURL: "https://trakt.tv/activate"}
	}))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/import-lists", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	body := rec.Body.String()
	require.Contains(t, body, `data-list="default/trakt-watchlist"`)
	require.Contains(t, body, `data-enabled="true"`)
	require.Contains(t, body, `data-source="trakt"`)
	require.Contains(t, body, `data-sync-level="logOnly"`)
	require.Contains(t, body, `data-auth-state="pending"`)
	require.Contains(t, body, "AB12-CD34", "the pending flow's user code must be shown clearly")
	require.Contains(t, body, "https://trakt.tv/activate", "the pending flow's verification URL must be shown clearly")
}

// TestImportListsPageEmptyStateCarriesNoRowAttributes mirrors
// ui/unmatched_test.go's TestUnmatchedPageEmptyStateCarriesNoRowAttributes:
// the empty state must not carry a stray data-list that a test asserting
// "no rows" could be fooled by.
func TestImportListsPageEmptyStateCarriesNoRowAttributes(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/import-lists", nil))
	require.NotContains(t, rec.Body.String(), "data-list")
}

// TestImportListsEventsStreamReflectsAChangeBetweenTicks mirrors
// ui/unmatched_test.go's TestUnmatchedEventsStreamReflectsAChangeBetweenTicks:
// changing the lists in the store between two frames exercises the "next
// frame the stream sends" contract: the stream asks the data service again
// at Options.LibraryRecheck and sends only what changed.
func TestImportListsEventsStreamReflectsAChangeBetweenTicks(t *testing.T) {
	c := libraryClient(t, importList("default", "list-a", nil))
	srv := ui.NewServer(t.Context(), withData(t, ui.Options{Namespace: "default", LibraryRecheck: 50 * time.Millisecond}, c, "default"))

	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpSrv.URL+"/events/import-lists", nil)
	require.NoError(t, err)
	resp, err := httpSrv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))

	reader := bufio.NewReader(resp.Body)
	firstFrame := readSSEEvent(t, reader)
	require.Contains(t, firstFrame, "event: import-lists")
	require.Contains(t, firstFrame, `data-list="default/list-a"`)

	require.NoError(t, c.Delete(ctx, importList("default", "list-a", nil)))
	require.NoError(t, c.Create(ctx, importList("default", "list-b", func(l *catalogv1.ImportList) {
		l.Spec.Trakt, l.Spec.Plex, l.Spec.Enabled = nil, &catalogv1.PlexWatchlist{}, ptr.To(false)
	})))
	// The delete and the create are two changes: a frame may show the one
	// between them (no list at all). The frame that shows list-b must not
	// show list-a.
	var secondFrame string
	for !strings.Contains(secondFrame, `data-list="default/list-b"`) {
		secondFrame = readSSEEvent(t, reader)
		require.NotContains(t, secondFrame, `data-list="default/list-a"`,
			"a later frame must reflect the change, not repeat the first frame's list")
	}
}

// TestAStreamSendsNothingWhenNothingChanged: a stream writes a frame only
// when what the page shows changed, and a vendored component with no id of
// its own takes a new random one at every render, so every recheck sent all
// of the fragment again and the page swapped it
// (R2-orch-import-lists-stream-resends: the import lists' switches). Two
// rechecks over the same data send one frame, for each streamed fragment.
//
// Nor does the time (R3-content-B2, 2026-12-13): a relative time the server
// wrote ("next in 14m") re-sent the import lists' grid at every minute. The
// lists' last and next syncs are set to cross a minute's words while the
// stream is open ("just now" to "1m ago", "in 1m" to "any moment"), and the
// server's clock moves 61 s at every read; still one frame, its times the
// instants for livetv.js to word.
//
// The streams it covers are every one that sends a page's content: the two
// fragments (streamFragment) and a library tab's manifest
// (handleLibraryEvents). GET /events/art sends an image's key when its
// bytes change, nothing the clock or a render could vary.
func TestAStreamSendsNothingWhenNothingChanged(t *testing.T) {
	for event, tc := range map[string]struct {
		path string
		objs []client.Object
	}{
		"import-lists": {"/events/import-lists", []client.Object{importList("default", "list-a", nil), importList("default", "list-b", nil)}},
		"unmatched": {"/events/unmatched", []client.Object{unmatchedScan("default", "scan-a", "movies",
			catalogv1.UnmatchedFile{Path: "a.mkv", Reason: "no embedded id"}, catalogv1.UnmatchedFile{Path: "b.mkv", Reason: "no embedded id"})}},
		"library-manifest": {"/events/library/movies", mixedMovies("default")},
	} {
		t.Run(event, func(t *testing.T) {
			c := libraryClient(t, tc.objs...)
			srv := ui.NewServer(t.Context(), withData(t, ui.Options{Namespace: "default", LibraryRecheck: 40 * time.Millisecond}, c, "default"))
			var reads atomic.Int64
			ui.SetNowForTest(srv, func() time.Time {
				return time.Now().Add(time.Duration(reads.Add(1)) * 61 * time.Second)
			})
			httpSrv := httptest.NewServer(srv.Handler())
			defer httpSrv.Close()

			window := 700 * time.Millisecond
			if event == "import-lists" {
				// A status keeps whole seconds: the last sync 58 s before this
				// second and the next one 62 s after it cross their minute
				// one to two seconds from now, while the stream is open.
				window = 2500 * time.Millisecond
				sec := time.Now().Truncate(time.Second)
				for _, name := range []string{"list-a", "list-b"} {
					var l catalogv1.ImportList
					require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "default", Name: name}, &l))
					l.Status.LastSyncAt = &metav1.Time{Time: sec.Add(-58 * time.Second)}
					l.Status.NextSyncAt = &metav1.Time{Time: sec.Add(62 * time.Second)}
					require.NoError(t, c.Update(t.Context(), &l))
				}
			}

			ctx, cancel := context.WithTimeout(context.Background(), window)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpSrv.URL+tc.path, nil)
			require.NoError(t, err)
			resp, err := httpSrv.Client().Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			frames := 0
			var data strings.Builder
			reader := bufio.NewReader(resp.Body)
			for {
				line, err := reader.ReadString('\n')
				if strings.HasPrefix(line, "event: "+event) {
					frames++
				}
				data.WriteString(line)
				if err != nil {
					break
				}
			}
			require.Equal(t, 1, frames, "the same data rechecked must not be sent again")
			if event == "import-lists" {
				sent := data.String()
				require.Contains(t, sent, `Synced <time data-local="relative" datetime="`, "the instant, for livetv.js to word, a word apart")
				require.Contains(t, sent, `next <time data-local="relative" data-relative-next`)
				for _, words := range []string{"just now", " ago", "any moment", "next in "} {
					require.NotContains(t, sent, words, "no relative time the server wrote")
				}
			}
		})
	}
}

// TestAWatchedListSaysHowOftenItIsChecked: a list the import agent asks after
// between its full syncs says that interval, not the full sync's hours; one
// that is off, or that only its schedule polls, does not.
func TestAWatchedListSaysHowOftenItIsChecked(t *testing.T) {
	at := time.Date(2026, 12, 31, 21, 21, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		edit func(*catalogv1.ImportList)
		want string
	}{
		"plex at 15s": {func(l *catalogv1.ImportList) {
			l.Spec.Plex, l.Spec.RefreshInterval.Duration = &catalogv1.PlexWatchlist{}, 15*time.Second
		}, "15s"},
		"plex with no interval": {func(l *catalogv1.ImportList) {
			l.Spec.Plex, l.Spec.RefreshInterval.Duration = &catalogv1.PlexWatchlist{}, 0
		}, "2m"},
		"custom at 90m": {func(l *catalogv1.ImportList) {
			l.Spec.Custom, l.Spec.RefreshInterval.Duration = &catalogv1.CustomList{URL: "https://example.com/l.json"}, 90*time.Minute
		}, "1h30m"},
		"custom with no interval": {func(l *catalogv1.ImportList) {
			l.Spec.Custom, l.Spec.RefreshInterval.Duration = &catalogv1.CustomList{URL: "https://example.com/l.json"}, 0
		}, ""},
		"plex, off": {func(l *catalogv1.ImportList) {
			l.Spec.Plex, l.Spec.RefreshInterval.Duration, l.Spec.Enabled = &catalogv1.PlexWatchlist{}, 15*time.Second, new(false)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			srv := importListsServer(t, "default", importList("default", "list", func(l *catalogv1.ImportList) {
				l.Spec.Trakt = nil
				l.Status.NextSyncAt = &metav1.Time{Time: at}
				tc.edit(l)
			}))
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/import-lists", nil))
			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			if tc.want == "" {
				require.NotContains(t, body, "checked every")
				require.Contains(t, body, "next <time")
				return
			}
			require.Contains(t, body, "checked every "+tc.want+"<")
			require.Contains(t, body, `title="Next full sync 2026-12-31 21:21"`)
			require.NotContains(t, body, "next <time")
		})
	}
}

// TestImportListsAreInSectionsByType: each importer type is a section under
// its name, every list in its own. Every card is a quarter of the page: one or
// two lists are a half with two columns, four or more a full row of four, and
// three a full row unless a half would stand alone. Full rows come first.
func TestImportListsAreInSectionsByType(t *testing.T) {
	sources := map[byte]func(*catalogv1.ImportList){
		'T': nil,
		'C': func(l *catalogv1.ImportList) {
			l.Spec.Trakt, l.Spec.Custom = nil, &catalogv1.CustomList{URL: "https://example.com/l.json"}
		},
		'I': func(l *catalogv1.ImportList) { l.Spec.Trakt, l.Spec.ImdbCSV = nil, &catalogv1.CSVList{} },
	}
	for name, tc := range map[string]struct {
		// lists is a letter for each list, its type; the lists are named a, b, c...
		lists string
		want  []string
	}{
		"three alone is a row":               {"TTT", []string{"Trakt full: a b c"}},
		"three between two halves is a row":  {"TCICCT", []string{"Custom full: b d e", "IMDb CSV half: c", "Trakt half: a f"}},
		"three stands beside a lone half":    {"CCCT", []string{"Custom half: a b c", "Trakt half: d"}},
		"only one three fills a lone half":   {"CCCTIII", []string{"IMDb CSV full: e f g", "Custom half: a b c", "Trakt half: d"}},
		"four and more are rows of the page": {"TCCCCIIIII", []string{"Custom full: b c d e", "IMDb CSV full: f g h i j", "Trakt half: a"}},
	} {
		t.Run(name, func(t *testing.T) {
			var lists []client.Object
			for i := range len(tc.lists) {
				lists = append(lists, importList("default", string(rune('a'+i)), sources[tc.lists[i]]))
			}
			srv := importListsServer(t, "default", lists...)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/import-lists", nil))
			require.Equal(t, http.StatusOK, rec.Code)

			var got []string
			for _, sec := range strings.Split(rec.Body.String(), "<section ")[1:] {
				sec, _, _ = strings.Cut(sec, "</section>")
				_, title, _ := strings.Cut(sec, "data-section-header>")
				title, _, _ = strings.Cut(title, "<")
				full := strings.Contains(sec, "@4xl:col-span-2")
				require.Equal(t, full, strings.Contains(sec, "@4xl:grid-cols-4"), "a full section has four columns and a half two")
				width := "half"
				if full {
					width = "full"
				}
				line := title + " " + width + ":"
				for _, part := range strings.Split(sec, `data-list="default/`)[1:] {
					line += " " + part[:1]
				}
				got = append(got, line)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// TestImportListsNoAuthRendersNoAuthState proves an entry with no pending
// device-code flow carries no data-auth-state value and shows no user code
// or verification URL -- the page must not fabricate an authorization box
// for a list that has none.
func TestImportListsNoAuthRendersNoAuthState(t *testing.T) {
	srv := importListsServer(t, "default", importList("default", "plex-watchlist", func(l *catalogv1.ImportList) {
		l.Spec.Trakt, l.Spec.Plex = nil, &catalogv1.PlexWatchlist{}
	}))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/import-lists", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	body := rec.Body.String()
	require.Contains(t, body, `data-auth-state=""`)
	require.NotContains(t, body, "Authorization required")
}

// TestImportListsPageHasAddEditAndDelete: the Import Lists page manages
// its lists (2026-09-24) through the settings forms -- Add above the rows,
// each card opening its list's sheet (whose Delete is the sheet's,
// 2026-11-28), every link returning to this page -- and the cards' links
// and switches ride the SSE-swapped rows, so they survive a refresh.
func TestImportListsPageHasAddEditAndDelete(t *testing.T) {
	srv := importListsServer(t, "media", importList("media", "trakt-watchlist", nil))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/import-lists", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, `href="/settings/new/importlists?return=/import-lists"`, "an Add link to the new-list form")
	rows := strings.Index(body, `id="import-lists-rows"`)
	edit := strings.Index(body, `href="/settings/edit/importlists/media/trakt-watchlist?return=/import-lists"`)
	require.Greater(t, edit, rows, "Edit sits in the swapped rows")
	requireTag(t, body, `data-card-link`, `data-modal-open`, `href="/settings/edit/importlists/media/trakt-watchlist?return=/import-lists"`)
	requireTag(t, body, `data-list-enabled`, `hx-post="/import-lists/media/trakt-watchlist/enabled"`)
	require.NotContains(t, body, `hx-post="/settings/delete/importlists/`, "Delete is the sheet's, not the card's face")
}
