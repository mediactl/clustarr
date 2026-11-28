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

package episode

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// The Episode's own view of its Series' entries, read off the Series in
// hand, is of the entries covering it: an entry that covers another
// episode moving changes neither its active entry nor whether a donor is
// open for it (the property S24's wake rests on, rollup.MovedCoverage).
func TestTheEpisodesDownloadViewIsOfTheEntriesCoveringIt(t *testing.T) {
	n := func(s, e int32) catalogv1alpha1.EpisodeNumber {
		return catalogv1alpha1.EpisodeNumber{Season: s, Number: e}
	}
	ep := &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show-s01e02"},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: 2},
	}
	show := func(single commonv1.DownloadPhase, purpose commonv1.DownloadPurpose) *catalogv1alpha1.Series {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show"}}
		s.Status.Downloads = []catalogv1alpha1.DownloadEntry{
			{ID: "pack", Phase: commonv1.DownloadPhaseDownloading, Episodes: []catalogv1alpha1.EpisodeNumber{n(1, 1), n(1, 2), n(1, 3)}},
			{ID: "single", Phase: single, Purpose: purpose, Episodes: []catalogv1alpha1.EpisodeNumber{n(2, 1)}},
		}
		return s
	}
	ctx := context.Background()
	active, donor := downloadView(ctx, ep, show(commonv1.DownloadPhaseQueued, ""))
	require.NotNil(t, active)
	assert.Equal(t, "pack", active.ID)
	for name, moved := range map[string]*catalogv1alpha1.Series{
		"the other entry's phase":    show(commonv1.DownloadPhaseDownloading, ""),
		"the other entry is a donor": show(commonv1.DownloadPhaseDownloading, commonv1.DownloadPurposeAudioDonor),
	} {
		a, d := downloadView(ctx, ep, moved)
		assert.Equal(t, active, a, name)
		assert.Equal(t, donor, d, name)
	}
}
