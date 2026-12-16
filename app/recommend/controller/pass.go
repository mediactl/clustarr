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
// recommender design, 2026-12-16, §8 and §13), all of it on the lease
// holder: a feed that keeps each person's signals in step with Plex's own
// tables; a catalog of every title the library holds as the recommender
// knows it; a scheduler that publishes a person's turn with the model once
// they have been quiet; a keeper that applies what the recommend agent
// chose as the recommended PlexCollections' members and rows; and a pass
// that writes each person's History, the earlier engine's record, which an
// ImportList that asks the model (spec.llm) is still built from.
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
	"github.com/mediactl/clustarr/pkg/metadata/extended"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// The pass's reach into what people watched.
const (
	// Lookback is how far back a History reaches.
	Lookback = 365 * 24 * time.Hour
	// firstAfter is the first pass's delay after the lease is won, so a
	// manager's start is not also a pass, and the feed has read first.
	firstAfter = 2 * time.Minute
	// ownerLocal is the local account id the Plex server gives its owner.
	ownerLocal = 1
)

// Pass writes every managed person's History from their signals: what
// they watched in the last Lookback and the titles its provider recommends
// beside each. It reads nothing of Plex: the feed has.
type Pass struct {
	// Reader is the manager's client: Movies and Series by name and by
	// their lookup.External index.
	Reader    client.Reader
	Namespace string
	// Signals is clustarr-recommend-signals, Extended
	// clustarr-metadata-extended; History is clustarr-recommend-history,
	// which the pass writes.
	Signals  events.KV
	Extended events.KV
	History  events.KV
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
	people, err := signals.All(ctx, p.Signals)
	if err != nil {
		return err
	}
	src := &sourcer{p: p, similar: map[string][]recommend.Similar{}, owned: map[string]bool{}}
	log := logging.FromContext(ctx)
	for _, who := range people {
		if !who.Owner && !who.Managed {
			continue
		}
		h, err := p.history(ctx, now, who, src)
		if err != nil {
			return err
		}
		b, err := json.Marshal(h)
		if err != nil {
			return err
		}
		if _, err := p.History.Put(ctx, recommend.AccountKey(h.Account), b); err != nil {
			return fmt.Errorf("recommend: the history of %d: %w", h.Account, err)
		}
		log.InfoContext(ctx, "recommendation history written", "account", h.Account,
			"watched", len(h.Recent), "candidates", len(h.Candidates))
	}
	return nil
}

// history is who's recent titles and candidates: every title of theirs
// played, or marked as watched, inside the Lookback is a source.
func (p *Pass) history(ctx context.Context, now time.Time, who signals.Record, src *sourcer) (recommend.History, error) {
	h := recommend.History{Account: who.Account, Username: who.Username, Owner: who.Owner, BuiltAt: now.UTC()}
	var (
		srcs    []recommend.Source
		watched []recommend.Watched
	)
	for _, e := range who.Entries {
		// LastAt is their latest play or mark: zero for a title only
		// started or rated, which is no source.
		if e.TmdbID == 0 || e.LastAt.IsZero() || now.Sub(e.LastAt) > Lookback {
			continue
		}
		similar, err := src.of(ctx, e)
		if err != nil {
			return h, err
		}
		w := recommend.Watched{Kind: e.Kind, Title: e.Title, Year: e.Year, TmdbID: e.TmdbID, ViewedAt: e.LastAt}
		srcs = append(srcs, recommend.Source{Watched: w, Similar: similar})
		watched = append(watched, w)
	}
	if len(srcs) == 0 {
		return h, nil
	}
	// Owned is a plain function: the pass asks the index for every
	// candidate first, so it reads only the map.
	for _, s := range srcs {
		src.owned[recommend.Key(s.Watched.Kind, s.Watched.TmdbID)] = true
		for _, sim := range s.Similar {
			if _, err := src.owns(ctx, s.Watched.Kind, sim.TmdbID); err != nil {
				return h, err
			}
		}
	}
	owned := func(kind recommend.Kind, tmdb int64) bool { return src.owned[recommend.Key(kind, tmdb)] }
	h.Candidates = recommend.Candidates(now, srcs, owned)
	h.Recent = recommend.Recent(watched)
	return h, nil
}

// sourcer reads the similar titles of what people watched, once a title in
// a pass, and remembers what the library owns.
type sourcer struct {
	p       *Pass
	similar map[string][]recommend.Similar
	owned   map[string]bool
}

// of is the titles e's provider recommends beside it, from its extended
// document. A title whose library item is gone, or whose document is not
// written yet, has none; it still says the person watched it, so it is
// never recommended to them from the library.
func (s *sourcer) of(ctx context.Context, e signals.Entry) ([]recommend.Similar, error) {
	if sim, ok := s.similar[e.ID]; ok {
		return sim, nil
	}
	var (
		obj   client.Object = &catalogv1.Movie{}
		mkind               = commonv1.MediaKindMovie
	)
	if e.Kind == recommend.KindSeries {
		obj, mkind = &catalogv1.Series{}, commonv1.MediaKindSeries
	}
	var out []recommend.Similar
	err := s.p.Reader.Get(ctx, client.ObjectKey{Namespace: s.p.Namespace, Name: e.Name}, obj)
	switch {
	case client.IgnoreNotFound(err) != nil:
		return nil, fmt.Errorf("recommend: %s: %w", e.Name, err)
	case err == nil:
		doc, derr := s.p.Extended.Get(ctx, extended.Key(mkind, obj.GetUID()))
		if derr != nil && !errors.Is(derr, events.ErrKeyNotFound) {
			return nil, fmt.Errorf("recommend: the extended document of %s: %w", e.Name, derr)
		}
		if derr == nil {
			d, uerr := extended.Decode(doc.Value)
			if uerr != nil {
				logging.FromContext(ctx).WarnContext(ctx, "undecodable extended document", "item", e.Name, "err", uerr)
			}
			for _, sim := range d.Similar {
				if uerr != nil || sim.TmdbID == 0 {
					continue
				}
				out = append(out, recommend.Similar{Title: sim.Title, Year: sim.Year, TmdbID: sim.TmdbID, TvdbID: sim.TvdbID, Poster: sim.Poster})
			}
		}
	}
	s.similar[e.ID] = out
	return out, nil
}

// owns says whether the library holds kind's tmdb title, asking the index
// once per title in a pass.
func (s *sourcer) owns(ctx context.Context, kind recommend.Kind, tmdb int64) (bool, error) {
	key := recommend.Key(kind, tmdb)
	if v, ok := s.owned[key]; ok {
		return v, nil
	}
	var list client.ObjectList = &catalogv1.MovieList{}
	if kind == recommend.KindSeries {
		list = &catalogv1.SeriesList{}
	}
	obj, err := find(ctx, s.p.Reader, s.p.Namespace, list, "tmdb", strconv.FormatInt(tmdb, 10))
	if err != nil {
		return false, err
	}
	s.owned[key] = obj != nil
	return obj != nil, nil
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

func seriesTmdb(s *catalogv1.Series) int64 {
	if md := s.Status.Metadata; md != nil {
		id, _ := strconv.ParseInt(md.ExternalIDs["tmdb"], 10, 64)
		return id
	}
	return 0
}

func (p *Pass) now() time.Time {
	if p.Clock != nil {
		return p.Clock()
	}
	return time.Now()
}
