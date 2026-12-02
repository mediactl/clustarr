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
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/source"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/mediafile"
	"github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
)

// watchedAnnotations wake a file at watch priority (§3.3, S1): import's
// observed fingerprint, the DLQ projector's dead-lettered marker (folded into
// DeadLettered, §2.8) and an operator's replay request (the replay actuator,
// §3.9).
var watchedAnnotations = []string{mediafile.AnnotationObservedFingerprint, k8s.AnnotationDeadLettered, history.AnnotationReplay}

// intentAnnotations wake a file at PriorityUser (§2.9).
var intentAnnotations = catalogv1alpha1.IntentAnnotations()

// Source is one watch a planner or actuator adds to the loop's controller:
// Raw for a records waker (WatchesRawSource), else Object with Handler.
// Name dedups a source two planners both need ("S2'/Movie").
//
// Every source that watches an object is one a start can replay (the
// resumable-reconcile design §9): its Handler is declared pure (Pure), or
// it has a Replay.
type Source struct {
	Name       string
	Object     client.Object
	Handler    handler.TypedEventHandler[client.Object, Key]
	Predicates []predicate.Predicate
	Raw        source.TypedSource[Key]
	// Replay answers for the source when a start replays an object that
	// changed while no manager ran, in place of Handler and whatever its
	// Predicates say. Given the object as it stands, it returns every key
	// any of the source's handlers could name for this object now. More
	// keys than needed is allowed; a key that needs the object as it was
	// (the parent a file left) comes from the stored refs, not from here.
	// It reads the cache and does nothing else: the manager's dry-run test
	// holds it as it holds a pure handler. It is for a source whose
	// handler answers only updates, by comparing old with new, and never
	// runs for a live event -- giving such a handler a Create arm instead
	// would change what a created object wakes.
	Replay func(ctx context.Context, o client.Object) []Key
	// Feed and Projections answer the source's events when Object is a
	// library kind fed by its change feed (the ADR-0025 batch, E2), for a
	// handler that compares old with new by hand. A map handler under
	// projector predicates needs neither: its feed is worked out.
	Feed        FeedFunc
	Projections []libfeed.Projection
}

// ReplaySelf is a Replay naming the object's own key of kind: for a source
// whose handler can name no other.
func ReplaySelf(kind KeyKind) func(context.Context, client.Object) []Key {
	return func(_ context.Context, o client.Object) []Key {
		return []Key{{Kind: kind, Namespace: o.GetNamespace(), Name: o.GetName()}}
	}
}

// Watcher is a planner or actuator with sources beyond S1.
type Watcher interface {
	Sources(mgr ctrl.Manager) ([]Source, error)
}

// MapFiles adapts a map function from an object to the files it concerns.
func MapFiles(fn func(context.Context, client.Object) []types.NamespacedName) handler.TypedEventHandler[client.Object, Key] {
	// A map function from the object as it stands: pure for a replay.
	return Pure(newMapHandler(func(ctx context.Context, o client.Object) []Key {
		nns := fn(ctx, o)
		out := make([]Key, 0, len(nns))
		for _, nn := range nns {
			out = append(out, Key{Kind: KindMediaFile, Namespace: nn.Namespace, Name: nn.Name})
		}
		return out
	}))
}

// mediaFileEvents is S1's file arm: create and delete always; an update by
// fileUpdateWakes; the initial list at handler.LowPriority (TypedFuncs). A
// status-only update never maps to the file key (the self-trigger rule);
// one that changes the file's subtitles profile or phase signals
// profileWake, the slim SubtitleProfile reconciler's wake (S1', §2.13);
// S1' and the item keys of S1 are the item arm, ItemReconciler.fileWakes,
// registered on the same controller (§3.3).
func mediaFileEvents(profileWake func(), vacated func(path string, peek bool) []Key) handler.TypedEventHandler[client.Object, Key] {
	key := func(o client.Object) Key {
		return Key{Kind: KindMediaFile, Namespace: o.GetNamespace(), Name: o.GetName()}
	}
	// A file that leaves its path -- moved, or gone -- wakes the renames a
	// collision there holds (the ADR-0025 batch, D9): woken, not timed. A
	// dry run (the start's reckoning) only looks.
	freed := func(ctx context.Context, path string, q workqueue.TypedRateLimitingInterface[Key]) {
		if vacated == nil || path == "" {
			return
		}
		for _, k := range vacated(path, IsDry(ctx)) {
			q.Add(k)
		}
	}
	return handler.TypedFuncs[client.Object, Key]{
		CreateFunc: func(_ context.Context, e event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			q.Add(key(e.Object))
		},
		UpdateFunc: func(ctx context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			if was, now := filePath(e.ObjectOld), filePath(e.ObjectNew); was != now {
				freed(ctx, was, q)
			}
			if profileWake != nil && subtitleProfileSignature(e.ObjectOld) != subtitleProfileSignature(e.ObjectNew) {
				profileWake() // S1': the slim SubtitleProfile reconciler re-counts (§2.13)
			}
			wake, user := fileUpdateWakes(e.ObjectOld, e.ObjectNew)
			switch {
			case !wake:
			case user:
				addWithPriority(q, key(e.ObjectNew), PriorityUser)
			default:
				q.Add(key(e.ObjectNew))
			}
		},
		DeleteFunc: func(ctx context.Context, e event.TypedDeleteEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			freed(ctx, filePath(e.Object), q)
			if profileWake != nil && subtitleProfileSignature(e.Object) != "" {
				profileWake() // a planned file is gone: its profile counts one fewer
			}
			q.Add(key(e.Object))
		},
	}
}

