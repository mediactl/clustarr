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
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/records/recordsource"
)

// Sources implements remediation.Watcher: S29, clustarr-searches (A4.2
// step 3). A record whose item is a searchable kind wakes it -- the search
// stage incorporates the answer -- and its container too (an Episode's
// Series, an Issue's Comic), whose grab stage reads it (R7); a season
// record's item is its Series (Wave S), a volume record's its Comic
// (2026-11-10 design D10), whose search stage incorporates it and whose
// grab stage reads it. A record of a Search (an interactive search) wakes
// no item: the Search controller has its own source. S31: a planned Search
// wakes the Series it names. S32: a searchable item's own status write that
// turns it wanted, or not, wakes it. And S33: a Comic whose volumeSearch
// moved wakes its Issues, which fold the answer or stop waiting for it --
// the volume half of the loop's S24, which wakes a Series' Episodes on its
// seasonSearch.
func (s *Stage) Sources(ctrl.Manager) ([]remediation.Source, error) {
	src := recordsource.NewItems(s.o.Bus, events.BucketSearches, func(item schema.ItemRef, value []byte) []remediation.Key {
		var keys []remediation.Key
		if k, ok := itemKey(item); ok {
			keys = append(keys, k)
		}
		var rec schema.SearchRecord
		if err := json.Unmarshal(value, &rec); err == nil && rec.Container != nil {
			if k, ok := itemKey(*rec.Container); ok {
				keys = append(keys, k)
			}
		}
		return keys
	})
	out := []remediation.Source{
		{Name: "S29/" + events.BucketSearches, Raw: src},
		// S31 (Wave S): a planned Search -- a series or season search with
		// grabBest, or a comic's volume search with grabBest (design D10)
		// -- created, changed (its phase settling is the handshake) or
		// deleted wakes the container it names, at once.
		// Its Create names the container from the Search as it stands, and
		// nothing else: pure for a replay.
		{Name: "S31/Search", Object: &catalogv1alpha1.Search{}, Handler: remediation.Pure(plannedSearchWakes())},
		// S33 (design D10): a Comic's volumeSearch phase or reason moving
		// wakes its Issues at low priority.
		// It answers an update by the volume search's move: a replay names
		// every Issue.
		{
			Name: "S33/Comic", Object: &catalogv1alpha1.Comic{}, Handler: volumeWakes(s.o.Reader), Replay: comicIssues(s.o.Reader),
			Projections: volumeProjections(), Feed: volumeFeed(s.o.Reader),
		},
	}
	// S32: a searchable item's own status write that moves what this stage
	// reads of it wakes it (wantedWakes).
	for _, w := range []struct {
		kind remediation.KeyKind
		obj  client.Object
	}{
		{remediation.KindMovie, &catalogv1alpha1.Movie{}},
		{remediation.KindEpisode, &catalogv1alpha1.Episode{}},
		{remediation.KindAlbum, &catalogv1alpha1.Album{}},
		{remediation.KindBook, &catalogv1alpha1.Book{}},
		{remediation.KindAudiobook, &catalogv1alpha1.Audiobook{}},
		{remediation.KindIssue, &catalogv1alpha1.Issue{}},
	} {
		// The item itself is the one key S32 can name.
		projs, feed := wantedFeed(w.kind, s.o.Clock)
		out = append(out, remediation.Source{
			Name: "S32/" + string(w.kind), Object: w.obj, Handler: wantedWakes(w.kind, s.o.Clock), Replay: remediation.ReplaySelf(w.kind),
			Feed: feed, Projections: projs,
		})
	}
	return out, nil
}

