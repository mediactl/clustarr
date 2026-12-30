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
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// certManagerVersion is the cert-manager release whose
// CustomResourceDefinitions test/data/certmanager holds.
const certManagerVersion = "v1.21.3"

// CertManagerCRDs are the CustomResourceDefinitions of the named kinds of
// cert-manager, from test/data/certmanager (its README says where they are
// from): a Certificate or an Issuer a test applies is then held to
// cert-manager's own schema. The chart does not install cert-manager, so
// there is no vendored chart to read them out of.
func CertManagerCRDs(tb testing.TB, kinds ...string) []*apiextensionsv1.CustomResourceDefinition {
	tb.Helper()
	var out []*apiextensionsv1.CustomResourceDefinition
	for _, kind := range kinds {
		path := filepath.Join(RepoRoot(tb), "test", "data", "certmanager", certManagerVersion, strings.ToLower(kind)+".yaml.gz")
		f, err := os.Open(path) //nolint:gosec // a path under the repository.
		if err != nil {
			tb.Fatalf("the cert-manager %s CRD: %v", kind, err)
		}
		gz, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			tb.Fatalf("read %s: %v", path, err)
		}
		var raw bytes.Buffer
		_, err = io.Copy(&raw, io.LimitReader(gz, 16<<20))
		_ = f.Close()
		if err != nil {
			tb.Fatalf("read %s: %v", path, err)
		}
		crd := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.Unmarshal(raw.Bytes(), crd); err != nil {
			tb.Fatalf("decode the cert-manager %s CRD: %v", kind, err)
		}
		if crd.Spec.Names.Kind != kind {
			tb.Fatalf("%s defines %q", path, crd.Spec.Names.Kind)
		}
		out = append(out, crd)
	}
	return out
}
