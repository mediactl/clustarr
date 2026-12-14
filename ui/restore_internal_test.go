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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// htmx's history restore (a Back whose snapshot htmx does not hold) is a
// navigation, answered with the whole page, as a boosted link is
// (R4-carried-review-726-10): a season's page answered it with its episode
// list alone, which htmx put in place of the body.
func TestAHistoryRestoreIsANavigation(t *testing.T) {
	for name, tc := range map[string]struct {
		headers map[string]string
		part    bool
	}{
		"a navigation":      {nil, false},
		"an htmx request":   {map[string]string{"HX-Request": "true"}, true},
		"a boosted link":    {map[string]string{"HX-Request": "true", "HX-Boosted": "true"}, false},
		"a history restore": {map[string]string{"HX-Request": "true", "HX-History-Restore-Request": "true"}, false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/library/ns/series/x/seasons/1", nil)
		for k, v := range tc.headers {
			r.Header.Set(k, v)
		}
		require.Equal(t, tc.part, isHTMX(r), name)
	}
}
