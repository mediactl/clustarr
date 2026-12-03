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

// Internal (package episode) so it can call the unexported map function and
// predicate.
package episode

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	seriesctl "github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// builderIndexer registers the indexes the Episode's item path reads on a
// fake client builder: its own (RegisterIndexes), the loop's MediaFile
// indexes (mfindex) and the Series' Episodes (seriesctl.RegisterIndexes),
// which the remediation loop registers in production.
type builderIndexer struct{ b *fake.ClientBuilder }

func (i builderIndexer) IndexField(_ context.Context, obj client.Object, field string, fn client.IndexerFunc) error {
	i.b.WithIndex(obj, field, fn)
	return nil
}

func newFakeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	b := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
		WithStatusSubresource(&catalogv1alpha1.Episode{}, &catalogv1alpha1.Series{}).
		WithObjects(objs...)
	require.NoError(t, RegisterIndexes(context.Background(), builderIndexer{b}))
	require.NoError(t, mfindex.Register(context.Background(), builderIndexer{b}))
	require.NoError(t, seriesctl.RegisterIndexes(context.Background(), builderIndexer{b}))
	return b.Build()
}

func testSeries(name string, monitored bool) *catalogv1alpha1.Series {
	return &catalogv1alpha1.Series{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tv", Name: name},
		Spec: catalogv1alpha1.SeriesSpec{
			TvdbID: 1, QualityProfileRef: "hd", RootFolderRef: "tv",
			Monitored: new(monitored),
		},
	}
}

func testEpisode(name, series string) *catalogv1alpha1.Episode {
	aired := metav1.NewTime(time.Now().Add(-48 * time.Hour))
	return &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tv", Name: name},
		Spec: catalogv1alpha1.EpisodeSpec{
			SeriesRef: series, SeasonNumber: 1, EpisodeNumber: 1,
			Monitored: new(true),
		},
		Status: catalogv1alpha1.EpisodeStatus{AirDate: &aired},
	}
}

// A monitored, aired, missing episode of an unmonitored Series is not
// wanted: Sonarr searches an episode only when its series is monitored too.
func TestEpisodeOfAnUnmonitoredSeriesIsUnmonitored(t *testing.T) {
	for _, tc := range []struct {
		seriesMonitored bool
		want            catalogv1alpha1.EpisodePhase
	}{
		{true, catalogv1alpha1.EpisodePhaseWanted},
		{false, catalogv1alpha1.EpisodePhaseUnmonitored},
	} {
		c := newFakeClient(t, testSeries("show", tc.seriesMonitored), testEpisode("show-s01e01", "show"))
		r := &Reconciler{Client: c, Scheme: c.Scheme()}
		_, err := r.ReconcileItem(context.Background(), types.NamespacedName{Namespace: "tv", Name: "show-s01e01"})
		require.NoError(t, err)
		var got catalogv1alpha1.Episode
		require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "tv", Name: "show-s01e01"}, &got))
		assert.Equal(t, tc.want, got.Status.Phase, "series monitored=%t", tc.seriesMonitored)
	}
}

// Turning a Series' monitoring on or off wakes its episodes, and only its.
func TestMapSeriesEnqueuesItsEpisodes(t *testing.T) {
	c := newFakeClient(t,
		testEpisode("show-s01e01", "show"), testEpisode("show-s01e02", "show"), testEpisode("other-s01e01", "other"))
	r := &Reconciler{Client: c, Scheme: c.Scheme()}
	reqs := r.mapSeries(context.Background(), testSeries("show", false))
	names := make([]string, 0, len(reqs))
	for _, rq := range reqs {
		names = append(names, rq.Name)
	}
	assert.ElementsMatch(t, []string{"show-s01e01", "show-s01e02"}, names)
}

// Only a change of spec.monitored passes, never the initial sync's creates:
// the Episode source enqueues every Episode already.
func TestSeriesMonitoredChangedPredicate(t *testing.T) {
	p := seriesMonitoredChanged()
	assert.False(t, p.Create(event.CreateEvent{Object: testSeries("show", true)}))
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: testSeries("show", true), ObjectNew: testSeries("show", false)}))
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: testSeries("show", true), ObjectNew: testSeries("show", true)}))
	unset := testSeries("show", true)
	unset.Spec.Monitored = nil
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: unset, ObjectNew: testSeries("show", true)}), "unset is the default, true")
}

