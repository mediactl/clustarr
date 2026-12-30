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

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	cataloghistory "github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// sources are the item path's sources beyond the kinds' own watches
// (A3.3 step 4): S24, the intent wakes at PriorityUser, S30, the delivery
// wakes, and each stage that is a Watcher.
func (ir *ItemReconciler) sources(mgr ctrl.Manager) ([]Source, error) {
	var out []Source
	if len(ir.Stages) == 0 {
		return out, nil
	}
	c := mgr.GetClient()
	out = append(out,
		// S24 answers an update by what moved between the old object and
		// the new: a replay, which has no old object, names every child.
		Source{
			Name: "S24/Series", Object: &catalogv1alpha1.Series{}, Handler: containerWakes(c, KindSeries), Replay: ContainerChildren(c, KindSeries),
			Projections: containerProjections(KindSeries), Feed: containerFeed(c, KindSeries),
		},
		Source{
			Name: "S24/Comic", Object: &catalogv1alpha1.Comic{}, Handler: containerWakes(c, KindComic), Replay: ContainerChildren(c, KindComic),
			Projections: containerProjections(KindComic), Feed: containerFeed(c, KindComic),
		},
	)
	for _, kind := range []KeyKind{KindMovie, KindSeries, KindAlbum, KindBook, KindAudiobook, KindComic} {
		obj, _ := newItemObject(kind)
		// The owner itself is the one key an intent can name.
		projs, feed := intentFeed(kind)
		out = append(out, Source{
			Name: "intent/" + string(kind), Object: obj, Handler: intentWakes(kind), Replay: ReplaySelf(kind),
			Feed: feed, Projections: projs,
		})
	}
	if ir.Inbox != nil {
		out = append(out, Source{Name: "S30", Raw: &chanSource[schema.ItemRef]{
			ch: ir.Inbox.Wakes(), toKey: itemRefKey, priority: PriorityUser,
		}})
	}

	if ir.BacklogWakes != nil {
		out = append(out, Source{Name: "backlog", Raw: &chanSource[schema.ItemRef]{
			ch: ir.BacklogWakes, toKey: itemRefKey, priority: 0,
		}})
	}
	if ir.DeliveryWakes != nil {
		out = append(out, Source{Name: "delivery", Raw: &chanSource[cataloghistory.Target]{
			ch: ir.DeliveryWakes, toKey: targetKey, priority: 0,
		}})
	}
	if ir.Dispatch != nil {
		// A slot freed on a search lane: its waiters ask again now, where
		// they polled the ledger every 10 s (dispatch.Ledger.Wakes).
		out = append(out, Source{Name: "ledger", Raw: &chanSource[dispatch.Key]{
			ch: ir.Dispatch.Wakes(), toKey: ledgerKey, priority: PriorityUser,
		}})
	}
	if ir.Dubs != nil {
		// The MAL-Dubs list changed (pkg/dubs): the anime whose English it
		// moved are planned again, their audio policy with them.
		// The manager's client: the source reads keys through k8s.Keys.
		out = append(out, Source{Name: "dubs", Raw: &dubSource{ix: ir.Dubs, c: mgr.GetClient()}})
	}
	for _, s := range ir.Stages {
		w, ok := s.(Watcher)
		if !ok {
			continue
		}
		srcs, err := w.Sources(mgr)
		if err != nil {
			return nil, err
		}
		out = append(out, srcs...)
	}
	return out, nil
}

// itemRefKey is an ItemRef's item key, false for a kind the loop has no key
// for.
func itemRefKey(ref schema.ItemRef) (Key, bool) {
	kind := KeyKind(ref.Kind)
	if _, ok := newItemObject(kind); !ok || ref.Name == "" {
		return Key{}, false
	}
	return Key{Kind: kind, Namespace: ref.Namespace, Name: ref.Name}, true
}

// ledgerKey is a ledger key's item key, false for any other kind.
func ledgerKey(k dispatch.Key) (Key, bool) {
	kind := KeyKind(k.Kind)
	if _, ok := newItemObject(kind); !ok || k.Name == "" {
		return Key{}, false
	}
	return Key{Kind: kind, Namespace: k.Namespace, Name: k.Name}, true
}

