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
	"context"
	"errors"
	"maps"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/components/chart"
	"github.com/mediactl/clustarr/ui/prom"
	"github.com/mediactl/clustarr/ui/views"
)

// dashRange is one range the dashboard charts: how far back, at what step,
// and how a sample time is labelled.
type dashRange struct {
	Name   string
	Span   time.Duration
	Step   time.Duration
	Layout string
	// Loc is the zone sample times are labelled in: the reader's when the
	// request named one, else the process's.
	Loc *time.Location
}

func (r dashRange) loc() *time.Location {
	if r.Loc != nil {
		return r.Loc
	}
	return time.Local
}

var dashRanges = []dashRange{
	{"6h", 6 * time.Hour, 5 * time.Minute, "15:04", nil},
	{"24h", 24 * time.Hour, 15 * time.Minute, "15:04", nil},
	{"7d", 7 * 24 * time.Hour, 2 * time.Hour, "Mon 15h", nil},
}

const defaultDashRange = "24h"

// dashRangeNamed is the range r names, or the default.
func dashRangeNamed(name string) dashRange {
	for _, r := range dashRanges {
		if r.Name == name {
			return r
		}
	}
	return dashRangeNamed(defaultDashRange)
}

// panelSeries is one query of a panel: a fixed series (Key and Label), or
// one series per value of the By label. $step in Query is the range's step.
type panelSeries struct {
	Key   string
	Label string
	Query string
	By    string
	Scale float64
}

// panelDef is one chart of the dashboard.
type panelDef struct {
	ID string
	// Section is the dashboard section it stands in (views.dashboardSections).
	Section     string
	Title       string
	Description string
	Kind        string
	Stacked     bool
	// Count is a panel of counts, ticked in whole numbers (views.countAxis).
	Count  bool
	Series []panelSeries
}

// dashPanels are the dashboard's charts, over cluster-plex's Plex metrics
// (clusterplex_plex_*) and clustarr's own (clustarr_*). A gauge is charted
// as each step's peak (max_over_time): sampled once a step, the 7-day view's
// two-hour points missed every stream shorter than that.
var dashPanels = []panelDef{
	{ID: "plex-sessions", Section: "plex", Title: "Plex sessions", Description: "Peak sessions and Plex transcodes", Kind: "area", Count: true, Series: []panelSeries{
		{Key: "sessions", Label: "Sessions", Query: `sum(max_over_time(clusterplex_plex_sessions[$step]))`},
		{Key: "transcodes", Label: "Transcodes", Query: `sum(max_over_time(clusterplex_plex_transcode_sessions[$step]))`},
	}},
	{ID: "plex-bandwidth", Section: "plex", Title: "Plex bandwidth", Description: "Peak streaming to clients, Mb/s", Kind: "area", Series: []panelSeries{
		{Key: "bandwidth", Label: "Mb/s", Query: `sum(max_over_time(clusterplex_plex_stream_bandwidth_bytes_per_second[$step]))`, Scale: 8 / 1e6},
	}},
	{ID: "plex-plays", Section: "plex", Title: "Plex plays", Description: "Plays started, by media type", Kind: "bar", Stacked: true, Count: true, Series: []panelSeries{
		{Query: `sum by (media_type) (increase(clusterplex_plex_plays_total[$step]))`, By: "media_type"},
	}},
	{ID: "livetv", Section: "livetv", Title: "Live TV", Description: "Peak viewers and tuners in use", Kind: "line", Count: true, Series: []panelSeries{
		{Key: "viewers", Label: "Viewers", Query: `sum(max_over_time(clustarr_livetv_viewers[$step]))`},
		{Key: "tuners", Label: "Tuners", Query: `sum(max_over_time(clustarr_livetv_tuners_in_use[$step]))`},
	}},
	{ID: "transcodes", Section: "transcodes", Title: "Transcodes finished", Description: "By outcome", Kind: "bar", Stacked: true, Count: true, Series: []panelSeries{
		{Query: `sum by (outcome) (increase(clustarr_transcode_duration_seconds_count[$step]))`, By: "outcome"},
	}},
	{ID: "transcode-workers", Section: "transcodes", Title: "Transcode workers", Description: "Peak jobs by hardware tier", Kind: "area", Stacked: true, Count: true, Series: []panelSeries{
		{Query: `sum by (tier) (max_over_time(clustarr_transcode_jobs_active[$step]))`, By: "tier"},
	}},
	{ID: "transcode-backlog", Section: "transcodes", Title: "Transcode backlog", Description: "Files waiting outside the window", Kind: "line", Count: true, Series: []panelSeries{
		{Key: "backlog", Label: "Files", Query: `sum(clustarr_transcode_backlog_files)`},
	}},
	{ID: "grabs", Section: "downloads", Title: "Grabs and imports", Description: "Releases grabbed and files imported", Kind: "bar", Count: true, Series: []panelSeries{
		{Key: "grabbed", Label: "Grabbed", Query: `sum(increase(clustarr_search_decisions_total{decision="grabbed"}[$step]))`},
		{Key: "imported", Label: "Imported", Query: `sum(increase(clustarr_import_files_total{outcome="imported"}[$step]))`},
	}},
}

