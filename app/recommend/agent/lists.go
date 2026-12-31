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

package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// modelsWait is how long a settle waits for the models that stood at the
// agent's start to be loaded. With LeadsBudget before it, it stays well
// inside the consumer's AckWait of a minute.
const modelsWait = 10 * time.Second

// libraryKey is a Plex library and the kind of title it holds.
type libraryKey struct {
	section string
	kind    recommend.Kind
}

// cachedLibrary is a source.Library and what it was built from: it is built
// again when the model is swapped or the catalog is read again.
type cachedLibrary struct {
	model  *linear.Model
	titles []recommend.Title
	lib    *source.Library
}

// revision is the revision of account's signals record, 0 with none.
func (s *Settler) revision(ctx context.Context, account int64) (uint64, error) {
	e, err := s.Signals.Get(ctx, signals.Key(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("recommend: the signals of %d: %w", account, err)
	}
	return e.Revision, nil
}

// lists builds and writes the person's list of each library want names, and
// returns those it wrote. A library the catalog holds no title of on the
// server is left alone: a catalog that is not whole is no reason to empty a
// shelf.
func (s *Settler) lists(ctx context.Context, prof *profile.Profile, revision uint64, want []recommend.Declared, now time.Time) (map[libraryKey]list.Record, error) {
	wait, cancel := context.WithTimeout(ctx, modelsWait)
	defer cancel()
	if err := s.Models.Wait(wait); err != nil {
		return nil, fmt.Errorf("recommend: the models are not loaded yet: %w", err)
	}
	titles, err := s.Catalog.Titles(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("recommend: the catalog for the lists of %d: %w", prof.Account(), err)
	}
	out := map[libraryKey]list.Record{}
	seen := map[libraryKey]bool{}
	var errs []error
	for _, d := range want {
		key := libraryKey{d.Section, d.Kind}
		if seen[key] {
			continue
		}
		seen[key] = true
		if !slices.ContainsFunc(titles, func(t recommend.Title) bool {
			return t.OnServer && t.Section == key.section && t.Kind == key.kind
		}) {
			logging.FromContext(ctx).InfoContext(ctx, "recommend: no list of a library the catalog holds nothing of", "library", key.section)
			continue
		}
		rec, err := s.list(ctx, prof, revision, key, titles, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out[key] = rec
	}
	return out, errors.Join(errs...)
}

// list builds one library's list of the person and writes it.
func (s *Settler) list(ctx context.Context, prof *profile.Profile, revision uint64, key libraryKey, titles []recommend.Title, now time.Time) (rec list.Record, err error) {
	ctx, span := tracing.Start(ctx, "recommend.agent.List")
	began := time.Now()
	defer func() {
		metrics.RecommendListSeconds.WithLabelValues().Observe(time.Since(began).Seconds())
		tracing.RecordError(span, err)
		span.End()
	}()
	lib, encoder, err := s.library(key, titles)
	if err != nil {
		return rec, err
	}
	rec = list.Build(list.Input{
		Taste: prof, Signals: prof.Record(), Revision: revision, Library: key.section, Source: lib,
		Encoder: encoder, Options: merge.DefaultOptions(), Now: now,
	})
	if err := list.Put(ctx, s.Lists, rec); err != nil {
		return rec, err
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: a list was written", "account", rec.Account,
		"library", key.section, "source", rec.Source, "entries", len(rec.Entries), "model", rec.Model)
	return rec, nil
}

// library is what the library's current model and the catalog say of it, and
// what made the model's content table.
func (s *Settler) library(key libraryKey, titles []recommend.Title) (*source.Library, string, error) {
	model, meta := s.Models.Current(key.section)
	// A model of another kind's library of the same name holds other ids.
	if model != nil && meta.Kind != "" && meta.Kind != string(key.kind) {
		model = nil
	}
	encoder := ""
	if model != nil {
		encoder = meta.Encoder
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The loader hands out one slice for as long as it keeps a read.
	if c, ok := s.libraries[key]; ok && c.model == model && len(c.titles) == len(titles) && &c.titles[0] == &titles[0] {
		return c.lib, encoder, nil
	}
	var lastDay time.Time
	if model != nil {
		lastDay = meta.LastDay
	}
	lib, err := list.Library(model, key.kind, key.section, titles, lastDay)
	if err != nil {
		return nil, "", fmt.Errorf("recommend: the library %s: %w", key.section, err)
	}
	if s.libraries == nil {
		s.libraries = map[libraryKey]cachedLibrary{}
	}
	s.libraries[key] = cachedLibrary{model: model, titles: titles, lib: lib}
	return lib, encoder, nil
}
