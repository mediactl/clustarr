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

package ownership_test

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/mediactl/clustarr/pkg/library/ownership"
)

// retired are the writers talos's census found that hold no share: people
// with kubectl before the library left the apiserver, and one-off tools.
// After the cutover nothing writes under these names (spec §3.1).
var retired = map[string]bool{
	"kubectl-annotate": true, "kubectl-patch": true, "hand-repair": true,
	"transcoderetry": true, "kill-staging": true, "adr25-staged-kill": true,
}

// createApplies are census writers whose apply only ever created the
// object: applyAlbum (app/import/manager/scanapply/create.go) applies an
// Album it found on disk, which this plan's task O5 makes a Create that
// tolerates AlreadyExists (spec §3.2, "an apply that finds no live row is a
// create").
var createApplies = map[[2]string]bool{{"Album", "import-worker"}: true}

// containers are census paths that name a container's own entry (the "."
// of FieldsV1), not a field: no rule is asked about them.
var containers = map[string]bool{
	"spec": true, "status": true, "metadata.annotations": true, "metadata.labels": true, "metadata.finalizers": true,
}

// TestEveryCensusPathHasItsWritersShare: every leaf a declared writer held
// on talos (the census, 2026-12-01) resolves to a rule naming that
// writer's share. "clustarr", the client's default owner, is the name
// every create was written under, so its census lines are creates, which
// may set any field (spec §3.2); the writes it makes after a create
// (finalizers, consumed intents) are checked by its own rules below.
func TestEveryCensusPathHasItsWritersShare(t *testing.T) {
	f, err := os.Open("testdata/census-2026-12-01.tsv")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	tab := ownership.Default()
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), "\t")
		require.Len(t, parts, 4, "census line %q", sc.Text())
		kind, manager, sub, path := parts[0], parts[1], parts[2], parts[3]
		if retired[manager] || manager == ownership.DefaultOwner || containers[path] || createApplies[[2]string{kind, manager}] {
			continue
		}
		n++
		r, ok := tab.Rule(kind, path)
		if !assert.True(t, ok, "%s %s: no rule (written by %s/%s)", kind, path, manager, sub) {
			continue
		}
		assert.True(t, r.Allows(ownership.Share{Manager: manager, Subresource: sub}),
			"%s %s: rule %q does not name %s/%q, which wrote it on talos", kind, path, r.Path, manager, sub)
	}
	require.NoError(t, sc.Err())
	require.Positive(t, n, "the census is empty")
}

// TestEverySchemaPathHasAnOwner walks each library kind's schema to every
// leaf of spec and status: each resolves to a rule, so no field is left
// without a writer when ownership is enforced.
func TestEverySchemaPathHasAnOwner(t *testing.T) {
	tab := ownership.Default()
	files, err := filepath.Glob("../schemas/*.yaml")
	require.NoError(t, err)
	require.Len(t, files, 11)
	declared := 0
	for _, file := range files {
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		var crd apiextensionsv1.CustomResourceDefinition
		require.NoError(t, yaml.Unmarshal(raw, &crd))
		kind := crd.Spec.Names.Kind
		if len(tab.Rules(kind)) == 0 {
			continue // the five declared kinds (ADR-0030) have no table: static ownership is not built for them
		}
		declared++
		root := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
		for _, top := range []string{"spec", "status"} {
			s := root.Properties[top]
			for _, leaf := range leaves(&s, top) {
				_, ok := tab.Rule(kind, leaf)
				assert.True(t, ok, "%s %s has no owner", kind, leaf)
			}
		}
	}
	require.Equal(t, len(tab.Kinds()), declared, "every kind the table declares has a schema")
}

