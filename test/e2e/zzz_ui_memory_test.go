//go:build e2e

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

package e2e

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// uiMemoryBudget is the stateless ui design's budget (2026-12-03,
// §Guards): the ui keeps no copy of the library, so after its pages and a
// Plex scan have been served it holds what a request needs and no more.
// talos' ui rested at 520-630 MiB holding the library.
const uiMemoryBudget = 100 << 20

// uiMetricsPort is the ui's plain-http metrics listener.
const uiMetricsPort = 8081

// TestTheUIStaysUnderItsMemoryBudget runs last (zzz): every page the suite
// visited, then the library page, the dashboard and the Plex provider's
// listings once more, then the ui's resident memory against the budget.
func TestTheUIStaysUnderItsMemoryBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	base, stop := portForwardService(ctx, t, "ui", uiServicePort)
	defer stop()
	client := &http.Client{Timeout: 30 * time.Second}
	for _, path := range []string{"/library/movies", "/library/tv", "/dashboard", "/activity/transcodes", "/plex/movies", "/plex/tv"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoErrorf(t, err, "GET %s", path)
		_ = resp.Body.Close()
		require.Lessf(t, resp.StatusCode, 500, "GET %s", path)
	}
	// The ui serves /metrics over plain http on its metrics port, apart
	// from its pages (templates/servicemonitor.yaml).
	mbase, mstop := portForwardService(ctx, t, "ui", uiMetricsPort)
	defer mstop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mbase+"/metrics", nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	resident, n := metricSum(string(body), "process_resident_memory_bytes")
	require.Equal(t, 1, n, "the ui reports its resident memory")
	require.Lessf(t, resident, float64(uiMemoryBudget), "the ui holds %.0f MiB: over its %d MiB budget", resident/(1<<20), uiMemoryBudget>>20)
}
