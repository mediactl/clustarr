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
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events/s3blobs/s3test"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/test/starttest"
)

// refusals is how many informers of kind the manager's cache refused.
func refusals(t *testing.T, kind string) float64 {
	t.Helper()
	var m dto.Metric
	var c prometheus.Counter = metrics.LibraryInformerRefusals.WithLabelValues(kind)
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

// TestTheManagerStartsWithNoInformerOfTheFiveKinds (ADR-0030, plan task 12;
// ADR-0025 decision 7 for every item kind): the whole manager as register
// builds it, started on a real control plane and a JetStream bus, with one
// Movie, Series, Artist, Author and Comic made. Nothing asks its guarded
// cache for an informer of any of the five -- the guard counts each refusal
// (clustarr_library_informer_refusals_total) and the count stays 0 -- and
// the manager leads and keeps running, which a builder's Watches, a
// source.Kind, a field index through the cache or a warmer of one of them
// would have prevented (the cache's sync would fail at the refusal).
// Falsify: put a GetInformer of a Movie in a runnable the manager adds.
func TestTheManagerStartsWithNoInformerOfTheFiveKinds(t *testing.T) {
	five := []string{"Movie", "Series", "Artist", "Author", "Comic"}
	before := map[string]float64{}
	for _, kind := range five {
		before[kind] = refusals(t, kind)
	}

	env := starttest.StartEnv(t)
	o := DefaultOptions()
	o.Namespace = "default"
	o.NATSURL, o.BusSingleNode = starttest.EmbeddedNATS(t), true
	s3test.Setenv(t) // the object stores' bytes (ADR-0029)
	o.MetricsBindAddress = k8s.DisabledBindAddress
	o.HealthProbeBindAddress = starttest.FreeAddress(t)
	o.ExternalMetricsBindAddress = starttest.FreeAddress(t)
	o.NativeImage = "ghcr.io/mediactl/clustarr/native:dev"
	o.DataDir = t.TempDir()
	o.GracefulShutdownTimeout = 10 * time.Second
	o.RESTConfig, o.SkipNameValidation = env.Config, true
	o.LeaderElect = false
	starttest.Run(t, func(ctx context.Context) error { return Run(ctx, o) })
	starttest.WaitForProbe(t, "http://"+o.HealthProbeBindAddress+"/readyz")

	c, err := librarytest.NewClient(env.Config, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	ctx := t.Context()
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "default"} }
	for _, obj := range []client.Object{
		&catalogv1alpha1.Movie{ObjectMeta: meta("heat"), Spec: catalogv1alpha1.MovieSpec{TmdbID: 949, QualityProfileRef: "hd", RootFolderRef: "movies"}},
		&catalogv1alpha1.Series{ObjectMeta: meta("wire"), Spec: catalogv1alpha1.SeriesSpec{TvdbID: 79126, QualityProfileRef: "hd", RootFolderRef: "tv"}},
		&catalogv1alpha1.Artist{ObjectMeta: meta("boc"), Spec: catalogv1alpha1.ArtistSpec{MusicBrainzID: "69158f97-4c07-4c4e-baf8-4e4ab1ed666e", QualityProfileRef: "lossless", RootFolderRef: "music"}},
		&catalogv1alpha1.Author{ObjectMeta: meta("herbert"), Spec: catalogv1alpha1.AuthorSpec{OpenLibraryID: "OL79034A", QualityProfileRef: "ebook", RootFolderRef: "books"}},
		&catalogv1alpha1.Comic{ObjectMeta: meta("saga"), Spec: catalogv1alpha1.ComicSpec{Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "49901", QualityProfileRef: "comics", RootFolderRef: "comics"}},
	} {
		require.NoError(t, c.Create(ctx, obj))
	}

	// The controllers take the Movie's event from its feed.
	require.Eventually(t, func() bool {
		var m catalogv1alpha1.Movie
		return c.Get(ctx, client.ObjectKey{Namespace: "default", Name: "heat"}, &m) == nil && m.Status.Phase != ""
	}, 60*time.Second, 200*time.Millisecond, "the manager's controllers never took the Movie's event from its feed")

	// Every leader-only runnable has started by now; one that asked the cache
	// for an informer of a row has been refused, and counted.
	refused := func() string {
		for _, kind := range five {
			if refusals(t, kind) != before[kind] {
				return kind
			}
		}
		return ""
	}
	assert.Never(t, func() bool { return refused() != "" }, 5*time.Second, 100*time.Millisecond,
		"the cache refused an informer of a declared kind: something still asks for one")
}
