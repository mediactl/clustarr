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

package backlogsearch

import (
	"context"
	"fmt"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/backlog"
	seriesctl "github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
)

// A cycle over the library store (the ADR-0025 batch, A1-20): a library
// kind's backlog is read oldest first from itemread.BacklogOldestIndex's
// rows (Store.IndexFirstValues), so a cycle decodes the items it may pick
// -- each kind's due ones up to the queue's perCycle, those a candidate's
// test turns away, and a picked episode's season -- never the whole
// backlog; the queue's sizes are counts of the index rows. Movies, custom
// resources, are listed from the cache as before.

// oldestTimeLayout is the fixed-width time BacklogOldestValues writes.
const oldestTimeLayout = "2006-01-02T15:04:05Z"

// oldestFirstPage is the least page a kind's oldest backlog is read in;
// each further page doubles.
const oldestFirstPage = 8

// libraryKind is the typed object of a library kind a backlog searches,
// nil for a custom resource (a Movie).
func libraryKind(kind commonv1.MediaKind) client.Object {
	switch kind {
	case commonv1.MediaKindEpisode:
		return &catalogv1alpha1.Episode{}
	case commonv1.MediaKindAlbum:
		return &catalogv1alpha1.Album{}
	case commonv1.MediaKindBook:
		return &catalogv1alpha1.Book{}
	case commonv1.MediaKindAudiobook:
		return &catalogv1alpha1.Audiobook{}
	case commonv1.MediaKindIssue:
		return &catalogv1alpha1.Issue{}
	}
	return nil
}

// schemaOf is a library kind's store schema.
func (r *Reconciler) schemaOf(obj client.Object) (*library.Schema, error) {
	sch := r.Library.SchemaFor(r.Client.Scheme(), obj)
	if sch == nil {
		return nil, fmt.Errorf("backlogsearch: %T is no library kind", obj)
	}
	return sch, nil
}

// due is Select's test of a candidate.
func due(c backlog.Candidate, q backlog.Queue, searchChanged, now time.Time) bool {
	return !c.Granted && (c.LastLive == nil || now.Sub(*c.LastLive) >= q.Cooldown || c.LastLive.Before(searchChanged))
}

// oldest is a library kind's backlog for reason as a cycle reads it: the
// index's rows oldest first, each read and judged as candidate judges a
// listed one, until perCycle are due or the rows' last live search says no
// later one is.
func (r *Reconciler) oldest(ctx context.Context, kind commonv1.MediaKind, namespace string, reason schema.SearchReason, cfg backlog.Config,
	now time.Time, containers map[string]container,
) ([]backlog.Candidate, error) {
	proto := libraryKind(kind)
	sch, err := r.schemaOf(proto)
	if err != nil {
		return nil, err
	}
	q := cfg.Queues[reason]
	if q.PerCycle <= 0 {
		return nil, nil
	}
	prefix := string(reason) + "/"
	read := 0
	var out []backlog.Candidate
	dueN := 0
	for limit := max(2*q.PerCycle, oldestFirstPage); ; limit *= 2 {
		entries, err := r.Library.IndexFirstValues(ctx, sch, namespace, itemread.BacklogOldestIndex, prefix, limit)
		if err != nil {
			return nil, fmt.Errorf("backlogsearch: the oldest %s backlog: %w", kind, err)
		}
		for _, e := range entries[read:] {
			read++
			if at, err := time.Parse(oldestTimeLayout, strings.TrimPrefix(e.Value, prefix)); err == nil && !at.IsZero() &&
				at.After(now.Add(-q.Cooldown)) && !at.Before(cfg.SearchChanged) {
				return out, nil // no later row is due
			}
			o := proto.DeepCopyObject().(client.Object)
			if err := r.Client.Get(ctx, e.Key, o); err != nil {
				if client.IgnoreNotFound(err) != nil {
					return nil, err
				}
				continue
			}
			c, ok, err := r.candidate(ctx, o, reason, now, containers)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			out = append(out, c)
			if due(c, q, cfg.SearchChanged, now) {
				if dueN++; dueN >= q.PerCycle {
					return out, nil
				}
			}
		}
		if len(entries) < limit {
			return out, nil
		}
	}
}

// seasons adds to cands the other episodes of each season a picked episode
// is in, read through the series' episodes, so a season unit groups them as
// a cycle that listed the whole backlog did.
func (r *Reconciler) seasons(ctx context.Context, cands []backlog.Candidate, now time.Time, containers map[string]container) ([]backlog.Candidate, error) {
	type seasonKey struct {
		ns, series string
		season     int32
	}
	have := map[string]bool{}
	want := map[seasonKey]bool{}
	for _, c := range cands {
		have[string(c.Item.UID)] = true
		if c.Series != nil && c.Season != nil && *c.Season != 0 {
			want[seasonKey{c.Item.Namespace, c.Series.Name, *c.Season}] = true
		}
	}
	for k := range want {
		keys, err := k8s.Keys(ctx, r.Client, &catalogv1alpha1.EpisodeList{}, client.InNamespace(k.ns), client.MatchingFields{seriesctl.EpisodeBySeriesRefIndex: k.series})
		if err != nil {
			return nil, fmt.Errorf("backlogsearch: the episodes of %s/%s: %w", k.ns, k.series, err)
		}
		for _, key := range keys {
			var ep catalogv1alpha1.Episode
			if err := r.Client.Get(ctx, key, &ep); err != nil {
				if client.IgnoreNotFound(err) != nil {
					return nil, err
				}
				continue
			}
			if ep.Spec.SeasonNumber != k.season || have[string(ep.UID)] {
				continue
			}
			w, ok := wantedcron.CandidateOf(&ep, now)
			if !ok || w.Reason == "" {
				continue
			}
			c, ok, err := r.candidate(ctx, &ep, w.Reason, now, containers)
			if err != nil {
				return nil, err
			}
			if ok {
				have[string(ep.UID)] = true
				cands = append(cands, c)
			}
		}
	}
	return cands, nil
}

// indexCounts is each queue's size from the index rows of the library
// kinds bs searches: every row its candidates, and its due ones those whose
// last live search is past the queue's cooldown or before the search
// changed.
func (r *Reconciler) indexCounts(ctx context.Context, bs *catalogv1alpha1.BacklogSearch, cfg backlog.Config, now time.Time) (map[schema.SearchReason]backlog.Counts, error) {
	out := map[schema.SearchReason]backlog.Counts{}
	for _, kind := range searchedKinds {
		proto := libraryKind(kind)
		if proto == nil || !bs.Spec.Searches(kind) {
			continue
		}
		sch, err := r.schemaOf(proto)
		if err != nil {
			return nil, err
		}
		for reason, q := range cfg.Queues {
			prefix := string(reason) + "/"
			upper, _ := library.PrefixUpper(prefix)
			all, err := r.Library.IndexCount(ctx, sch, bs.Namespace, itemread.BacklogOldestIndex, prefix, upper)
			if err != nil {
				return nil, err
			}
			cutoff := now.Add(-q.Cooldown).UTC().Truncate(time.Second).Add(time.Second)
			if sc := cfg.SearchChanged.UTC().Truncate(time.Second); sc.After(cutoff) {
				cutoff = sc
			}
			dueN, err := r.Library.IndexCount(ctx, sch, bs.Namespace, itemread.BacklogOldestIndex, prefix, prefix+cutoff.Format(oldestTimeLayout))
			if err != nil {
				return nil, err
			}
			n := out[reason]
			n.Candidates += all
			n.Due += dueN
			out[reason] = n
		}
	}
	return out, nil
}