// chartTabDef is one tab of a section's chart card (owner, 2026-11-04,
// after shadcn's "Bar Chart - Interactive"): the panel it shows -- only the
// Keys series when set, as that chart shows one series a tab -- its label,
// and how the tab's figure reduces what it shows over the range.
type chartTabDef struct {
	Value, Label, Panel string
	Keys                []string
	Reduce              func(views.ChartPanel) float64
}

// dashChartTabs are the chart cards' tabs, by section; a section without
// any shows its panels as cards of their own.
var dashChartTabs = map[string][]chartTabDef{
	"downloads": {
		{Value: "grabbed", Label: "Grabbed", Panel: "grabs", Keys: []string{"grabbed"}, Reduce: totalOf},
		{Value: "imported", Label: "Imported", Panel: "grabs", Keys: []string{"imported"}, Reduce: totalOf},
	},
	"transcodes": {
		{Value: "finished", Label: "Finished", Panel: "transcodes", Reduce: totalOf},
		{Value: "workers", Label: "Peak workers", Panel: "transcode-workers", Reduce: peakOf},
		{Value: "backlog", Label: "Backlog", Panel: "transcode-backlog", Reduce: latestOf},
	},
}

// stepSum is a datum's series summed.
func stepSum(p views.ChartPanel, d chart.Datum) float64 {
	var sum float64
	for _, k := range p.Keys {
		if v, ok := d[k].(float64); ok {
			sum += v
		}
	}
	return sum
}

// totalOf is everything a panel counts over the range; peakOf its highest
// step; latestOf its last step.
func totalOf(p views.ChartPanel) float64 {
	var total float64
	for _, d := range p.Data {
		total += stepSum(p, d)
	}
	return total
}

func peakOf(p views.ChartPanel) float64 {
	var peak float64
	for _, d := range p.Data {
		peak = max(peak, stepSum(p, d))
	}
	return peak
}

func latestOf(p views.ChartPanel) float64 {
	if len(p.Data) == 0 {
		return 0
	}
	return stepSum(p, p.Data[len(p.Data)-1])
}

// chartTabs builds each section's chart tabs from the panels: the tab's
// panel (narrowed to its series), its figure and, when it shows one
// series, that series' colour.
func chartTabs(panels []views.ChartPanel) map[string][]views.ChartTab {
	out := map[string][]views.ChartTab{}
	for section, defs := range dashChartTabs {
		for _, def := range defs {
			i := slices.IndexFunc(panels, func(p views.ChartPanel) bool { return p.ID == def.Panel })
			if i < 0 {
				continue
			}
			tab := views.ChartTab{Value: def.Value, Label: def.Label, Panel: onlySeries(panels[i], def.Keys, def.Value), Figure: "–"}
			if tab.Panel.Err == "" && len(tab.Panel.Data) > 0 {
				tab.Figure = groupDigits(int64(math.Round(def.Reduce(tab.Panel))))
			}
			if len(tab.Panel.Config) == 1 {
				tab.Swatch = tab.Panel.Config[0].Color
			}
			out[section] = append(out[section], tab)
		}
	}
	return out
}

