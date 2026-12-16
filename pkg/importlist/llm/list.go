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

// Package llm is the import list a language model answers (the
// recommendations design, 2026-12-16, §14): a prompt, the watch history of
// the people it names from clustarr-recommend-history, and either the
// candidates TMDB recommends beside what they watched that the library
// lacks, for the model to choose among (grounded), or nothing, for it to
// name titles of its own, each looked up by title and year (freeform).
package llm

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/titles"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/rank"
)

// DefaultLimit is how many titles of a kind a list adds when its config
// names no number.
const DefaultLimit = 10

// Histories reads every person's history: recommend.Histories on
// clustarr-recommend-history.
type Histories func(ctx context.Context) ([]recommend.History, error)

// Search is the metadata gateway's search for kind named title, in the
// provider's order.
type Search func(ctx context.Context, kind commonv1.MediaKind, title string, year int32) ([]metadata.SearchHit, error)

// Answer is the list's last answer of its kind: what the model was shown
// (Inputs, recommend.Digest), when, and the items it came to.
type Answer struct {
	Inputs  string            `json:"inputs"`
	BuiltAt time.Time         `json:"builtAt"`
	Items   []importlist.Item `json:"items"`
}

// Store keeps a list's Answer of one kind between syncs.
type Store interface {
	Load(ctx context.Context) (Answer, bool, error)
	Save(ctx context.Context, a Answer) error
}

// ErrUnsupportedKind is a kind an llm list yields none of.
var ErrUnsupportedKind = errors.New("llm: unsupported kind")

// List is one kind of an llm list.
type List struct {
	name      string
	kind      commonv1.MediaKind
	cfg       importlist.LLMConfig
	model     rank.Asker
	histories Histories
	search    Search
	store     Store
	now       func() time.Time
}

// New is the list of kind, movie or series. store may be nil: every sync
// then asks the model.
func New(name string, kind commonv1.MediaKind, cfg importlist.LLMConfig, model rank.Asker, histories Histories, search Search, store Store) (*List, error) {
	if kind != commonv1.MediaKindMovie && kind != commonv1.MediaKindSeries {
		return nil, fmt.Errorf("llm: %s is not asked for: %w", kind, ErrUnsupportedKind)
	}
	if cfg.Limit <= 0 {
		cfg.Limit = DefaultLimit
	}
	return &List{name: name, kind: kind, cfg: cfg, model: model, histories: histories, search: search, store: store, now: time.Now}, nil
}

func (l *List) Name() string             { return l.name }
func (l *List) Kind() commonv1.MediaKind { return l.kind }

// Fetch is the model's answer: the last one while what it would be shown
// is unchanged and it is younger than recommend.MaxAge, else a new one.
func (l *List) Fetch(ctx context.Context) (_ []importlist.Item, err error) {
	ctx, span := tracing.Start(ctx, "importlist.llm.fetch")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	kind := recommend.KindMovie
	if l.kind == commonv1.MediaKindSeries {
		kind = recommend.KindSeries
	}
	var (
		recent []recommend.Watched
		cands  []recommend.Candidate
	)
	if !l.cfg.Freeform || !l.cfg.IgnoreHistory {
		hs, err := l.histories(ctx)
		if err != nil {
			return nil, err
		}
		recent, cands = recommend.Merge(recommend.Of(hs, l.cfg.Users))
	}
	ask := recommend.AskOf(kind, false, l.cfg.Freeform, l.cfg.Prompt, recent, cands, l.cfg.Limit)
	if !l.cfg.Freeform && len(ask.Candidates) == 0 {
		// Nothing they watched recommends anything the library lacks yet.
		return nil, nil
	}
	inputs := recommend.Digest(ask, l.cfg.URL, l.cfg.Model)
	now := l.now()
	if l.store != nil {
		prev, ok, err := l.store.Load(ctx)
		if err != nil {
			return nil, err
		}
		if ok && recommend.Stands(l.cfg.Model, prev.Inputs, prev.BuiltAt, inputs, now) {
			return prev.Items, nil
		}
	}
	var picks []recommend.Pick
	if l.cfg.Freeform {
		picks, err = rank.Suggest(ctx, l.model, ask)
	} else {
		picks, err = rank.Choose(ctx, l.model, ask)
	}
	if err != nil {
		return nil, fmt.Errorf("llm: ask %s: %w", l.cfg.Model, err)
	}
	items := make([]importlist.Item, 0, len(picks))
	for _, p := range picks {
		item, ok, err := l.item(ctx, p)
		if err != nil {
			return nil, err
		}
		if ok {
			items = append(items, item)
		}
	}
	if l.store != nil {
		if err := l.store.Save(ctx, Answer{Inputs: inputs, BuiltAt: now.UTC(), Items: items}); err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "llm: the answer was not kept; the next sync asks again", "list", l.name, "err", err)
		}
	}
	return items, nil
}

// item is p as a list item: a grounded pick by its ids, a freeform one by
// the first search hit of its title and year, false when there is none.
func (l *List) item(ctx context.Context, p recommend.Pick) (importlist.Item, bool, error) {
	item := importlist.Item{Title: p.Title, Year: p.Year}
	if p.TmdbID > 0 {
		item.ExternalIDs.TMDB = strconv.FormatInt(p.TmdbID, 10)
		if p.TvdbID > 0 {
			item.ExternalIDs.TVDB = strconv.FormatInt(p.TvdbID, 10)
		}
		return item, true, nil
	}
	hits, err := l.search(ctx, l.kind, p.Title, p.Year)
	if err != nil {
		return item, false, fmt.Errorf("llm: look up %q: %w", p.Title, err)
	}
	hit, ok := Match(hits, p.Title, p.Year)
	if !ok {
		logging.FromContext(ctx).InfoContext(ctx, "llm: a title the model named was not found; dropped", "list", l.name, "title", p.Title, "year", p.Year)
		return item, false, nil
	}
	item.Title, item.Year = hit.Title, hit.Year
	item.ExternalIDs.TMDB = hit.IDs[metadata.KeyTMDB]
	item.ExternalIDs.TVDB = hit.IDs[metadata.KeyTVDB]
	item.ExternalIDs.IMDb = hit.IDs[metadata.KeyIMDb]
	if item.ExternalIDs.TMDB == "" && item.ExternalIDs.TVDB == "" && item.ExternalIDs.IMDb == "" {
		return item, false, nil
	}
	return item, true, nil
}

// Match is the first of hits whose title is title, as a video title is
// compared, from within a year of year (any year when either is unknown).
// A model that misremembers a title or a year names nothing.
func Match(hits []metadata.SearchHit, title string, year int32) (metadata.SearchHit, bool) {
	want := titles.VideoNorm(strings.TrimSpace(title))
	if want == "" {
		return metadata.SearchHit{}, false
	}
	for _, h := range hits {
		if titles.VideoNorm(h.Title) != want {
			continue
		}
		if year > 0 && h.Year > 0 && (h.Year-year > 1 || year-h.Year > 1) {
			continue
		}
		return h, true
	}
	return metadata.SearchHit{}, false
}
