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

// Package controller is the manager's half of recommendations (the
// recommendations design, 2026-12-16): a pass, on the lease holder, that
// reads the Plex server's watch history, finds what each person watched
// in the library, gathers the titles its provider recommends beside each
// from the extended documents, and hands each person's candidates to the
// recommend agent as one task; and a keeper that makes each person's picks
// from the library a "Recommended for <name>" PlexCollection.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/metadata/extended"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/version"
)

// The pass's reach into the history.
const (
	// Lookback is how far back the history is read.
	Lookback = 365 * 24 * time.Hour
	// MaxViews caps the views read.
	MaxViews = 2000
	// firstAfter is the first pass's delay after the lease is won, so a
	// manager's start is not also a history read.
	firstAfter = 2 * time.Minute
	// ownerLocal is the local account id the Plex server gives its owner.
	ownerLocal = 1
)

// Plex is what the pass asks the Plex server.
type Plex interface {
	History(ctx context.Context, since time.Time, limit int) ([]sharing.View, error)
	Items(ctx context.Context, ratingKeys []string) ([]sharing.Item, error)
}

// Pass builds every person's recommendation task.
type Pass struct {
	Plex Plex
	// Reader is the manager's client: Movies and Series by their
	// lookup.External index, PlexSharings and PlexUsers.
	Reader    client.Reader
	Namespace string
	// Extended is clustarr-metadata-extended; Dismissed is
	// clustarr-recommend-dismissed; Picks is clustarr-recommend, read so a
	// person whose inputs have not changed is not ranked again (nil ranks
	// everyone every pass).
	Extended  events.KV
	Dismissed events.KV
	Picks     events.KV
	Bus       events.Publisher
	// Every is the pass's period.
	Every time.Duration
	Clock func() time.Time
}

// Run passes every Every until ctx ends, the first firstAfter after it
// starts. A pass that fails is logged and the next is still Every later.
func (p *Pass) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.controller")
	t := time.NewTimer(firstAfter)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if err := p.Once(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommendation pass failed", "err", err)
		}
		t.Reset(p.Every)
	}
}

// person is one Plex account the pass builds for.
type person struct {
	account  int64
	username string
	watched  map[string]*recommend.Watched // by item rating key
}