// onlySeries is p showing keys alone, under an id of its own (its chart
// is drawn beside p's other series' tabs); all of p for no keys.
func onlySeries(p views.ChartPanel, keys []string, value string) views.ChartPanel {
	if len(keys) == 0 {
		return p
	}
	out := p
	out.ID, out.Keys, out.Config = p.ID+"-"+value, nil, nil
	for i, k := range p.Keys {
		if slices.Contains(keys, k) {
			out.Keys = append(out.Keys, k)
			out.Config = append(out.Config, p.Config[i])
		}
	}
	return out
}

// groupDigits writes n with thousands separators, as the chart tooltip
// does (toLocaleString("en-US")).
func groupDigits(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// maxPanelSeries caps a By panel's series, keeping the largest.
const maxPanelSeries = 6

// panelColors are the series colors: the theme's accent first, then hues
// far apart -- the theme's own chart palette is shades of one orange, so two
// series drawn from it could not be told apart.
var panelColors = []string{
	"var(--chart-1)", "oklch(0.68 0.14 245)", "oklch(0.72 0.15 150)", "oklch(0.65 0.2 25)",
	"oklch(0.7 0.14 300)", "var(--chart-4)", "var(--chart-2)", "var(--chart-3)",
}

// chartsTimeout bounds one render's queries.
const chartsTimeout = 15 * time.Second

// handleDashboard is the page's frame (2026-12-31; owner: "Send the
// Dashboard's shell first"): it reads nothing, so its first byte waits for
// neither the data service nor the metrics store. The two pollers ask for the
// summary and the charts as it loads, the summary on the tabs and pages the
// URL names.
func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	shape := dashboardShape(r)
	summary := views.DashboardSummaryView{
		Pending: true, Shape: shape,
		Tabs: map[string]string{}, Asked: map[string]bool{}, Pages: map[string]views.ListPage{},
	}
	for _, section := range []string{"downloads", "transcodes"} {
		if tab := q.Get("tab-" + section); tab != "" {
			summary.Tabs[section], summary.Asked[section] = tab, true
		}
	}
	for key := range q {
		if list, ok := strings.CutPrefix(key, "page-"); ok {
			n, _ := strconv.Atoi(q.Get(key))
			summary.Pages[list] = views.ListPage{Page: min(max(n, 1), maxActivityPageNumber)}
		}
	}
	v := views.DashboardView{Summary: summary, Charts: s.dashboardFrame(dashRangeNamed(q.Get("range")), shape)}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.Dashboard(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render dashboard", "err", err)
	}
}