// TestTheTableIsWellFormed: no kind names one path twice, a rule's shares
// write the subresource its path is in, and every keyed rule is under
// labels, annotations or finalizers.
func TestTheTableIsWellFormed(t *testing.T) {
	tab := ownership.Default()
	for _, kind := range tab.Kinds() {
		seen := map[string]bool{}
		for _, r := range tab.Rules(kind) {
			assert.False(t, seen[r.Path], "%s names %s twice", kind, r.Path)
			seen[r.Path] = true
			want := ""
			if strings.HasPrefix(r.Path, "status") {
				want = "status"
			}
			for _, sh := range append(slices.Clone(r.Shares), r.Consumers...) {
				assert.Equal(t, want, sh.Subresource, "%s %s: %s writes the wrong subresource", kind, r.Path, sh.Manager)
			}
			if r.Class == ownership.Keyed {
				assert.Regexp(t, `^metadata\.(labels|annotations|finalizers)\[.+\]$`, r.Path, "%s: a keyed rule is under a keyed field", kind)
			} else {
				assert.Empty(t, r.Consumers, "%s %s: only a keyed rule has consumers", kind, r.Path)
			}
			if r.Class == ownership.Exclusive {
				assert.Len(t, r.Shares, 1, "%s %s: an exclusive rule has one share", kind, r.Path)
			}
		}
	}
}

// TestEveryManagerIsDeclared: every share names a field manager declared
// in pkg/k8s/fieldmanager.go (read as source: the library must not import
// pkg/k8s).
func TestEveryManagerIsDeclared(t *testing.T) {
	declared := fieldManagers(t)
	tab := ownership.Default()
	for _, kind := range tab.Kinds() {
		for _, r := range tab.Rules(kind) {
			for _, sh := range append(slices.Clone(r.Shares), r.Consumers...) {
				assert.True(t, declared[sh.Manager], "%s %s: %q is no field manager", kind, r.Path, sh.Manager)
			}
		}
	}
}

// TestRuleLookup is the lookup's own test: the longest path wins, a path
// under a list item resolves through the list, and a keyed rule matches its
// key or its prefix.
func TestRuleLookup(t *testing.T) {
	tab := ownership.Default()
	r, ok := tab.Rule("Album", "status.metadata.selectedReleaseID")
	require.True(t, ok)
	assert.Equal(t, "status.metadata.selectedReleaseID", r.Path)
	r, ok = tab.Rule("Album", "status.metadata.releases[].title")
	require.True(t, ok)
	assert.Equal(t, "status.metadata", r.Path)
	r, ok = tab.Rule("MediaFile", "metadata.labels[catalog.clustarr.io/hdr]")
	require.True(t, ok)
	assert.Equal(t, ownership.Keyed, r.Class)
	assert.True(t, r.Allows(ownership.Share{Manager: "catalog"}))
	r, ok = tab.Rule("MediaFile", "spec.nothing")
	require.True(t, ok, "a spec path no rule names resolves to spec's")
	assert.Equal(t, "spec", r.Path)
	_, ok = tab.Rule("MediaFile", "elsewhere.field")
	assert.False(t, ok, "outside every rule")
}

// leaves are the schema's leaf paths under prefix, a list's items marked
// with "[]" and a map's values with "[*]".
func leaves(s *apiextensionsv1.JSONSchemaProps, prefix string) []string {
	switch {
	case s.Type == "object" && len(s.Properties) > 0:
		var out []string
		for name, p := range s.Properties {
			out = append(out, leaves(&p, prefix+"."+name)...)
		}
		return out
	case s.Type == "object" && s.AdditionalProperties != nil && s.AdditionalProperties.Schema != nil:
		return leaves(s.AdditionalProperties.Schema, prefix+"[*]")
	case s.Type == "array" && s.Items != nil && s.Items.Schema != nil:
		return leaves(s.Items.Schema, prefix+"[]")
	}
	return []string{prefix}
}

func fieldManagers(t *testing.T) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "../../k8s/fieldmanager.go", nil, 0)
	require.NoError(t, err)
	out := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for _, v := range vs.Values {
			if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				s, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				out[s] = true
			}
		}
		return true
	})
	require.True(t, out["catalog"], "fieldmanager.go read no managers")
	return out
}
