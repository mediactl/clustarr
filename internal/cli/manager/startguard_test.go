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
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/mediactl/clustarr/pkg/events/s3blobs/s3test"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/installtest"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/test/starttest"
)

// served is a discovery answering for the catalog group alone.
type served struct {
	discovery.DiscoveryInterface
	resources []metav1.APIResource // nil: the group is not served
}

func (s served) ServerResourcesForGroupVersion(gv string) (*metav1.APIResourceList, error) {
	if s.resources == nil {
		return nil, apierrors.NewNotFound(schema.GroupResource{Resource: gv}, gv)
	}
	return &metav1.APIResourceList{GroupVersion: gv, APIResources: s.resources}, nil
}

// TestTheStartGuardRefusesWhileTheFiveAreCustomResourcesUncopied: the
// condition on its own, over a store and a stand-in discovery.
func TestTheStartGuardRefusesWhileTheFiveAreCustomResourcesUncopied(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	movies := metav1.APIResource{Name: "movies", Kind: "Movie"}
	seriesRes := metav1.APIResource{Name: "series", Kind: "Series"}
	other := metav1.APIResource{Name: "rootfolders", Kind: "RootFolder"}

	require.NoError(t, checkDeclaredCopy(ctx, served{}, st), "a fresh install serves none of the group")
	require.NoError(t, checkDeclaredCopy(ctx, served{resources: []metav1.APIResource{other}}, st), "the group without the five")
	err := checkDeclaredCopy(ctx, served{resources: []metav1.APIResource{movies, seriesRes, other}}, st)
	require.ErrorContains(t, err, "Movie, Series")
	require.ErrorContains(t, err, "declared-kinds-into-postgres.md")

	require.NoError(t, st.MarkCopied(ctx, "Movie", 3))
	err = checkDeclaredCopy(ctx, served{resources: []metav1.APIResource{movies, seriesRes}}, st)
	require.ErrorContains(t, err, "Series", "a kind without its marker still refuses")
	require.NotContains(t, err.Error(), "Movie,")

	require.NoError(t, st.MarkCopied(ctx, "Series", 0))
	require.NoError(t, checkDeclaredCopy(ctx, served{resources: []metav1.APIResource{movies, seriesRes}}, st))

	// The way back (librarycopy --forget-copy, or --reparent --write) deletes
	// the markers: rows copied before it are stale once the custom resources
	// are the truth again, and the guard must refuse until a new copy.
	require.NoError(t, st.ForgetCopied(ctx, "Movie", "Series"))
	err = checkDeclaredCopy(ctx, served{resources: []metav1.APIResource{movies, seriesRes}}, st)
	require.ErrorContains(t, err, "Movie, Series", "markers outlive nothing: a forgotten copy is no copy")
}

// TestTheManagerRefusesToStartOnUncopiedFiveAndStartsOnceCopied: a whole
// manager start against a control plane whose movies CRD is installed.
// Without a copy marker Run returns the error before any controller exists
// (the tables are empty: the collector's start sweep would have deleted every
// child); with it, it starts; with no CRD, it starts (every other envtest
// manager test). Falsify: delete the checkDeclaredCopyFor call in Run.
func TestTheManagerRefusesToStartOnUncopiedFiveAndStartsOnceCopied(t *testing.T) {
	newOptions := func(t *testing.T) (Options, *envtest.Environment) {
		env := starttest.StartEnv(t)
		_, err := envtest.InstallCRDs(env.Config, envtest.CRDInstallOptions{
			Paths: []string{filepath.Join(installtest.RepoRoot(t), "pkg", "library", "schemas", "catalog.clustarr.io_movies.yaml")},
		})
		require.NoError(t, err)
		o := DefaultOptions()
		o.Namespace = "default"
		o.NATSURL, o.BusSingleNode = starttest.EmbeddedNATS(t), true
		s3test.Setenv(t)
		o.MetricsBindAddress = k8s.DisabledBindAddress
		o.HealthProbeBindAddress = starttest.FreeAddress(t)
		o.ExternalMetricsBindAddress = starttest.FreeAddress(t)
		o.NativeImage = "ghcr.io/mediactl/clustarr/native:dev"
		o.DataDir = t.TempDir()
		o.GracefulShutdownTimeout = 10 * time.Second
		o.RESTConfig, o.SkipNameValidation = env.Config, true
		o.LeaderElect = false
		return o, env
	}

	t.Run("no marker: refused", func(t *testing.T) {
		o, _ := newOptions(t)
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		err := Run(ctx, o)
		require.ErrorContains(t, err, "the apiserver still serves Movie")
		require.ErrorContains(t, err, "declared-kinds-into-postgres.md")
	})

	t.Run("marked: starts", func(t *testing.T) {
		o, env := newOptions(t)
		var st *library.Store = librarytest.For(t, env.Config)
		require.NoError(t, st.MarkCopied(t.Context(), "Movie", 0))
		starttest.Run(t, func(ctx context.Context) error { return Run(ctx, o) })
		starttest.WaitForProbe(t, "http://"+o.HealthProbeBindAddress+"/readyz")
	})
}
