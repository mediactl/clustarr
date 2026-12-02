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
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/app/import/mediafilespec"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/test/installtest"
)

// TestTheOwnershipTablesKeysAreTheApplications: the ownership table names
// the annotation keys app/ defines as literals (pkg/ may not import app/);
// each is the application's constant, or a renamed key would fall out of
// the table and every write of it be counted as a violation.
func TestTheOwnershipTablesKeysAreTheApplications(t *testing.T) {
	assert.Equal(t, history.AnnotationReplay, ownership.AnnotationReplay)
	assert.Equal(t, importtarget.AnnotationImportTarget, ownership.AnnotationImportTarget)
	assert.Equal(t, importtarget.AnnotationImportOverride, ownership.AnnotationImportOverride)
	assert.Equal(t, mediafilespec.AnnotationObservedFingerprint, ownership.AnnotationObservedFingerprint)
}

// annotationConsts are the values of every exported or unexported constant
// named Annotation* in the non-test Go files under dirs.
func annotationConsts(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range dirs {
		require.NoError(t, filepath.WalkDir(filepath.Join(installtest.RepoRoot(t), dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			for _, decl := range f.Decls {
				g, ok := decl.(*ast.GenDecl)
				if !ok || g.Tok != token.CONST {
					continue
				}
				for _, spec := range g.Specs {
					vs := spec.(*ast.ValueSpec)
					for i, name := range vs.Names {
						if !strings.HasPrefix(name.Name, "Annotation") || i >= len(vs.Values) {
							continue
						}
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							v, _ := strconv.Unquote(lit.Value)
							rel, _ := filepath.Rel(installtest.RepoRoot(t), path)
							out[v] = rel + " " + name.Name
						}
					}
				}
			}
			return nil
		}))
	}
	return out
}

// annotationLiterals are the string literals the non-test Go files under
// dirs use as an annotation key in place of a constant: an index into an
// object's Annotations or GetAnnotations(), or a key of a map literal given
// as Annotations.
func annotationLiterals(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	isAnnotations := func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.SelectorExpr:
			return x.Sel.Name == "Annotations"
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			return ok && sel.Sel.Name == "GetAnnotations"
		}
		return false
	}
	for _, dir := range dirs {
		require.NoError(t, filepath.WalkDir(filepath.Join(installtest.RepoRoot(t), dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(installtest.RepoRoot(t), path)
			note := func(lit ast.Expr) {
				if b, ok := lit.(*ast.BasicLit); ok && b.Kind == token.STRING {
					v, _ := strconv.Unquote(b.Value)
					out[v] = fmt.Sprintf("%s:%d", rel, fset.Position(b.Pos()).Line)
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.IndexExpr:
					if isAnnotations(x.X) {
						note(x.Index)
					}
				case *ast.KeyValueExpr:
					if id, ok := x.Key.(*ast.Ident); ok && id.Name == "Annotations" {
						if m, ok := x.Value.(*ast.CompositeLit); ok {
							for _, e := range m.Elts {
								if kv, ok := e.(*ast.KeyValueExpr); ok {
									note(kv.Key)
								}
							}
						}
					}
				}
				return true
			})
			return nil
		}))
	}
	return out
}

// TestEveryAnnotationKeyIsOwnedOrNotALibraryKinds: an annotation key the
// code names (a constant Annotation*, or a literal used as an object's
// annotation key, anywhere in api/, app/, ui/, pkg/ or internal/) is either declared by the ownership table on some library kind
// -- so the conversion never removes it as an orphan, and a write of it is
// judged -- or listed here as a key no library kind carries, with why. A new
// key fails until it is one or the other.
func TestEveryAnnotationKeyIsOwnedOrNotALibraryKinds(t *testing.T) {
	tab := ownership.Default()
	keys := annotationConsts(t, "api", "app", "ui", "pkg", "internal")
	for key, where := range annotationLiterals(t, "api", "app", "ui", "pkg", "internal") {
		keys[key] = where + " (a literal)"
	}
	for key, where := range keys {
		owned := false
		for _, kind := range tab.Kinds() {
			if _, ok := tab.Rule(kind, "metadata.annotations["+key+"]"); ok {
				owned = true
			}
		}
		if _, listed := notLibraryAnnotations[key]; owned || listed {
			continue
		}
		t.Errorf("%s (%s): no library kind's annotation in the ownership table, and not listed as another object's", key, where)
	}
}

// notLibraryAnnotations are annotation keys the code names that no library
// kind carries: each on another object, said where.
var notLibraryAnnotations = map[string]string{
	"autoscale.clustarr.io/min-replicas":     "an agent's Deployment, read by the autoscaler",
	"autoscale.clustarr.io/paused":           "an agent's Deployment, read by the autoscaler",
	"catalog.clustarr.io/classify":           "a Series' or a Movie's (custom resources)",
	"catalog.clustarr.io/exclusion-keys":     "an ImportExclusion's (a custom resource)",
	"catalog.clustarr.io/hubs-reset":         "a PlexHubLayout's (a custom resource)",
	"catalog.clustarr.io/last-scan-tick":     "a RootFolder's schedule (a custom resource)",
	"clustarr.io/lineup-allow-collapse":      "an IPTVProvider's (a custom resource)",
	"clustarr.io/livetv-refresh":             "an IPTVProvider's (a custom resource)",
	"transcode.clustarr.io/applied-template": "a transcode pool's Deployment",
}