// targetKey is a history target's item key, false for any other kind (a
// MediaFile's delivery wakes the file path through its records).
func targetKey(t cataloghistory.Target) (Key, bool) {
	kind := KeyKind(t.Kind)
	if _, ok := newItemObject(kind); !ok || t.Name == "" {
		return Key{}, false
	}
	return Key{Kind: kind, Namespace: t.Namespace, Name: t.Name}, true
}

// intentWakes enqueues an owner at PriorityUser when one of its download
// intent annotations changed (§6.10): a person is waiting on it.
func intentWakes(kind KeyKind) handler.TypedEventHandler[client.Object, Key] {
	return handler.TypedFuncs[client.Object, Key]{
		UpdateFunc: func(_ context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			if e.ObjectOld == nil || e.ObjectNew == nil {
				return
			}
			oa, na := e.ObjectOld.GetAnnotations(), e.ObjectNew.GetAnnotations()
			for _, a := range catalogv1alpha1.DownloadIntentAnnotations() {
				ov, ook := oa[a]
				nv, nok := na[a]
				if ov != nv || ook != nok {
					addWithPriority(q, Key{Kind: kind, Namespace: e.ObjectNew.GetNamespace(), Name: e.ObjectNew.GetName()}, PriorityUser)
					return
				}
			}
		},
	}
}

// intentFeed is intentWakes on a library kind's change feed (E2), which
// holds no old object: an update that moved a download intent annotation
// -- its value, or whether it is there -- enqueues the owner at
// PriorityUser.
func intentFeed(kind KeyKind) ([]libfeed.Projection, FeedFunc) {
	name := "intent/" + string(kind) + "/annotations"
	projs := []libfeed.Projection{{Name: name, Of: downloadIntents}}
	return projs, func(_ context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[Key]) {
		if e.Type == watch.Modified && e.Object != nil && e.Changed[name] {
			addWithPriority(q, Key{Kind: kind, Namespace: e.Key.Namespace, Name: e.Key.Name}, PriorityUser)
		}
	}
}

// downloadIntents is o's download intent annotations, each that is there
// with its value: what intentWakes compares.
func downloadIntents(o client.Object) string {
	a := o.GetAnnotations()
	var b strings.Builder
	for _, k := range catalogv1alpha1.DownloadIntentAnnotations() {
		if v, ok := a[k]; ok {
			fmt.Fprintf(&b, "%s=%q\n", k, v)
		}
	}
	return b.String()
}

// containerWakes is S24 (§6.11): a Series or Comic status change that
// moved an entry or a pending grab (rollup.MovedCoverage) enqueues the
// Episodes or Issues that entry covers, in the old and the new object, so
// each re-renders its view of the entries covering it; a Series whose
// SeasonSearchSignature changed (Wave S) enqueues the changed seasons'
// Episodes at low priority.
func containerWakes(c client.Reader, kind KeyKind) handler.TypedEventHandler[client.Object, Key] {
	return handler.TypedFuncs[client.Object, Key]{
		UpdateFunc: func(ctx context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			switch kind {
			case KindSeries:
				o, ok1 := e.ObjectOld.(*catalogv1alpha1.Series)
				n, ok2 := e.ObjectNew.(*catalogv1alpha1.Series)
				if !ok1 || !ok2 {
					return
				}
				// The season search's second signature (Wave S, §7): a
				// changed season wakes its Episodes at low priority, so
				// they fold the answer or stop waiting for it.
				if rollup.SeasonSearchSignature(o.Status.SeasonSearch) != rollup.SeasonSearchSignature(n.Status.SeasonSearch) {
					for _, k := range seasonEpisodeKeys(ctx, c, n, rollup.SeasonsChanged(o.Status.SeasonSearch, n.Status.SeasonSearch)) {
						addWithPriority(q, k, handler.LowPriority)
					}
				}
				// The Episodes the entries that moved cover, old and new:
				// an Episode reads only the entries covering it.
				covered, _ := rollup.MovedCoverage(o.Status.Downloads, n.Status.Downloads, o.Status.PendingGrabs, n.Status.PendingGrabs)
				for _, k := range coveredEpisodeKeys(ctx, c, n, covered) {
					q.Add(k)
				}
			case KindComic:
				o, ok1 := e.ObjectOld.(*catalogv1alpha1.Comic)
				n, ok2 := e.ObjectNew.(*catalogv1alpha1.Comic)
				if !ok1 || !ok2 {
					return
				}
				_, covered := rollup.MovedCoverage(o.Status.Downloads, n.Status.Downloads, o.Status.PendingGrabs, n.Status.PendingGrabs)
				for _, k := range coveredIssueKeys(ctx, c, n, covered) {
					q.Add(k)
				}
			}
		},
	}
}

