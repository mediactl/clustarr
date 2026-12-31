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
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/prom"
)

// countingActivity is a data service that answers every list empty and
// counts what it was asked.
type countingActivity struct {
	pb.ActivityServiceClient
	calls atomic.Int32
}

func (c *countingActivity) ListActivity(_ context.Context, req *pb.ListActivityRequest, _ ...grpc.CallOption) (*pb.ListActivityResponse, error) {
	c.calls.Add(1)
	resp := &pb.ListActivityResponse{}
	for _, l := range req.GetLists() {
		resp.Lists = append(resp.Lists, &pb.ActivityPage{List: l.GetList()})
	}
	return resp, nil
}

// everySeries answers every query with one sample, so every chart draws.
type everySeries struct{ asked atomic.Int32 }

func (*everySeries) Configured() bool { return true }

func (s *everySeries) QueryRange(_ context.Context, _ string, start, _ time.Time, _ time.Duration) ([]prom.Series, error) {
	s.asked.Add(1)
	return []prom.Series{{Labels: map[string]string{"tier": "intel", "outcome": "ok", "media_type": "movie"}, Points: []prom.Point{{T: start, V: 1}}}}, nil
}

func shellServer(t *testing.T) (*ui.Server, *countingActivity, *everySeries) {
	t.Helper()
	activity, metrics := &countingActivity{}, &everySeries{}
	return ui.NewServer(t.Context(), ui.Options{Data: &dataclient.Client{Activity: activity}, Metrics: metrics}), activity, metrics
}

func document(t *testing.T, srv *ui.Server, path string, cookies ...*http.Cookie) *goquery.Document {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	doc, err := goquery.NewDocumentFromReader(rec.Body)
	require.NoError(t, err)
	return doc
}

func attrs(s *goquery.Selection, name string) []string {
	var out []string
	s.Each(func(_ int, e *goquery.Selection) { out = append(out, e.AttrOr(name, "")) })
	slices.Sort(out)
	return out
}

// The page is its frame (2026-12-31): it reads neither the data service nor
// the metrics store, its pollers ask at load, and nothing in it reads as an
// empty library.
func TestTheDashboardPageIsItsFrame(t *testing.T) {
	srv, activity, metrics := shellServer(t)

	doc := document(t, srv, "/dashboard")

	assert.Zero(t, activity.calls.Load(), "the data service is not asked")
	assert.Zero(t, metrics.asked.Load(), "nor the metrics store")
	for _, id := range []string{"#dashboard-summary-poller", "#dashboard-charts-poller"} {
		assert.Contains(t, doc.Find(id).AttrOr("hx-trigger", ""), "load, ", id+" asks as the page loads")
	}
	page := doc.Find("#page-body")
	text := page.Text()
	for _, never := range []string{"Nothing is", "Nothing has", "No transcode was", "No data", "All caught up"} {
		assert.NotContains(t, text, never)
	}
	assert.Equal(t, 0, page.Find("[data-fingerprint], [data-count]").Length(), "no count is claimed")
	assert.Equal(t, 4, page.Find("#dashboard-tiles[data-dashboard-pending] > a[data-tile]").Length())
	assert.Equal(t, 8, page.Find("#dashboard-tiles [data-dashboard-skeleton]").Length(), "a number and a line each")
	assert.Equal(t, 1, page.Find("#dashboard-status [data-dashboard-skeleton]").Length())
	// A live card's tabs hold no press and report no choice.
	cards := page.Find("[data-dashboard-tabs=downloads], [data-dashboard-tabs=transcodes]")
	assert.Equal(t, 2, cards.Filter("[data-pending-tabs]").Length())
	assert.Equal(t, 2, cards.Find(`[role="tablist"][inert]`).Length())
	assert.Equal(t, 7, cards.Find(`[role="tabpanel"] [data-dashboard-skeleton]`).Length())
	// Nor do they stand for a count, or draw a guess as the chosen tab.
	assert.Equal(t, 0, page.Find(`[role="tab"] [data-count-text], [role="tab"] [data-dashboard-skeleton]`).Length())
	assert.Equal(t, 2, cards.Filter("[data-tab-unknown]").Length())
	assert.Equal(t, 0, page.Find(`[data-dashboard-tabs$="-charts"][data-tab-unknown]`).Length(), "a chart card opens on its first tab")
	// The phone's pull-down has its capsule, before the strip it hides.
	page.Find("[data-dashboard-tabs]").Each(func(_ int, c *goquery.Selection) {
		assert.Equal(t, 1, c.Find(`[data-tabs-skeleton] ~ [role="tablist"]`).Length())
	})
	// A download's row is the tier's height, any other card's one row's.
	assert.Equal(t, "flex:none;height:var(--dash-download-h)", strings.TrimSuffix(page.Find(`[data-list="downloads-running"]`).AttrOr("style", ""), ";"))
	// No figure either, anywhere a count will stand: shell.js names a
	// pull-down's choice by its tab's text ("Pending · 0").
	page.Find(`[role="tab"], #dashboard-tiles > a, #dashboard-status`).Each(func(_ int, e *goquery.Selection) {
		assert.NotRegexp(t, `[0-9]`, e.Text())
	})
	// No chart is in the frame, only its place.
	assert.Equal(t, 0, page.Find(`[data-slot="chart"], template`).Length())
	assert.Positive(t, page.Find("[data-dash-chart-pending] > [data-dashboard-skeleton]").Length())
}

