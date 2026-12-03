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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestTheContainerFeedWakesWhatTheWatchDid (ADR-0030, plan task 7): S24 on a
// Series' or Comic's feed, which holds no old object, wakes through the
// kept coverage and season search the children the informer's handler woke
// from the old object and the new: the covered numbers of an entry added,
// moved or removed and of a pending grab, the changed seasons, and nothing
// for a change S24 does not read.
func TestTheContainerFeedWakesWhatTheWatchDid(t *testing.T) {
	const ns = "media"
	var children []client.Object
	for _, n := range []catalogv1alpha1.EpisodeNumber{{Season: 1, Number: 1}, {Season: 1, Number: 2}, {Season: 2, Number: 1}} {
		children = append(children, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "wire-" + string(rune('0'+n.Season)) + string(rune('0'+n.Number))},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "wire", SeasonNumber: n.Season, EpisodeNumber: n.Number},
		})
	}
	for _, n := range []string{"1", "2", "3"} {
		children = append(children, &catalogv1alpha1.Issue{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "saga-" + n},
			Spec:       catalogv1alpha1.IssueSpec{ComicRef: "saga", Number: n},
		})
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
		WithIndex(&catalogv1alpha1.Episode{}, series.EpisodeBySeriesRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Episode).Spec.SeriesRef}
		}).
		WithIndex(&catalogv1alpha1.Issue{}, comic.IssueByComicRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Issue).Spec.ComicRef}
		}).
		WithObjects(children...).Build()

	entry := func(id string, phase commonv1.DownloadPhase, eps []catalogv1alpha1.EpisodeNumber, issues ...string) catalogv1alpha1.DownloadEntry {
		return catalogv1alpha1.DownloadEntry{ID: id, Phase: phase, Episodes: eps, Issues: issues}
	}
	s1e1 := []catalogv1alpha1.EpisodeNumber{{Season: 1, Number: 1}}
	s2e1 := []catalogv1alpha1.EpisodeNumber{{Season: 2, Number: 1}}
	pend := func(title string, eps []catalogv1alpha1.EpisodeNumber, issues ...string) catalogv1alpha1.PendingGrab {
		return catalogv1alpha1.PendingGrab{ReleaseTitle: title, Episodes: eps, Issues: issues}
	}
	seasons := func(uid string, phase catalogv1alpha1.SeasonSearchPhase) *catalogv1alpha1.SeasonSearchState {
		return &catalogv1alpha1.SeasonSearchState{
			Request: catalogv1alpha1.SeasonSearchRequest{UID: uid},
			Seasons: []catalogv1alpha1.SeasonSearchSeason{{Number: 1, Phase: phase}, {Number: 2, Phase: catalogv1alpha1.SeasonSearchSearching}},
		}
	}
	show := func(mutate func(*catalogv1alpha1.SeriesStatus)) client.Object {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "wire"}}
		s.Status.Downloads = []catalogv1alpha1.DownloadEntry{entry("a", commonv1.DownloadPhaseDownloading, s1e1), entry("b", commonv1.DownloadPhaseDownloading, s2e1)}
		s.Status.SeasonSearch = seasons("u1", catalogv1alpha1.SeasonSearchSearching)
		if mutate != nil {
			mutate(&s.Status)
		}
		return s
	}
	base := show(nil)
	seriesRows := []transition{
		{"an entry moved phase", watch.Modified, base, show(func(s *catalogv1alpha1.SeriesStatus) { s.Downloads[0].Phase = commonv1.DownloadPhaseCompleted })},
		{"an entry added", watch.Modified, base, show(func(s *catalogv1alpha1.SeriesStatus) {
			s.Downloads = append(s.Downloads, entry("c", commonv1.DownloadPhaseQueued, []catalogv1alpha1.EpisodeNumber{{Season: 1, Number: 2}}))
		})},
		{"an entry removed", watch.Modified, base, show(func(s *catalogv1alpha1.SeriesStatus) { s.Downloads = s.Downloads[:1] })},
		{"a pending grab said", watch.Modified, base, show(func(s *catalogv1alpha1.SeriesStatus) { s.PendingGrabs = []catalogv1alpha1.PendingGrab{pend("x", s2e1)} })},
		{"a season finished", watch.Modified, base, show(func(s *catalogv1alpha1.SeriesStatus) {
			s.SeasonSearch = seasons("u1", catalogv1alpha1.SeasonSearchAnswered)
		})},
		{"a search replaced", watch.Modified, base, show(func(s *catalogv1alpha1.SeriesStatus) {
			s.SeasonSearch = seasons("u2", catalogv1alpha1.SeasonSearchSearching)
		})},
		{"the search cleared", watch.Modified, base, show(func(s *catalogv1alpha1.SeriesStatus) { s.SeasonSearch = nil })},
		{"a field S24 does not read", watch.Modified, base, show(func(s *catalogv1alpha1.SeriesStatus) { s.ObservedGeneration = 9 })},
	}
	projs, feed := containerProjections(KindSeries), containerFeed(c, KindSeries)
	moved := 0
	for _, tc := range seriesRows {
		t.Run("Series/"+tc.name, func(t *testing.T) {
			informer, fed := woken(containerWakes(c, KindSeries), nil, projs, feed, tc.typ, tc.old, tc.nw)
			assert.ElementsMatch(t, informer, fed)
			if len(informer) > 0 {
				moved++
			}
		})
	}
	require.Equal(t, len(seriesRows)-1, moved, "every row but the unread field wakes something: the comparison is not vacuous")

	comicWith := func(mutate func(*catalogv1alpha1.ComicStatus)) client.Object {
		s := &catalogv1alpha1.Comic{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "saga"}}
		s.Status.Downloads = []catalogv1alpha1.DownloadEntry{entry("a", commonv1.DownloadPhaseDownloading, nil, "1")}
		if mutate != nil {
			mutate(&s.Status)
		}
		return s
	}
	cbase := comicWith(nil)
	comicRows := []transition{
		{"an entry moved phase", watch.Modified, cbase, comicWith(func(s *catalogv1alpha1.ComicStatus) { s.Downloads[0].Phase = commonv1.DownloadPhaseCompleted })},
		{"an entry added", watch.Modified, cbase, comicWith(func(s *catalogv1alpha1.ComicStatus) {
			s.Downloads = append(s.Downloads, entry("b", commonv1.DownloadPhaseQueued, nil, "2"))
		})},
		{"an entry removed", watch.Modified, cbase, comicWith(func(s *catalogv1alpha1.ComicStatus) { s.Downloads = nil })},
		{"a pending grab said", watch.Modified, cbase, comicWith(func(s *catalogv1alpha1.ComicStatus) {
			s.PendingGrabs = []catalogv1alpha1.PendingGrab{pend("x", nil, "3")}
		})},
		{"a field S24 does not read", watch.Modified, cbase, comicWith(func(s *catalogv1alpha1.ComicStatus) { s.ObservedGeneration = 9 })},
	}
	cprojs, cfeed := containerProjections(KindComic), containerFeed(c, KindComic)
	moved = 0
	for _, tc := range comicRows {
		t.Run("Comic/"+tc.name, func(t *testing.T) {
			informer, fed := woken(containerWakes(c, KindComic), nil, cprojs, cfeed, tc.typ, tc.old, tc.nw)
			assert.ElementsMatch(t, informer, fed)
			if len(informer) > 0 {
				moved++
			}
		})
	}
	require.Equal(t, len(comicRows)-1, moved)
}
