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

	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/source"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// Catalog is the whole catalog: profile.Loader.Titles.
type Catalog interface {
	Titles(ctx context.Context, now time.Time) ([]recommend.Title, error)
}

var _ Catalog = (*profile.Loader)(nil)

// Leads looks up a title the catalog does not hold: the metadata gateway's
// document for it, in the catalog's shape (media.Gateway's Title).
type Leads interface {
	Title(ctx context.Context, kind recommend.Kind, tmdb int64) (recommend.Title, error)
}

// LeadsBudget bounds the lookups of one settle. A title's document is kept
// (media.GatewayTTL, and by the gateway itself), so what one settle does
// not reach the next finds answered.
const LeadsBudget = 20 * time.Second

// keepsWants says the settler has somewhere to write wants and a catalog to
// choose them from.
func (s *Settler) keepsWants() bool { return s.Wants.KV != nil && s.Catalog != nil }

// keepWants works the person's wants out (§10) and writes the record when
// it changed. It needs no model of language. The titles it chooses from are
// the catalog's and the person's leads, which no library row holds: films the
// crowd puts forward for them (phase 4, section 1), and what the provider
// lists beside the titles they are for.
func (s *Settler) keepWants(ctx context.Context, prof *profile.Profile, now time.Time) error {
	if !s.keepsWants() {
		return nil
	}
	titles, err := s.Catalog.Titles(ctx, now)
	if err != nil {
		return fmt.Errorf("recommend: the catalog for the wants of %d: %w", prof.Account(), err)
	}
	// With the crowd not to be asked, or not of every film library, the other
	// wants go on and what it had found stays.
	crowd, lacking, crowdErr := s.crowd(ctx, prof, titles)
	if crowdErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		logging.FromContext(ctx).WarnContext(ctx, "recommend: wants are made without the crowd's leads",
			"account", prof.Account(), "err", crowdErr)
	}
	keep := lacking || crowdErr != nil
	places, chosen := wants.Places(crowd, wants.Leads(prof, 0))
	catalog := make(map[string]bool, len(titles))
	for _, t := range titles {
		catalog[t.ID] = true
	}
	if keep {
		// What stays is looked up too: only a document says whether it has
		// since been ruled out.
		rec, _, err := s.Wants.Read(ctx, prof.Account())
		if err != nil {
			return err
		}
		places = wants.Standing(places, rec.Wants, catalog)
	}
	var taste recommend.Taste = prof
	found := s.leads(ctx, places)
	if len(found) > 0 {
		// A lead is scored as a catalog title is: by its likeness to what
		// they watched, which needs it in the index the taste reads.
		titles = append(slices.Clone(titles), found...)
		taste = profile.Build(prof.Record(), titles, nil, now)
	}
	rec, wrote, err := s.Wants.Replace(ctx, prof.Account(), func(prev *wants.Record) wants.Record {
		r := wants.WorkCrowd(taste, prof.Record(), titles, chosen, prev, now)
		if keep {
			r = wants.KeepCrowd(r, prev, taste, prof.Record(), catalog)
		}
		return r
	})
	if err != nil {
		return err
	}
	if wrote {
		for _, w := range rec.Wants {
			// A want that stood keeps the time it was first wanted.
			if w.At.Equal(now) {
				metrics.RecommendWantsTotal.WithLabelValues(w.Source).Inc()
			}
		}
		logging.FromContext(ctx).InfoContext(ctx, "recommend: wants kept", "account", prof.Account(),
			"wants", len(rec.Wants), "leads", len(found), "crowdLeads", len(chosen))
	}
	return nil
}

// crowd is the person's ranking of the films the crowd puts forward from each
// film library that has a leads file: those enough of their positives speak
// for, with a value over 0 (the 200th and on have none), held ones marked. It
// waits for the models that stood at the start, so that a record is not
// written without the crowd's wants while they are being read. lacking says a
// film library is without its leads (Holders.Crowd).
func (s *Settler) crowd(
	ctx context.Context, prof *profile.Profile, titles []recommend.Title,
) (ranking []wants.Crowd, lacking bool, err error) {
	if s.Models == nil || s.Leads == nil {
		return nil, false, nil
	}
	wait, cancel := context.WithTimeout(ctx, modelsWait)
	defer cancel()
	if err := s.Models.Wait(wait); err != nil {
		return nil, false, fmt.Errorf("the models are not loaded yet: %w", err)
	}
	libraries, lacking := s.Models.Crowd()
	if len(libraries) == 0 {
		return nil, lacking, nil
	}
	held := make(map[string]bool, len(titles))
	for _, t := range titles {
		held[t.ID] = true
	}
	for _, e := range prof.Record().Entries {
		held[e.ID] = true
	}
	var rankings [][]wants.Crowd
	for _, l := range libraries {
		lib, err := list.Library(l.Model, recommend.KindMovie, l.Library, titles, l.Meta.LastDay)
		if err != nil {
			return nil, false, fmt.Errorf("the library %s: %w", l.Library, err)
		}
		person, _ := lib.PersonFrom(prof.Watched(), nil, nil)
		var own []wants.Crowd
		for _, x := range l.Leads.Score(source.DefaultOptions(), person) {
			if x.Evidence < wants.MinEvidence || x.Crowd <= 0 {
				continue
			}
			id := recommend.TitleID(recommend.KindMovie, int64(x.ID))
			_, seen := prof.Weight(id)
			c := wants.Crowd{ID: id, TmdbID: int64(x.ID), Value: float64(x.Crowd), Evidence: x.Evidence, Held: seen || held[id]}
			for _, b := range x.Because {
				c.Because = append(c.Because, lib.TitleID(b.Position))
			}
			own = append(own, c)
		}
		rankings = append(rankings, own)
	}
	return wants.Rank(rankings...), lacking, nil
}

// leads are the documents of places, as many as answer inside LeadsBudget.
// One the gateway cannot answer is left out; a busy gateway ends the round.
func (s *Settler) leads(ctx context.Context, places []wants.Lead) []recommend.Title {
	if s.Leads == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, LeadsBudget)
	defer cancel()
	var out []recommend.Title
	for _, l := range places {
		t, err := s.Leads.Title(ctx, l.Kind, l.TmdbID)
		if errors.Is(err, media.ErrBusy) || ctx.Err() != nil {
			break
		}
		if err != nil || t.ID != l.ID {
			continue
		}
		t.OnServer, t.Section = false, ""
		out = append(out, t)
	}
	return out
}
