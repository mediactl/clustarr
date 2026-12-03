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

package remediation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/episode"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestTheFirstSeriesChangeAfterAStartWakesItsEpisodes: the Episode's watch on
// its Series (seriesMonitoredChanged, every arm an UpdateOf) answers from the
// Series' feed as the loop starts it, from the head with no initial list. A
// Series written before the start and then unmonitored is that feed's first
// sight of the row; its first change must wake, not be taken for a create.
func TestTheFirstSeriesChangeAfterAStartWakesItsEpisodes(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := createRow(t, st, "Series", &catalogv1alpha1.Series{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "show"},
		Spec:       catalogv1alpha1.SeriesSpec{TvdbID: 7, Monitored: ptr.To(true)}})

	var w rollup.Watch
	for _, c := range (&episode.Reconciler{}).Watches() {
		if _, ok := c.Object.(*catalogv1alpha1.Series); ok {
			w = c
		}
	}
	require.NotNil(t, w.Object, "the Episode watches its Series")
	w.Map = func(_ context.Context, o client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName() + "-s01e01"}}}
	}
	projs, feed, err := feedOf("Episode/Series", watchHandler(KindEpisode, w), w.Predicates, nil, nil)
	require.NoError(t, err)
	q := &wakeLog{}
	seen := followFrom(t, st, sch, func() client.Object { return &catalogv1alpha1.Series{} }, projs, feed, q)

	_, err = st.Patch(t.Context(), sch, "default", "show", []byte(`{"spec":{"monitored":false}}`), "clustarr-ui", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(seen()) >= 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, watch.Modified, seen()[0], "a change at first sight is a change")
	want := Key{Kind: KindEpisode, Namespace: "default", Name: "show-s01e01"}
	require.Eventually(t, func() bool { return len(q.woken()) > 0 }, 5*time.Second, 10*time.Millisecond,
		"the first unmonitor after a start wakes the Series' Episodes")
	assert.Equal(t, []Key{want}, q.woken())

	_, err = st.Patch(t.Context(), sch, "default", "show", []byte(`{"spec":{"monitored":true}}`), "clustarr-ui", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(q.woken()) >= 2 }, 5*time.Second, 10*time.Millisecond, "and so does the next")
}
