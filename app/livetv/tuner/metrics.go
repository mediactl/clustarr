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

package tuner

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// The Live TV metrics (spec §5.5), labelled by provider ("ns/name") and a
// bounded reason or source; never by channel, since a channel name is a
// title.
var (
	tunersInUse = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "clustarr_livetv_tuners_in_use", Help: "Tuners streaming now, per provider.",
	}, []string{"provider"})
	viewers = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "clustarr_livetv_viewers", Help: "Viewers attached now, per provider.",
	}, []string{"provider"})
	streamBytes = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_stream_bytes_total", Help: "Bytes relayed from upstreams, per provider.",
	}, []string{"provider"})
	upstreamErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_upstream_errors_total", Help: "Upstream failures, per provider and reason.",
	}, []string{"provider", "reason"})
	viewersDropped = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_viewers_dropped_total", Help: "Viewers cut off for falling a whole stream buffer behind their upstream, per provider.",
	}, []string{"provider"})
	streamsDry = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_streams_dry_total", Help: "Times a watched stream's held-back cushion ran out before its upstream sent more, per provider.",
	}, []string{"provider"})
	upstreamFirstByte = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "clustarr_livetv_upstream_first_byte_seconds", Help: "Time from a stream's upstream request to its first byte, per provider.",
		Buckets: prometheus.ExponentialBuckets(0.1, 2, 9),
	}, []string{"provider"})
	fetchDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "clustarr_livetv_fetch_duration_seconds", Help: "Playlist and guide fetch time, per provider and source.",
		Buckets: prometheus.ExponentialBuckets(0.1, 2, 12),
	}, []string{"provider", "source"})
	// The Plex grid fetch loop (the custom-guides design §5.3).
	gridCalls = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_grid_calls_total", Help: "Plex guide service grid requests, per provider and result (ok, held, error, empty).",
	}, []string{"provider", "result"})
	gridHold = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "clustarr_livetv_grid_hold_seconds", Help: "Seconds left of the hold the guide service's last 429 set on a provider's grid fetches; 0 when none holds.",
	}, []string{"provider"})
	// The render (ADR-0025, part 11): each is the whole lineup and guide
	// built again in the manager's heap, and nothing counted them.
	renders = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_renders_total", Help: "Lineup and guide renders, per provider and the first reason asked (config, playlist, guide, account, grid, plexLineup, logos, again).",
	}, []string{"provider", "reason"})
	renderRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_render_requests_total", Help: "Requests for a render, per provider and reason; several are answered by one render.",
	}, []string{"provider", "reason"})
	renderSeconds = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_render_seconds_total", Help: "Seconds spent rendering lineups and guides, per provider.",
	}, []string{"provider"})
	guideBuilds = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "clustarr_livetv_guide_builds_total", Help: "Renders by what became of their guides, per provider: built, or kept because nothing they are built from had changed since the last build.",
	}, []string{"provider", "result"})

	metricsOnce sync.Once
)

func registerMetrics() {
	metricsOnce.Do(func() {
		ctrlmetrics.Registry.MustRegister(tunersInUse, viewers, streamBytes, upstreamErrors, viewersDropped, streamsDry, upstreamFirstByte, fetchDuration, gridCalls, gridHold, renders, renderSeconds, renderRequests, guideBuilds)
	})
}

// forgetMetrics drops a removed provider's series.
func forgetMetrics(key types.NamespacedName) {
	l := prometheus.Labels{"provider": label(key)}
	tunersInUse.DeletePartialMatch(l)
	renders.DeletePartialMatch(l)
	renderRequests.DeletePartialMatch(l)
	renderSeconds.DeletePartialMatch(l)
	guideBuilds.DeletePartialMatch(l)
	viewers.DeletePartialMatch(l)
	streamBytes.DeletePartialMatch(l)
	upstreamErrors.DeletePartialMatch(l)
	viewersDropped.DeletePartialMatch(l)
	streamsDry.DeletePartialMatch(l)
	upstreamFirstByte.DeletePartialMatch(l)
	fetchDuration.DeletePartialMatch(l)
	gridCalls.DeletePartialMatch(l)
	gridHold.DeletePartialMatch(l)
}
