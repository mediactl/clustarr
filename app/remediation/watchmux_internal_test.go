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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// One watch a kind hands an event to each of the kind's sources as its own
// watch did: behind its own predicates, in the order registered, with the
// queue tagged with its name ("@start" for the initial list) and the
// priority its handler adds at. A source whose predicates refuse an event
// does not see it, and the others do.
func TestOneWatchAKindRunsEachSourceAsItsOwnWatchDid(t *testing.T) {
	q := priorityqueue.New[Key]("watchmux-test")
	t.Cleanup(q.ShutDown)
	w := newWakeTable()
	ws := newWatches(w)
	var order []string
	adds := func(name string, kind KeyKind) handler.TypedEventHandler[client.Object, Key] {
		add := func(o client.Object, q workqueue.TypedRateLimitingInterface[Key]) {
			order = append(order, name)
			q.Add(Key{Kind: kind, Namespace: o.GetNamespace(), Name: o.GetName()})
		}
		return handler.TypedFuncs[client.Object, Key]{
			CreateFunc: func(_ context.Context, e event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
				add(e.Object, q)
			},
			UpdateFunc: func(_ context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
				add(e.ObjectNew, q)
			},
			DeleteFunc: func(_ context.Context, e event.TypedDeleteEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
				add(e.Object, q)
			},
		}
	}
	updatesOnly := predicate.Funcs{
		CreateFunc: func(event.CreateEvent) bool { return false },
		DeleteFunc: func(event.DeleteEvent) bool { return false },
	}
	never := predicate.Funcs{UpdateFunc: func(event.UpdateEvent) bool { return false }}
	ws.add("first", &catalogv1alpha1.MediaFile{}, adds("first", KindMediaFile))
	ws.add("updates", &catalogv1alpha1.MediaFile{}, adds("updates", "Episode"), updatesOnly)
	ws.add("both", &catalogv1alpha1.MediaFile{}, adds("both", "Movie"), updatesOnly, never) // every predicate must pass
	ws.add("other-kind", &catalogv1alpha1.Series{}, adds("other-kind", "Series"))
	require.Len(t, ws.order, 2, "one watch a kind")
	mux := ws.by[ws.order[0]]
	require.Len(t, mux.subs, 3)

	file := &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat", ResourceVersion: "1"}}
	fileKey, episodeKey, movieKey := Key{Kind: KindMediaFile, Namespace: "media", Name: "heat"}, Key{Kind: "Episode", Namespace: "media", Name: "heat"}, Key{Kind: "Movie", Namespace: "media", Name: "heat"}
	ctx := context.Background()
	drain := func() map[Key]int {
		out := map[Key]int{}
		for q.Len() > 0 {
			k, prio, _ := q.GetWithPriority()
			out[k] = prio
			q.Done(k)
		}
		return out
	}

	// The initial list: the one source whose predicates pass creates, at
	// the low priority its handler gives the initial list.
	mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: file, IsInInitialList: true}, q)
	assert.Equal(t, []string{"first"}, order)
	assert.Equal(t, map[Key]int{fileKey: handler.LowPriority}, drain())
	assert.Equal(t, []string{"first" + StartSuffix}, w.take(fileKey))

	// An update: two sources, in the order registered; the third's second
	// predicate refuses it.
	order = nil
	newer := file.DeepCopy()
	newer.ResourceVersion = "2"
	mux.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: file, ObjectNew: newer}, q)
	assert.Equal(t, []string{"first", "updates"}, order)
	assert.Equal(t, map[Key]int{fileKey: 0, episodeKey: 0}, drain())
	assert.Equal(t, []string{"first"}, w.take(fileKey))
	assert.Equal(t, []string{"updates"}, w.take(episodeKey))
	assert.Equal(t, []string{TriggerTimer}, w.take(movieKey), "a source whose predicates refused the event added a key")

	// A delete.
	order = nil
	mux.Delete(ctx, event.TypedDeleteEvent[client.Object]{Object: file}, q)
	assert.Equal(t, []string{"first"}, order)
	drain()

	// The same three events as the informer hands them to the loop's own
	// watch of the kind (kindwatch.go), which stands where the controller's
	// own source stood: the same sources run, behind the same predicates,
	// with the same tags and at the same priorities.
	w.take(fileKey)
	in := &muxEvents{ctx: ctx, mux: mux, q: q}
	order = nil
	in.OnAdd(file, true)
	assert.Equal(t, []string{"first"}, order)
	assert.Equal(t, map[Key]int{fileKey: handler.LowPriority}, drain(), "the initial list is not told from an object that appeared")
	assert.Equal(t, []string{"first" + StartSuffix}, w.take(fileKey))
	order = nil
	in.OnAdd(file, false)
	assert.Equal(t, map[Key]int{fileKey: 0}, drain())
	assert.Equal(t, []string{"first"}, w.take(fileKey))
	order = nil
	in.OnUpdate(file, newer)
	assert.Equal(t, []string{"first", "updates"}, order)
	assert.Equal(t, map[Key]int{fileKey: 0, episodeKey: 0}, drain())
	assert.Equal(t, []string{"first"}, w.take(fileKey))
	assert.Equal(t, []string{"updates"}, w.take(episodeKey))
	order = nil
	in.OnDelete(file)
	assert.Equal(t, []string{"first"}, order)
	drain()
	// A delete the watch missed arrives as a tombstone of the object as it
	// was last seen: it is a delete of that object all the same.
	order = nil
	in.OnDelete(toolscache.DeletedFinalStateUnknown{Key: "media/heat", Obj: file})
	assert.Equal(t, []string{"first"}, order, "a tombstone's delete reached no source")
	assert.Equal(t, map[Key]int{fileKey: 0}, drain())
	// What carries no object reaches no source.
	order = nil
	in.OnAdd("not an object", false)
	in.OnUpdate(file, 7)
	in.OnDelete(toolscache.DeletedFinalStateUnknown{Key: "media/heat", Obj: "gone"})
	assert.Empty(t, order)
	assert.Empty(t, drain())
}
