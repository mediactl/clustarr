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

// Package trailerplan decides which Movie or Series is owed a look at its
// trailer, and builds the task that asks the trailers agent for one
// (ADR-0028, the data service design §7.2). The manager decides and the
// agent does: a task carries exactly what a look reads of the item, so the
// agent reads no custom resource, and the agent's record in
// clustarr-trailers (pkg/trailers) is its answer.
//
// It is pure: the remediation loop's trailers stage gathers what Plan
// decides from, and the agent's tests build their tasks through Task.
package trailerplan

import (
	"slices"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/trailers"
	"github.com/mediactl/clustarr/pkg/version"
)

const (
	// Lapse is how long a look that was asked for is waited on before it
	// is asked for again: longer than the work stream's duplicates window
	// and than the agent's pause when the site refuses it, either of which
	// leaves a look with no answer.
	Lapse = 2 * time.Hour
	// Unready is how soon an item that is wanted, but whose metadata or
	// root folder is not known yet, is planned again: the pass that learns
	// them does not wake the item by itself.
	Unready = 5 * time.Minute
)

// Wanted is whether obj is a Movie or Series to keep a trailer for: one
// that is monitored or holds a file. ok is false for any other kind.
func Wanted(obj client.Object) (wanted, ok bool) {
	switch o := obj.(type) {
	case *catalogv1alpha1.Movie:
		return o.Status.HasFile || (o.Spec.Monitored != nil && *o.Spec.Monitored), true
	case *catalogv1alpha1.Series:
		return o.Status.EpisodeFileCount > 0 || (o.Spec.Monitored != nil && *o.Spec.Monitored), true
	}
	return false, false
}

// RootFolder is the name of the root folder obj is kept under.
func RootFolder(obj client.Object) string {
	switch o := obj.(type) {
	case *catalogv1alpha1.Movie:
		return o.Spec.RootFolderRef
	case *catalogv1alpha1.Series:
		return o.Spec.RootFolderRef
	}
	return ""
}

// Kind is the kind obj's trailer record and file are kept under
// (trailers.KindMovie, KindSeries), "" for any other object.
func Kind(obj client.Object) string {
	switch obj.(type) {
	case *catalogv1alpha1.Movie:
		return trailers.KindMovie
	case *catalogv1alpha1.Series:
		return trailers.KindSeries
	}
	return ""
}

// Task is the look of obj, a Movie or Series kept under the root folder at
// root: what the agent reads of the item, and nothing else of it. ok is
// false while there is nothing to look for -- the item's metadata has not
// been fetched, or its root folder's path is not known.
func Task(obj client.Object, root string) (task schema.TrailerLookTask, ok bool) {
	task.Item = schema.ItemRef{Ref: schema.Ref{Namespace: obj.GetNamespace(), Name: obj.GetName(), UID: string(obj.GetUID())}}
	task.Root = root
	switch o := obj.(type) {
	case *catalogv1alpha1.Movie:
		task.Item.Kind = "Movie"
		md := o.Status.Metadata
		if md == nil {
			return task, false
		}
		task.IDs = md.ExternalIDs
		if id := md.ExternalIDs["plex"]; id != "" {
			task.PlexIDs = []string{id}
		}
	case *catalogv1alpha1.Series:
		task.Item.Kind = "Series"
		md := o.Status.Metadata
		if md == nil {
			return task, false
		}
		task.IDs = md.ExternalIDs
		if id := md.ExternalIDs["plex"]; id != "" {
			task.PlexIDs = []string{id}
		}
		// Plex keeps most TV trailers on a season, and the provider's
		// extras route answers them with the show's own.
		seasons := slices.Clone(md.PlexSeasons)
		slices.SortStableFunc(seasons, func(a, b catalogv1alpha1.PlexSeasonRef) int { return int(a.Number - b.Number) })
		for _, p := range seasons {
			if p.Number > 0 && p.ID != "" {
				task.PlexIDs = append(task.PlexIDs, p.ID)
			}
		}
	default:
		return task, false
	}
	return task, root != "" && task.Item.UID != ""
}

// Input is what Plan decides from.
type Input struct {
	// Wanted is whether the item is one to keep a trailer for; Ready
	// whether there is a task to ask with (Task's ok).
	Wanted, Ready bool
	// Entry is the item's record, when it Has one.
	Entry trailers.Entry
	Has   bool
	Now   time.Time
}

