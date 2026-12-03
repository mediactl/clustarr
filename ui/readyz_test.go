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

// TestReadyzGatesOnTheDataService is X14's /readyz gate: /readyz stays 503
// until Options.DataReady (the data client's connection state in production)
// reports the service reachable. The ui holds no copy of the library to
// wait for, but a pod that cannot reach the service would report Ready and
// answer every page with an error.
func TestReadyzGatesOnTheDataService(t *testing.T) {
	var reachable atomic.Bool
	srv := ui.NewServer(t.Context(), ui.Options{DataReady: reachable.Load})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, "/readyz must be 503 while the data service is unreachable")

	reachable.Store(true)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusOK, rec.Code, "/readyz must be 200 once it is reachable")
}