// containerProjections are what S24 keeps of a Series or Comic on its feed,
// which holds no old object: the coverage of its entries and pending grabs
// (rollup.Coverage) and, for a Series, its season search (rollup.SeasonSearchKept).
func containerProjections(kind KeyKind) []libfeed.Projection {
	cov := libfeed.Projection{Name: containerCoverage(kind), Keep: true, Of: func(o client.Object) string {
		switch v := o.(type) {
		case *catalogv1alpha1.Series:
			return rollup.CoverageOf(v.Status.Downloads, v.Status.PendingGrabs).Encode()
		case *catalogv1alpha1.Comic:
			return rollup.CoverageOf(v.Status.Downloads, v.Status.PendingGrabs).Encode()
		}
		return ""
	}}
	if kind != KindSeries {
		return []libfeed.Projection{cov}
	}
	return []libfeed.Projection{cov, {Name: containerSeasons, Keep: true, Of: func(o client.Object) string {
		if v, ok := o.(*catalogv1alpha1.Series); ok {
			return rollup.SeasonSearchKept(v.Status.SeasonSearch)
		}
		return ""
	}}}
}

func containerCoverage(kind KeyKind) string { return "S24/" + string(kind) + "/coverage" }

const containerSeasons = "S24/Series/seasons"

// containerFeed is containerWakes on the container's feed: the same wakes,
// from the kept values of the coverage and the seasons an update moved.
func containerFeed(c client.Reader, kind KeyKind) FeedFunc {
	cov := containerCoverage(kind)
	return func(ctx context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[Key]) {
		if e.Type != watch.Modified || e.Object == nil {
			return
		}
		switch n := e.Object.(type) {
		case *catalogv1alpha1.Series:
			if e.Changed[containerSeasons] {
				for _, k := range seasonEpisodeKeys(ctx, c, n, rollup.SeasonsChangedKept(e.Previous[containerSeasons], rollup.SeasonSearchKept(n.Status.SeasonSearch))) {
					addWithPriority(q, k, handler.LowPriority)
				}
			}
			if e.Changed[cov] {
				covered, _ := rollup.MovedCoverageOf(rollup.DecodeCoverage(e.Previous[cov]), rollup.CoverageOf(n.Status.Downloads, n.Status.PendingGrabs))
				for _, k := range coveredEpisodeKeys(ctx, c, n, covered) {
					q.Add(k)
				}
			}
		case *catalogv1alpha1.Comic:
			if e.Changed[cov] {
				_, covered := rollup.MovedCoverageOf(rollup.DecodeCoverage(e.Previous[cov]), rollup.CoverageOf(n.Status.Downloads, n.Status.PendingGrabs))
				for _, k := range coveredIssueKeys(ctx, c, n, covered) {
					q.Add(k)
				}
			}
		}
	}
}

// ContainerChildren is a Replay (Source.Replay) for a source that wakes a
// container's children by what moved in the container: every Episode of a
// Series, every Issue of a Comic, through the child's index. One
// container's children, for a container that changed while no manager ran.
func ContainerChildren(c client.Reader, kind KeyKind) func(context.Context, client.Object) []Key {
	return func(ctx context.Context, o client.Object) []Key {
		var out []Key
		switch kind {
		case KindSeries:
			var list catalogv1alpha1.EpisodeList
			if err := c.List(ctx, &list, client.InNamespace(o.GetNamespace()), client.MatchingFields{series.EpisodeBySeriesRefIndex: o.GetName()}); err != nil {
				logging.FromContext(ctx).Warn("remediation: a replay could not list a series' episodes", "series", o.GetName(), "err", err)
				return nil
			}
			for i := range list.Items {
				out = append(out, Key{Kind: KindEpisode, Namespace: list.Items[i].Namespace, Name: list.Items[i].Name})
			}
		case KindComic:
			var list catalogv1alpha1.IssueList
			if err := c.List(ctx, &list, client.InNamespace(o.GetNamespace()), client.MatchingFields{comic.IssueByComicRefIndex: o.GetName()}); err != nil {
				logging.FromContext(ctx).Warn("remediation: a replay could not list a comic's issues", "comic", o.GetName(), "err", err)
				return nil
			}
			for i := range list.Items {
				out = append(out, Key{Kind: KindIssue, Namespace: list.Items[i].Namespace, Name: list.Items[i].Name})
			}
		}
		return out
	}
}

