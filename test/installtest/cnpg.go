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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// CloudNativePGCRDs are the CustomResourceDefinitions of the named kinds
// (every kind when none is named) from the operator chart this chart
// vendors, charts/clustarr/charts/cloudnative-pg-<version>.tgz: the
// resources a test applies are then held to the schema the pinned operator
// serves, its validation rules with it. `make chart-deps` puts the archive
// there; without it the test fails and says so.
func CloudNativePGCRDs(tb testing.TB, kinds ...string) []*apiextensionsv1.CustomResourceDefinition {
	tb.Helper()
	found, err := filepath.Glob(filepath.Join(RepoRoot(tb), "charts", "clustarr", "charts", "cloudnative-pg-*.tgz"))
	if err != nil || len(found) != 1 {
		tb.Fatalf("the vendored CloudNativePG chart: want one charts/clustarr/charts/cloudnative-pg-*.tgz, got %v (run `make chart-deps`): %v", found, err)
	}
	raw := chartFile(tb, found[0], "cloudnative-pg/templates/crds/crds.yaml")
	// The file is one `if .Values.crds.create` around plain manifests.
	var plain []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "{{") {
			plain = append(plain, line)
		}
	}
	var out []*apiextensionsv1.CustomResourceDefinition
	for doc := range strings.SplitSeq(strings.Join(plain, "\n"), "\n---") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		crd := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.Unmarshal([]byte(doc), crd); err != nil {
			tb.Fatalf("decode a CloudNativePG CRD: %v", err)
		}
		if len(kinds) == 0 || slices.Contains(kinds, crd.Spec.Names.Kind) {
			out = append(out, crd)
		}
	}
	if len(kinds) > 0 && len(out) != len(kinds) {
		tb.Fatalf("the vendored CloudNativePG chart has %d of the kinds %v", len(out), kinds)
	}
	return out
}

// chartFile is the file called name in the chart archive at path.
func chartFile(tb testing.TB, path, name string) []byte {
	tb.Helper()
	f, err := os.Open(path) //nolint:gosec // a path under the repository.
	if err != nil {
		tb.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		tb.Fatalf("read %s: %v", path, err)
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			tb.Fatalf("%s has no %s", path, name)
		}
		if err != nil {
			tb.Fatalf("read %s: %v", path, err)
		}
		if hdr.Name != name {
			continue
		}
		var buf bytes.Buffer
		if _, err := io.Copy(&buf, io.LimitReader(tr, 64<<20)); err != nil {
			tb.Fatalf("read %s from %s: %v", name, path, err)
		}
		return buf.Bytes()
	}
}
