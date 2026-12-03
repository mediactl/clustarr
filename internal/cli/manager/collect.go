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

package manager

import (
	"context"
	"reflect"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
)

// libraryOwnerKinds are the kinds whose controllers set an owner reference
// on a library object: a Series on its Episodes, an Artist on its Albums,
// an Author on its Books and Audiobooks, a Comic on its Issues. Each is a
// row of the same store as its children (ADR-0030), so the collector asks
// the store whether an owner is there, and hears of its delete from the
// kind's change feed; no informer of one exists.
var libraryOwnerKinds = []schema.GroupVersionKind{
	catalogv1.GroupVersion.WithKind("Series"),
	catalogv1.GroupVersion.WithKind("Artist"),
	catalogv1.GroupVersion.WithKind("Author"),
	catalogv1.GroupVersion.WithKind("Comic"),
}

// newCollector builds the library's collector (ADR-0025, part 4): an
// owner's delete reaches it as the event the owner kind's change feed
// delivers, through a durable follower, so nothing polls. api is the
// manager's uncached reader, which alone may say an owner that is no row is
// gone; an owner that is a row is asked of the store.
func newCollector(mgr ctrl.Manager, store *library.Store, api client.Reader, positions libfeed.Positions) *readwrite.Collector {
	c := &readwrite.Collector{
		Store: store, Owners: api,
		OwnerKinds: libraryOwnerKinds, Cache: mgr.GetCache(), Scheme: mgr.GetScheme(),
	}
	c.Watch = func(ctx context.Context, gvk schema.GroupVersionKind) error {
		sch := store.Schemas().For(gvk)
		if sch == nil {
			informer, err := mgr.GetCache().GetInformerForKind(ctx, gvk)
			if err != nil {
				return err
			}
			_, err = informer.AddEventHandler(ownerEvents(c, gvk))
			return err
		}
		go func() {
			_ = libfeed.RunDeletes(ctx, libfeed.DeleteOptions{
				Store: store, Schema: sch, Source: libfeed.DeleteSource("collector", gvk.Kind), Positions: positions,
				Handle: func(_ context.Context, d libfeed.Deleted) error {
					c.OwnerDeleted(gvk, d.Key.Namespace, d.Key.Name, d.UID)
					return nil
				},
				// Run sweeps once at its start already; a follow that lost
				// deletes behind the feed's trim asks for another.
				Sweep: func(context.Context) error { c.SweepSoon(); return nil },
			})
		}()
		return nil
	}
	return c
}

// ownerSink is what an owner kind's events are reported to: the collector.
type ownerSink interface {
	OwnerDeleted(gvk schema.GroupVersionKind, namespace, name string, uid types.UID)
	SweepSoon()
}

// ownerEvents reports the owners of kind gvk that went, from that kind's
// informer:
//
//   - a delete, with the object that went;
//   - an update whose uid changed. A watch that reconnects relists, and
//     client-go reports an owner deleted and made again under its name in
//     the gap as one update from the old object to the new: the old one
//     went, and no delete says so;
//   - a delete seen without the object (a tombstone that carries none):
//     there is no uid to collect for, so the collector sweeps.
func ownerEvents(sink ownerSink, gvk schema.GroupVersionKind) toolscache.ResourceEventHandlerFuncs {
	gone := func(obj any) {
		if o := objectOf(obj); o != nil && o.GetUID() != "" {
			sink.OwnerDeleted(gvk, o.GetNamespace(), o.GetName(), o.GetUID())
			return
		}
		sink.SweepSoon()
	}
	return toolscache.ResourceEventHandlerFuncs{
		DeleteFunc: func(obj any) {
			if tombstone, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
				obj = tombstone.Obj
			}
			gone(obj)
		},
		UpdateFunc: func(oldObj, newObj any) {
			was, is := objectOf(oldObj), objectOf(newObj)
			if was == nil || is == nil || was.GetUID() == is.GetUID() {
				return
			}
			gone(was)
		},
	}
}

// objectOf is obj as an object, nil when it is none or a nil pointer in an
// interface (a tombstone can hold one).
func objectOf(obj any) client.Object {
	o, ok := obj.(client.Object)
	if !ok || o == nil {
		return nil
	}
	if v := reflect.ValueOf(o); v.Kind() == reflect.Pointer && v.IsNil() {
		return nil
	}
	return o
}
