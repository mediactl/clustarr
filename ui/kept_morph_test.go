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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAKeptPageIsAskedForAgainAndMorphedOnlyWhenItMay runs the served
// pwa.js: a page answered from the kept copy is asked for again through
// #page-refresh once it has settled, and the fresh answer is morphed in only
// when it says something new and nothing of the reader's would be lost.
func TestAKeptPageIsAskedForAgainAndMorphedOnlyWhenItMay(t *testing.T) {
	script := scriptSource(t, "pwa.js")
	env := testdata(t, "kept_env.js")

	const (
		item  = "/library/clustarr-system/movie/arrival"
		fresh = `answered(body("fresh"))`
	)
	for _, tc := range []struct {
		name  string
		path  string
		do    string // between the kept page and the fresh answer, and the answer
		swap  bool
		kept  bool   // marked an offline copy
		leave string // the address the document is sent to
	}{
		{name: "it differs", do: fresh, swap: true},
		{name: "it is the same", do: `answered(body("kept"))`},
		{name: "only the components' ids differ", do: `answered(body("kept", "BBBBBBBBBBBBBBBBBBBBBBBBBB"))`},
		{name: "a sheet or popup is open", do: `layerOpen = true; ` + fresh},
		{name: "a sheet is pending", do: `attrs["data-with-pending-sheet"] = ""; ` + fresh},
		{name: "rows are selected", do: `attrs["data-selecting-rows"] = ""; ` + fresh},
		{name: "a field holds unsaved text", do: `fields = [{ tagName: "INPUT", type: "text", value: "x", defaultValue: "" }]; ` + fresh},
		{name: "a box was ticked", do: `fields = [{ tagName: "INPUT", type: "checkbox", checked: true, defaultChecked: false }]; ` + fresh},
		{name: "untouched fields", do: `fields = [{ tagName: "SELECT", selectedIndex: 0, options: [{}, {}] }, { tagName: "INPUT", type: "text", value: "a", defaultValue: "a" }]; ` + fresh, swap: true},
		{name: "a field has the focus", do: `document.activeElement = { tagName: "INPUT" }; ` + fresh},
		{name: "the reader pressed something", do: `dispatch("click", {}, inPage); ` + fresh},
		{name: "an action was sent", do: `dispatch("htmx:beforeRequest", { requestConfig: { verb: "post" }, target: {} }); ` + fresh},
		{name: "the reader left the page", do: `location.pathname = "/settings"; ` + fresh},
		{name: "a library tab is its stream's", path: "/library/tv", do: fresh},
		{name: "the worker had only the kept copy", do: `answered(body("an older copy"), { "Clustarr-Kept": "2026-12-31T00:00:00.000Z" })`, kept: true},
		{name: "an error", do: `answered("", null, 500)`, kept: true},
		{name: "signed out", do: `answered(body("sign in"), null, 200, "https://clustarr.test/auth/login")`, leave: "https://clustarr.test/auth/login"},
		{name: "another build", do: `answered(body("fresh"), { "Clustarr-Build": "b2" })`, leave: item},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := tc.path
			if path == "" {
				path = item
			}
			run := scriptVM(t, env, script)
			run(`show("` + path + `")`)
			require.Equal(t, int64(1), run(`asked.length`).ToInteger(), "asked anew once")
			assert.Equal(t, path, run(`asked[0].path`).String())
			assert.Equal(t, "morph:outerHTML", run(`asked[0].swap`).String())
			assert.Equal(t, "page-refresh", run(`asked[0].source`).String(), "not a navigation: the network answers")
			assert.False(t, run(`root.hasAttribute("data-kept")`).ToBoolean(), "a page answered first is not an offline copy")

			run(tc.do)
			assert.Equal(t, tc.kept, run(`root.hasAttribute("data-kept")`).ToBoolean(), "marked a kept copy")
			if tc.leave != "" {
				assert.Equal(t, tc.leave, run(`assigned.join()`).String())
				assert.False(t, run(`swapped.shouldSwap`).ToBoolean())
				return
			}
			assert.Empty(t, run(`assigned.join()`).String())
			assert.Equal(t, tc.swap, run(`swapped.shouldSwap`).ToBoolean(), "morphed in")
			if tc.swap {
				run(`window.scrollY = 0; dispatch("htmx:afterSwap", { xhr: asked[0].xhr, target: { id: "page-body" } })`)
				assert.Equal(t, int64(120), run(`scrolled`).ToInteger(), "the scroll does not move")
				assert.Contains(t, run(`swapped.serverResponse`).String(), "id-AAAAAAAAAAAAAAAAAAAAAAAAAA")
			}
		})
	}

	t.Run("the ids on screen are kept", func(t *testing.T) {
		run := scriptVM(t, env, script)
		run(`show("` + item + `"); answered(body("fresh", "BBBBBBBBBBBBBBBBBBBBBBBBBB"))`)
		assert.Contains(t, run(`swapped.serverResponse`).String(), `id="id-AAAAAAAAAAAAAAAAAAAAAAAAAA">fresh`)
	})

	t.Run("a revalidation that never answers marks the copy and nothing else", func(t *testing.T) {
		run := scriptVM(t, env, script)
		run(`show("` + item + `"); dispatch("htmx:sendError", { xhr: asked[0].xhr, target: { id: "page-body" }, requestConfig: { verb: "get" }, pathInfo: { requestPath: "` + item + `" } })`)
		assert.True(t, run(`root.hasAttribute("data-kept")`).ToBoolean())
		assert.Empty(t, run(`assigned.join()`).String(), "no load of the document, as a failed navigation gets")
	})

	t.Run("a page from the network is not asked for again", func(t *testing.T) {
		run := scriptVM(t, env, script)
		run(`location.pathname = "` + item + `"; var x = xhr({ "Clustarr-Build": "b1" });
			dispatch("htmx:beforeSwap", detail(x, { id: "" }, body("net"))); dispatch("htmx:afterSettle", { target: { id: "page-body" }, xhr: x })`)
		assert.Zero(t, run(`asked.length`).ToInteger())
	})
}
