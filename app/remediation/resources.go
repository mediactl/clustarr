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
	"maps"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Custom resources at a start (the resumable-reconcile design §3.3, §9). A
// resource has no sequence the loop may rely on, so it has no floor: the
// store keeps, for each, the resourceVersion whose event's wakes are
// durable (handled_rv). A start compares that with the object the cache
// holds:
//
//   - the same version: nothing happened to it while no manager ran;
//   - another, or none recorded: it changed, or appeared, and is run
//     through its kind's sources as it stands, with the keys its events
//     last woke (its refs);
//   - recorded, and no object: it was deleted, and what a start has of it
//     is its refs -- or, where its last event woke more keys than refs
//     hold (fanOutRef), its kind's sources run on a stub carrying its
//     namespace and name.
//
// A watch event writes an object's handled version as it is dealt with.
// An object no event has touched since the manager started has none
// written by that, so a start that passed every key and settled writes the
// versions it found: they are the versions whose wakes that start passed.
// Until one start has (resourcesSource has no cursor), every resource
// would read as new, and resources are not compared.

//
// The version a start compares is the one the kind's handler was handed in
// the informer's initial list (foundFirst), and the reckoning waits for
// every such handler to have dealt with its list (resourcesListed,
// kindwatch.go). A second list made at reckoning time carried what this
// manager's own controllers had written since the lease, whose live events
// the handlers had not reached yet, and those resources read as changed
// while no manager ran (talos, set 12's start, 2026-11-28). For the same
// reason a live event dealt with before the reckoning has read the store
// holds its handled version until it has (handledLive, releaseHandled).

// resourcesSource is the cursor a settled start leaves to say the custom
// resources' handled versions are recorded.
const resourcesSource = "resources"

// resourceName names an object of a watched kind.
type resourceName struct{ kind, namespace, name string }

// resourceAt is a resource as a start found it.
type resourceAt struct {
	resourceName
	version string
	// recorded is whether the store already held this version for it.
	recorded bool
}

// foundFirst notes the version of a resource as the loop's handler was
// handed it in its initial list.
func (w *wakeTable) foundFirst(kind, namespace, name, version string) {
	w.mu.Lock()
	if w.first != nil {
		w.first[resourceName{kind, namespace, name}] = version
	}
	w.mu.Unlock()
}

// handledLive notes that a watch event of a resource carrying version has
// been dealt with during a start: its handled version is that event's,
// not the one the start found it at. It reports whether it holds the
// version back: until the start's reckoning has read the stored handled
// versions, a live event's is kept here and written by the reckoning
// (releaseHandled). Written at once it would be what the reckoning reads,
// and the resource would read as changed against the version its initial
// list carried. Holding a handled version back is safe whenever: the
// event's owed rows are written first as ever, and a resource whose
// handled version is behind reads as changed, one wake more.
func (w *wakeTable) handledLive(kind, namespace, name, version string) (held bool) {
	n := resourceName{kind, namespace, name}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.live != nil {
		w.live[n] = struct{}{}
	}
	if w.held == nil {
		return false
	}
	w.held[n] = version
	return true
}

// awaitResources makes the loop keep each resource's first version and
// hold its early handled versions for a start's reckoning.
func (w *wakeTable) awaitResources() {
	w.mu.Lock()
	w.first, w.held = map[resourceName]string{}, map[resourceName]string{}
	w.mu.Unlock()
}

// releaseHandled ends the hold: the handled versions held for the
// reckoning are written, and from here a live event writes its own. The
// reckoning calls it once it has read the store, or cannot.
func (w *wakeTable) releaseHandled() {
	w.mu.Lock()
	held, progress := w.held, w.progress
	w.first, w.held = nil, nil
	if w.live != nil {
		for n := range held {
			w.live[n] = struct{}{}
		}
	}
	w.mu.Unlock()
	if progress == nil {
		return
	}
	for n, version := range held {
		progress.Handled(n.kind, n.namespace, n.name, version)
	}
}

// resourcesListedWithin is how long a start's reckoning waits for the
// loop's handlers to have dealt with the initial list of every resource
// kind. A kind's handler runs its sources on each object of the list, and
// a source that maps a root folder to its files waits for the files' rows
// first: tens of seconds on a real library. Once the start-up pass is
// gone an initial list adds nothing and this is over at once.
const resourcesListedWithin = 2 * time.Minute

