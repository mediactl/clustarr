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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDriftIsAnAuditPassThatWrote (C4): a pass has drifted when its only
// trigger was the audit lane's, its key was not due, and it wrote; it is
// counted against what wrote first.
func TestDriftIsAnAuditPassThatWrote(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	wrote := &passInfo{wrote: true, by: "status", fields: []string{"transcode"}}
	for _, tc := range []struct {
		name     string
		triggers []string
		due      time.Time
		info     *passInfo
		planner  string
		drifted  bool
	}{
		{name: "an audit pass that wrote", triggers: []string{TriggerPacer}, info: wrote, planner: "status", drifted: true},
		{name: "one whose due is still to come", triggers: []string{TriggerPacer}, due: now.Add(time.Hour), info: wrote, planner: "status", drifted: true},
		{name: "one that kept", triggers: []string{TriggerPacer}, info: &passInfo{}},
		{name: "a version-lane pass that wrote", triggers: []string{TriggerVersion}, info: wrote},
		{name: "an audit pass whose due had come", triggers: []string{TriggerPacer}, due: now.Add(-time.Minute), info: wrote},
		{name: "a pass the audit and an event asked for", triggers: []string{TriggerPacer, "S1"}, info: wrote},
		{name: "an event's pass", triggers: []string{"S1"}, info: wrote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			planner, drifted := driftOf(tc.triggers, tc.due, now, tc.info)
			assert.Equal(t, tc.drifted, drifted)
			assert.Equal(t, tc.planner, planner)
		})
	}
}

// TestEveryDriftReasonNamesItsEventMapping (C4, A1-12): every reason the
// package counts drift under has a row in driftReasons naming the event
// mapping whose fix would have prevented it.
func TestEveryDriftReasonNamesItsEventMapping(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	consts := map[string]string{}
	var calls []*ast.CallExpr
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, name := range n.Names {
					if i < len(n.Values) {
						if lit, ok := n.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							v, _ := strconv.Unquote(lit.Value)
							consts[name.Name] = v
						}
					}
				}
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "countDrift" {
					calls = append(calls, n)
				}
			}
			return true
		})
	}
	require.NotEmpty(t, calls)
	for _, c := range calls {
		require.Len(t, c.Args, 5)
		var reason string
		switch a := c.Args[3].(type) {
		case *ast.Ident:
			reason = consts[a.Name]
		case *ast.BasicLit:
			reason, _ = strconv.Unquote(a.Value)
		default:
			t.Errorf("%s: a drift reason is a constant or a literal, so this test can read it", fset.Position(c.Pos()))
			continue
		}
		assert.NotEmpty(t, driftReasons[reason], "%s counts drift as %q, which names no event mapping in driftReasons", fset.Position(c.Pos()), reason)
	}
	for reason, mapping := range driftReasons {
		assert.NotEmpty(t, mapping, "%s names no mapping", reason)
	}
}
