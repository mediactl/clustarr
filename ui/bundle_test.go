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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
)

// The page's one script (ui.go, 2026-12-31): assets/js/app.js, which esbuild
// builds from assets/js/input.js and every script it imports. The scripts
// themselves are build inputs, read here as they are written.

var (
	bundleScript = regexp.MustCompile(`<script src="/static/js/app\.js\?v=[0-9a-f]{16}" defer></script>`)
	bundleImport = regexp.MustCompile(`(?m)^import (?:[^"\n]+ from )?"\./([^"]+)";$`)
)

// scriptSource is one of the ui's scripts or stylesheets as it is
// written: assets/js/<name> or assets/css/<name>.
func scriptSource(t *testing.T, name string) string {
	t.Helper()
	dir := "js"
	if filepath.Ext(name) == ".css" {
		dir = "css"
	}
	b, err := os.ReadFile(filepath.Join("assets", dir, name))
	require.NoError(t, err)
	return string(b)
}

// servedBundle is the script a page runs, as the server sends it: minified, so
// its strings and its global names are the sources' and its local ones not.
func servedBundle(t *testing.T, srv *ui.Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/js/app.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

// bundleOrder is the scripts the bundle runs, in order: input.js's imports.
func bundleOrder(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, m := range bundleImport.FindAllStringSubmatch(scriptSource(t, "input.js"), -1) {
		names = append(names, m[1])
	}
	require.NotEmpty(t, names, "input.js imports the scripts")
	return names
}

// requireLoaded holds a page to loading the script name: its head links the
// bundle, deferred, and the bundle runs name. It answers name's place in the
// bundle's order.
func requireLoaded(t *testing.T, page, name string) int {
	t.Helper()
	head, _, ok := strings.Cut(page, "</head>")
	require.True(t, ok, "the page has a head")
	require.Regexp(t, bundleScript, head, "the head loads the bundle")
	at := slices.Index(bundleOrder(t), name)
	require.GreaterOrEqual(t, at, 0, "input.js imports %s", name)
	return at
}

// TestTheBundleIsBuiltFromItsSources: the committed bundle is what esbuild
// makes of the scripts as they stand, by ui.go's own line. A script edited
// and not built again would ship as it was before, with every test of its
// source passing: the binary holds the bundle alone.
func TestTheBundleIsBuiltFromItsSources(t *testing.T) {
	gen, err := os.ReadFile("ui.go")
	require.NoError(t, err)
	const line = "//go:generate go tool esbuild --minify --bundle --sourcemap assets/js/input.js --outfile=assets/js/app.js\n"
	require.Contains(t, string(gen), line, "the line this test runs is ui.go's")

	cmd := exec.CommandContext(t.Context(), "go", "tool", "esbuild", "--minify", "--bundle", "assets/js/input.js", "--log-level=error")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	built, err := cmd.Output()
	require.NoError(t, err, stderr.String())
	require.NotEmpty(t, built)
	// The script is the same bytes with or without a map; ui.go's line adds
	// the one that names it (esbuild writes a map only beside a file).
	built = append(built, []byte(bundleMapLine)...)
	committed := scriptSource(t, "app.js")
	if string(built) != committed {
		t.Fatalf("ui/assets/js/app.js (%d bytes) is not what its sources build (%d bytes): run `make assets` and commit it with them", len(committed), len(built))
	}
}

// bundleMapLine is the bundle's last line, by which developer tools find
// its source map.
const bundleMapLine = "//# sourceMappingURL=app.js.map\n"

// TestTheBundlesSourceMapIsItsSources (owner, 2026-12-31: "Should include
// Tree shaking, minification, and source maps"): the committed map holds
// every script input.js imports as it stands now, so a script edited and
// not built again fails here too; the bundle's last line names the map; and
// the map is served for developer tools alone -- never cached, in no
// worker's install list and no part of the build's name, so the app fetches
// 1.3 MB less than it would and a roll's bundle never meets the last one's
// map.
func TestTheBundlesSourceMapIsItsSources(t *testing.T) {
	require.True(t, strings.HasSuffix(scriptSource(t, "app.js"), bundleMapLine), "the bundle names its map")

	var m struct {
		Version        int      `json:"version"`
		Sources        []string `json:"sources"`
		SourcesContent []string `json:"sourcesContent"`
		Mappings       string   `json:"mappings"`
	}
	require.NoError(t, json.Unmarshal([]byte(scriptSource(t, "app.js.map")), &m))
	require.Equal(t, 3, m.Version)
	require.NotEmpty(t, m.Mappings)
	require.Len(t, m.SourcesContent, len(m.Sources))
	held := map[string]string{}
	for i, src := range m.Sources {
		// A source is named from the map's own directory, assets/js.
		held[src] = m.SourcesContent[i]
	}
	for _, name := range bundleOrder(t) {
		content, ok := held[name]
		require.True(t, ok, "the map holds %s", name)
		if content != scriptSource(t, name) {
			t.Fatalf("ui/assets/js/app.js.map holds another %s than the tree's: run `make assets` and commit it with its sources", name)
		}
	}

	h := ui.NewServer(t.Context(), withServiceWorker(emptyLibraryOpts(t))).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/js/app.js.map", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	require.JSONEq(t, scriptSource(t, "app.js.map"), rec.Body.String())

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "app.js.map", "no worker fetches a map at install")
	require.Contains(t, rec.Body.String(), "/static/js/app.js?v=", "and it still fetches the bundle")
}

