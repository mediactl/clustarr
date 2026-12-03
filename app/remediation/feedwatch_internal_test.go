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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
)

// feedEventOf is the event a feed source delivers for old becoming nw:
// each projection changed when its value moved (every one at a create and
// a delete), and a kept one's old value in Previous -- libfeed's rule.
func feedEventOf(projs []libfeed.Projection, typ watch.EventType, old, nw client.Object) libfeed.Event {
	obj := nw
	if typ == watch.Deleted {
		obj = old
	}
	e := libfeed.Event{Type: typ, Key: types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}, Object: obj, Changed: map[string]bool{}}
	for _, p := range projs {
		if typ != watch.Modified || p.Of(old) != p.Of(nw) {
			e.Changed[p.Name] = true
			if p.Keep && typ != watch.Added {
				if e.Previous == nil {
					e.Previous = map[string]string{}
				}
				e.Previous[p.Name] = p.Of(old)
			}
		}
	}
	return e
}

// woken runs one transition through h and through feed and answers what
// each added.
func woken(h handlerOf, predicates []predicate.Predicate, projs []libfeed.Projection, feed FeedFunc, typ watch.EventType, old, nw client.Object) (informer, fed []Key) {
	ctx := context.Background()
	iq, fq := &syncQueue{}, &syncQueue{}
	passes := func(f func(predicate.Predicate) bool) bool {
		for _, p := range predicates {
			if !f(p) {
				return false
			}
		}
		return true
	}
	switch typ {
	case watch.Added:
		h.Create(ctx, event.TypedCreateEvent[client.Object]{Object: nw}, iq)
	case watch.Modified:
		if passes(func(p predicate.Predicate) bool { return p.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: nw}) }) {
			h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: old, ObjectNew: nw}, iq)
		}
	case watch.Deleted:
		h.Delete(ctx, event.TypedDeleteEvent[client.Object]{Object: old}, iq)
	}
	feed(ctx, feedEventOf(projs, typ, old, nw), fq)
	return iq.added(), fq.added()
}

type transition struct {
	name    string
	typ     watch.EventType
	old, nw client.Object
}