// Decision is what a pass of the item does.
type Decision struct {
	// Look asks the agent for a look now, under Epoch.
	Look bool
	// Epoch tells one owed look from the next: the moment of the decision
	// it is owed for, and the lapse it is asked in. A look asked for again
	// under the same epoch is the same look.
	Epoch int64
	// Settled says no look is out for the item, as far as its record
	// tells: the agent's answer has landed, or none is owed.
	Settled bool
	// Due is when the item is planned next; zero for no timer.
	Due time.Time
}

// Plan decides one pass. An item that is not wanted has no trailer kept
// and nothing asked; one that is not ready is planned again soon; one with
// no record, or whose record's decision has lapsed, is looked at; and any
// other waits for its record to lapse.
func Plan(in Input) Decision {
	switch {
	case !in.Wanted:
		return Decision{Settled: true}
	case !in.Ready:
		return Decision{Settled: true, Due: in.Now.Add(Unready)}
	case in.Has && !in.Entry.Due(in.Now):
		return Decision{Settled: true, Due: in.Entry.DueAt()}
	}
	stood := int64(0)
	if in.Has {
		stood = in.Entry.CheckedAt.Unix()
		if in.Entry.VerifiedAt.After(in.Entry.CheckedAt) {
			stood = in.Entry.VerifiedAt.Unix()
		}
	}
	lapse := int64(Lapse / time.Second)
	return Decision{Look: true, Epoch: stood*1000 + in.Now.Unix()/lapse%1000, Due: in.Now.Add(Lapse)}
}

// LookMessage is the subject, Msg-Id and envelope of a look.
func LookMessage(t schema.TrailerLookTask, epoch int64, now time.Time) (subject, msgID string, env *events.Envelope, err error) {
	name, data, err := schema.Encode(t)
	if err != nil {
		return "", "", nil, err
	}
	kind := kindOf(t.Item.Kind)
	id := events.MsgIDForTrailerLook(kind, t.Item.UID, epoch)
	env = &events.Envelope{
		ID: id, Type: "catalog.TrailerLookTask", Schema: name, Source: "catalog@" + version.String(),
		Key: t.Item.Namespace + "/" + t.Item.Name, Time: now.UTC(), Data: data,
	}
	return events.WorkTrailerLookSubject(kind, t.Item.UID), id, env, nil
}

// kindOf is the trailers kind of an item's Kind: KindOf's, spelled for the
// message builders, which have no object.
func kindOf(itemKind string) string {
	switch itemKind {
	case "Movie":
		return trailers.KindMovie
	case "Series":
		return trailers.KindSeries
	}
	return ""
}

// KindOf is the kind a task's record and file are kept under, "" for a
// task of an item that has no trailer.
func KindOf(t schema.TrailerLookTask) string { return kindOf(t.Item.Kind) }

// Gone are the keys of the records whose items are no longer in the
// library: every key that is none of live's. It is nothing when live is
// empty -- a library that reads as empty is a cache that holds nothing yet,
// never a reason to remove every trailer.
func Gone(keys []string, live map[string]bool) []string {
	if len(live) == 0 {
		return nil
	}
	var gone []string
	for _, k := range keys {
		if !live[k] {
			gone = append(gone, k)
		}
	}
	return gone
}

// ForgetMessage is the subject, Msg-Id and envelope of the removal of the
// record at key: asked once in an hour at most.
func ForgetMessage(key string, roots []string, now time.Time) (subject, msgID string, env *events.Envelope, err error) {
	name, data, err := schema.Encode(schema.TrailerForgetTask{Key: key, Roots: roots})
	if err != nil {
		return "", "", nil, err
	}
	id := "trailers/forget/" + key + "/" + now.UTC().Format("2006010215")
	env = &events.Envelope{
		ID: id, Type: "catalog.TrailerForgetTask", Schema: name, Source: "catalog@" + version.String(),
		Key: key, Time: now.UTC(), Data: data,
	}
	kind, uid, _ := cutKey(key)
	return events.WorkTrailerForgetSubject(kind, uid), id, env, nil
}

// cutKey is a record key's kind and uid.
func cutKey(key string) (kind, uid string, ok bool) {
	for i := range len(key) {
		if key[i] == '.' {
			return key[:i], key[i+1:], true
		}
	}
	return "", key, false
}
