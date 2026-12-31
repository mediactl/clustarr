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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestABuildIsNamedByItsFilesAndItsBinary holds the build's name to change
// with any static file's bytes and with the binary's version, and with
// nothing else: it names the worker's caches and the worker's own bytes, so
// a name that stayed would leave a browser on the old files, and one that
// moved between two replicas of a build would never let a worker install.
func TestABuildIsNamedByItsFilesAndItsBinary(t *testing.T) {
	files := map[string]string{"app.css": "aaaa", "library.js": "bbbb"}
	base := buildID(files, "1.0+abc")
	assert.Equal(t, base, buildID(map[string]string{"library.js": "bbbb", "app.css": "aaaa"}, "1.0+abc"), "the same build twice")
	assert.NotEqual(t, base, buildID(map[string]string{"app.css": "aaaa", "library.js": "cccc"}, "1.0+abc"), "a script changed")
	assert.NotEqual(t, base, buildID(map[string]string{"app.css": "aaaa", "library.js": "bbbb", "pwa.js": "dddd"}, "1.0+abc"), "a script added")
	assert.NotEqual(t, base, buildID(files, "1.0+abd"), "the binary changed")
	assert.Regexp(t, `^[0-9a-f]{12}$`, base)

	require.NotEmpty(t, staticDigests["css/app.css"])
	assert.NotEqual(t, workerScript(base, files), workerScript(buildID(files, "1.0+abd"), files), "the worker's bytes change with the build")
	assert.NotEqual(t, workerScript(base, files), workerScript(base, map[string]string{"app.css": "aaaa", "library.js": "cccc"}), "and with a file")
}
