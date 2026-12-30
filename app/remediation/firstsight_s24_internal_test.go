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
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestTheFirstCoverageChangeAfterAStartWakesTheCoveredEpisode (S24): a Series
// written before the loop's feed started, then a grab covering S01E01 is
// recorded as a pending grab. The row was seeded, so that is a diff against
// the seeded values and the covered Episode wakes.
func TestTheFirstCoverageChangeAfterAStartWakesTheCoveredEpisode(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := createRow(t, st, "Series", &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "wire"}, Spec: catalogv1alpha1.SeriesSpec{TvdbID: 7}})

	ep := &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "wire-11"},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "wire", SeasonNumber: 1, EpisodeNumber: 1},
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
		WithIndex(&catalogv1alpha1.Episode{}, series.EpisodeBySeriesRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Episode).Spec.SeriesRef}
		}).WithObjects(ep).Build()

	q := &wakeLog{}
	seen := followFrom(t, st, sch, func() client.Object { return &catalogv1alpha1.Series{} }, containerProjections(KindSeries), containerFeed(c, KindSeries), q)

	pg := catalogv1alpha1.SeriesStatus{PendingGrabs: []catalogv1alpha1.PendingGrab{{ReleaseTitle: "x", Episodes: []catalogv1alpha1.EpisodeNumber{{Season: 1, Number: 1}}, GrabAt: metav1.Now()}}}
	raw, err := json.Marshal(map[string]any{"status": pg})
	require.NoError(t, err)
	_, err = st.Patch(t.Context(), sch, "default", "wire", raw, "catalog", true)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(seen()) >= 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, watch.Modified, seen()[0], "the first change of a seeded row is a change")
	require.Eventually(t, func() bool { return len(q.woken()) > 0 }, 5*time.Second, 10*time.Millisecond,
		"the grab's covered Episode wakes")
	assert.Equal(t, []Key{{Kind: KindEpisode, Namespace: "default", Name: "wire-11"}}, q.woken())
}
