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

package actions_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/ui/actions"
)

// TestAddItemAgainstARealAPIServer is Add New's apiserver proof
// (docs/superpowers/specs/2026-09-29-add-new-design.md, Testing): each of
// the four kinds, asked of the data service (ADR-0028) over the
// apiserver, is accepted by its CRD's schema and CEL rules with no status
// field; a second add lands on the first; and a value the CRD enum refuses
// is returned, not swallowed.
func TestAddItemAgainstARealAPIServer(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })

	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1alpha1.AddToScheme(scheme))
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()
	const ns = "default"

	reqs := []actions.AddRequest{
		{Kind: mediakind.Movie, Title: "Heat", ProviderID: "949", Monitor: "movieOnly", MinimumAvailability: "released"},
		{Kind: mediakind.Series, Title: "Breaking Bad", ProviderID: "81189", Monitor: "future", SeriesType: "standard", MonitorNewItems: "all", SeasonFolder: true},
		{Kind: mediakind.Artist, Title: "Radiohead", ProviderID: "a74b1b7f-71a5-4011-9441-d0b5e4122711", Monitor: "all", MonitorNewItems: "new"},
		{Kind: mediakind.Author, Title: "Jane Austen", ProviderID: "OL21594A", Monitor: "all", MonitorNewItems: "all"},
	}
	for _, req := range reqs {
		req.Namespace, req.RootFolderRef, req.QualityProfileRef, req.Monitored, req.SearchOnAdd = ns, "root", "profile", true, true
		t.Run(string(req.Kind), func(t *testing.T) {
			name, existed, err := addActions(t, c, ns).AddItem(ctx, req)
			require.NoError(t, err)
			require.False(t, existed)

			obj := itemFixtures[req.Kind]("", ns)
			gvk := mustGVK(t, obj, scheme)
			got := getUnstructured(ctx, t, c, gvk, name, ns)
			requireNeverOnStatus(t, got)
			require.Nil(t, got.Object["status"], "nothing but spec was written")

			_, existed, err = addActions(t, c, ns).AddItem(ctx, req)
			require.NoError(t, err)
			require.True(t, existed, "the second add lands on the first")
		})
	}

	bad := reqs[0]
	bad.Namespace, bad.RootFolderRef, bad.QualityProfileRef, bad.ProviderID, bad.Monitor = ns, "root", "profile", "550", "bogus"
	_, _, err = addActions(t, c, ns).AddItem(ctx, bad)
	require.Error(t, err, "the CRD enum refuses monitor=bogus, and the error is returned")
}
