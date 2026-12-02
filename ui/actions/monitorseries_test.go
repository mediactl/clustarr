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
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/mediakind"
)

// unmonitoredSeries has a specials season off, season 1 off by override
// and season 2 known only from its status.
func unmonitoredSeries() *catalogv1alpha1.Series {
	return &catalogv1alpha1.Series{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "bb", ResourceVersion: "41"},
		Spec: catalogv1alpha1.SeriesSpec{
			Monitored: new(false),
			Seasons:   []catalogv1alpha1.SeasonSpec{{Number: 0, Monitored: new(false)}, {Number: 1, Monitored: new(false)}},
		},
		Status: catalogv1alpha1.SeriesStatus{Seasons: []catalogv1alpha1.SeasonStatus{{Number: 0}, {Number: 1}, {Number: 2}}},
	}
}

// The Edit dialog's seasons are every season but the specials monitored,
// the specials' entry as it was and none added for them.
func TestAllSeasonsMonitoredLeavesTheSpecials(t *testing.T) {
	require.Equal(t, []catalogv1alpha1.SeasonSpec{
		{Number: 0, Monitored: new(false)}, {Number: 1, Monitored: new(true)}, {Number: 2, Monitored: new(true)},
	}, actions.AllSeasonsMonitored(unmonitoredSeries()))
	s := unmonitoredSeries()
	s.Spec.Seasons = nil
	require.Equal(t, []catalogv1alpha1.SeasonSpec{{Number: 1, Monitored: new(true)}, {Number: 2, Monitored: new(true)}},
		actions.AllSeasonsMonitored(s))
}

// The Edit dialog's seasons go out under the series' resourceVersion, and
// only for a series.
func TestEditItemSendsSeasonsUnderTheReadResourceVersion(t *testing.T) {
	w := &fakeWriter{}
	s := unmonitoredSeries()
	_, err := actions.EditItem(t.Context(), w, "media", mediakind.Series, "bb", actions.EditRequest{
		QualityProfileRef: "hd", Monitored: new(true),
		Seasons: actions.AllSeasonsMonitored(s), ResourceVersion: s.ResourceVersion,
	})
	require.NoError(t, err)
	require.Len(t, w.patches, 1)
	require.JSONEq(t, `{"metadata":{"resourceVersion":"41"},"spec":{"qualityProfileRef":"hd","monitored":true,"seasons":[
		{"number":0,"monitored":false},{"number":1,"monitored":true},{"number":2,"monitored":true}]}}`, string(w.patches[0].data))

	_, err = actions.EditItem(t.Context(), w, "media", mediakind.Movie, "heat", actions.EditRequest{
		QualityProfileRef: "hd", Seasons: actions.AllSeasonsMonitored(s), ResourceVersion: "7",
	})
	require.ErrorIs(t, err, actions.ErrInvalid)
}
