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

package libfeed

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// MarkedOptions configure a marked source.
type MarkedOptions struct {
	Store  *library.Store
	Schema *library.Schema
	// New is a new typed object of the kind.
	New func() client.Object
	// Consumer names the source.
	Consumer string
	// Marker is the object's mark -- a missing file's, a request
	// annotation's value -- and whether it carries one.
	Marker func(client.Object) (string, bool)
	// Index and Value name the index holding the marked objects: what the
	// start reads, the marks made while no manager ran.
	Index, Value string
}

// markedIndexWait is how often a start asks again for a marker's index the
// leader's indexer is still building.
const markedIndexWait = time.Second

// Marked is a source of the objects carrying a mark, for a controller that
// acts on the mark and removes it (the ADR-0025 batch, E3: missingfile,
// history replay, metadata refresh): at its start every object its index
// holds marked -- a bounded read of its own work set, which covers what
// was marked while no manager ran, so it needs no recorded position -- and
// from then each object whose mark appears or changes, from the kind's
// change feed. A delete takes the mark with it and asks nothing.
func Marked(o MarkedOptions) source.TypedSource[reconcile.Request] {
	return MarkedFor(o, func(key types.NamespacedName) reconcile.Request { return reconcile.Request{NamespacedName: key} })
}

// MarkedFor is Marked for a controller whose request is not a
// reconcile.Request: request makes each marked object's (one controller
// serving several kinds keys its queue by kind and name, k8s.KindRequest).
func MarkedFor[R comparable](o MarkedOptions, request func(types.NamespacedName) R) source.TypedSource[R] {
	marker := func(obj client.Object) string {
		if v, ok := o.Marker(obj); ok {
			return v
		}
		return "\x00"
	}
	feed := Source(SourceOptions[R]{
		Store: o.Store, Schema: o.Schema, New: o.New, Consumer: o.Consumer,
		Projections: []Projection{{Name: "marker", Of: marker}},
		Handle: func(_ context.Context, e Event, q workqueue.TypedRateLimitingInterface[R]) {
			if e.Type == watch.Deleted || e.Object == nil || !e.Changed["marker"] {
				return
			}
			if _, ok := o.Marker(e.Object); !ok {
				return
			}
			q.Add(request(e.Key))
		},
	})
	return &markedSource[R]{o: o, feed: feed, request: request}
}

type markedSource[R comparable] struct {
	o       MarkedOptions
	feed    source.TypedSource[R]
	request func(types.NamespacedName) R
}

func (s *markedSource[R]) String() string {
	return "library marks " + s.o.Schema.GVK.Kind + " (" + s.o.Consumer + ")"
}

// Start follows the feed from the head, then hands the index's marked set.
func (s *markedSource[R]) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[R]) error {
	if err := s.feed.Start(ctx, q); err != nil {
		return err
	}
	go func() {
		keys, err := s.marked(ctx)
		if err != nil {
			if ctx.Err() == nil {
				logging.FromContext(ctx).Error("libfeed: the marked set could not be read at the start", "kind", s.o.Schema.GVK.Kind, "consumer", s.o.Consumer, "err", err)
			}
			return
		}
		for _, k := range keys {
			q.Add(s.request(k))
		}
	}()
	return nil
}

// marked is the index's marked set, once the index is built: on the
// leader once its indexer has caught the kind up (Store.IndexReady, the
// architect's L2), else once the index is usable at all.
func (s *markedSource[R]) marked(ctx context.Context) ([]types.NamespacedName, error) {
	if ready := s.o.Store.IndexReady(s.o.Schema.GVK); ready != nil {
		select {
		case <-ready:
			return s.o.Store.IndexKeys(ctx, s.o.Schema, "", s.o.Index, s.o.Value)
		case <-ctx.Done():
			return nil, fmt.Errorf("libfeed: the %s index %s was not caught up: %w", s.o.Schema.GVK.Kind, s.o.Index, ctx.Err())
		}
	}
	for {
		usable, err := s.o.Store.IndexUsable(ctx, s.o.Schema, s.o.Index)
		if err != nil {
			return nil, err
		}
		if usable {
			return s.o.Store.IndexKeys(ctx, s.o.Schema, "", s.o.Index, s.o.Value)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("libfeed: the %s index %s was not built: %w", s.o.Schema.GVK.Kind, s.o.Index, ctx.Err())
		case <-time.After(markedIndexWait):
		}
	}
}
