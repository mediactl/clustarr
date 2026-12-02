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

package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/test/starttest"
)

// sum adds a metric vector's series whose labels hold match's.
func sum(t *testing.T, c prometheus.Collector, match map[string]string) float64 {
	t.Helper()
	ch := make(chan prometheus.Metric, 512)
	go func() { c.Collect(ch); close(ch) }()
	total := 0.0
	for m := range ch {
		var d dto.Metric
		require.NoError(t, m.Write(&d))
		ok := true
		labels := map[string]string{}
		for _, l := range d.GetLabel() {
			labels[l.GetName()] = l.GetValue()
		}
		for k, v := range match {
			if labels[k] != v {
				ok = false
			}
		}
		if !ok {
			continue
		}
		switch {
		case d.Counter != nil:
			total += d.GetCounter().GetValue()
		case d.Gauge != nil:
			total += d.GetGauge().GetValue()
		}
	}
	return total
}

// seedEpisodes makes a Series' worth of Episodes in namespace media.
func seedEpisodes(t *testing.T, admin client.Client, n int) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, client.IgnoreAlreadyExists(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "media"}})))
	for i := range n {
		require.NoError(t, admin.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: fmt.Sprintf("show-s01e%02d", i+1)},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: int32(i + 1), Monitored: ptr.To(true)},
		}))
	}
}

// TestTheManagerAsRunBuiltStartsNoLibraryInformer (the architect's review
// of the ADR-0025 batch, D1-E7, envtest 1): the manager exactly as Run
// builds it -- the guarded cache, the queried client, every registration
// -- with library objects in the store and a resumed start, runs a minute
// as the leader with no informer, index or cache read of a library kind
// refused (each would be a reader the queried wiring missed) and no error.
// Falsify with a controller that reads a library kind through the cache.
func TestTheManagerAsRunBuiltStartsNoLibraryInformer(t *testing.T) {
	env := starttest.StartEnv(t)
	admin, err := librarytest.NewClient(env.Config, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	seedEpisodes(t, admin, 12)

	o, probe, _ := managerCase(t, env.Config, starttest.EmbeddedNATS(t))
	o.Autoscale = false
	o.LeaderElect = false
	o.RemediationStart = remediation.StartResume
	refused := sum(t, metrics.LibraryInformerRefusals, nil)
	start(t, o)
	starttest.WaitForProbe(t, "http://"+probe+"/readyz")
	starttest.Hold(t, time.Minute)
	assert.Zero(t, sum(t, metrics.LibraryInformerRefusals, nil)-refused, "the manager asked its cache for a library kind")
}

// TestAStuckInvalidatorFailsClosedInTheManager (the architect's review,
// envtest 7; H2): with the manager running as Run builds it, a library
// kind's feed that cannot be read stops being cached -- the byte cache's
// follower falls behind, and past its bound the kind's entries are
// purged -- and is cached again once the feed reads. Falsify by staying
// armed (the cache keeps its bytes).
func TestAStuckInvalidatorFailsClosedInTheManager(t *testing.T) {
	env := starttest.StartEnv(t)
	admin, err := librarytest.NewClient(env.Config, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	seedEpisodes(t, admin, 6)
	store := librarytest.For(t, env.Config)

	o, probe, _ := managerCase(t, env.Config, starttest.EmbeddedNATS(t))
	o.Autoscale = false
	o.LeaderElect = false
	start(t, o)
	starttest.WaitForProbe(t, "http://"+probe+"/readyz")
	cached := func() float64 { return sum(t, metrics.LibraryCacheBytes, nil) }
	starttest.WaitUntil(t, "the manager's passes to fill the byte cache", 2*time.Minute, time.Second, func() bool { return cached() > 0 })

	_, err = store.DB().ExecContext(t.Context(), `ALTER TABLE library.change RENAME TO change_stuck`)
	require.NoError(t, err)
	restore := func() {
		_, _ = store.DB().ExecContext(context.Background(), `ALTER TABLE library.change_stuck RENAME TO change`)
	}
	defer restore()
	starttest.WaitUntil(t, "the byte cache's follower to report its lag", 2*time.Minute, time.Second, func() bool {
		return sum(t, metrics.LibraryFeedLag, map[string]string{"consumer": "bytecache", "kind": "Episode"}) > 30
	})
	starttest.WaitUntil(t, "a kind its follower cannot read to be purged from the cache", time.Minute, time.Second,
		func() bool { return cached() == 0 })

	restore()
	starttest.WaitUntil(t, "the follower to read to the head again", time.Minute, time.Second, func() bool {
		return sum(t, metrics.LibraryFeedLag, map[string]string{"consumer": "bytecache", "kind": "Episode"}) == 0
	})
}
