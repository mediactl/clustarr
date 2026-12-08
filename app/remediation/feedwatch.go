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
	"slices"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
)

// The loop's watches of the library kinds on their change feeds (the
// ADR-0025 batch, E2). A feed holds no old object: each of the kind's
// sources answers an event from the projections it declares -- the values
// its predicates compare (k8s.Projector) and, for a map from an object to
// keys, the keys the map named, kept, so a parent an object left is woken
// from the event's Previous. Sources on custom resources keep their
// informers.

// FeedFunc answers one event of a library kind's feed with keys.
type FeedFunc func(ctx context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[Key])

// keyMapper is a handler that is a map from an object to keys.
type keyMapper interface {
	MapKeys(ctx context.Context, o client.Object) []Key
}

// mapHandler is a map handler that says its map.
type mapHandler struct {
	handler.TypedEventHandler[client.Object, Key]
	m func(context.Context, client.Object) []Key
}

// MapKeys implements keyMapper.
func (h mapHandler) MapKeys(ctx context.Context, o client.Object) []Key { return h.m(ctx, o) }

// newMapHandler is the handler enqueueing m's keys, saying m.
func newMapHandler(m func(context.Context, client.Object) []Key) mapHandler {
	return mapHandler{TypedEventHandler: handler.TypedEnqueueRequestsFromMapFunc(m), m: m}
}

// mapperOf is h's map, when it is a map handler.
func mapperOf(h handlerOf) (keyMapper, bool) {
	switch v := h.(type) {
	case pureHandler:
		return mapperOf(v.handlerOf)
	case keyMapper:
		return v, true
	}
	return nil, false
}

// mappedProjection names the kept projection of a map's keys.
func mappedProjection(source string) string { return "mapped/" + source }

// mapFeed is a map handler's feed: an object first seen, or changed in a
// value its predicates compare, wakes the keys the map names for it; a
// change of those keys wakes the old ones too; a delete wakes the keys the
// map named for it last.
func mapFeed(source string, m keyMapper, pr k8s.Projector) ([]libfeed.Projection, FeedFunc) {
	mapped := mappedProjection(source)
	projs := projectionsOf(pr)
	if k8s.IsUpdatesOnly(pr) {
		// The informer's predicate passed no create and no delete: only an
		// update that moved a value it compares wakes the map's keys, and a
		// change of the keys alone wakes nothing (the map is not kept).
		return projs, func(ctx context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[Key]) {
			if e.Type != watch.Modified || e.Object == nil || !pr.PassesChanged(e.Changed) {
				return
			}
			for _, k := range m.MapKeys(ctx, e.Object) {
				q.Add(k)
			}
		}
	}
	read := func(ctx context.Context, o client.Object) string { return keysString(m.MapKeys(ctx, o)) }
	projs = append(projs, libfeed.Projection{Name: mapped, Keep: true, Read: read, Of: func(o client.Object) string {
		return read(context.Background(), o)
	}})
	return projs, func(ctx context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[Key]) {
		var keys []Key
		switch {
		case e.Type == watch.Deleted && e.Object == nil:
			keys = parseKeys(e.Previous[mapped])
		case e.Type == watch.Deleted, e.Type == watch.Added:
			keys = m.MapKeys(ctx, e.Object)
		default:
			if pr.PassesChanged(e.Changed) || e.Changed[mapped] {
				keys = m.MapKeys(ctx, e.Object)
			}
			if e.Changed[mapped] {
				keys = append(keys, parseKeys(e.Previous[mapped])...)
			}
		}
		for _, k := range keys {
			q.Add(k)
		}
	}
}

// projectionsOf is a Projector's projections as a feed's.
func projectionsOf(pr k8s.Projector) []libfeed.Projection {
	var out []libfeed.Projection
	for _, p := range pr.Projections() {
		out = append(out, libfeed.Projection{Name: p.Name, Of: p.Of})
	}
	return out
}

// keysString is keys, sorted and joined: a kept projection's value.
func keysString(keys []Key) string {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, string(k.Kind)+"/"+k.Namespace+"/"+k.Name)
	}
	slices.Sort(parts)
	return strings.Join(slices.Compact(parts), "\n")
}

// parseKeys is keysString's keys.
func parseKeys(s string) []Key {
	if s == "" {
		return nil
	}
	var out []Key
	for _, p := range strings.Split(s, "\n") {
		f := strings.SplitN(p, "/", 3)
		if len(f) == 3 {
			out = append(out, Key{Kind: KeyKind(f[0]), Namespace: f[1], Name: f[2]})
		}
	}
	return out
}

// feedOf is a library kind's source's feed: its own when it has one, else
// its map's under its predicates; an error for a source that compares old
// with new by hand and says nothing of it.
func feedOf(name string, h handlerOf, predicates []predicate.Predicate, explicit FeedFunc, explicitProjs []libfeed.Projection) ([]libfeed.Projection, FeedFunc, error) {
	if explicit != nil {
		return explicitProjs, explicit, nil
	}
	m, ok := mapperOf(h)
	if !ok {
		return nil, nil, fmt.Errorf("remediation: the library kind's source %s answers no feed: give it a Feed, or make its handler a map", name)
	}
	pr, ok := k8s.ProjectorOf(predicates)
	if !ok {
		return nil, nil, fmt.Errorf("remediation: the library kind's source %s has a predicate that is no projector", name)
	}
	projs, feed := mapFeed(name, m, pr)
	return projs, feed, nil
}

// SourceFeed is the feed the loop answers a library kind's source from: its
// own, or its map's under its projector predicates. It is how a test holds a
// source to what its informer handler woke.
func SourceFeed(s Source) ([]libfeed.Projection, FeedFunc, error) {
	return feedOf(s.Name, s.Handler, s.Predicates, s.Feed, s.Projections)
}

// feedEvent hands one feed event to every source of the kind: the floor's
// bookkeeping as for a watch event -- the event's sequence is the row's --
// and each source's feed.
func (m *watchMux) feedEvent(ctx context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[Key]) {
	obj := e.Object
	if obj == nil {
		obj = &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Namespace: e.Key.Namespace, Name: e.Key.Name}}
	}
	obj.SetResourceVersion(strconv.FormatInt(e.Seq, 10))
	var named []Key
	at, seq := m.at(obj, false, &named)
	for i := range m.subs {
		s := &m.subs[i]
		if s.feed != nil {
			s.feed(ctx, e, m.w.tagAt(q, s.name, at))
		}
	}
	m.dealt(obj, false, e.Type == watch.Deleted, seq, named)
}