// Once is one pass.
func (p *Pass) Once(ctx context.Context) (err error) {
	ctx, span := tracing.Start(ctx, "recommend.pass")
	defer func() {
		outcome := "ok"
		if err != nil {
			outcome = "failed"
			tracing.RecordError(span, err)
		}
		metrics.RecommendPassesTotal.WithLabelValues(outcome).Inc()
		span.End()
	}()
	now := p.now()
	people, err := p.people(ctx)
	if err != nil {
		return err
	}
	if len(people) == 0 {
		return nil
	}
	views, err := p.Plex.History(ctx, now.Add(-Lookback), MaxViews)
	if err != nil {
		return fmt.Errorf("recommend: the watch history: %w", err)
	}
	var keys []string
	seen := map[string]bool{}
	for _, v := range views {
		local := people[localOf(v.Account, people)]
		if local == nil {
			continue
		}
		key, ok := itemKey(v)
		if !ok {
			continue
		}
		if w := local.watched[key]; w == nil || v.ViewedAt.After(w.ViewedAt) {
			local.watched[key] = &recommend.Watched{ViewedAt: v.ViewedAt}
		}
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	items, err := p.Plex.Items(ctx, keys)
	if err != nil {
		return fmt.Errorf("recommend: the watched items: %w", err)
	}
	r := &resolver{p: p, owned: map[string]bool{}}
	sources := map[string]source{}
	for _, it := range items {
		s, ok, err := r.source(ctx, it)
		if err != nil {
			return err
		}
		if ok {
			sources[it.RatingKey] = s
		}
	}
	log := logging.FromContext(ctx)
	for _, who := range people {
		task, err := p.task(ctx, now, who, sources, r)
		if err != nil {
			return err
		}
		if len(task.Candidates) == 0 {
			continue
		}
		task.Inputs = recommend.Digest(task)
		stands, err := p.stands(ctx, now, task)
		if err != nil {
			return err
		}
		if stands {
			log.DebugContext(ctx, "recommendations stand", "account", task.Account)
			continue
		}
		if err := p.publish(ctx, now, task); err != nil {
			return err
		}
		metrics.RecommendTasksTotal.WithLabelValues().Inc()
		log.InfoContext(ctx, "recommendation task published", "account", task.Account,
			"watched", len(task.Recent), "candidates", len(task.Candidates))
	}
	return nil
}

// people are the server's owner and its Active users, by local account
// id: the owner is 1 on the server, everyone else their plex.tv id.
func (p *Pass) people(ctx context.Context) (map[int64]*person, error) {
	out := map[int64]*person{}
	var sharings catalogv1.PlexSharingList
	if err := p.Reader.List(ctx, &sharings, client.InNamespace(p.Namespace)); err != nil {
		return nil, fmt.Errorf("recommend: PlexSharings: %w", err)
	}
	for _, s := range sharings.Items {
		if s.Status.OwnerID != 0 {
			out[ownerLocal] = &person{account: s.Status.OwnerID, username: s.Status.Owner, watched: map[string]*recommend.Watched{}}
			break
		}
	}
	var users catalogv1.PlexUserList
	if err := p.Reader.List(ctx, &users, client.InNamespace(p.Namespace)); err != nil {
		return nil, fmt.Errorf("recommend: PlexUsers: %w", err)
	}
	for _, u := range users.Items {
		if u.Status.State != catalogv1.PlexUserActive || u.Status.ID == 0 || u.Status.ID == ownerLocal {
			continue
		}
		if o := out[ownerLocal]; o != nil && o.account == u.Status.ID {
			continue
		}
		out[u.Status.ID] = &person{account: u.Status.ID, username: u.Status.Username, watched: map[string]*recommend.Watched{}}
	}
	return out, nil
}

// localOf is a view's account as people keys it: the owner's own plex.tv
// id, should the server report it, is the owner's local 1.
func localOf(account int64, people map[int64]*person) int64 {
	if o := people[ownerLocal]; o != nil && account == o.account {
		return ownerLocal
	}
	return account
}

// itemKey is what a view recommends by: a movie, or an episode's show.
func itemKey(v sharing.View) (string, bool) {
	switch v.Type {
	case "movie":
		return v.RatingKey, v.RatingKey != ""
	case "episode":
		return v.ShowKey, v.ShowKey != ""
	}
	return "", false
}

// source is one watched library item and its provider's similar titles.
type source struct {
	watched recommend.Watched
	similar []recommend.Similar
}

// resolver finds Plex items in the library and remembers what it owns.
type resolver struct {
	p     *Pass
	owned map[string]bool
}

// source finds it in the library by its provider ids and reads its
// extended document's similar titles. An item the library does not hold is
// no source; one whose document is not written yet is a source with no
// similar titles, which still says the person watched it, so it is never
// recommended to them from the library.
func (r *resolver) source(ctx context.Context, it sharing.Item) (source, bool, error) {
	var (
		kind  recommend.Kind
		mkind commonv1.MediaKind
		obj   client.Object
		tmdb  int64
	)
	tmdb, _ = strconv.ParseInt(it.Guids["tmdb"], 10, 64)
	switch it.Type {
	case "movie":
		kind, mkind = recommend.KindMovie, commonv1.MediaKindMovie
		if tmdb == 0 {
			return source{}, false, nil
		}
		m, err := r.find(ctx, &catalogv1.MovieList{}, "tmdb", it.Guids["tmdb"])
		if err != nil || m == nil {
			return source{}, false, err
		}
		obj = m
	case "show":
		kind, mkind = recommend.KindSeries, commonv1.MediaKindSeries
		var s client.Object
		var err error
		for _, src := range []string{"tvdb", "tmdb"} {
			if it.Guids[src] == "" {
				continue
			}
			if s, err = r.find(ctx, &catalogv1.SeriesList{}, src, it.Guids[src]); err != nil {
				return source{}, false, err
			}
			if s != nil {
				break
			}
		}
		if s == nil {
			return source{}, false, nil
		}
		obj = s
		if tmdb == 0 {
			tmdb = seriesTmdb(s.(*catalogv1.Series))
		}
		if tmdb == 0 {
			return source{}, false, nil
		}
	default:
		return source{}, false, nil
	}
	r.owned[recommend.Key(kind, tmdb)] = true
	s := source{watched: recommend.Watched{Kind: kind, Title: it.Title, Year: it.Year, TmdbID: tmdb}}
	e, err := r.p.Extended.Get(ctx, extended.Key(mkind, obj.GetUID()))
	if errors.Is(err, events.ErrKeyNotFound) {
		return s, true, nil
	}
	if err != nil {
		return source{}, false, fmt.Errorf("recommend: the extended document of %s: %w", obj.GetName(), err)
	}
	doc, err := extended.Decode(e.Value)
	if err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "undecodable extended document", "item", obj.GetName(), "err", err)
		return s, true, nil
	}
	for _, sim := range doc.Similar {
		if sim.TmdbID == 0 {
			continue
		}
		s.similar = append(s.similar, recommend.Similar{Title: sim.Title, Year: sim.Year, TmdbID: sim.TmdbID, TvdbID: sim.TvdbID, Poster: sim.Poster})
	}
	return s, true, nil
}

// find is the one item of list's kind the External index holds under
// src:id; nil for none.
func (r *resolver) find(ctx context.Context, list client.ObjectList, src, id string) (client.Object, error) {
	return find(ctx, r.p.Reader, r.p.Namespace, list, src, id)
}

