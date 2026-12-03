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

package guards

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// uiKubernetes are the imports the ui is to hold none of (ADR-0028; the
// owner, 2026-12-02: the ui "only uses the grpc client and never k8s
// clients/crds"): a client of the cluster, the Kubernetes API machinery,
// the custom resources' types, and the library store. What it reads and
// writes it asks of the manager's data service (pkg/data/dataclient).
var uiKubernetes = []string{
	"sigs.k8s.io/controller-runtime",
	"k8s.io/client-go",
	"k8s.io/api/",
	"k8s.io/apimachinery",
	"k8s.io/apiextensions-apiserver",
	mod + "api/",
	mod + "pkg/library",
	mod + "pkg/k8s",
}

// TestTheUIMovesOffKubernetes holds the move done (2026-12-02): no source
// file of the ui (ui/, internal/cli/ui, cmd/ui) imports one of
// uiKubernetes. It was a ratchet over a list of the files still to move;
// the list emptied with the wiring. TestUIHoldsNoClientOfTheClusterOrTheDatabase
// holds cmd/ui's dependency graph to linking no client of either.
func TestTheUIMovesOffKubernetes(t *testing.T) {
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	files := 0
	for _, dir := range []string{"ui", "internal/cli/ui", "cmd/ui"} {
		err = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			files++
			rel, _ := filepath.Rel(root, path)
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				if slices.ContainsFunc(uiKubernetes, func(prefix string) bool { return strings.HasPrefix(p, prefix) }) {
					assert.Fail(t, "the ui imports Kubernetes", "%s imports %s: the ui asks the manager's data service "+
						"(pkg/data/dataclient, ADR-0028) and holds no client of the cluster, no custom resource's type and no library store",
						filepath.ToSlash(rel), p)
				}
			}
			return nil
		})
		require.NoError(t, err)
	}
	require.Greater(t, files, 100, "the walk found the ui's files")
}

// TestTheUIHoldsNoCopyOfTheLibrary holds the stateless ui's last step (the
// stateless ui design, 2026-12-03, phase 4): the ui keeps no copy of the
// library -- no mirror of the data service's messages, no projection
// computed over them -- so no package under ui/ named mirror or projection
// exists to be imported, by a file of the ui or by anything cmd/ui links.
// The Plex provider asks the service's LookupService a request at a time.
func TestTheUIHoldsNoCopyOfTheLibrary(t *testing.T) {
	banned := func(p string) bool {
		rest, ok := strings.CutPrefix(p, mod+"ui/")
		if !ok {
			return false
		}
		return slices.ContainsFunc(strings.Split(rest, "/"), func(seg string) bool { return seg == "mirror" || seg == "projection" })
	}
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	files := 0
	for _, dir := range []string{"ui", "internal/cli/ui", "cmd/ui"} {
		err = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			files++
			rel, _ := filepath.Rel(root, path)
			for _, imp := range f.Imports {
				if p, _ := strconv.Unquote(imp.Path.Value); banned(p) {
					assert.Fail(t, "the ui holds a copy of the library", "%s imports %s: the ui holds nothing of the library "+
						"and computes nothing over it; it asks the data service (pkg/data/dataclient)", filepath.ToSlash(rel), p)
				}
			}
			return nil
		})
		require.NoError(t, err)
	}
	require.Greater(t, files, 100, "the walk found the ui's files")
	for _, banned := range []string{"mirror", "projection"} {
		_, err := os.Stat(filepath.Join(root, "ui", banned))
		require.True(t, os.IsNotExist(err), "ui/%s exists again: the ui holds no copy of the library", banned)
	}

	g := depsGraph(t, mod+"cmd/ui", linuxStatic...)
	for _, p := range g.Packages() {
		assert.False(t, banned(p), "cmd/ui links %s: %v", p, g.Chain(p))
	}
	g.Require(t, mod+"ui/plex", "anchor: the provider reads the lookup service")
}