// TestThePageLoadsTheBundleAndNoSourceIsServed: every script under
// assets/js
// is in the bundle, the head names the bundle and the component bundle and
// no other, and a script's own path answers 404 -- a page that named one
// would run it beside the bundle's copy, and the service worker would fetch
// every one of them at install.
func TestThePageLoadsTheBundleAndNoSourceIsServed(t *testing.T) {
	h := ui.NewServer(t.Context(), emptyLibraryOpts(t)).Handler()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	page := get("/library/tv").Body.String()
	head, _, ok := strings.Cut(page, "</head>")
	require.True(t, ok)
	require.Regexp(t, bundleScript, head)
	scripts := regexp.MustCompile(`<script[^>]* src="([^"?]+)`).FindAllStringSubmatch(page, -1)
	require.Len(t, scripts, 2, "the bundle and the component bundle: %v", scripts)
	assert.Equal(t, "/static/js/app.js", scripts[0][1], "the page's script runs before the components'")
	assert.Regexp(t, `^/static/js/shadcn-templ-[0-9a-f]+\.js$`, scripts[1][1])

	bundle := get("/static/js/app.js")
	require.Equal(t, http.StatusOK, bundle.Code)
	assert.Contains(t, bundle.Header().Get("Content-Type"), "javascript")

	// globals.js imports the two libraries; input.js imports everything else.
	imported := map[string]bool{"input.js": true}
	for _, name := range bundleOrder(t) {
		assert.False(t, imported[name], "%s is imported once", name)
		imported[name] = true
	}
	for _, m := range bundleImport.FindAllStringSubmatch(scriptSource(t, "globals.js"), -1) {
		imported[m[1]] = true
	}
	sources, err := filepath.Glob(filepath.Join("assets", "js", "*.js"))
	require.NoError(t, err)
	require.Greater(t, len(sources), 25)
	for _, src := range sources {
		name := filepath.Base(src)
		if name == "app.js" || strings.HasPrefix(name, "shadcn-templ-") {
			continue // the two built bundles, which are served
		}
		assert.True(t, imported[name], "assets/js/%s is in no bundle: import it in input.js", name)
		assert.Equal(t, http.StatusNotFound, get("/static/js/"+name).Code, "/static/js/%s is not served", name)
	}
	for name := range imported {
		_, err := os.Stat(filepath.Join("assets", "js", name))
		assert.NoError(t, err, "%s is imported and is not there", name)
	}
}