// resourcesListed waits until the handler of every resource kind has
// dealt with its initial list, and reports whether all had within the
// bound.
func (w *wakeTable) resourcesListed(ctx context.Context, ws *watches, within time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		all := true
		for _, typ := range ws.order {
			if m := ws.by[typ]; !m.row && m.watch != nil && !m.watch.listed() {
				all = false
				break
			}
		}
		if all {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
}

// reckoned is what the reckoning found of the custom resources.
type reckonedResources struct {
	found []resourceAt
	gone  []resourceName
	// changed counts the resources that changed or appeared, deleted those
	// that went; wide names those whose replay reached more than refsCap
	// keys (a profile edited while no manager ran: the reckoning is then
	// the library, and the start says nothing of the cursors' precision).
	changed, deleted int
	wide             []string
	// unknown counts the resources that are keys and have no pass
	// recorded; unrecorded is their keys.
	unknown    int
	unrecorded []Key
}

// reckonResources compares each watched custom resource with what the
// store holds of it and adds to wake the keys a start that passed only
// what changed would wake for them. compare is false until a settled
// start has recorded the handled versions: the resources are then found,
// to be recorded, and nothing is named for them.
func (w *wakeTable) reckonResources(ctx context.Context, ws *watches, compare bool, list func(ctx context.Context, m *watchMux) ([]client.Object, error), wake map[Key]bool) (reckonedResources, error) {
	var out reckonedResources
	r := w.shadow.reader
	w.mu.Lock()
	first := maps.Clone(w.first)
	w.mu.Unlock()
	for _, t := range ws.order {
		m := ws.by[t]
		if m.row {
			continue
		}
		objs, err := list(ctx, m)
		if err != nil {
			return out, err
		}
		handled, err := r.Handled(ctx, m.kind)
		if err != nil {
			return out, err
		}
		_, isKey := newItemObject(KeyKind(m.kind))
		var passed map[types.NamespacedName]struct{}
		if isKey {
			if passed, err = r.Passed(ctx, m.kind); err != nil {
				return out, err
			}
		}
		here := make(map[types.NamespacedName]struct{}, len(objs))
		for _, o := range objs {
			nn := types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName()}
			here[nn] = struct{}{}
			if isKey {
				if _, ok := passed[nn]; !ok {
					out.unknown++
					out.unrecorded = append(out.unrecorded, Key{Kind: KeyKind(m.kind), Namespace: nn.Namespace, Name: nn.Name})
				}
			}
			// The version the kind's handler was handed in its initial
			// list, not the one listed now: what was written since is a
			// live event's, dealt with behind its sources' predicates. An
			// object with none appeared after that list, and is a live
			// event's whole.
			version, listed := o.GetResourceVersion(), true
			if first != nil {
				version, listed = first[resourceName{m.kind, nn.Namespace, nn.Name}]
			}
			if !listed {
				continue
			}
			at := resourceAt{resourceName: resourceName{m.kind, nn.Namespace, nn.Name}, version: version}
			at.recorded = handled[nn] == at.version
			out.found = append(out.found, at)
			if at.recorded || !compare {
				continue
			}
			out.changed++
			keys, _ := m.dry(ctx, o)
			refs, err := r.Refs(ctx, m.kind, nn.Namespace, nn.Name)
			if err != nil {
				return out, err
			}
			if len(keys) > refsCap {
				out.wide = append(out.wide, m.kind+"/"+nn.Namespace+"/"+nn.Name)
			}
			for _, k := range append(keys, refs...) {
				if k.Kind != fanOutRef { // the object is here: its sources were run on it
					wake[k] = false
				}
			}
		}
		for nn := range handled {
			if _, ok := here[nn]; ok {
				continue
			}
			out.gone = append(out.gone, resourceName{m.kind, nn.Namespace, nn.Name})
			if !compare {
				continue
			}
			out.deleted++
			refs, err := r.Refs(ctx, m.kind, nn.Namespace, nn.Name)
			if err != nil {
				return out, err
			}
			for _, k := range refs {
				if k.Kind != fanOutRef {
					wake[k] = false
					continue
				}
				// Its last event reached more keys than refs hold: the
				// kind's sources say which, from a stub of it.
				stub := m.obj.DeepCopyObject().(client.Object)
				stub.SetNamespace(nn.Namespace)
				stub.SetName(nn.Name)
				keys, _ := m.dry(ctx, stub)
				if len(keys) > refsCap {
					out.wide = append(out.wide, m.kind+"/"+nn.Namespace+"/"+nn.Name+" (deleted)")
				}
				for _, k := range keys {
					wake[k] = false
				}
			}
			if isKey {
				wake[Key{Kind: KeyKind(m.kind), Namespace: nn.Namespace, Name: nn.Name}] = false
			}
		}
	}
	return out, nil
}

// settledResources writes down what a settled start that passed every key
// has dealt with of the custom resources: each one's version as the start
// found it, unless a watch event has since written a later one, and the
// cursor that says they are recorded. It forgets the objects the
// reckoning found recorded and gone. A start that did not pass every key
// writes none of it here: its replay owes and records each as it goes --
// but it forgets the gone, once settled: the keys their replay named were
// queued by the plan and have passed (the ADR-0025 batch, D8), and a gone
// object never forgotten would be woken again at every start.
func (w *wakeTable) settledResources() {
	w.mu.Lock()
	found, live, gone := w.resources, w.live, w.gone
	w.resources, w.live, w.gone = nil, nil, nil
	progress, full := w.progress, w.passesAll
	w.mu.Unlock()
	if progress == nil {
		return
	}
	if !full {
		for _, g := range gone {
			progress.Forget(g.kind, g.namespace, g.name)
		}
		return
	}
	if found == nil {
		return
	}
	for _, at := range found {
		if _, later := live[at.resourceName]; later || at.recorded {
			continue
		}
		progress.Handled(at.kind, at.namespace, at.name, at.version)
	}
	for _, g := range gone {
		progress.Forget(g.kind, g.namespace, g.name)
	}
	progress.Floor(resourcesSource, "", 1)
}
