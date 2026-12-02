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

package crdcheck

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// TestAScanRenameIsAnEnum compiles LibraryScan's spec.rename against a real
// apiserver: it accepts only off, dryRun and apply. (MediaFile's
// status.naming round trip went with the MediaFile CRD: the kind is a
// library row, ADR-0024, with no CRD in the apiserver.)
func TestAScanRenameIsAnEnum(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test` to install the CRDs")
	}

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{"../../config/crd/bases"},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	require.NoError(t, err, "start envtest")
	t.Cleanup(func() { require.NoError(t, env.Stop()) })

	dyn, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)
	ctx := context.Background()

	gvrLibraryScans := schema.GroupVersionResource{Group: "catalog.clustarr.io", Version: "v1alpha1", Resource: "libraryscans"}
	scan := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1",
		"kind":       "LibraryScan",
		"metadata":   map[string]any{"name": "movies-abc", "namespace": "default"},
		"spec": map[string]any{
			"rootFolderRef": "movies",
			"rename":        "sideways",
		},
	}}
	_, err = dyn.Resource(gvrLibraryScans).Namespace("default").Create(ctx, scan, metav1.CreateOptions{})
	require.Error(t, err, "rename accepts only off, dryRun and apply")
}
