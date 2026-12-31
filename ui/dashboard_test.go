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
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/prom"
)

func TestTheIndexIsTheDashboard(t *testing.T) {
	rec := get(t, ui.NewServer(t.Context(), ui.Options{}), "/")

	require.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/dashboard", rec.Header().Get("Location"))
}

// dashboardServer serves the dashboard's objects through the data service.
func dashboardServer(t *testing.T, edit func(*ui.Options), objs ...client.Object) *ui.Server {
	t.Helper()
	opts := activityOpts(t, "media", 42, append(dashboardObjects("media"), objs...)...)
	if edit != nil {
		edit(&opts)
	}
	return ui.NewServer(t.Context(), opts)
}

func TestTheDashboardShowsWhatIsRunningPendingFailedAndSkipped(t *testing.T) {
	srv := dashboardServer(t, func(o *ui.Options) {
		o.Metrics = prom.New("")
		o.TransferProgress = func(_ context.Context, uid string) (schema.DownloadProgress, bool, error) {
			return schema.DownloadProgress{DownRateBytesPerSec: 2 << 20, ETASeconds: 90}, true, nil
		}
	})

	rec := get(t, srv, "/dashboard")
	require.Equal(t, http.StatusOK, rec.Code)
	page := rec.Body.String()
	// The rows land by the summary, which the page asks for as it loads.
	rec = get(t, srv, "/dashboard/summary")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, want := range []string{
		`data-transcode="tenma" data-phase="Running"`,
		`data-progress="42"`,
		`data-transcode="nina" data-phase="Planned"`,
		`data-transcode="johan" data-phase="Failed"`,
		`data-transcode="grimmer" data-phase="Skipped"`,
		`data-download="02" data-phase="Downloading"`,
		`data-download="03" data-phase="Queued"`,
		`data-download="04" data-phase="Failed"`,
		"2.00 MiB/s",
		"why johan",
	} {
		assert.Contains(t, body, want, want)
	}
	// A section per subject (owner, 2026-11-04), in the order work flows,
	// each with one card after shadcn's interactive chart: the title, then
	// a tab per state carrying its count, and each tab's rows in a panel;
	// Plex's and Live TV's are charts alone, which need --metrics-url.
	require.Less(t, strings.Index(page, `data-dashboard-section="downloads"`), strings.Index(page, `data-dashboard-section="transcodes"`), "Downloads, then Transcodes")
	require.Contains(t, page, `data-dashboard-section="downloads"`)
	assert.NotContains(t, page, `data-dashboard-section="plex"`)
	downloadsAt := strings.Index(body, `id="dashboard-live-downloads"`)
	transcodesAt := strings.Index(body, `id="dashboard-live-transcodes"`)
	require.True(t, downloadsAt >= 0 && transcodesAt > downloadsAt)
	downloads, transcodes := body[downloadsAt:transcodesAt], body[transcodesAt:]
	for section, tabs := range map[string]map[string]string{
		"downloads":  {"Running": "1", "Queued": "1", "Failed": "1"},
		"transcodes": {"Running": "1", "Pending": "30", "Failed": "1", "Skipped": "2"},
	} {
		html := map[string]string{"downloads": downloads, "transcodes": transcodes}[section]
		assert.Contains(t, html, `data-section-card="`+section+`"`)
		for label, n := range tabs {
			assert.Regexp(t, `role="tab"[^>]*data-count="`+n+`"[^>]*data-stat="`+label+`"`, html, section+": "+label)
		}
	}
	for _, want := range []string{`data-list="downloads-running"`, `data-list="downloads-queued"`, `data-list="downloads-failed"`, `data-download="03"`, `data-download="04"`} {
		assert.Contains(t, downloads, want, "downloads: "+want)
	}
	for _, want := range []string{`data-list="transcodes-running"`, `data-list="transcodes-pending"`, `data-list="transcodes-failed"`, `data-list="transcodes-skipped"`, `data-transcode="nina"`} {
		assert.Contains(t, transcodes, want, "transcodes: "+want)
	}
	assert.NotContains(t, transcodes, `data-download=`, "no download in the Transcodes section")
	// A card opens on its first tab with rows; every tab pages its rows,
	// four to a page, with a pager under them.
	assert.Regexp(t, `aria-selected="true"[^>]*data-templ-value="running"`, downloads)
	assert.Regexp(t, `data-list="transcodes-pending"[\s\S]*?data-dashboard-page-list="transcodes-pending" data-dashboard-page="1"[\s\S]*?data-pager="transcodes-pending"`, body)
	pending := body[strings.Index(body, `data-list="transcodes-pending"`):strings.Index(body, `data-list="transcodes-failed"`)]
	assert.Equal(t, 4, strings.Count(pending, `data-transcode="`), "four rows, of a total of 30, on the first page")
	// A row's percent sits at the right of the line under its bar.
	assert.Regexp(t, `>why tenma( · [^<]*)?</span>\s*<span[^>]*data-percent>42%</span>`, body)
	assert.Regexp(t, `>2.00 MiB/s · ETA 1m30s</span>\s*<span[^>]*data-percent>0%</span>`, body)
	assert.Contains(t, page, `hx-get="/dashboard/summary"`, "the summary refreshes itself")
	assert.Regexp(t, `<script src="/static/dashboard\.js\?v=[0-9a-f]+" defer>`, page, "the script that keeps a card's tab across refreshes")
	assert.Contains(t, page, "Metrics are not configured", "no --metrics-url")
	assert.Regexp(t, `<a href="/dashboard" [^>]*data-active[ >]`, page, "the sidebar marks the Dashboard")
}