// What the frame stands for is what the two answers then draw: the same
// cards, panels, tabs and frames, and each chart held in a template in a
// frame the renderer does not see until the script puts it there.
func TestTheDashboardFrameStandsForWhatLands(t *testing.T) {
	srv, _, _ := shellServer(t)
	frame := document(t, srv, "/dashboard")
	summary := document(t, srv, "/dashboard/summary")
	charts := document(t, srv, "/dashboard/charts")

	landed := func(sel, name string) []string {
		return append(attrs(summary.Find(sel), name), attrs(charts.Find(sel), name)...)
	}
	for name, d := range map[string]*goquery.Document{"frame": frame, "answer": charts} {
		assert.Equal(t, "none", d.Find("#dashboard-charts-poller").AttrOr("data-feedback", ""), name+": a failed poll is no toast")
		assert.Equal(t, 0, d.Find("#dashboard-range [data-feedback], #dashboard-range[data-feedback]").Length(), name+": a picked range's failure is")
	}
	for _, d := range []*goquery.Document{summary, charts} {
		assert.Equal(t, 0, d.Find("[data-tabs-skeleton], [data-tab-unknown]").Length(), "no frame's mark lands")
	}
	for sel, name := range map[string]string{
		"[data-section-card]": "data-section-card",
		"[data-panel]":        "data-panel",
		`[role="tab"]`:        "id",
		"[data-tile]":         "data-tile",
	} {
		want := landed(sel, name)
		slices.Sort(want)
		assert.NotEmpty(t, want, sel)
		assert.Equal(t, want, attrs(frame.Find("#page-body "+sel), name), sel)
	}

	frames := charts.Find("[data-dash-chart]")
	require.Positive(t, frames.Length())
	assert.Equal(t, frames.Length(), frame.Find("[data-dash-chart-pending]").Length(), "a place for every chart")
	frames.Each(func(_ int, f *goquery.Selection) {
		id := f.AttrOr("data-dash-chart", "")
		assert.Equal(t, 1, f.ChildrenFiltered("[data-dashboard-skeleton]").Length(), id+": a skeleton until it is drawn")
		assert.Equal(t, 1, f.ChildrenFiltered(`template`).Find(`[data-slot="chart"] script[data-templ-chart-model]`).Length(), id+": its chart, held")
		assert.Equal(t, 0, f.ChildrenFiltered(`[data-slot="chart"]`).Length(), id+": not in the document")
		classes := strings.Fields(f.AttrOr("class", ""))
		inner := strings.Fields(f.Find(`[data-slot="chart"]`).AttrOr("class", ""))
		for _, h := range []string{"h-[220px]", "h-[250px]"} {
			assert.Equal(t, slices.Contains(inner, h), slices.Contains(classes, h), id+": the frame is its chart's height")
		}
	})
	assert.Equal(t, charts.Find(`[data-slot="chart"]`).Length(), charts.Find(`template [data-slot="chart"]`).Length(), "no chart outside a template")
}

// The URL's tab and page are the reader's choice: the frame carries them for
// the summary's request.
func TestTheDashboardFrameKeepsTheURLsChoices(t *testing.T) {
	srv, _, _ := shellServer(t)

	doc := document(t, srv, "/dashboard?tab-downloads=failed&page-downloads-running=2&range=7d")

	card := doc.Find("[data-dashboard-tabs=downloads]")
	_, pending := card.Attr("data-pending-tabs")
	assert.False(t, pending, "an asked tab is reported")
	assert.Equal(t, 0, card.Filter("[data-tab-unknown]").Length(), "and drawn as chosen")
	assert.Equal(t, "failed", card.Find(`[role="tab"][aria-selected="true"]`).AttrOr("data-templ-value", ""))
	_, other := doc.Find("[data-dashboard-tabs=transcodes]").Attr("data-pending-tabs")
	assert.True(t, other, "a tab nobody chose is not")
	assert.Equal(t, "2", doc.Find(`[data-dashboard-page-list="downloads-running"]`).AttrOr("data-dashboard-page", ""))
	assert.Equal(t, "/dashboard/charts?range=7d", doc.Find("#dashboard-charts-poller").AttrOr("hx-get", ""))
}