// handleDashboardSummary answers the summary poller, each section card on
// the tab, and each running list on the page, the poller says it shows
// (tab-<section>, page-<list>, ui/assets/js/dashboard.js).
func (s *Server) handleDashboardSummary(w http.ResponseWriter, r *http.Request) {
	v, err := s.dashboardSummary(r.Context(), r)
	if err != nil {
		activityLog(r.Context(), "the dashboard's summary", err)
		http.Error(w, "The dashboard could not be read; try again shortly.", http.StatusServiceUnavailable)
		return
	}
	if unchanged(r.URL.Query(), v.Pages, v.Counts) {
		notModified(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.DashboardSummary(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render dashboard summary", "err", err)
	}
}

// handleDashboardCharts answers the charts poller and the range picker,
// each chart card on the tab the request says it shows
// (tab-<section>-charts, ui/assets/js/dashboard.js).
func (s *Server) handleDashboardCharts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	rg := dashRangeNamed(r.URL.Query().Get("range"))
	// The reader's zone (dashboard.js sends it): the ui pod's is UTC in a
	// cluster, while the TV Guide's times are the browser's.
	if loc, err := time.LoadLocation(r.URL.Query().Get("tz")); err == nil && r.URL.Query().Get("tz") != "" {
		rg.Loc = loc
	}
	v := s.dashboardCharts(r.Context(), rg)
	v.Selected = map[string]string{}
	for section := range dashChartTabs {
		v.Selected[section] = r.URL.Query().Get("tab-" + section + "-charts")
	}
	if err := views.DashboardCharts(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render dashboard charts", "err", err)
	}
}

// listPerPage is how many rows of a list a page shows (owner, 2026-11-04:
// "one item per line with a 5 item cap and pagination", then every list,
// then "reduce the max rows ... to 4" so the cards fit beside their charts).
const listPerPage = 4

// dashboardAsks are the lists the dashboard reads, by the activity they are
// of: the service gathers one activity's lists at a time, so a request per
// activity, at once, costs the slowest (the grabs, about four fifths of the
// whole) rather than their sum (2026-12-31).
var dashboardAsks = [][]activityAsk{
	{
		{pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE, "downloads-running", listPerPage},
		{pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_PENDING, "downloads-queued", listPerPage},
		{pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_FAILED, "downloads-failed", listPerPage},
	},
	{
		{pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING, "transcodes-running", listPerPage},
		{pb.ActivityList_ACTIVITY_LIST_TRANSCODES_PENDING, "transcodes-pending", listPerPage},
		{pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED, "transcodes-failed", listPerPage},
		{pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED, "transcodes-skipped", listPerPage},
	},
	{
		{pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SEARCHING, "", 0},
		{pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED, "", 0},
		{pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED, "", 0},
	},
	{
		{pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING, "", 0},
		{pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND, "", 0},
		{pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR, "", 0},
	},
}

// askDashboard asks for dashboardAsks, the activities at once, and joins the
// answers; the first error is the answer's.
func (s *Server) askDashboard(ctx context.Context, page func(key string) int) (activityAnswer, error) {
	answers := make([]activityAnswer, len(dashboardAsks))
	errs := make([]error, len(dashboardAsks))
	var wg sync.WaitGroup
	for i, asks := range dashboardAsks {
		wg.Go(func() { answers[i], errs[i] = s.askActivity(ctx, page, asks) })
	}
	wg.Wait()
	out := activityAnswer{lists: map[pb.ActivityList]*pb.ActivityPage{}, paged: map[string]views.ListPage{}}
	for _, a := range answers {
		maps.Copy(out.lists, a.lists)
		maps.Copy(out.paged, a.paged)
	}
	return out, errors.Join(errs...)
}

// dashboardSummary is the data service's dashboard on the tabs and the
// lists' pages r asks for (tab-<section>, page-<list>): each running,
// queued and failed list its page (listPerPage rows) and total, the other
// lists their totals, and the active downloads on their page with their
// transfer telemetry.
func (s *Server) dashboardSummary(ctx context.Context, r *http.Request) (views.DashboardSummaryView, error) {
	q := r.URL.Query()
	v := views.DashboardSummaryView{Tabs: map[string]string{}, Pages: map[string]views.ListPage{}}
	for _, section := range []string{"downloads", "transcodes"} {
		v.Tabs[section] = q.Get("tab-" + section)
	}
	page := func(key string) int {
		n, _ := strconv.Atoi(q.Get("page-" + key))
		return n
	}
	got, err := s.askDashboard(ctx, page)
	v.Pages = got.paged
	if err != nil {
		return v, err
	}
	ns := s.opts.Namespace
	d := &v.Summary
	d.Downloads.Active = s.downloadRowsOf(got.page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE))
	d.Downloads.Pending = s.downloadRowsOf(got.page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_PENDING))
	d.Downloads.Failed = s.downloadRowsOf(got.page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_FAILED))
	d.Transcodes.Running = views.TranscodeListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING))
	d.Transcodes.Pending = views.TranscodeListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_PENDING))
	d.Transcodes.Failed = views.TranscodeListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED))
	d.Transcodes.Skipped = views.TranscodeListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED))
	d.Subtitles.Searching = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SEARCHING))
	d.Subtitles.Wanted = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED))
	d.Subtitles.Failed = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED))
	d.Markers.Pending = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING))
	d.Markers.Found = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND))
	d.Markers.Error = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR))
	s.withTranscodeProgress(ctx, d.Transcodes.Running.Rows)
	v.Active = s.downloadViews(ctx, d.Downloads.Active.Rows)
	stamp(v.Pages, "downloads-running", v.Active, d.Downloads.Active.Total)
	stamp(v.Pages, "downloads-queued", d.Downloads.Pending.Rows, d.Downloads.Pending.Total)
	stamp(v.Pages, "downloads-failed", d.Downloads.Failed.Rows, d.Downloads.Failed.Total)
	stamp(v.Pages, "transcodes-running", d.Transcodes.Running.Rows, d.Transcodes.Running.Total)
	stamp(v.Pages, "transcodes-pending", d.Transcodes.Pending.Rows, d.Transcodes.Pending.Total)
	stamp(v.Pages, "transcodes-failed", d.Transcodes.Failed.Rows, d.Transcodes.Failed.Total)
	stamp(v.Pages, "transcodes-skipped", d.Transcodes.Skipped.Rows, d.Transcodes.Skipped.Total)
	// The tiles and the status sentence read every list's total, the ones
	// the cards do not list too.
	v.Counts = fingerprint(d.Downloads.Active.Total, d.Downloads.Pending.Total, d.Downloads.Failed.Total,
		d.Transcodes.Running.Total, d.Transcodes.Pending.Total, d.Transcodes.Failed.Total, d.Transcodes.Skipped.Total,
		d.Subtitles.Searching.Total, d.Subtitles.Wanted.Total, d.Subtitles.Failed.Total,
		d.Markers.Pending.Total, d.Markers.Found.Total, d.Markers.Error.Total)
	return v, nil
}

