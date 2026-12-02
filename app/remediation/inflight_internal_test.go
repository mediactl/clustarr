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

package remediation

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// enumValues is every value of the string type typeName declared as a
// constant in the Go files of dir: the enum as api/ writes it.
func enumValues(t *testing.T, dir, typeName string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	require.NoError(t, err)
	var out []string
	for _, f := range files {
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != typeName {
					continue
				}
				for _, v := range vs.Values {
					if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						s, _ := strconv.Unquote(lit.Value)
						out = append(out, s)
					}
				}
			}
		}
	}
	require.NotEmpty(t, out, "no %s constant in %s", typeName, dir)
	return out
}

// TestEveryInFlightPhaseIsListed (the ADR-0025 batch, D2): every value of
// the four phases a resumed start reads is listed either as in flight or as
// settled, never both -- a new phase is a decision here, not a key a start
// silently leaves waiting for an answer that came while no manager ran.
func TestEveryInFlightPhaseIsListed(t *testing.T) {
	for _, tc := range []struct {
		dir, typ          string
		inflight, settled []string
	}{
		{"../../api/catalog/v1alpha1", "TranscodePhase", strs(transcodeInFlight), strs(transcodeSettled)},
		{"../../api/catalog/v1alpha1", "SubtitlesPhase", strs(subtitlesInFlight), strs(subtitlesSettled)},
		{"../../api/catalog/v1alpha1", "GraftPhase", strs(graftInFlight), strs(graftSettled)},
		{"../../api/common/v1alpha1", "DownloadPhase", strs(downloadInFlight), strs(downloadSettled)},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			for _, v := range tc.inflight {
				assert.NotContains(t, tc.settled, v, "%s is listed in flight and settled", v)
			}
			assert.ElementsMatch(t, enumValues(t, tc.dir, tc.typ), append(append([]string{}, tc.inflight...), tc.settled...),
				"every %s is in flight or settled", tc.typ)
		})
	}
}