func TestTheSummaryRefreshesAlone(t *testing.T) {
	srv := dashboardServer(t, nil)

	rec := get(t, srv, "/dashboard/summary")

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.True(t, strings.HasPrefix(strings.TrimSpace(body), `<p id="dashboard-status"`), "a fragment, not a page: the status line first")
	assert.Regexp(t, `<div id="dashboard-tiles"[^>]*hx-swap-oob="morph"`, body, "the summary tiles, out of band")
	for _, group := range []string{"downloads", "transcodes"} {
		assert.Regexp(t, `<div id="dashboard-live-`+group+`" class="contents" hx-swap-oob="morph">`, body, "each section's live cards, out of band and morphed, so focus, hover and a bar's motion survive the poll")
	}
	assert.Contains(t, body, `data-transcode="tenma"`)
	assert.NotContains(t, body, "<html")
}

// The summary poller says which tab each card shows (ui/static/dashboard.js),
// and the refresh keeps it open; a tab the card has not is the default.
func TestTheSummaryKeepsTheOpenTab(t *testing.T) {
	srv := dashboardServer(t, nil)

	body := get(t, srv, "/dashboard/summary?tab-downloads=failed&tab-transcodes=skipped").Body.String()
	split := strings.Index(body, `id="dashboard-live-transcodes"`)
	require.Positive(t, split)
	assert.Regexp(t, `aria-selected="true"[^>]*data-templ-value="failed"`, body[:split])
	assert.Regexp(t, `aria-selected="true"[^>]*data-templ-value="skipped"`, body[split:])

	body = get(t, srv, "/dashboard/summary?tab-downloads=nope").Body.String()
	assert.Regexp(t, `aria-selected="true"[^>]*data-templ-value="running"`, body, "an unknown tab is the default")
}

