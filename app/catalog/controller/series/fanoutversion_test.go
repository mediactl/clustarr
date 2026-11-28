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

package series_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation/childsync"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// fanOutGolden is what one fixed Series fan-out leaves, by the version of
// the fan-out memo it was recorded under (childsync.Version).
var fanOutGolden = map[string]string{
	"1": "0fa3dd4a53282eac7879df36eabc6b9b512d897f2e605321e572a4f216226048",
}

// TestTheFanOutMemosVersionMovesWithWhatAFanOutLeaves: the containers' fan-
// out memo is kept in the library store (ADR-0025), so a fan-out a manager
// recorded is not run again by the next while its inputs stand. The
// fan-out's own code is an input the memo's key does not name: a change to
// what it leaves for the same Series and the same provider list must raise
// childsync.Version, or the Series already fanned out keep the old code's
// children until their metadata is refreshed or a day has passed. This
// holds one fixed fan-out to the hash recorded under the version.
func TestTheFanOutMemosVersionMovesWithWhatAFanOutLeaves(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	day := func(d int) *time.Time { return ptr.To(now.AddDate(0, 0, d)) }
	s := &catalogv1alpha1.Series{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "the-wire"},
		Spec: catalogv1alpha1.SeriesSpec{
			TvdbID: 79126, QualityProfileRef: "hd", RootFolderRef: "tv",
			AddOptions: catalogv1alpha1.SeriesAddOptions{Monitor: catalogv1alpha1.SeriesMonitorAll},
		},
	}
	fetched := []metadata.Episode{
		{SeasonNumber: 0, EpisodeNumber: 1, Title: "The Last Word", AirDate: day(-400), Runtime: 25, IDs: metadata.ExternalIDs{metadata.KeyTVDB: "300001"}},
		{SeasonNumber: 1, EpisodeNumber: 1, AbsoluteNumber: ptr.To[int32](1), Title: "The Target", Overview: "A detective talks out of turn.", AirDate: day(-300), Runtime: 62, IDs: metadata.ExternalIDs{metadata.KeyTVDB: "300002"}, PlexID: "5d9c0", PlexConsulted: true},
		{SeasonNumber: 1, EpisodeNumber: 2, AbsoluteNumber: ptr.To[int32](2), Title: "The Detail", AirDate: day(-293), Runtime: 58, PlexConsulted: true},
		{SeasonNumber: 2, EpisodeNumber: 1, Title: "Ebb Tide", AirDate: day(30)},
		{SeasonNumber: 2, EpisodeNumber: 2, Title: "TBA"},
	}
	var out []any
	for _, applied := range []bool{false, true} {
		out = append(out, series.DesiredEpisodes(s, applied, map[string]bool{"the-wire-s01e01": true}, fetched, now))
	}
	b, err := json.Marshal(out)
	require.NoError(t, err)
	sum := sha256.Sum256(b)
	got := hex.EncodeToString(sum[:])
	want, recorded := fanOutGolden[childsync.Version]
	require.True(t, recorded && want != "", "childsync.Version is %q and no fan-out is recorded under it: record %s in fanOutGolden", childsync.Version, got)
	assert.Equal(t, want, got, "a Series fan-out leaves something else for the same inputs: raise childsync.Version (app/remediation/childsync) and record the new hash under it, so the Series already fanned out are fanned out again")
}
