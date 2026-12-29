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
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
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
// it changed. It needs no model. The titles it chooses from are the
// catalog's and the person's leads: what the provider lists beside the
// titles they are for and no library row holds.
func (s *Settler) keepWants(ctx context.Context, prof *profile.Profile, now time.Time) error {
	if !s.keepsWants() {
		return nil
	}
	titles, err := s.Catalog.Titles(ctx, now)
	if err != nil {
		return fmt.Errorf("recommend: the catalog for the wants of %d: %w", prof.Account(), err)
	}
	var taste recommend.Taste = prof
	found := s.leads(ctx, prof)
	if len(found) > 0 {
		// A lead is scored as a catalog title is: by its likeness to what
		// they watched, which needs it in the index the taste reads.
		titles = append(slices.Clone(titles), found...)
		taste = profile.Build(prof.Record(), titles, nil, now)
	}
	rec, wrote, err := s.Wants.Replace(ctx, prof.Account(), func(prev *wants.Record) wants.Record {
		return wants.Work(taste, prof.Record(), titles, prev, now)
	})
	if err != nil {
		return err
	}
	if wrote {
		logging.FromContext(ctx).InfoContext(ctx, "recommend: wants kept", "account", prof.Account(),
			"wants", len(rec.Wants), "leads", len(found))
	}
	return nil
}

// leads are the documents of the person's leads, as many as answer inside
// LeadsBudget. One the gateway cannot answer is left out; a busy gateway
// ends the round.
func (s *Settler) leads(ctx context.Context, prof *profile.Profile) []recommend.Title {
	if s.Leads == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, LeadsBudget)
	defer cancel()
	var out []recommend.Title
	for _, l := range wants.Leads(prof, wants.MaxLeads) {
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
