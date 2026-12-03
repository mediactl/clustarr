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
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
)

// TestReadyzGatesOnTheFirstProjectionRound is X14's /readyz gate: /readyz
// stays 503 until Options.Projected (projection.Projection.Projected in
// production) reports the first round done. A round lists the data service
// unless the mirror already holds a full listing, so before it a fresh pod
// would report Ready and serve empty pages.
func TestReadyzGatesOnTheFirstProjectionRound(t *testing.T) {
	var projected atomic.Bool
	srv := ui.NewServer(t.Context(), ui.Options{Projected: projected.Load})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, "/readyz must be 503 before the first projection round")

	projected.Store(true)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusOK, rec.Code, "/readyz must be 200 once the first round has completed")
}

// TestReadyzDefaultsToReadyWithNothingConfigured: a ui process with no data
// service configured at all (a developer running `clustarr ui` alone) must
// still become Ready rather than sitting at 503 forever with nothing that
// will ever flip it.
func TestReadyzDefaultsToReadyWithNothingConfigured(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusOK, rec.Code)
}

// TestNothingConfiguredStillServesTheActivityPages: with no data service
// and no projection wired, every Activity page still answers 200.
func TestNothingConfiguredStillServesTheActivityPages(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})

	for _, path := range []string{"/activity/downloads", "/activity/transcodes", "/activity/subtitles", "/activity/markers"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
	}
}