// A running list is a row a line, four to a page, with the pages beneath
// (owner, 2026-11-04); the summary poller asks for the page a list shows,
// and a page past the last is the last.
func TestTheRunningListsPage(t *testing.T) {
	// Seven running files, all started before the fixture's tenma: the
	// second page holds the last three of them and tenma.
	var running []client.Object
	for i := range 7 {
		running = append(running, actTranscode("media", fmt.Sprintf("run%d", i), catalogv1.TranscodePhaseRunning, i-20, ""))
	}
	srv := dashboardServer(t, nil, running...)
	list := func(body string) string {
		at := strings.Index(body, `data-list="transcodes-running"`)
		require.Positive(t, at)
		end := strings.Index(body[at:], `data-list="transcodes-pending"`)
		require.Positive(t, end)
		return body[at : at+end]
	}

	first := list(get(t, srv, "/dashboard/summary").Body.String())
	assert.Equal(t, 4, strings.Count(first, `data-transcode="run`), "four to a page")
	assert.Contains(t, first, `class="grid gap-3" data-dashboard-page-list="transcodes-running" data-dashboard-page="1"`, "a row a line")
	assert.Contains(t, first, `data-pager="transcodes-running"`)
	requireTag(t, first, `data-dashboard-goto="2"`, `data-dashboard-list="transcodes-running"`, `href="/dashboard?page-transcodes-running=2"`)
	assert.NotContains(t, first, `data-more`, "the pages say how many, not a See all")

	second := list(get(t, srv, "/dashboard/summary?page-transcodes-running=2").Body.String())
	assert.Equal(t, 3, strings.Count(second, `data-transcode="run`))
	assert.Contains(t, second, `data-transcode="run5"`)
	assert.Contains(t, second, `data-dashboard-page="2"`)

	past := list(get(t, srv, "/dashboard/summary?page-transcodes-running=9").Body.String())
	assert.Contains(t, past, `data-dashboard-page="2"`, "a page past the last is the last")

	one := list(get(t, dashboardServer(t, nil), "/dashboard/summary").Body.String())
	assert.Contains(t, one, `data-pager="transcodes-running"`, "a pager under every list, one page or many")
	assert.Regexp(t, `<button[^>]*disabled[^>]*>[^<]*(<svg[\s\S]*?</svg>)?\s*<span[^>]*>Next</span>|data-dashboard-goto="2"[^>]*disabled`, one, "one page offers no second")
}

// fakeQuerier answers each query with the series registered for it.
type fakeQuerier struct {
	mu      sync.Mutex
	answers map[string][]prom.Series
	errs    map[string]error
	asked   []string
}

func (f *fakeQuerier) Configured() bool { return true }

func (f *fakeQuerier) QueryRange(_ context.Context, q string, _, _ time.Time, _ time.Duration) ([]prom.Series, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, q)
	if err := f.errs[q]; err != nil {
		return nil, err
	}
	return f.answers[q], nil
}

