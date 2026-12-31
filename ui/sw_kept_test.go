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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
)

// What a step of a worker's life expects of the answer.
const (
	fromNetwork = "network" // asked of the ui, answered as it came
	keptFirst   = "stale"   // the kept copy at once, marked to be asked again
	keptFresh   = "fresh"   // the kept copy a preload has just brought, unmarked
	offlineCopy = "offline" // the ui not reached: the kept copy, marked kept
)

// TestTheWorkerAnswersATapFromItsKeptCopy runs the served /sw.js: a boosted
// link's page it has kept is answered from the cache first, marked for
// pwa.js to ask again, only on the pages that may be shown old, only while
// young enough for their kind, never after a write until asked for anew,
// never across a sign-in, and never for another build; a redraw of the page
// shown (not boosted) always asks the ui, and falls back as before.
func TestTheWorkerAnswersATapFromItsKeptCopy(t *testing.T) {
	h := ui.NewServer(t.Context(), withServiceWorker(emptyLibraryOpts(t))).Handler()
	rec := pwaGet(t, h, "/sw.js")
	require.Equal(t, http.StatusOK, rec.Code)
	worker := rec.Body.String()
	env := testdata(t, "sw_env.js")

	const (
		tap     = `{"HX-Request": "true", "HX-Boosted": "true", "HX-Target": "page-body"}`
		preload = `{"HX-Request": "true", "HX-Boosted": "true", "HX-Target": "page-body", "HX-Preloaded": "true"}`
		redraw  = `{"HX-Request": "false", "HX-Target": "page-body"}`
		item    = "/library/clustarr-system/movie/arrival"
		hour    = "3600000"
		online  = `server = function () { return new Response("page", { headers: { "Content-Type": "text/html", "Clustarr-Build": BUILD } }); }`
	)
	get := func(path, headers string) string { return `request("GET", "` + path + `", ` + headers + `)` }
	post := func(path string) string { return `request("POST", "` + path + `", {})` }
	later := func(ms string) string { return "now += " + ms }

	type step struct {
		do    string
		want  string // empty: no answer to check
		path  string
		check string // an expression that must hold after do
	}
	visit := func(path string) step { return step{do: get(path, tap), want: fromNetwork, path: path} }
	tapAgain := func(path, want string) step { return step{do: get(path, tap), want: want, path: path} }
	do := func(s string) step { return step{do: s} }
	// Nothing kept is left, the documents no more than the bodies.
	dropped := func() step {
		return step{do: "0", check: `!store.has("bodies-" + BUILD) && !store.has("pages-" + BUILD)`}
	}

	cases := []struct {
		name  string
		steps []step
	}{
		{"a library tab, again", []step{visit("/library/tv"), tapAgain("/library/tv", keptFirst)}},
		{"an item page", []step{visit(item), tapAgain(item, keptFirst)}},
		{"a season's page", []step{visit("/library/clustarr-system/series/x/seasons/1"), tapAgain("/library/clustarr-system/series/x/seasons/1", keptFirst)}},
		{"a settings list", []step{visit("/settings/indexers"), tapAgain("/settings/indexers", keptFirst)}},
		{"the dashboard", []step{visit("/dashboard"), tapAgain("/dashboard", keptFirst)}},
		{"an activity queue", []step{visit("/activity/downloads"), tapAgain("/activity/downloads", keptFirst)}},
		{"the account page", []step{visit("/settings/account"), tapAgain("/settings/account", fromNetwork)}},
		{"a search", []step{visit("/library/find?q=a"), tapAgain("/library/find?q=a", fromNetwork)}},
		{"a filtered tab", []step{visit("/library/tv?sort=year"), tapAgain("/library/tv?sort=year", fromNetwork)}},
		{"the TV guide", []step{visit("/livetv/guide"), tapAgain("/livetv/guide", fromNetwork)}},
		{"Add New", []step{visit("/library/tv/add"), tapAgain("/library/tv/add", fromNetwork)}},
		{"a redraw of the page shown", []step{visit("/library/tv"), {do: get("/library/tv", redraw), want: fromNetwork, path: "/library/tv"}}},
		{"an item page an hour old", []step{visit(item), do(later(hour)), tapAgain(item, fromNetwork)}},
		{"a library tab two hours old", []step{visit("/library/tv"), do(later("2 * " + hour)), tapAgain("/library/tv", keptFirst)}},
		{"a library tab a day old", []step{visit("/library/tv"), do(later("24 * " + hour)), tapAgain("/library/tv", fromNetwork)}},
		{"activity five minutes old", []step{visit("/activity/downloads"), do(later("300000")), tapAgain("/activity/downloads", fromNetwork)}},
		{"after a write, until asked for anew", []step{
			visit(item), do(post("/library/clustarr-system/movie/arrival/monitor")),
			tapAgain(item, fromNetwork), do(later("6000")), visit(item), tapAgain(item, keptFirst),
		}},
		{"a write, seen by a restarted worker", []step{
			visit(item), do(post("/library/clustarr-system/movie/arrival/monitor")), do("written = null"), tapAgain(item, fromNetwork),
		}},
		{"a grid's cards are no write", []step{visit("/library/tv"), do(post("/library/tv/cards")), tapAgain("/library/tv", keptFirst)}},
		{"signing out", []step{visit(item), do(post("/auth/logout")), dropped(), tapAgain(item, fromNetwork)}},
		{"signing in", []step{visit(item), do(get("/auth/callback", `{}`)), dropped(), tapAgain(item, fromNetwork)}},
		{"an answer that says to sign in", []step{
			visit(item),
			do(`server = function () { return new Response("", { status: 401, headers: { "HX-Redirect": "/auth/login" } }); }`),
			do(get(item, redraw)), do(online), tapAgain(item, fromNetwork),
		}},
		{"an answer redirected to the sign-in", []step{
			visit(item),
			do(`server = function () { return new Response("in", { redirected: true, url: "https://clustarr.test/auth/login" }); }`),
			do(get(item, redraw)), do(online), tapAgain(item, fromNetwork),
		}},
		{"another build answers", []step{
			visit(item),
			do(`server = function () { return new Response("new", { headers: { "Content-Type": "text/html", "Clustarr-Build": "other" } }); }`),
			do(get(item, redraw)), do(online), tapAgain(item, fromNetwork),
		}},
		{"a preload's page, just brought", []step{do(get(item, preload)), tapAgain(item, keptFresh)}},
		{"a preload's page, later", []step{do(get(item, preload)), do(later("11000")), tapAgain(item, keptFirst)}},
		{"a preload of a kept page asks nothing", []step{visit(item), {do: get(item, preload), want: keptFirst, path: item}}},
		{"the ui gone, a redraw", []step{
			visit(item), do(`server = function () { throw new Error("offline"); }`),
			{do: get(item, redraw), want: offlineCopy, path: item},
		}},
		{"the ui gone, a page not shown old", []step{
			visit("/livetv/guide"), do(`server = function () { throw new Error("offline"); }`),
			{do: get("/livetv/guide", tap), want: offlineCopy, path: "/livetv/guide"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := scriptVM(t, env, worker, online)
			for i, s := range tc.steps {
				run(s.do)
				if s.check != "" {
					assert.True(t, run(s.check).ToBoolean(), "step %d: %s", i, s.check)
				}
				if s.want == "" {
					continue
				}
				network := run(`asked.length`).ToInteger()
				require.True(t, run(`answer !== null`).ToBoolean(), "step %d: no answer", i)
				stale, kept := run(`answer.stale`).ToBoolean(), run(`answer.kept`).ToBoolean()
				got := fromNetwork
				switch {
				case network == 0 && stale:
					got = keptFirst
				case network == 0:
					got = keptFresh
				case kept:
					got = offlineCopy
				}
				assert.Equal(t, s.want, got, "step %d: %s", i, strings.TrimSpace(s.do))
				assert.False(t, stale && kept, "a page answered first is not an offline copy")
			}
		})
	}
}