// wantedWakes is S32's handler (smoke finding O1): an item whose own status
// write moved what the search stage reads of it -- its sweep reason
// (missing, cutoff unmet or neither) or whether an audio donor is wanted,
// both wantedcron.CandidateOf's -- is woken, so the stage plans over what
// the kind's pass just wrote. The stage runs before the kind's own pass in
// one item pass (remediation.StageOrder), so the pass that turns an item Wanted -- its
// metadata arriving, its availability or air date passing, its file going --
// searched it from the phase before; and the kinds' own watches never wake
// an item for its own phase (moviePredicate's self-loop rule), so a new
// Movie waited for the twelve-hourly sweep. The next pass reads the same
// phase, so the wake settles after one pass.
//
// Updates only: a create moves nothing, and the cache's initial list wakes
// every item through the kinds' own watches already. At low priority, the
// wanted sweep's: a cold start or an import list that turns many items
// Wanted at once queues behind a person's work, and each item's first,
// live, search still reserves the namespace's pace slot before it
// dispatches (searchplan.Decide, ADR-0019 §5.4) -- an item searched before
// goes IndexOnly -- so the wakes release no indexer burst.
func wantedWakes(kind remediation.KeyKind, clock func() time.Time) handler.TypedEventHandler[client.Object, remediation.Key] {
	clock = orNow(clock)
	return handler.TypedFuncs[client.Object, remediation.Key]{
		UpdateFunc: func(_ context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[remediation.Key]) {
			if e.ObjectOld == nil || e.ObjectNew == nil {
				return
			}
			now := clock()
			if searchReading(e.ObjectOld, now) == searchReading(e.ObjectNew, now) {
				return
			}
			k := remediation.Key{Kind: kind, Namespace: e.ObjectNew.GetNamespace(), Name: e.ObjectNew.GetName()}
			if pq, ok := q.(priorityqueue.PriorityQueue[remediation.Key]); ok {
				pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, k)
				return
			}
			q.Add(k)
		},
	}
}

// orNow is the search ledger source's injected clock, or the process's.
func orNow(clock func() time.Time) func() time.Time {
	if clock == nil {
		return time.Now
	}
	return clock
}

// wantedFeed is wantedWakes on the item kind's feed (E2): the item's search
// reading, at each event's delivery, as a projection.
func wantedFeed(kind remediation.KeyKind, clock func() time.Time) ([]libfeed.Projection, remediation.FeedFunc) {
	clock = orNow(clock)
	name := "S32/" + string(kind) + "/reading"
	projs := []libfeed.Projection{{Name: name, Of: func(o client.Object) string { return fmt.Sprintf("%#v", searchReading(o, clock())) }}}
	return projs, func(_ context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[remediation.Key]) {
		if e.Type != watch.Modified || !e.Changed[name] {
			return
		}
		k := remediation.Key{Kind: kind, Namespace: e.Key.Namespace, Name: e.Key.Name}
		if pq, ok := q.(priorityqueue.PriorityQueue[remediation.Key]); ok {
			pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, k)
			return
		}
		q.Add(k)
	}
}

// reading is what the search stage reads of an item's own status.
type reading struct {
	reason schema.SearchReason
	donor  bool
}

// searchReading is o's reading at now.
func searchReading(o client.Object, now time.Time) reading {
	c, _ := wantedcron.CandidateOf(o, now)
	return reading{reason: c.Reason, donor: c.Donor}
}

// plannedSearchWakes is S31's handler: the Series a planned Search names,
// at PriorityUser, on any create, update or delete (an update's old or new
// spec may be the planned one).
func plannedSearchWakes() handler.TypedEventHandler[client.Object, remediation.Key] {
	add := func(q workqueue.TypedRateLimitingInterface[remediation.Key], objs ...client.Object) {
		for _, o := range objs {
			srch, ok := o.(*catalogv1alpha1.Search)
			if !ok || !srch.Spec.PlannedBySeries() || srch.Spec.MediaRef.Name == "" {
				continue
			}
			// The container the Search names: a Series, or a Comic for its
			// volume search (design D10).
			kind := remediation.KindSeries
			if srch.Spec.MediaRef.Kind == commonv1.MediaKindComic {
				kind = remediation.KindComic
			}
			k := remediation.Key{Kind: kind, Namespace: srch.Namespace, Name: srch.Spec.MediaRef.Name}
			if pq, ok := q.(priorityqueue.PriorityQueue[remediation.Key]); ok {
				pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(remediation.PriorityUser)}, k)
				continue
			}
			q.Add(k)
		}
	}
	return handler.TypedFuncs[client.Object, remediation.Key]{
		CreateFunc: func(_ context.Context, e event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[remediation.Key]) {
			add(q, e.Object)
		},
		UpdateFunc: func(_ context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[remediation.Key]) {
			add(q, e.ObjectOld, e.ObjectNew)
		},
		DeleteFunc: func(_ context.Context, e event.TypedDeleteEvent[client.Object], q workqueue.TypedRateLimitingInterface[remediation.Key]) {
			add(q, e.Object)
		},
	}
}

