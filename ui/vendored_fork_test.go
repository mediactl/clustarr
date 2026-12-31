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

	"github.com/stretchr/testify/require"
)

// Two vendored scripts are the fork's until upstream releases the fixes
// (docs/claude/ui.md, "Two vendored scripts come from the fork";
// axadrn/shadcn-templ#675 and #676): `shadcn-templ add` from the public
// registry puts the old ones back without a word, and the Dashboard then
// forces a layout a label again and every batch of mutations queries the
// whole document once per component.
func TestTheForksScriptsAreVendored(t *testing.T) {
	for path, mark := range map[string]string{
		"components/chart/chart.js":      "const sizeCache = new Map();",
		"components/baseui/lifecycle.js": "function collect(records) {",
	} {
		require.Contains(t, readStatic(t, path), mark,
			"%s is not the fork's: vendor it from github.com/mediactl/shadcn-templ (perf/both), or from the public registry once a release has the fix, and then delete this test", path)
	}
}
