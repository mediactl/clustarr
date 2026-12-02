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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// TestInitialListEventsWakeNothingUnderResume (the ADR-0025 batch, D4): a
// resumed start's work is its plan, so the cache's initial list wakes no
// key -- through a kind's own watch and through a tagged handler alike --
// while a full start's initial list wakes as it always has; an object that
// appears later wakes under either.
func TestInitialListEventsWakeNothingUnderResume(t *testing.T) {
	for _, tc := range []struct {
		mode  StartMode
		wakes bool
	}{{StartFull, true}, {StartResume, false}} {
		t.Run(string(tc.mode), func(t *testing.T) {
			w, ws, p, q := floorHarness(t)
			w.mode = tc.mode
			item := func(name string) Key { return Key{Kind: "Movie", Namespace: "media", Name: name} }
			ws.add("S1/items", &catalogv1alpha1.MediaFile{}, wakesFor(func(o client.Object) []Key { return []Key{item(o.GetName())} }))
			mux := ws.by[ws.order[0]]
			file := func(name string) client.Object {
				return &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name, ResourceVersion: "3"}}
			}
			ctx := context.Background()
			mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: file("listed"), IsInInitialList: true}, q)
			tagged := w.tagHandler("S2/tagged", wakesFor(func(o client.Object) []Key { return []Key{item("tagged-" + o.GetName())} }))
			tagged.Create(ctx, event.TypedCreateEvent[client.Object]{Object: file("listed"), IsInInitialList: true}, q)
			if tc.wakes {
				assert.Equal(t, []string{"add listed", "add tagged-listed"}, p.take(), "a full start's initial list wakes")
			} else {
				assert.Empty(t, p.take(), "a resumed start's initial list wakes nothing")
			}
			mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: file("new")}, q)
			assert.Equal(t, []string{"add new", "named MediaFile/new [new]"}, p.take(), "an object that appears wakes under either")
		})
	}
}

// TestAFileLeavingItsPathWakesItsWaiters (D9): the loop's file watch asks
// the actuators for the files waiting on a path the moment the file holding
// it moves away or goes, and adds them; the start's dry run only looks.
func TestAFileLeavingItsPathWakesItsWaiters(t *testing.T) {
	waiter := Key{Kind: KindMediaFile, Namespace: "media", Name: "waiter"}
	var asked []string
	var peeked []bool
	h := mediaFileEvents(nil, func(path string, peek bool) []Key {
		asked, peeked = append(asked, path), append(peeked, peek)
		return []Key{waiter}
	})
	file := func(path string) client.Object {
		return &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "holder"}, Spec: catalogv1alpha1.MediaFileSpec{Path: path}}
	}
	q := &syncQueue{}
	ctx := context.Background()
	h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: file("/t/a.mkv"), ObjectNew: file("/t/b.mkv")}, q)
	h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: file("/t/b.mkv"), ObjectNew: file("/t/b.mkv")}, q)
	h.Delete(ctx, event.TypedDeleteEvent[client.Object]{Object: file("/t/b.mkv")}, q)
	h.Delete(context.WithValue(ctx, dryKey{}, true), event.TypedDeleteEvent[client.Object]{Object: file("/t/c.mkv")}, q)
	assert.Equal(t, []string{"/t/a.mkv", "/t/b.mkv", "/t/c.mkv"}, asked, "a path left by a move and by a delete, and no other")
	assert.Equal(t, []bool{false, false, true}, peeked, "a dry run only looks")
	assert.Contains(t, q.added(), waiter)
}
