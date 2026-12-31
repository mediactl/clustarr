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
	"os"
	"testing"

	"github.com/dop251/goja"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scriptVM runs the scripts, one after another, in a JavaScript engine of its
// own.
func scriptVM(t *testing.T, scripts ...string) func(expr string) goja.Value {
	t.Helper()
	vm := goja.New()
	run := func(src string) goja.Value {
		t.Helper()
		v, err := vm.RunString(src)
		require.NoError(t, err)
		return v
	}
	for _, s := range scripts {
		run(s)
	}
	return run
}

func testdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return string(b)
}

// TestAPullsTouchListenerIsPassiveUntilThePageMoves runs the served
// pullrefresh.js: the touchmove listener a touch at the page's top adds is
// passive, so a scroll starts without waiting for script, and nothing is
// prevented; a touch that moves the page all the same (the root rubber-bands
// after all) turns it blocking for the rest of the touch, the session and the
// build; an engine with no overscroll-behavior blocks from the start.
func TestAPullsTouchListenerIsPassiveUntilThePageMoves(t *testing.T) {
	script := scriptSource(t, "pullrefresh.js")
	env := testdata(t, "pull_env.js")

	for _, tc := range []struct {
		name  string
		setup string // before the script runs
		bound string // the touch's listener at its start
		move  string // the touch, after its start at y=300
		after string // the listener after the move
		next  string // the next touch's listener
		saved bool   // whether the build is remembered
	}{
		{name: "a scroll from the top", bound: "passive", move: `touch("touchmove", 260)`, after: "none", next: "passive"},
		{name: "a pull", bound: "passive", move: `touch("touchmove", 304)`, after: "passive", next: "passive"},
		{
			name: "the scroll goes negative", bound: "passive",
			move:  `window.scrollY = -20; touch("touchmove", 304)`,
			after: "blocking", next: "blocking", saved: true,
		},
		{
			name: "a scroll event reports the bounce", bound: "passive",
			move:  `window.scrollY = -20; fire("window", "scroll", {})`,
			after: "blocking", next: "blocking", saved: true,
		},
		{
			name: "the visual viewport moves", bound: "passive",
			move:  `window.visualViewport.offsetTop = 12; touch("touchmove", 304)`,
			after: "blocking", next: "blocking", saved: true,
		},
		{
			name: "a pinched page's viewport moves", bound: "passive",
			move:  `window.visualViewport.scale = 2; window.visualViewport.offsetTop = 12; touch("touchmove", 304)`,
			after: "passive", next: "passive",
		},
		{name: "no overscroll-behavior", setup: `overscroll = false`, bound: "blocking", move: `touch("touchmove", 304)`, after: "blocking", next: "blocking"},
		{name: "a bounce this build saw before", setup: `store["clustarr.pull.bounced"] = "b1"`, bound: "blocking", move: `0`, after: "blocking", next: "blocking"},
		{name: "a bounce another build saw", setup: `store["clustarr.pull.bounced"] = "b0"`, bound: "passive", move: `0`, after: "passive", next: "passive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := scriptVM(t, env, tc.setup, script)
			mode := func() string { return run(`moveMode()`).String() }

			run(`touch("touchstart", 300)`)
			assert.Equal(t, tc.bound, mode(), "at the touch's start")
			run(tc.move)
			assert.Equal(t, tc.after, mode(), "after the move")
			if tc.bound == "passive" {
				assert.Zero(t, run(`prevented`).ToInteger(), "a passive listener prevents nothing")
			}
			run(`touch("touchend", 300); window.scrollY = 0; window.visualViewport.offsetTop = 0; window.visualViewport.scale = 1`)
			assert.Equal(t, "none", mode(), "the listener goes with the touch")
			run(`touch("touchstart", 300)`)
			assert.Equal(t, tc.next, mode(), "the next touch")
			if tc.saved {
				assert.Equal(t, "b1", run(`store["clustarr.pull.bounced"]`).String())
			}
		})
	}

	// A blocking listener still holds the page under a finger moving down.
	run := scriptVM(t, env, `overscroll = false`, script)
	run(`touch("touchstart", 300); touch("touchmove", 304)`)
	assert.Equal(t, int64(1), run(`prevented`).ToInteger())
}