// The skeletons are as tall as this browser last drew the page (the cookie
// ui/assets/js/dashboard.js writes), so nothing moves when the data lands.
func TestTheDashboardFrameIsTheSizeLastDrawn(t *testing.T) {
	srv, _, _ := shellServer(t)
	shape := &http.Cookie{Name: "clustarr_dash", Value: "status:40|statusw:212|tiles:260|live-downloads:181|tab-transcodes:skipped|plex-plays:20|grabs-grabbed:21|nonsense:9|live-transcodes:999999"}

	doc := document(t, srv, "/dashboard", shape)

	style := func(sel string) string { return strings.TrimSuffix(doc.Find(sel).AttrOr("style", ""), ";") }
	assert.Equal(t, "min-height:40px", style("#dashboard-status"))
	assert.Equal(t, "width:212px", style("#dashboard-status [aria-hidden]"))
	assert.Equal(t, "min-height:260px", style("#dashboard-tiles"))
	assert.Equal(t, "flex:none;height:181px", style(`[data-list="downloads-failed"]`))
	assert.Equal(t, "flex:none;height:76px", style(`[data-list="transcodes-failed"]`), "out of range: the default")
	assert.Equal(t, "height:20px", style(`[data-panel="plex-plays"] [data-dash-chart-pending]`))
	assert.Equal(t, "height:21px", style(`#dashboard-tabs-downloads-charts-panel-grabbed [data-dash-chart-pending]`))
	assert.Empty(t, style(`[data-panel="livetv"] [data-dash-chart-pending]`), "a chart's own height")
	assert.Equal(t, "skipped", doc.Find(`[data-dashboard-tabs=transcodes] [role="tab"][aria-selected="true"]`).AttrOr("data-templ-value", ""))
	_, pending := doc.Find("[data-dashboard-tabs=transcodes]").Attr("data-pending-tabs")
	assert.True(t, pending, "a remembered tab is shown, not asked for")
	assert.Equal(t, 0, doc.Find("[data-dashboard-tabs=transcodes][data-tab-unknown]").Length(), "and drawn as chosen")
	assert.Equal(t, 1, doc.Find("[data-dashboard-tabs=downloads][data-tab-unknown]").Length(), "one not remembered is not")
}

// A panel that draws no chart names itself, so its height can be kept.
func TestAChartlessPanelNamesItsFrame(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{Metrics: &fakeQuerier{}})

	doc := document(t, srv, "/dashboard/charts")

	assert.Equal(t, 1, doc.Find(`p[data-dashboard-frame="plex-plays"]`).Length())
	assert.Equal(t, 0, doc.Find("[data-dash-chart]").Length())
}

// meeting answers a list request only once every activity's is in hand, so a
// summary that asked for them one after another would not be answered.
type meeting struct {
	pb.ActivityServiceClient
	want    int
	mu      sync.Mutex
	arrived int
	all     chan struct{}
	lists   [][]pb.ActivityList
}

func (m *meeting) ListActivity(ctx context.Context, req *pb.ListActivityRequest, _ ...grpc.CallOption) (*pb.ListActivityResponse, error) {
	resp := &pb.ListActivityResponse{}
	var asked []pb.ActivityList
	for _, l := range req.GetLists() {
		asked = append(asked, l.GetList())
		// Each list's total is its own number, so a joined answer shows.
		resp.Lists = append(resp.Lists, &pb.ActivityPage{List: l.GetList(), Total: int32(l.GetList())})
	}
	m.mu.Lock()
	m.lists = append(m.lists, asked)
	if m.arrived++; m.arrived == m.want {
		close(m.all)
	}
	m.mu.Unlock()
	select {
	case <-m.all:
		return resp, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// The summary asks for each activity's lists at once (2026-12-31): the service
// gathers them one after another within a request.
func TestTheSummaryReadsTheActivitiesAtOnce(t *testing.T) {
	m := &meeting{want: 4, all: make(chan struct{})}
	srv := ui.NewServer(t.Context(), ui.Options{Data: &dataclient.Client{Activity: m}})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/dashboard/summary", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	doc, err := goquery.NewDocumentFromReader(rec.Body)
	require.NoError(t, err)
	for _, asked := range m.lists {
		activities := map[string]bool{}
		for _, l := range asked {
			activities[strings.Split(strings.TrimPrefix(l.String(), "ACTIVITY_LIST_"), "_")[0]] = true
		}
		assert.Len(t, activities, 1, "one activity to a request")
	}
	number := func(tile string) string {
		return strings.TrimSpace(doc.Find(`a[data-tile="` + tile + `"] > span`).Eq(1).Text())
	}
	for tile, list := range map[string]pb.ActivityList{
		"downloads":  pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE,
		"transcodes": pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING,
		"subtitles":  pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED,
		"markers":    pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING,
	} {
		assert.Equal(t, strconv.Itoa(int(list)), number(tile), tile)
	}
}
