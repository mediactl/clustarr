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
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// theFiveResources are the resources of the five declared kinds that moved
// into the library store (ADR-0030): their rows are read and written through
// the store, so no identity may name them, nor their subresources, in a role.
var theFiveResources = []string{"movies", "series", "artists", "authors", "comics"}

// TestNoIdentityReadsTheFiveFromTheApiserver holds ADR-0030's RBAC half: no
// ClusterRole under config/rbac (generated or hand-written) and no list item
// in any chart template names Movie, Series, Artist, Author or Comic -- or
// their /status and /finalizers -- in catalog.clustarr.io. The chart's roles
// are text with Go templates in them, so they are scanned line by line for a
// resource list item; the generated roles are parsed. Falsify: add one back
// to ui_role.yaml, to a chart role or to a marker, and it fails.
func TestNoIdentityReadsTheFiveFromTheApiserver(t *testing.T) {
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	named := func(resource string) bool {
		base, _, _ := strings.Cut(resource, "/")
		for _, f := range theFiveResources {
			if base == f || resource == "*" {
				return true
			}
		}
		return false
	}

	files, err := filepath.Glob(filepath.Join(root, "config", "rbac", "*_role.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		var role uiRoleDocument
		require.NoError(t, yaml.Unmarshal(raw, &role), f)
		for _, rule := range role.Rules {
			for _, g := range rule.APIGroups {
				if g != "catalog.clustarr.io" {
					continue
				}
				for _, r := range rule.Resources {
					require.False(t, named(r), "%s grants %q in %s: the five kinds are rows (ADR-0030)", filepath.Base(f), r, g)
				}
			}
		}
	}

	item := regexp.MustCompile(`^\s*-\s+"?(movies|series|artists|authors|comics)(/[a-z]+)?"?\s*$`)
	templates, err := filepath.Glob(filepath.Join(root, "charts", "clustarr", "templates", "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, templates)
	for _, f := range templates {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		for i, line := range strings.Split(string(raw), "\n") {
			require.False(t, item.MatchString(line), "%s:%d names a resource of the five kinds: %q (ADR-0030)", filepath.Base(f), i+1, line)
		}
	}
}