// dashboardFrame is the charts' frame over rg: every panel and tab the
// charts will have, from their definitions, with nothing queried.
func (s *Server) dashboardFrame(rg dashRange, shape views.DashboardShape) views.DashboardChartsView {
	v := views.DashboardChartsView{Range: rg.Name, Pending: true, Heights: shape.Heights}
	for _, r := range dashRanges {
		v.Ranges = append(v.Ranges, r.Name)
	}
	if q := s.opts.Metrics; q == nil || !q.Configured() {
		return v
	}
	v.Configured = true
	panel := func(p panelDef, id string) views.ChartPanel {
		return views.ChartPanel{
			ID: id, Section: p.Section, Title: p.Title, Description: p.Description, Kind: p.Kind,
			Pending: true, Height: shape.Heights[id],
		}
	}
	for _, p := range dashPanels {
		v.Panels = append(v.Panels, panel(p, p.ID))
	}
	v.Tabs = map[string][]views.ChartTab{}
	for section, defs := range dashChartTabs {
		for _, def := range defs {
			i := slices.IndexFunc(dashPanels, func(p panelDef) bool { return p.ID == def.Panel })
			if i < 0 {
				continue
			}
			id := def.Panel
			if len(def.Keys) > 0 {
				id += "-" + def.Value
			}
			v.Tabs[section] = append(v.Tabs[section], views.ChartTab{
				Value: def.Value, Label: def.Label, Pending: true, Panel: panel(dashPanels[i], id),
			})
		}
	}
	return v
}

// The cookie ui/assets/js/dashboard.js keeps what it drew in, and the most a
// height or width it names is taken to be.
const (
	dashShapeCookie = "clustarr_dash"
	dashShapeMax    = 2000
)

