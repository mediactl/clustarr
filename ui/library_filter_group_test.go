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
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

// TestAnEmptyCustomFilterDrawsNoRuleOverAddCondition: Add Condition is the
// conditions group's last row, and the hairline over it parts it from the
// last condition, so a filter with no condition draws none (owner,
// 2026-12-08: "After removing all filters in the library view, there should
// be no horizontal separator above the "+ Add Condition""). A sheet group
// rules every row after its first, and the conditions' wrapper, which is
// display: contents and stays when its last row goes, was that first row.
//
// The stylesheet's rule reads the group as exactly two children, the
// wrapper and then the button, with the conditions the wrapper's own
// children: this holds the page to that shape and the built stylesheet to
// the rule. What it looks like is checked in a browser.
func TestAnEmptyCustomFilterDrawsNoRuleOverAddCondition(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	doc, err := html.Parse(strings.NewReader(rec.Body.String()))
	require.NoError(t, err)
	group := withAttr(doc, "data-filter-group")
	require.NotNil(t, group, "the Custom Filter sheet's conditions group")

	elements := func(n *html.Node) []*html.Node {
		var out []*html.Node
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				out = append(out, c)
			}
		}
		return out
	}
	carries := func(n *html.Node, key string) bool {
		for _, a := range n.Attr {
			if a.Key == key {
				return true
			}
		}
		return false
	}
	kids := elements(group)
	require.Len(t, kids, 2, "the group is the conditions' wrapper and Add Condition")
	require.True(t, carries(kids[0], "data-filter-rows"), "the conditions' wrapper comes first")
	require.True(t, carries(kids[1], "data-filter-add"), "Add Condition is the group's last row")
	rows := elements(kids[0])
	require.NotEmpty(t, rows, "an unfiltered tab opens the sheet on one condition")
	for _, r := range rows {
		require.True(t, carries(r, "data-filter-row"), "the wrapper holds conditions and nothing else")
	}

	css, err := os.ReadFile("assets/css/app.css")
	require.NoError(t, err)
	flat := strings.Join(strings.Fields(string(css)), "")
	require.Contains(t, flat,
		`[data-filter-group]>[data-filter-rows]:not(:has(>[data-filter-row]))~[data-filter-add]{box-shadow:none`,
		"Add Condition draws no hairline while the wrapper holds no condition")
}