// find is the one item of list's kind in namespace the External index
// holds under src:id; nil for none.
func find(ctx context.Context, reader client.Reader, namespace string, list client.ObjectList, src, id string) (client.Object, error) {
	if err := reader.List(ctx, list, client.InNamespace(namespace),
		client.MatchingFields{lookup.External: lookup.ExternalKey(src, id)}); err != nil {
		return nil, fmt.Errorf("recommend: the library by %s:%s: %w", src, id, err)
	}
	switch l := list.(type) {
	case *catalogv1.MovieList:
		if len(l.Items) > 0 {
			return &l.Items[0], nil
		}
	case *catalogv1.SeriesList:
		if len(l.Items) > 0 {
			return &l.Items[0], nil
		}
	}
	return nil, nil
}

// owns says whether the library holds kind's tmdb title, asking the index
// once per title in a pass.
func (r *resolver) owns(ctx context.Context, kind recommend.Kind, tmdb int64) (bool, error) {
	key := recommend.Key(kind, tmdb)
	if v, ok := r.owned[key]; ok {
		return v, nil
	}
	var list client.ObjectList = &catalogv1.MovieList{}
	if kind == recommend.KindSeries {
		list = &catalogv1.SeriesList{}
	}
	obj, err := r.find(ctx, list, "tmdb", strconv.FormatInt(tmdb, 10))
	if err != nil {
		return false, err
	}
	r.owned[key] = obj != nil
	return obj != nil, nil
}

func seriesTmdb(s *catalogv1.Series) int64 {
	if md := s.Status.Metadata; md != nil {
		id, _ := strconv.ParseInt(md.ExternalIDs["tmdb"], 10, 64)
		return id
	}
	return 0
}

// task is who's candidates from the sources of what they watched.
func (p *Pass) task(ctx context.Context, now time.Time, who *person, sources map[string]source, r *resolver) (recommend.Task, error) {
	var (
		srcs    []recommend.Source
		watched []recommend.Watched
	)
	for key, w := range who.watched {
		s, ok := sources[key]
		if !ok {
			continue
		}
		s.watched.ViewedAt = w.ViewedAt
		srcs = append(srcs, recommend.Source{Watched: s.watched, Similar: s.similar})
		watched = append(watched, s.watched)
	}
	task := recommend.Task{Account: who.account, Username: who.username}
	if len(srcs) == 0 {
		return task, nil
	}
	dismissed, err := dismissedOf(ctx, p.Dismissed, who.account)
	if err != nil {
		return task, err
	}
	// Owned is a plain function: the pass asks the index for every
	// candidate first, so it reads only the map.
	for _, s := range srcs {
		for _, sim := range s.Similar {
			if _, err := r.owns(ctx, s.Watched.Kind, sim.TmdbID); err != nil {
				return task, err
			}
		}
	}
	owned := func(kind recommend.Kind, tmdb int64) bool { return r.owned[recommend.Key(kind, tmdb)] }
	task.Candidates = recommend.Candidates(now, srcs, owned, dismissed)
	task.Recent = recommend.Recent(watched)
	return task, nil
}

// dismissedOf is the titles account dismissed, read from
// clustarr-recommend-dismissed.
func dismissedOf(ctx context.Context, kv events.KV, account int64) (map[string]bool, error) {
	e, err := kv.Get(ctx, recommend.AccountKey(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("recommend: the dismissals of %d: %w", account, err)
	}
	var d recommend.Dismissed
	if err := json.Unmarshal(e.Value, &d); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "undecodable dismissals", "account", account, "err", err)
		return nil, nil
	}
	return d.Set(), nil
}

// stands says whether the person's last picks still answer task
// (recommend.Stands): built by the model from the same inputs, recently.
func (p *Pass) stands(ctx context.Context, now time.Time, task recommend.Task) (bool, error) {
	if p.Picks == nil {
		return false, nil
	}
	e, err := p.Picks.Get(ctx, recommend.AccountKey(task.Account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("recommend: the picks of %d: %w", task.Account, err)
	}
	var prev recommend.Picks
	if err := json.Unmarshal(e.Value, &prev); err != nil {
		return false, nil //nolint:nilerr // an unreadable record is rebuilt
	}
	return recommend.Stands(prev, task, now), nil
}

// publish hands task to the recommend agent. The Msg-Id names the task's
// inputs, so a second pass with nothing new inside the work stream's
// duplicate window is a duplicate.
func (p *Pass) publish(ctx context.Context, now time.Time, task recommend.Task) error {
	payload := schema.RecommendTask{Task: task}
	name, data, err := schema.Encode(payload)
	if err != nil {
		return err
	}
	key := recommend.AccountKey(task.Account)
	id := "recommend:" + key + ":" + task.Inputs[:min(len(task.Inputs), 16)]
	env := &events.Envelope{
		ID: id, Type: "catalog.RecommendTask", Schema: name,
		Source: "catalog@" + version.String(), Key: key, Time: now, Data: data,
	}
	if _, err := p.Bus.Publish(ctx, events.WorkRecommendSubject(key), env, events.WithMsgID(id)); err != nil {
		return fmt.Errorf("recommend: publish the task of %s: %w", key, err)
	}
	return nil
}

func (p *Pass) now() time.Time {
	if p.Clock != nil {
		return p.Clock()
	}
	return time.Now()
}