// oldSeriesMonitoredChanged is the hand-written predicate.Funcs the
// projection replaced (ADR-0030), kept as the oracle.
func oldSeriesMonitoredChanged() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			o, n := e.ObjectOld.(*catalogv1alpha1.Series), e.ObjectNew.(*catalogv1alpha1.Series)
			origOld, origNew := "", ""
			if o.Status.Metadata != nil {
				origOld = o.Status.Metadata.OriginalLanguage
			}
			if n.Status.Metadata != nil {
				origNew = n.Status.Metadata.OriginalLanguage
			}
			return ptr.Deref(o.Spec.Monitored, true) != ptr.Deref(n.Spec.Monitored, true) ||
				o.Spec.QualityProfileRef != n.Spec.QualityProfileRef || origOld != origNew ||
				o.Spec.AspectRatio != n.Spec.AspectRatio || !slices.Equal(o.Spec.SeasonAspectRatios, n.Spec.SeasonAspectRatios) ||
				o.Spec.AspectRatioFix != n.Spec.AspectRatioFix
		},
	}
}

// The projector form answers every transition as the old predicate did, and
// its projections are what a change feed compares.
func TestSeriesMonitoredChangedAsAProjectorAgreesWithTheHandPredicate(t *testing.T) {
	mut := map[string]func(*catalogv1alpha1.Series){
		"nothing":       func(*catalogv1alpha1.Series) {},
		"unmonitored":   func(s *catalogv1alpha1.Series) { s.Spec.Monitored = new(false) },
		"monitor unset": func(s *catalogv1alpha1.Series) { s.Spec.Monitored = nil },
		"profile":       func(s *catalogv1alpha1.Series) { s.Spec.QualityProfileRef = "uhd" },
		"language": func(s *catalogv1alpha1.Series) {
			s.Status.Metadata = &catalogv1alpha1.SeriesMetadata{OriginalLanguage: "ja"}
		},
		"aspect":     func(s *catalogv1alpha1.Series) { s.Spec.AspectRatio = catalogv1alpha1.AspectRatioFullscreen },
		"aspect fix": func(s *catalogv1alpha1.Series) { s.Spec.AspectRatioFix = "Crop" },
		"season": func(s *catalogv1alpha1.Series) {
			s.Spec.SeasonAspectRatios = []catalogv1alpha1.SeasonAspectRatio{{Number: 1}}
		},
		"title only": func(s *catalogv1alpha1.Series) { s.Annotations = map[string]string{"x": "y"} },
		"generation": func(s *catalogv1alpha1.Series) { s.Generation = 9 },
	}
	newP, oldP := seriesMonitoredChanged(), oldSeriesMonitoredChanged()
	pr, ok := k8s.ProjectorOf([]predicate.Predicate{newP})
	require.True(t, ok, "the predicate is a projector")
	assert.True(t, k8s.IsUpdatesOnly(pr), "and passes no create or delete")
	for name, m := range mut {
		for from, f := range mut {
			a, b := testSeries("show", true), testSeries("show", true)
			f(a)
			m(b)
			ev := event.UpdateEvent{ObjectOld: a, ObjectNew: b}
			assert.Equal(t, oldP.Update(ev), newP.Update(ev), "%s -> %s", from, name)
			changed := map[string]bool{}
			for _, p := range pr.Projections() {
				if p.Of(a) != p.Of(b) {
					changed[p.Name] = true
				}
			}
			assert.Equal(t, oldP.Update(ev), pr.PassesChanged(changed), "feed: %s -> %s", from, name)
		}
		c := event.CreateEvent{Object: testSeries("show", true)}
		d := event.DeleteEvent{Object: testSeries("show", true)}
		assert.False(t, newP.Create(c))
		assert.False(t, newP.Delete(d))
	}
}
