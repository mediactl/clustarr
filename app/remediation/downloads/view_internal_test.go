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
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup/rolluptest"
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

// What S24 compares of an entry is what an Episode's view reads of one.
// For each field of a download entry, changed alone on an entry that
// covers the episode -- beside a second covering entry, so that which of
// them is the active one is in play: if the view the stage renders moved,
// rollup.MovedCoverage must say the episode's coverage moved, or the
// episode is not woken for a change it shows. The other way round is
// allowed: a field compared that no view reads only wakes for nothing.
func TestS24ComparesEveryFieldAnEpisodesViewReads(t *testing.T) {
	number := catalogv1alpha1.EpisodeNumber{Season: 1, Number: 2}
	episode := &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show-s01e02"},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: 2},
	}
	at := metav1.NewTime(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	later := metav1.NewTime(at.Add(30 * time.Minute))
	base := catalogv1alpha1.DownloadEntry{ID: "first", UID: "uid-first", Phase: commonv1.DownloadPhaseDownloading, GrabbedAt: at, Episodes: []catalogv1alpha1.EpisodeNumber{number}}
	other := catalogv1alpha1.DownloadEntry{ID: "second", UID: "uid-second", Phase: commonv1.DownloadPhaseQueued, GrabbedAt: later, Episodes: []catalogv1alpha1.EpisodeNumber{number}}
	render := func(entry catalogv1alpha1.DownloadEntry) itempass.Contribution {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show"}}
		s.Status.Downloads = []catalogv1alpha1.DownloadEntry{entry, other}
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(s).Build()
		res, err := (&Stage{o: Options{Reader: c}}).view(context.Background(), &remediation.ItemView{Item: episode})
		require.NoError(t, err)
		out := res.Contribution
		out.Covering = nil // the entries themselves: what is read of them is the rest
		return out
	}
	was := render(base)
	require.NotNil(t, was.ActiveDownloadRef)
	checked := 0
	for field, changed := range rolluptest.EachFieldChanged(base, func(e catalogv1alpha1.DownloadEntry) catalogv1alpha1.DownloadEntry { return *e.DeepCopy() }) {
		if reflect.DeepEqual(was, render(changed)) {
			continue
		}
		checked++
		moved, _ := rollup.MovedCoverage([]catalogv1alpha1.DownloadEntry{base, other}, []catalogv1alpha1.DownloadEntry{changed, other}, nil, nil)
		assert.Contains(t, moved, number, "the episode's view reads an entry's %s, and S24 does not wake the episode when it alone changes", field)
	}
	assert.GreaterOrEqual(t, checked, 3, "the view moved for too few fields for this to be a test of anything (the phase, the id and the grab time at least)")
}