// coveredEpisodeKeys lists s's Episodes through .spec.seriesRef and keeps
// those whose numbers are covered.
func coveredEpisodeKeys(ctx context.Context, c client.Reader, s *catalogv1alpha1.Series, covered []catalogv1alpha1.EpisodeNumber) []Key {
	if len(covered) == 0 {
		return nil
	}
	var list catalogv1alpha1.EpisodeList
	if err := c.List(ctx, &list, client.InNamespace(s.Namespace), client.MatchingFields{series.EpisodeBySeriesRefIndex: s.Name}); err != nil {
		logging.FromContext(ctx).Warn("remediation: S24 could not list a series' episodes", "series", s.Name, "err", err)
		return nil
	}
	var out []Key
	for i := range list.Items {
		ep := &list.Items[i]
		n := catalogv1alpha1.EpisodeNumber{Season: ep.Spec.SeasonNumber, Number: ep.Spec.EpisodeNumber}
		if slices.Contains(covered, n) {
			out = append(out, Key{Kind: KindEpisode, Namespace: ep.Namespace, Name: ep.Name})
		}
	}
	return out
}

// seasonEpisodeKeys lists s's Episodes through .spec.seriesRef and keeps
// those of the given seasons.
func seasonEpisodeKeys(ctx context.Context, c client.Reader, s *catalogv1alpha1.Series, seasons []int32) []Key {
	if len(seasons) == 0 {
		return nil
	}
	var list catalogv1alpha1.EpisodeList
	if err := c.List(ctx, &list, client.InNamespace(s.Namespace), client.MatchingFields{series.EpisodeBySeriesRefIndex: s.Name}); err != nil {
		logging.FromContext(ctx).Warn("remediation: S24 could not list a series' episodes", "series", s.Name, "err", err)
		return nil
	}
	var out []Key
	for i := range list.Items {
		ep := &list.Items[i]
		if slices.Contains(seasons, ep.Spec.SeasonNumber) {
			out = append(out, Key{Kind: KindEpisode, Namespace: ep.Namespace, Name: ep.Name})
		}
	}
	return out
}

// coveredIssueKeys lists c's Issues through .spec.comicRef and keeps those
// whose numbers are covered.
func coveredIssueKeys(ctx context.Context, c client.Reader, co *catalogv1alpha1.Comic, covered []string) []Key {
	if len(covered) == 0 {
		return nil
	}
	var list catalogv1alpha1.IssueList
	if err := c.List(ctx, &list, client.InNamespace(co.Namespace), client.MatchingFields{comic.IssueByComicRefIndex: co.Name}); err != nil {
		logging.FromContext(ctx).Warn("remediation: S24 could not list a comic's issues", "comic", co.Name, "err", err)
		return nil
	}
	var out []Key
	for i := range list.Items {
		iss := &list.Items[i]
		if slices.Contains(covered, iss.Spec.Number) {
			out = append(out, Key{Kind: KindIssue, Namespace: iss.Namespace, Name: iss.Name})
		}
	}
	return out
}

// dubSource wakes, at handler.LowPriority, the items whose English the
// MAL-Dubs list's last change moved (dubs.Index.TakeChange): an anime Movie,
// and an anime Series with its Episodes, whose passes resolve their audio
// policy (decision.ForDub) and decide status.audio and the cutoff. The
// first list read moves every anime from Ungoverned; on talos that was 508
// series and 28 films, whose state no other change would have woken.
type dubSource struct {
	ix *dubs.Index
	c  client.Reader
	// w keeps the list's cursor (buckets.go); nil keeps none, and every
	// first read wakes every anime.
	w *wakeTable
}