// comicIssues is S33's Replay: every Issue of the Comic; none for a stage
// with no reader, as its handler wakes none.
func comicIssues(r client.Reader) func(context.Context, client.Object) []remediation.Key {
	if r == nil {
		return func(context.Context, client.Object) []remediation.Key { return nil }
	}
	return remediation.ContainerChildren(r, remediation.KindComic)
}

// volumeWakes is S33's handler: a Comic whose volume search's phases or
// reasons changed (rollup.SeasonSearchSignature over status.volumeSearch)
// wakes every Issue of the Comic at low priority, so each folds the answer
// into its own search or stops waiting for a volume no longer pending. The
// Issues are listed through the Comic's issue index; a stage with no
// reader wakes none.
func volumeWakes(r client.Reader) handler.TypedEventHandler[client.Object, remediation.Key] {
	return handler.TypedFuncs[client.Object, remediation.Key]{
		UpdateFunc: func(ctx context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[remediation.Key]) {
			o, ok1 := e.ObjectOld.(*catalogv1alpha1.Comic)
			n, ok2 := e.ObjectNew.(*catalogv1alpha1.Comic)
			if !ok1 || !ok2 || r == nil {
				return
			}
			if rollup.SeasonSearchSignature(o.Status.VolumeSearch) == rollup.SeasonSearchSignature(n.Status.VolumeSearch) {
				return
			}
			var list catalogv1alpha1.IssueList
			if err := r.List(ctx, &list, client.InNamespace(n.Namespace), client.MatchingFields{comic.IssueByComicRefIndex: n.Name}); err != nil {
				logging.FromContext(ctx).Warn("search: S33 could not list a comic's issues", "comic", n.Name, "err", err)
				return
			}
			for i := range list.Items {
				k := remediation.Key{Kind: remediation.KindIssue, Namespace: list.Items[i].Namespace, Name: list.Items[i].Name}
				if pq, ok := q.(priorityqueue.PriorityQueue[remediation.Key]); ok {
					pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, k)
					continue
				}
				q.Add(k)
			}
		},
	}
}

// volumeProjection is what S33 compares of a Comic on its feed.
const volumeProjection = "S33/Comic/volumeSearch"

// volumeProjections is S33's projection: the volume search's signature.
func volumeProjections() []libfeed.Projection {
	return []libfeed.Projection{{Name: volumeProjection, Of: func(o client.Object) string {
		if c, ok := o.(*catalogv1alpha1.Comic); ok {
			return strconv.FormatUint(rollup.SeasonSearchSignature(c.Status.VolumeSearch), 10)
		}
		return ""
	}}}
}

// volumeFeed is volumeWakes on the Comic's feed: a change of the volume
// search's signature wakes every Issue of the Comic at low priority.
func volumeFeed(r client.Reader) remediation.FeedFunc {
	return func(ctx context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[remediation.Key]) {
		n, ok := e.Object.(*catalogv1alpha1.Comic)
		if !ok || e.Type != watch.Modified || !e.Changed[volumeProjection] || r == nil {
			return
		}
		var list catalogv1alpha1.IssueList
		if err := r.List(ctx, &list, client.InNamespace(n.Namespace), client.MatchingFields{comic.IssueByComicRefIndex: n.Name}); err != nil {
			logging.FromContext(ctx).Warn("search: S33 could not list a comic's issues", "comic", n.Name, "err", err)
			return
		}
		for i := range list.Items {
			k := remediation.Key{Kind: remediation.KindIssue, Namespace: list.Items[i].Namespace, Name: list.Items[i].Name}
			if pq, ok := q.(priorityqueue.PriorityQueue[remediation.Key]); ok {
				pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, k)
				continue
			}
			q.Add(k)
		}
	}
}

