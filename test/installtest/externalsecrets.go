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

package installtest

import (
	"path/filepath"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// ExternalSecretsCRDs are the CustomResourceDefinitions of the named kinds
// from the External Secrets chart this chart vendors,
// charts/clustarr/charts/external-secrets-<version>.tgz, as that chart
// installs them by default: an ExternalSecret or a generator a test applies
// is then held to the schema the pinned operator serves. `make chart-deps`
// puts the archive there; without it the test fails and says so.
//
// Each kind is a file of its own in the chart, named for the kind in lower
// case, with a few template lines around and in a plain manifest.
func ExternalSecretsCRDs(tb testing.TB, kinds ...string) []*apiextensionsv1.CustomResourceDefinition {
	tb.Helper()
	found, err := filepath.Glob(filepath.Join(RepoRoot(tb), "charts", "clustarr", "charts", "external-secrets-*.tgz"))
	if err != nil || len(found) != 1 {
		tb.Fatalf("the vendored External Secrets chart: want one charts/clustarr/charts/external-secrets-*.tgz, got %v (run `make chart-deps`): %v", found, err)
	}
	var out []*apiextensionsv1.CustomResourceDefinition
	for _, kind := range kinds {
		raw := chartFile(tb, found[0], "external-secrets/templates/crds/"+strings.ToLower(kind)+".yaml")
		var plain []string
		for line := range strings.SplitSeq(string(raw), "\n") {
			switch {
			case strings.HasPrefix(strings.TrimSpace(line), "{{"):
				// A condition, or an annotation the values add: neither is
				// in a default install.
			case strings.Contains(line, "cert-manager.io/inject-ca-from"):
				// Inside a condition that is off by default.
			default:
				// The one value in a manifest's own line: whether the
				// version before v1 is served, which it is not.
				plain = append(plain, strings.ReplaceAll(line, "{{ .Values.crds.unsafeServeV1Beta1 }}", "false"))
			}
		}
		doc := strings.Join(plain, "\n")
		if strings.Contains(doc, "{{") {
			tb.Fatalf("the External Secrets chart's %s CRD has a template line this does not know: read it again", kind)
		}
		crd := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.Unmarshal([]byte(doc), crd); err != nil {
			tb.Fatalf("decode the External Secrets %s CRD: %v", kind, err)
		}
		if crd.Spec.Names.Kind != kind {
			tb.Fatalf("the External Secrets chart's %s.yaml defines %q", strings.ToLower(kind), crd.Spec.Names.Kind)
		}
		out = append(out, crd)
	}
	return out
}
