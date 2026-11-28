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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup/rolluptest"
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

// What S24 compares of an entry is what the Episode reads of one, here
// off the Series in hand: for each field of a download entry, changed
// alone on a covering entry beside a second one, a view that moved means
// rollup.MovedCoverage says the episode's coverage moved.
func TestS24ComparesEveryFieldTheEpisodesDownloadViewReads(t *testing.T) {
	number := catalogv1alpha1.EpisodeNumber{Season: 1, Number: 2}
	ep := &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show-s01e02"},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: 2},
	}
	at := metav1.NewTime(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	later := metav1.NewTime(at.Add(30 * time.Minute))
	base := catalogv1alpha1.DownloadEntry{ID: "first", UID: "uid-first", Phase: commonv1.DownloadPhaseDownloading, GrabbedAt: at, Episodes: []catalogv1alpha1.EpisodeNumber{number}}
	other := catalogv1alpha1.DownloadEntry{ID: "second", UID: "uid-second", Phase: commonv1.DownloadPhaseQueued, GrabbedAt: later, Episodes: []catalogv1alpha1.EpisodeNumber{number}}
	type view struct {
		active    string
		phase     catalogv1alpha1.EpisodePhase
		overlaid  bool
		donorOpen bool
	}
	render := func(entry catalogv1alpha1.DownloadEntry) view {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show"}}
		s.Status.Downloads = []catalogv1alpha1.DownloadEntry{entry, other}
		dl, donor := downloadView(context.Background(), ep, s)
		v := view{donorOpen: donor}
		if dl != nil {
			v.active = dl.ID
		}
		v.phase, v.overlaid = DownloadOverlay(dl)
		return v
	}
	was := render(base)
	require.Equal(t, "first", was.active)
	checked := 0
	for field, changed := range rolluptest.EachFieldChanged(base, func(e catalogv1alpha1.DownloadEntry) catalogv1alpha1.DownloadEntry { return *e.DeepCopy() }) {
		if was == render(changed) {
			continue
		}
		checked++
		moved, _ := rollup.MovedCoverage([]catalogv1alpha1.DownloadEntry{base, other}, []catalogv1alpha1.DownloadEntry{changed, other}, nil, nil)
		assert.Contains(t, moved, number, "the Episode reads an entry's %s, and S24 does not wake it when that alone changes", field)
	}
	assert.GreaterOrEqual(t, checked, 2, "the view moved for too few fields for this to be a test of anything (the phase and the grab time at least)")
}
