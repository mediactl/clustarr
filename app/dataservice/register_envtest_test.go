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

package dataservice_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/dataservice"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/test/starttest"
)

// The lookups' indexes as the manager registers them answer a read by
// one: a custom resource's from the manager's cache, a library kind's from
// the store's index tables, which the leader's indexer keeps.
func TestTheLookupIndexesAnswerInTheManager(t *testing.T) {
	env := starttest.StartEnv(t)
	mgr, err := librarytest.NewManager(env.Config, ctrl.Options{
		Scheme: k8s.MustNewScheme(), Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)
	require.NoError(t, dataservice.RegisterIndexes(t.Context(), mgr.GetFieldIndexer()))
	starttest.Start(t, mgr)
	c := starttest.Client(t, env.Config)
	ctx := t.Context()

	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "matrix", Namespace: "default"},
		Spec:       catalogv1.MovieSpec{TmdbID: 603, QualityProfileRef: "hd", RootFolderRef: "movies"},
	}
	require.NoError(t, c.Create(ctx, movie))
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "americans", Namespace: "default"},
		Spec:       catalogv1.SeriesSpec{TvdbID: 261690, QualityProfileRef: "hd", RootFolderRef: "tv"},
	}
	require.NoError(t, c.Create(ctx, series))
	ep := &catalogv1.Episode{
		ObjectMeta: metav1.ObjectMeta{Name: "americans-s01e01", Namespace: "default"},
		Spec:       catalogv1.EpisodeSpec{SeriesRef: "americans", SeasonNumber: 1, EpisodeNumber: 1, Monitored: ptr.To(true)},
	}
	require.NoError(t, c.Create(ctx, ep))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ep), ep))
	// The Plex id is the Series' fan-out's to write (ownership table), so the
	// fixture plants it as that writer.
	_, err = k8s.PatchStatusUnstructured(ctx, c, k8s.ManagerCatalogSeries, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": catalogv1.GroupVersion.String(),
		"kind":       "Episode",
		"metadata":   map[string]any{"name": ep.Name, "namespace": ep.Namespace},
		"status":     map[string]any{"plexID": "5d776825880197001ec96700"},
	}})
	require.NoError(t, err)

	read := mgr.GetClient()
	require.Eventually(t, func() bool {
		var ms catalogv1.MovieList
		return read.List(ctx, &ms, client.InNamespace("default"), client.MatchingFields{lookup.External: "tmdb:603"}) == nil && len(ms.Items) == 1
	}, 20*time.Second, 100*time.Millisecond, "a movie by its TMDB id, from the cache's index")
	require.Eventually(t, func() bool {
		var es catalogv1.EpisodeList
		return read.List(ctx, &es, client.InNamespace("default"), client.MatchingFields{lookup.PlexID: "5d776825880197001ec96700"}) == nil &&
			len(es.Items) == 1 && es.Items[0].Name == "americans-s01e01"
	}, 20*time.Second, 100*time.Millisecond, "an episode by its Plex id, from the store's index table")
	require.Eventually(t, func() bool {
		var es catalogv1.EpisodeList
		return read.List(ctx, &es, client.InNamespace("default"), client.MatchingFields{lookup.UID: string(ep.UID)}) == nil && len(es.Items) == 1
	}, 20*time.Second, 100*time.Millisecond, "an episode by its uid")
}