// dashboardShape reads the cookie: "key:value" pairs separated by "|", a
// height per frame, "statusw" the status sentence's width and "tab-<section>"
// the open tab. Anything else, or out of range, is ignored.
func dashboardShape(r *http.Request) views.DashboardShape {
	out := views.DashboardShape{Heights: map[string]int{}, Tabs: map[string]string{}}
	c, err := r.Cookie(dashShapeCookie)
	if err != nil {
		return out
	}
	frames := slices.Clone(views.DashboardChartSections)
	for _, p := range dashPanels {
		frames = append(frames, p.ID)
	}
	for _, defs := range dashChartTabs {
		for _, def := range defs {
			frames = append(frames, def.Panel+"-"+def.Value)
		}
	}
	for pair := range strings.SplitSeq(c.Value, "|") {
		key, value, ok := strings.Cut(pair, ":")
		if !ok {
			continue
		}
		if section, isTab := strings.CutPrefix(key, "tab-"); isTab {
			if section == "downloads" || section == "transcodes" {
				out.Tabs[section] = value
			}
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || n <= 0 || n > dashShapeMax {
			continue
		}
		if key == "statusw" {
			out.StatusWidth = n
		} else if slices.Contains(frames, key) {
			out.Heights[key] = n
		}
	}
	return out
}

// dashboardCharts queries every panel over rg, all at once.
func (s *Server) dashboardCharts(ctx context.Context, rg dashRange) views.DashboardChartsView {
	v := views.DashboardChartsView{Range: rg.Name}
	for _, r := range dashRanges {
		v.Ranges = append(v.Ranges, r.Name)
	}
	q := s.opts.Metrics
	if q == nil || !q.Configured() {
		return v
	}
	v.Configured = true
	ctx, cancel := context.WithTimeout(ctx, chartsTimeout)
	defer cancel()
	end := time.Now().Truncate(rg.Step)
	start := end.Add(-rg.Span)
	v.Panels = make([]views.ChartPanel, len(dashPanels))
	var wg sync.WaitGroup
	for i, p := range dashPanels {
		wg.Go(func() { v.Panels[i] = buildPanel(ctx, q, p, rg, start, end) })
	}
	wg.Wait()
	v.Tabs = chartTabs(v.Panels)
	return v
}

// buildPanel runs p's queries and lays their series out as one datum per
// step of the range, so the time axis is even; a missing sample reads 0
// (these metrics are absent while nothing happens).
func buildPanel(ctx context.Context, q prom.Querier, p panelDef, rg dashRange, start, end time.Time) views.ChartPanel {
	out := views.ChartPanel{ID: p.ID, Section: p.Section, Title: p.Title, Description: p.Description, Kind: p.Kind, Stacked: p.Stacked, Count: p.Count}
	type line struct {
		key, label string
		points     []prom.Point
		total      float64
	}
	var lines []line
	for _, ps := range p.Series {
		series, err := q.QueryRange(ctx, strings.ReplaceAll(ps.Query, "$step", promDuration(rg.Step)), start, end, rg.Step)
		if err != nil {
			out.Err = panelError(err)
			return out
		}
		var found []line
		for _, s := range series {
			// A copy: the client's cache hands every render the same
			// points, and scaling them in place rescaled them each time.
			l := line{key: ps.Key, label: ps.Label, points: append([]prom.Point(nil), s.Points...)}
			if ps.By != "" {
				value := s.Labels[ps.By]
				if value == "" {
					value = "other"
				}
				l.key, l.label = seriesKey(value), seriesLabel(value)
			}
			scale := ps.Scale
			if scale == 0 {
				scale = 1
			}
			for i := range l.points {
				l.points[i].V *= scale
				l.total += l.points[i].V
			}
			found = append(found, l)
		}
		if ps.By != "" {
			sort.SliceStable(found, func(i, j int) bool { return found[i].total > found[j].total })
			found = found[:min(len(found), maxPanelSeries)]
			sort.SliceStable(found, func(i, j int) bool { return found[i].label < found[j].label })
		}
		lines = append(lines, found...)
	}
	if len(lines) == 0 {
		return out
	}
	times := map[int64]chart.Datum{}
	for t := start; !t.After(end); t = t.Add(rg.Step) {
		d := chart.Datum{"t": t.In(rg.loc()).Format(rg.Layout)}
		times[t.Unix()] = d
		out.Data = append(out.Data, d)
	}
	for i, l := range lines {
		out.Keys = append(out.Keys, l.key)
		out.Config = append(out.Config, chart.Series{Key: l.key, Label: l.label, Color: panelColors[i%len(panelColors)]})
		for _, d := range out.Data {
			d[l.key] = 0.0
		}
		for _, pt := range l.points {
			if d := times[pt.T.Unix()]; d != nil {
				d[l.key] = math.Round(pt.V*100) / 100
			}
		}
	}
	return out
}

// panelError is the line a failed panel shows.
func panelError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "The metrics store did not answer in time."
	}
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return msg
}

// promDuration is d in PromQL's duration syntax.
func promDuration(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return strconv.FormatInt(int64(d/time.Hour), 10) + "h"
	case d%time.Minute == 0:
		return strconv.FormatInt(int64(d/time.Minute), 10) + "m"
	default:
		return strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
}

// seriesKey is a label value as a series key, which names a CSS custom
// property (--color-<key>): lower case letters, digits and dashes.
func seriesKey(value string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(value) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	key := strings.TrimSuffix(b.String(), "-")
	if key == "" {
		return "series"
	}
	return "s-" + key
}

// seriesLabel is a label value as a legend label.
func seriesLabel(value string) string {
	value = strings.ReplaceAll(value, "_", " ")
	if value == "" {
		return value
	}
	return strings.ToUpper(value[:1]) + value[1:]
}
