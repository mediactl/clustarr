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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/mediactl/clustarr/ui/views"
)

// fingerprint is a short hash of what a polled list shows, as data: its
// rows, its total and its page. An answer to a poll whose every fingerprint
// the page already holds would change nothing, so the handler says 204
// (owner's round-2 ruling, "an unchanged poll swaps nothing"): htmx does not
// swap a 204, and a quiet Activity page no longer morphs a card of 40,000
// nodes every ten seconds. A value that cannot be marshalled has no
// fingerprint, and a list without one is always answered.
func fingerprint(parts ...any) string {
	b, err := json.Marshal(parts)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:10])
}

// stamp sets the fingerprint of list key in pages from rows and total.
func stamp(pages map[string]views.ListPage, key string, rows any, total int) {
	pg := pages[key]
	pg.Fingerprint = fingerprint(key, pg.Page, pg.Pages, total, rows)
	pages[key] = pg
}

// unchanged reports whether the request names, for every list in pages and
// for counts when it has one, the fingerprint the answer would carry
// (dashboard.js sends fp-<list> for each list on the page). A request that
// leaves one out, or an answer with a list without a fingerprint, is not
// unchanged.
func unchanged(q url.Values, pages map[string]views.ListPage, counts string) bool {
	if len(pages) == 0 {
		return false
	}
	for key, pg := range pages {
		if pg.Fingerprint == "" || q.Get("fp-"+key) != pg.Fingerprint {
			return false
		}
	}
	return counts == "" || q.Get("fp-counts") == counts
}

// notModified answers a poll whose lists are unchanged: 204, no body, which
// htmx does not swap.
func notModified(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}
