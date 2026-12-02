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

// uiKubernetesList is the list TestTheUIMovesOffKubernetes holds.
const uiKubernetesList = "testdata/ui_kubernetes.txt"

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

// TestTheUIMovesOffKubernetes is the ratchet of that move. The ui was
// built on the cluster's clients and the custom resources' types; it moves
// onto the data service a family of actions and a page at a time. The list
// names every ui source file that still imports one of uiKubernetes:
//
//   - a file that is not on the list may not import one (nothing new is
//     built on Kubernetes);
//   - a file on the list that imports none no longer belongs there (what
//     has moved stays moved): delete its line.
//
// The move is done when the list is empty; cmd/ui's dependency graph is
// then held to linking none of them.
func TestTheUIMovesOffKubernetes(t *testing.T) {
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	var still []string
	for _, dir := range []string{"ui", "internal/cli/ui", "cmd/ui"} {
		err = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				if slices.ContainsFunc(uiKubernetes, func(prefix string) bool { return strings.HasPrefix(p, prefix) }) {
					rel, _ := filepath.Rel(root, path)
					still = append(still, filepath.ToSlash(rel))
					break
				}
			}
			return nil
		})
		require.NoError(t, err)
	}
	slices.Sort(still)

	if os.Getenv("CLUSTARR_UPDATE_UI_KUBERNETES") == "1" {
		require.NoError(t, os.WriteFile(uiKubernetesList, []byte(strings.Join(still, "\n")+"\n"), 0o644))
	}
	raw, err := os.ReadFile(uiKubernetesList)
	require.NoError(t, err)
	listed := strings.Fields(string(raw))
	assert.True(t, slices.IsSorted(listed), "%s is kept sorted", uiKubernetesList)

	for _, f := range still {
		assert.Contains(t, listed, f,
			"%s imports a Kubernetes client, the API machinery, a custom resource's type or the library store: the ui asks the manager's data service (pkg/data/dataclient, ADR-0028), and nothing new is built on Kubernetes", f)
	}
	for _, f := range listed {
		assert.Contains(t, still, f, "%s no longer imports any of them: delete its line from %s, so it stays moved", f, uiKubernetesList)
	}
	t.Logf("%d ui files still on Kubernetes", len(still))
}
