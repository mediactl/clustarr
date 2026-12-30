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

package search

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
)

type keysQueue struct {
	workqueue.TypedRateLimitingInterface[remediation.Key]
	keys []remediation.Key
}

func (q *keysQueue) Add(k remediation.Key) { q.keys = append(q.keys, k) }

// TestTheWantedFeedWakesWhatTheWatchDid (the ADR-0025 batch, E2): S32 on
// an item kind's feed wakes the item when, and only when, its search
// reading moves -- as its informer handler did.
func TestTheWantedFeedWakesWhatTheWatchDid(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ep := func(phase catalogv1alpha1.EpisodePhase, monitored bool) client.Object {
		return &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "e1"},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", Monitored: ptr.To(monitored)}, Status: catalogv1alpha1.EpisodeStatus{Phase: phase},
		}
	}
	h := wantedWakes(remediation.KindEpisode, clock)
	projs, feed := wantedFeed(remediation.KindEpisode, clock)
	for _, tc := range []struct {
		name    string
		old, nw client.Object
	}{
		{"turned wanted", ep(catalogv1alpha1.EpisodePhaseImported, true), ep(catalogv1alpha1.EpisodePhaseWanted, true)},
		{"still wanted", ep(catalogv1alpha1.EpisodePhaseWanted, true), ep(catalogv1alpha1.EpisodePhaseWanted, false)},
		{"no longer wanted", ep(catalogv1alpha1.EpisodePhaseWanted, true), ep(catalogv1alpha1.EpisodePhaseImported, true)},
	} {
		iq, fq := &keysQueue{}, &keysQueue{}
		h.Update(context.Background(), event.TypedUpdateEvent[client.Object]{ObjectOld: tc.old, ObjectNew: tc.nw}, iq)
		e := libfeed.Event{Type: watch.Modified, Key: types.NamespacedName{Namespace: "media", Name: "e1"}, Object: tc.nw, Changed: map[string]bool{}}
		for _, p := range projs {
			e.Changed[p.Name] = p.Of(tc.old) != p.Of(tc.nw)
		}
		feed(context.Background(), e, fq)
		assert.ElementsMatch(t, iq.keys, fq.keys, tc.name)
	}
}

// TestTheVolumeFeedWakesWhatTheWatchDid (ADR-0030, plan task 7): S33 on a
// Comic's feed wakes the Comic's Issues when, and only when, its volume
// search's phase or reason moves -- as its informer handler did.
func TestTheVolumeFeedWakesWhatTheWatchDid(t *testing.T) {
	var issues []client.Object
	for _, n := range []string{"1", "2"} {
		issues = append(issues, &catalogv1alpha1.Issue{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "saga-" + n},
			Spec:       catalogv1alpha1.IssueSpec{ComicRef: "saga", Number: n},
		})
	}
	r := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
		WithIndex(&catalogv1alpha1.Issue{}, comic.IssueByComicRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Issue).Spec.ComicRef}
		}).WithObjects(issues...).Build()
	volume := func(phase catalogv1alpha1.SeasonSearchPhase, observed int64) client.Object {
		return &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "saga"},
			Status: catalogv1alpha1.ComicStatus{
				ObservedGeneration: observed,
				VolumeSearch:       &catalogv1alpha1.SeasonSearchState{Seasons: []catalogv1alpha1.SeasonSearchSeason{{Number: 1, Phase: phase}}},
			},
		}
	}
	h := volumeWakes(r)
	projs, feed := volumeProjections(), volumeFeed(r)
	for _, tc := range []struct {
		name     string
		old, nw  client.Object
		wakeSome bool
	}{
		{"the volume answered", volume(catalogv1alpha1.SeasonSearchSearching, 1), volume(catalogv1alpha1.SeasonSearchAnswered, 1), true},
		{"a field the stage does not read", volume(catalogv1alpha1.SeasonSearchSearching, 1), volume(catalogv1alpha1.SeasonSearchSearching, 2), false},
	} {
		iq, fq := &keysQueue{}, &keysQueue{}
		h.Update(context.Background(), event.TypedUpdateEvent[client.Object]{ObjectOld: tc.old, ObjectNew: tc.nw}, iq)
		e := libfeed.Event{Type: watch.Modified, Key: types.NamespacedName{Namespace: "media", Name: "saga"}, Object: tc.nw, Changed: map[string]bool{}}
		for _, p := range projs {
			e.Changed[p.Name] = p.Of(tc.old) != p.Of(tc.nw)
		}
		feed(context.Background(), e, fq)
		assert.ElementsMatch(t, iq.keys, fq.keys, tc.name)
		assert.Equal(t, tc.wakeSome, len(fq.keys) > 0, tc.name)
	}
}