// filePath is a MediaFile's spec.path, "" for any other object.
func filePath(o client.Object) string {
	if mf, ok := o.(*catalogv1alpha1.MediaFile); ok {
		return mf.Spec.Path
	}
	return ""
}

// PathWaiters is an actuator holding files back until a path frees (the
// rename actuator's collisions, D9): Vacated is the files to wake once the
// file holding path has left it, taken unless peek.
type PathWaiters interface {
	Vacated(path string, peek bool) []Key
}

// mediaFileFeed is S1's file arm on the MediaFile feed (E2): what
// mediaFileEvents compares between old and new, as projections -- the
// generation, each watched and intent annotation, the user's labels, the
// subtitle profile's signature, and the path, kept for the renames waiting
// on it (D9).
func mediaFileFeed(profileWake func(), vacated func(path string, peek bool) []Key) ([]libfeed.Projection, FeedFunc) {
	annotation := func(k string) func(client.Object) string {
		return func(o client.Object) string {
			if v, ok := o.GetAnnotations()[k]; ok {
				return v
			}
			return "\x00"
		}
	}
	projs := []libfeed.Projection{
		{Name: "S1/generation", Of: func(o client.Object) string { return strconv.FormatInt(o.GetGeneration(), 10) }},
		{Name: "S1/userLabels", Of: func(o client.Object) string { return userLabelsOf(o.GetLabels()) }},
		{Name: "S1/subtitles", Of: subtitleProfileSignature},
		{Name: "S1/path", Keep: true, Of: filePath},
	}
	for _, k := range watchedAnnotations {
		projs = append(projs, libfeed.Projection{Name: "S1/watched/" + k, Of: annotation(k)})
	}
	for _, k := range intentAnnotations {
		projs = append(projs, libfeed.Projection{Name: "S1/intent/" + k, Of: annotation(k)})
	}
	return projs, func(ctx context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[Key]) {
		k := Key{Kind: KindMediaFile, Namespace: e.Key.Namespace, Name: e.Key.Name}
		freed := func(path string) {
			if vacated == nil || path == "" {
				return
			}
			for _, w := range vacated(path, IsDry(ctx)) {
				q.Add(w)
			}
		}
		switch e.Type {
		case watch.Added:
			q.Add(k)
		case watch.Deleted:
			freed(e.Previous["S1/path"])
			if profileWake != nil && (e.Object == nil || subtitleProfileSignature(e.Object) != "") {
				profileWake()
			}
			q.Add(k)
		default:
			if e.Changed["S1/path"] {
				freed(e.Previous["S1/path"])
			}
			if profileWake != nil && e.Changed["S1/subtitles"] {
				profileWake()
			}
			wake, user := e.Changed["S1/generation"], e.Changed["S1/userLabels"]
			for _, a := range watchedAnnotations {
				wake = wake || e.Changed["S1/watched/"+a]
			}
			for _, a := range intentAnnotations {
				user = user || e.Changed["S1/intent/"+a]
			}
			switch {
			case user:
				addWithPriority(q, k, PriorityUser)
			case wake:
				q.Add(k)
			}
		}
	}
}

// userLabelsOf is labels without the loop's own, as one value.
func userLabelsOf(labels map[string]string) string {
	skip := map[string]bool{}
	for _, k := range mediafile.LoopLabelKeys {
		skip[k] = true
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		if !skip[k] {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + labels[k] + "\n")
	}
	return b.String()
}

// fileUpdateWakes is S1's update predicate: wake on a generation change, a
// watched annotation, an intent annotation or a user's label (the last two
// at PriorityUser); never on a status-only update or the loop's own labels.
func fileUpdateWakes(old, nw client.Object) (wake, user bool) {
	if old.GetGeneration() != nw.GetGeneration() {
		wake = true
	}
	differs := func(k string) bool {
		a, aok := old.GetAnnotations()[k]
		b, bok := nw.GetAnnotations()[k]
		return a != b || aok != bok
	}
	for _, k := range watchedAnnotations {
		if differs(k) {
			wake = true
		}
	}
	for _, k := range intentAnnotations {
		if differs(k) {
			wake, user = true, true
		}
	}
	if userLabelsDiffer(old.GetLabels(), nw.GetLabels()) {
		wake, user = true, true
	}
	return wake, user
}

// userLabelsDiffer reports a change to any label but the loop's own.
func userLabelsDiffer(a, b map[string]string) bool {
	skip := map[string]bool{}
	for _, k := range mediafile.LoopLabelKeys {
		skip[k] = true
	}
	for k, v := range a {
		if bv, ok := b[k]; !skip[k] && (!ok || bv != v) {
			return true
		}
	}
	for k := range b {
		if _, ok := a[k]; !skip[k] && !ok {
			return true
		}
	}
	return false
}

func addWithPriority(q workqueue.TypedRateLimitingInterface[Key], k Key, p int) {
	if pq, ok := q.(priorityqueue.PriorityQueue[Key]); ok {
		pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(p)}, k)
		return
	}
	q.Add(k)
}