var _ source.TypedSource[Key] = (*dubSource)(nil)

// Start implements source.TypedSource.
func (s *dubSource) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.ix.Changes():
				ch := s.ix.Take()
				all, ids := ch.All, ch.IDs
				if all && s.w.inputIs(dubsInput, ch.Digest) {
					// The first read, of the list the last manager had
					// finished with: no item at rest was planned under
					// another. What this process asked before the read
					// was answered "not known", and is planned again.
					all, ids = ch.UnreadNoID, ch.Unread
				}
				keys := s.keys(ctx, all, ids)
				if pq, ok := q.(priorityqueue.PriorityQueue[Key]); ok && len(keys) > 0 {
					pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, keys...)
				} else {
					for _, k := range keys {
						q.Add(k)
					}
				}
				// After the adds, each owed before it was made: the list
				// whose wakes are durable.
				s.w.inputAt(dubsInput, ch.Digest)
			}
		}
	}()
	return nil
}

// keys are the anime items a change moved: all of them, or those whose MAL
// id is among ids -- read as keys through the anime and MAL indexes
// (itemread.AnimeIndex, MALIndex), never a kind decoded whole (2026-11-03:
// every Series and Movie at the manager's start).
func (s *dubSource) keys(ctx context.Context, all bool, ids map[int]struct{}) []Key {
	log := logging.FromContext(ctx)
	var out []Key
	for _, nn := range s.moved(ctx, &catalogv1alpha1.SeriesList{}, all, ids) {
		out = append(out, Key{Kind: KindSeries, Namespace: nn.Namespace, Name: nn.Name})
		eps, err := k8s.Keys(ctx, s.c, &catalogv1alpha1.EpisodeList{}, client.InNamespace(nn.Namespace), client.MatchingFields{series.EpisodeBySeriesRefIndex: nn.Name})
		if err != nil {
			log.Warn("remediation: the MAL-Dubs source could not list a series' episodes", "series", nn.Name, "err", err)
			continue
		}
		for _, ep := range eps {
			out = append(out, Key{Kind: KindEpisode, Namespace: ep.Namespace, Name: ep.Name})
		}
	}
	for _, nn := range s.moved(ctx, &catalogv1alpha1.MovieList{}, all, ids) {
		out = append(out, Key{Kind: KindMovie, Namespace: nn.Namespace, Name: nn.Name})
	}
	return out
}

// moved lists the anime of list's kind a change moved: every anime when
// all, else those whose MAL id is among ids (dubs.Moved's rule, through the
// indexes).
func (s *dubSource) moved(ctx context.Context, list client.ObjectList, all bool, ids map[int]struct{}) []types.NamespacedName {
	log := logging.FromContext(ctx)
	if all {
		keys, err := k8s.Keys(ctx, s.c, list, client.MatchingFields{itemread.AnimeIndex: itemread.IndexTrue})
		if err != nil {
			log.Warn("remediation: the MAL-Dubs source could not list the anime", "kind", fmt.Sprintf("%T", list), "err", err)
		}
		return keys
	}
	var out []types.NamespacedName
	for id := range ids {
		keys, err := k8s.Keys(ctx, s.c, list, client.MatchingFields{itemread.MALIndex: strconv.Itoa(id)})
		if err != nil {
			log.Warn("remediation: the MAL-Dubs source could not list an anime by MAL id", "mal", id, "err", err)
			continue
		}
		out = append(out, keys...)
	}
	return out
}

// String implements fmt.Stringer for the controller's logs.
func (s *dubSource) String() string { return "remediation MAL-Dubs source" }

// chanSource adapts a leader-local wake channel to a loop source: each
// value maps to a key, added at priority.
type chanSource[T any] struct {
	ch       <-chan T
	toKey    func(T) (Key, bool)
	priority int
}

var _ source.TypedSource[Key] = (*chanSource[schema.ItemRef])(nil)

// Start implements source.TypedSource.
func (s *chanSource[T]) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case v, ok := <-s.ch:
				if !ok {
					return
				}
				if k, ok := s.toKey(v); ok {
					addWithPriority(q, k, s.priority)
				}
			}
		}
	}()
	return nil
}

// String implements fmt.Stringer for the controller's logs.
func (s *chanSource[T]) String() string { return "remediation channel source" }