// TestAFeedWakesWhatTheWatchDid (the ADR-0025 batch, E2; A1-4): for every
// library kind's source the loop answers from a feed, each transition -- a
// create, a change of each compared field, a change no comparison reads, a
// parent re-pointed, a delete -- wakes through the feed exactly the keys the
// informer's handler woke, the old parent included.
func TestAFeedWakesWhatTheWatchDid(t *testing.T) {
	file := func(gen int64, mutate func(*catalogv1alpha1.MediaFile)) client.Object {
		mf := &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat-file", Generation: gen},
			Spec: catalogv1alpha1.MediaFileSpec{MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}, Path: "/m/heat.mkv"}}
		if mutate != nil {
			mutate(mf)
		}
		return mf
	}
	base := file(1, nil)
	fileRows := []transition{
		{"created", watch.Added, nil, base},
		{"spec changed", watch.Modified, base, file(2, nil)},
		{"a watched annotation", watch.Modified, base, file(1, func(m *catalogv1alpha1.MediaFile) {
			m.Annotations = map[string]string{watchedAnnotations[0]: "x"}
		})},
		{"an intent annotation", watch.Modified, base, file(1, func(m *catalogv1alpha1.MediaFile) {
			m.Annotations = map[string]string{intentAnnotations[0]: "x"}
		})},
		{"a user's label", watch.Modified, base, file(1, func(m *catalogv1alpha1.MediaFile) { m.Labels = map[string]string{"mine": "y"} })},
		{"status only", watch.Modified, base, file(1, func(m *catalogv1alpha1.MediaFile) { m.Status.ProbeHash = "p2" })},
		{"moved", watch.Modified, base, file(2, func(m *catalogv1alpha1.MediaFile) { m.Spec.Path = "/m/heat (2).mkv" })},
		{"deleted", watch.Deleted, base, nil},
	}

	t.Run("S1", func(t *testing.T) {
		var profiles int
		vacated := func(path string, _ bool) []Key {
			return []Key{{Kind: KindMediaFile, Namespace: "media", Name: "waiting-on-" + path}}
		}
		projs, feed := mediaFileFeed(func() { profiles++ }, vacated)
		h := mediaFileEvents(func() { profiles++ }, vacated)
		for _, tc := range fileRows {
			before := profiles
			informer, fed := woken(h, nil, projs, feed, tc.typ, tc.old, tc.nw)
			assert.ElementsMatch(t, informer, fed, tc.name)
			assert.Equal(t, 2*((profiles-before)/2), profiles-before, "%s: the profile wake is told by both alike", tc.name)
		}
	})
	t.Run("S1/items", func(t *testing.T) {
		ir := &ItemReconciler{Items: map[KeyKind]rollup.Item{KindMovie: nil}}
		projs, feed := ir.fileWakesFeed()
		for _, tc := range append(fileRows, transition{"re-pointed", watch.Modified, base, file(2, func(m *catalogv1alpha1.MediaFile) {
			m.Spec.MediaRef.Name = "ronin"
		})}, transition{"signature", watch.Modified, base, file(1, func(m *catalogv1alpha1.MediaFile) {
			m.Status.Transcode = &catalogv1alpha1.TranscodeState{Phase: catalogv1alpha1.TranscodePhaseRunning}
		})}) {
			informer, fed := woken(ir.fileWakes(), nil, projs, feed, tc.typ, tc.old, tc.nw)
			assert.ElementsMatch(t, informer, fed, tc.name)
		}
	})
	t.Run("a map watch, a parent re-pointed", func(t *testing.T) {
		parent := func(o client.Object) []Key {
			return []Key{{Kind: KindSeries, Namespace: o.GetNamespace(), Name: o.GetLabels()["series"]}}
		}
		tier := k8s.StatusFieldChanged(func(o client.Object) string { return o.GetLabels()["tier"] })
		h := newMapHandler(func(_ context.Context, o client.Object) []Key { return parent(o) })
		pr, _ := k8s.ProjectorOf([]predicate.Predicate{tier})
		projs, feed := mapFeed("own/Episode", h, pr)
		ep := func(series, tier, other string) client.Object {
			return &catalogv1alpha1.Episode{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "e1",
				Labels: map[string]string{"series": series, "tier": tier, "other": other}}}
		}
		for _, tc := range []transition{
			{"created", watch.Added, nil, ep("show", "a", "")},
			{"compared field", watch.Modified, ep("show", "a", ""), ep("show", "b", "")},
			{"no comparison reads it", watch.Modified, ep("show", "a", ""), ep("show", "a", "z")},
			{"re-pointed", watch.Modified, ep("show", "a", ""), ep("other-show", "a", "")},
			{"deleted", watch.Deleted, ep("show", "a", ""), nil},
		} {
			informer, fed := woken(h, []predicate.Predicate{tier}, projs, feed, tc.typ, tc.old, tc.nw)
			if tc.name == "re-pointed" {
				// The informer's map handler maps old and new, the
				// predicate aside, only when the predicate passes; the
				// feed wakes a re-pointed parent whatever it compares --
				// a parent left is never missed.
				assert.ElementsMatch(t, []Key{{Kind: KindSeries, Namespace: "media", Name: "other-show"}, {Kind: KindSeries, Namespace: "media", Name: "show"}}, fed, tc.name)
				continue
			}
			assert.ElementsMatch(t, informer, fed, tc.name)
		}
	})
	t.Run("a deleted row found by the anti-join wakes its parent from what was kept", func(t *testing.T) {
		h := newMapHandler(func(_ context.Context, o client.Object) []Key {
			return []Key{{Kind: KindSeries, Namespace: o.GetNamespace(), Name: o.GetLabels()["series"]}}
		})
		pr, _ := k8s.ProjectorOf(nil)
		projs, feed := mapFeed("own/Episode", h, pr)
		old := &catalogv1alpha1.Episode{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "e1", Labels: map[string]string{"series": "show"}}}
		e := feedEventOf(projs, watch.Deleted, old, nil)
		e.Object = nil
		q := &syncQueue{}
		feed(context.Background(), e, q)
		assert.Equal(t, []Key{{Kind: KindSeries, Namespace: "media", Name: "show"}}, q.added())
	})
	_ = fmt.Sprint
}

// TestAnUpdatesOnlyWatchWakesNothingForACreateOrADelete: a watch whose
// predicate passes no create and no delete (k8s.UpdateOf; the Episode's watch
// on its Series, ADR-0030) answers its feed as the informer did: only an
// update that moved the value wakes the map's keys.
func TestAnUpdatesOnlyWatchWakesNothingForACreateOrADelete(t *testing.T) {
	series := func(profile string, labels map[string]string) client.Object {
		return &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "tv", Name: "show", Labels: labels},
			Spec: catalogv1alpha1.SeriesSpec{QualityProfileRef: profile}}
	}
	mapper := newMapHandler(func(_ context.Context, o client.Object) []Key {
		return []Key{{Kind: KindEpisode, Namespace: o.GetNamespace(), Name: o.GetName() + "-s01e01"}}
	})
	preds := []predicate.Predicate{k8s.UpdateOf(func(o client.Object) string {
		return o.(*catalogv1alpha1.Series).Spec.QualityProfileRef
	})}
	projs, feed, err := feedOf("test", mapper, preds, nil, nil)
	assert.NoError(t, err)
	for _, tc := range []transition{
		{"created", watch.Added, nil, series("hd", nil)},
		{"deleted", watch.Deleted, series("hd", nil), nil},
		{"profile changed", watch.Modified, series("hd", nil), series("uhd", nil)},
		{"another field", watch.Modified, series("hd", nil), series("hd", map[string]string{"a": "b"})},
	} {
		iq, fq := &syncQueue{}, &syncQueue{}
		if tc.typ == watch.Modified && preds[0].Update(event.UpdateEvent{ObjectOld: tc.old, ObjectNew: tc.nw}) {
			mapper.Update(context.Background(), event.TypedUpdateEvent[client.Object]{ObjectOld: tc.old, ObjectNew: tc.nw}, iq)
		}
		feed(context.Background(), feedEventOf(projs, tc.typ, tc.old, tc.nw), fq)
		assert.ElementsMatch(t, iq.added(), fq.added(), tc.name)
	}
}