func TestTheChartsQueryEveryPanelOverTheRange(t *testing.T) {
	at := time.Now().Truncate(time.Hour)
	f := &fakeQuerier{
		answers: map[string][]prom.Series{
			`sum by (tier) (max_over_time(clustarr_transcode_jobs_active[5m]))`: {
				{Labels: map[string]string{"tier": "intel"}, Points: []prom.Point{{T: at, V: 2}}},
				{Labels: map[string]string{"tier": "nvidia"}, Points: []prom.Point{{T: at, V: 1}}},
			},
		},
		errs: map[string]error{`sum(clustarr_transcode_backlog_files)`: errors.New("prom: 502 Bad Gateway")},
	}
	srv := ui.NewServer(t.Context(), ui.Options{Metrics: f})

	rec := get(t, srv, "/dashboard/charts?range=6h")

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `data-range="6h"`)
	assert.Contains(t, body, `hx-get="/dashboard/charts?range=6h"`, "the charts refresh over the range picked")
	// The range picker morphs out of band, so the item pressed keeps focus
	// (an outerHTML swap left it on <body>, 2026-12-08).
	assert.Regexp(t, `id="dashboard-range"[^>]*hx-swap-oob="morph"`, body, "the range picker, out of band and morphed")
	// Downloads' and Transcodes' charts are a card each behind tabs (owner,
	// 2026-11-04), a tab per chart or series carrying its figure over the
	// range: the workers' peak is 2 intel and 1 nvidia at once, and a chart
	// that failed or has nothing shows a dash.
	for label, figure := range map[string]string{"Finished": "–", "Peak workers": "3", "Backlog": "–", "Grabbed": "–", "Imported": "–"} {
		assert.Regexp(t, `role="tab"[^>]*data-count="`+figure+`"[^>]*data-stat="`+label+`"`, body, label)
	}
	// A chart is a picture with a name: its container is role=img, labelled
	// with its card and the range (R1-lens-input-4), and the charts' groups
	// morph, so a range pick keeps the drawn charts (R1-activity-dashboard-5).
	assert.Regexp(t, `aria-label="Transcode activity, the last 6 hours" role="img"`, body, "a chart is named by its card and the range")
	// Each chart stands in its subject's section, swapped out of band:
	// Plex's and Live TV's as cards of their own.
	groups := []string{"downloads", "transcodes", "plex", "livetv"}
	panels := map[string][]string{"plex": {"plex-sessions", "plex-bandwidth", "plex-plays"}, "livetv": {"livetv"}}
	for i, group := range groups {
		open := `<div id="dashboard-charts-` + group + `" class="contents" hx-swap-oob="morph">`
		at := strings.Index(body, open)
		require.GreaterOrEqual(t, at, 0, group)
		end := len(body)
		if i+1 < len(groups) {
			end = strings.Index(body, `id="dashboard-charts-`+groups[i+1]+`"`)
		}
		got := regexp.MustCompile(`data-panel="([^"]+)"`).FindAllStringSubmatch(body[at:end], -1)
		var ids []string
		for _, m := range got {
			ids = append(ids, m[1])
		}
		assert.Equal(t, panels[group], ids, group)
		if panels[group] == nil {
			assert.Contains(t, body[at:end], `data-section-card="`+group+`-charts"`, group)
		}
	}
	// A chart card keeps the tab its request says it shows.
	body = get(t, srv, "/dashboard/charts?range=6h&tab-transcodes-charts=backlog").Body.String()
	cardAt := strings.Index(body, `data-section-card="transcodes-charts"`)
	require.Positive(t, cardAt)
	assert.Regexp(t, `aria-selected="true"[^>]*data-templ-value="backlog"`, body[cardAt:])
	assert.Contains(t, body, `data-chart="chart-dash-transcode-workers"`)
	// A chart is drawn at its container's size and not at all at height 0:
	// every container carries w-full and its height as classes of their own
	// (34fb3832d glued them into "w-fullh-[220px]" and every chart on the
	// dashboard vanished, 2026-11-28 to 2026-12-08).
	containers := regexp.MustCompile(`data-chart="chart-dash-[^"]+" class="([^"]+)"`).FindAllStringSubmatch(body, -1)
	require.NotEmpty(t, containers)
	for _, c := range containers {
		classes := strings.Fields(c[1])
		assert.Contains(t, classes, "w-full", c[0])
		assert.True(t, slices.ContainsFunc(classes, func(s string) bool { return regexp.MustCompile(`^h-\[\d+px\]$`).MatchString(s) }), "a height class of its own: %s", c[0])
	}
	assert.Contains(t, body, "--color-s-intel", "one series per tier, keyed for its color")
	assert.Contains(t, body, "prom: 502 Bad Gateway", "a failing panel says why")
	assert.Contains(t, body, "No data in this range.")
	assert.Contains(t, f.asked, `sum by (outcome) (increase(clustarr_transcode_duration_seconds_count[5m]))`, "$step is the range's step")
}

func TestAnUnknownRangeIsTheDefault(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{Metrics: &fakeQuerier{}})

	rec := get(t, srv, "/dashboard/charts?range=1y")

	assert.Contains(t, rec.Body.String(), `data-range="24h"`)
}
