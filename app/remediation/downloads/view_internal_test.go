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

package downloads

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// An Episode's view of its Series' entries reads the entries that cover it
// and no other: the property S24's wake rests on (rollup.MovedCoverage
// wakes only the Episodes a moved entry covers). A Series with a pack over
// a season and a single in another: the single moving leaves an Episode of
// the pack with the very same view, and moves the single's own.
func TestAnEpisodesViewReadsOnlyTheEntriesCoveringIt(t *testing.T) {
	ep := func(s, n int32) catalogv1alpha1.EpisodeNumber {
		return catalogv1alpha1.EpisodeNumber{Season: s, Number: n}
	}
	episode := func(name string, s, n int32) *catalogv1alpha1.Episode {
		return &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: s, EpisodeNumber: n},
		}
	}
	show := func(single commonv1.DownloadPhase) *catalogv1alpha1.Series {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show"}}
		s.Status.Downloads = []catalogv1alpha1.DownloadEntry{
			{ID: "pack", Phase: commonv1.DownloadPhaseDownloading, Episodes: []catalogv1alpha1.EpisodeNumber{ep(1, 1), ep(1, 2), ep(1, 3)}},
			{ID: "single", Phase: single, Episodes: []catalogv1alpha1.EpisodeNumber{ep(2, 1)}},
		}
		return s
	}
	view := func(s *catalogv1alpha1.Series, e *catalogv1alpha1.Episode) remediation.ItemResult {
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(s).Build()
		res, err := (&Stage{o: Options{Reader: c}}).view(context.Background(), &remediation.ItemView{Item: e})
		require.NoError(t, err)
		return res
	}
	inPack, theSingle := episode("show-s01e02", 1, 2), episode("show-s02e01", 2, 1)
	before, after := show(commonv1.DownloadPhaseQueued), show(commonv1.DownloadPhaseDownloading)

	assert.Equal(t, view(before, inPack), view(after, inPack), "an entry that does not cover the episode moved its view: S24 must then wake it for that entry too")
	require.Len(t, view(before, inPack).Contribution.Covering, 1)
	assert.NotEqual(t, view(before, theSingle), view(after, theSingle), "the episode the entry covers did not see it move")
}