// itemKey is a record item's loop key: a searchable kind, or a Series or
// Comic container.
func itemKey(ref schema.ItemRef) (remediation.Key, bool) {
	kind := ref.Kind
	if kind == "" || ref.Name == "" {
		return remediation.Key{}, false
	}
	kind = strings.ToUpper(kind[:1]) + kind[1:]
	if !itemread.Searchable(kind) && kind != "Series" && kind != "Comic" {
		return remediation.Key{}, false
	}
	return remediation.Key{Kind: remediation.KeyKind(kind), Namespace: ref.Namespace, Name: ref.Name}, true
}

// LedgerSource rebuilds catalog-search-normal's outstanding dispatches
// from every searchable item's searchDispatch (seq > answeredSeq) in the
// cache, after a leader change (A4.2 step 4).
type LedgerSource struct{}

var _ dispatch.KeyedSource = LedgerSource{}

// InFlight implements dispatch.KeyedSource: k's item's searchDispatch, read
// from the cache; an item the cache does not hold shows nothing in flight.
func (LedgerSource) InFlight(ctx context.Context, r client.Reader, k dispatch.Key) (int64, bool, error) {
	var o client.Object
	switch k.Kind {
	case "Movie":
		o = &catalogv1alpha1.Movie{}
	case "Episode":
		o = &catalogv1alpha1.Episode{}
	case "Album":
		o = &catalogv1alpha1.Album{}
	case "Book":
		o = &catalogv1alpha1.Book{}
	case "Audiobook":
		o = &catalogv1alpha1.Audiobook{}
	case "Issue":
		o = &catalogv1alpha1.Issue{}
	default:
		return 0, false, nil
	}
	if err := r.Get(ctx, client.ObjectKey{Namespace: k.Namespace, Name: k.Name}, o); err != nil {
		if apierrors.IsNotFound(err) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("search: read %s for the ledger audit: %w", k, err)
	}
	d := itemread.SearchDispatch(o)
	if !d.InFlight() {
		return 0, false, nil
	}
	return d.Seq, true, nil
}

// Durable implements dispatch.Source.
func (LedgerSource) Durable() string { return searchplan.Durable }

// Rebuild implements dispatch.Source.
func (LedgerSource) Rebuild(ctx context.Context, r client.Reader) ([]dispatch.Outstanding, error) {
	var out []dispatch.Outstanding
	add := func(o client.Object) {
		if d := itemread.SearchDispatch(o); d.InFlight() {
			out = append(out, dispatch.Outstanding{
				Key: dispatch.Key{Kind: itemread.Kind(o), Namespace: o.GetNamespace(), Name: o.GetName(), Sub: history.DispatchSubSearch},
				Seq: d.Seq,
			})
		}
	}
	lists := []client.ObjectList{
		&catalogv1alpha1.MovieList{}, &catalogv1alpha1.EpisodeList{}, &catalogv1alpha1.AlbumList{},
		&catalogv1alpha1.BookList{}, &catalogv1alpha1.AudiobookList{}, &catalogv1alpha1.IssueList{},
	}
	for _, l := range lists {
		// Only the items whose dispatch is in flight (a few), through the
		// index: a whole kind decoded from the row cache was the manager's
		// start-up peak (2026-11-03).
		if err := r.List(ctx, l, client.MatchingFields{itemread.SearchInFlightIndex: itemread.IndexTrue}); err != nil {
			return nil, fmt.Errorf("search: rebuild the ledger: %w", err)
		}
		switch t := l.(type) {
		case *catalogv1alpha1.MovieList:
			for i := range t.Items {
				add(&t.Items[i])
			}
		case *catalogv1alpha1.EpisodeList:
			for i := range t.Items {
				add(&t.Items[i])
			}
		case *catalogv1alpha1.AlbumList:
			for i := range t.Items {
				add(&t.Items[i])
			}
		case *catalogv1alpha1.BookList:
			for i := range t.Items {
				add(&t.Items[i])
			}
		case *catalogv1alpha1.AudiobookList:
			for i := range t.Items {
				add(&t.Items[i])
			}
		case *catalogv1alpha1.IssueList:
			for i := range t.Items {
				add(&t.Items[i])
			}
		}
	}
	return out, nil
}
