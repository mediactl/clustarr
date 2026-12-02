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
package manager

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/mediactl/clustarr/pkg/library"
)

// The apply memory is made under the schemas appliedSchemas names, and is
// forgotten when they move: the same declaration under another CRD may
// leave another object (a field pruned then is kept now). It is the same
// name while nothing changes, and another once a CRD of the catalog group
// does -- read from what the apiserver publishes, with no right to read a
// CustomResourceDefinition.
func TestTheApplyMemorysSchemasMoveWithACRD(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CLUSTARR_REQUIRE_TOOLS") == "1" {
			t.Fatal("KUBEBUILDER_ASSETS is unset and CLUSTARR_REQUIRE_TOOLS=1")
		}
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, env.Stop()) })

	// The group's document is published a moment after the CRDs are
	// established (the leader asks again, newApplied).
	var first string
	require.Eventually(t, func() bool {
		first, err = appliedSchemas(cfg, library.StorageJSON)
		return err == nil
	}, 30*time.Second, 200*time.Millisecond, "the apiserver never published the catalog group's document: %v", err)
	require.NotEmpty(t, first)
	again, err := appliedSchemas(cfg, library.StorageJSON)
	require.NoError(t, err)
	assert.Equal(t, first, again, "the schemas have another name with nothing changed")

	// A CRD of the group changes: one description, as a new field's would.
	scheme := runtime.NewScheme()
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "movies.catalog.clustarr.io"}, &crd))
	crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Description = "changed for a test"
	require.NoError(t, c.Update(t.Context(), &crd))
	require.Eventually(t, func() bool {
		now, err := appliedSchemas(cfg, library.StorageJSON)
		return err == nil && now != first
	}, 30*time.Second, 200*time.Millisecond, "a changed CRD left the schemas' name as it was")
}
