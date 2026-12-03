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
