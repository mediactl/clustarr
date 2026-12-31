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
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// listFingerprints reads each polled list's data-fingerprint out of a
// fragment: the tag that names the list holds both.
func listFingerprints(t *testing.T, body string) url.Values {
	t.Helper()
	q := url.Values{}
	for _, tag := range regexp.MustCompile(`<[^>]*data-dashboard-page-list="[^"]+"[^>]*>`).FindAllString(body, -1) {
		list := regexp.MustCompile(`data-dashboard-page-list="([^"]+)"`).FindStringSubmatch(tag)[1]
		fp := regexp.MustCompile(`data-fingerprint="([^"]*)"`).FindStringSubmatch(tag)
		require.NotNil(t, fp, "list %s carries its fingerprint: %s", list, tag)
		require.NotEmpty(t, fp[1], list)
		q.Set("fp-"+list, fp[1])
	}
	require.NotEmpty(t, q, "the fragment has lists")
	return q
}

// An Activity poll whose every fingerprint matches is answered 204 with
// no body, which htmx does not swap; one list changed (or not named) is
// answered with the card (the round-2 ruling "an unchanged poll swaps
// nothing", R1-activity-dashboard-7).
func TestAnUnchangedActivityPollIsNoContent(t *testing.T) {
	srv := activityServer(t)
	q := listFingerprints(t, getPage(t, srv, "/activity/markers"))

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/activity/markers/list?"+q.Encode(), nil))
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Empty(t, rec.Body.String())

	q.Set("fp-markers-found", "stale")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/activity/markers/list?"+q.Encode(), nil))
	require.Equal(t, http.StatusOK, rec.Code, "one changed list answers the shown panel and the counts")
	require.Contains(t, rec.Body.String(), `id="activity-count-markers-found"`)

	q.Del("fp-markers-found")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/activity/markers/list?"+q.Encode(), nil))
	require.Equal(t, http.StatusOK, rec.Code, "a list the poll does not name is answered")

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/activity/markers/list", nil))
	require.Equal(t, http.StatusOK, rec.Code, "a first poll names nothing")
}

// The dashboard's summary says the same of its lists and its counts.
func TestAnUnchangedDashboardPollIsNoContent(t *testing.T) {
	srv := dashboardServer(t, nil)
	body := getPage(t, srv, "/dashboard/summary")
	q := listFingerprints(t, body)
	counts := regexp.MustCompile(`data-fingerprint-for="counts"\s+data-fingerprint="([^"]+)"`).FindStringSubmatch(body)
	require.NotNil(t, counts, "the tiles carry the counts' fingerprint")
	q.Set("fp-counts", counts[1])

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dashboard/summary?"+q.Encode(), nil))
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Empty(t, rec.Body.String())

	q.Set("fp-counts", "stale")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dashboard/summary?"+q.Encode(), nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `id="dashboard-tiles"`)
}
