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

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

// errNoAnswer is a shelf with no answer yet.
var errNoAnswer = errors.New("recommend: no answer yet")

// current is the shelf's answer as it stands in clustarr-recommend.
func (c *Case) current(ctx context.Context) (recommend.Picks, error) {
	var p recommend.Picks
	e, err := c.h.Picks.Get(ctx, c.d.UID)
	if errors.Is(err, events.ErrKeyNotFound) {
		return p, nil
	}
	if err != nil {
		return p, fmt.Errorf("recommend: the picks of %s: %w", c.d.Name, err)
	}
	_ = json.Unmarshal(e.Value, &p)
	return p, nil
}

// topUp is the shelf as it stands, filled to its limit from its window in
// score order with no reasons (§9): what a shelf is when the model cannot
// be reached for a day.
func (c *Case) topUp() []memory.Pick {
	out := append([]memory.Pick(nil), c.kept...)
	have := map[string]bool{}
	for _, pk := range out {
		have[pk.ID] = true
	}
	w := window.Top(c.p, c.d.Section, c.d.Kind, window.RebuildSize, func(id string) bool {
		return c.mem.IsPassed(id) || c.others[id]
	})
	for _, e := range w.Entries {
		if len(out) >= c.d.Limit {
			break
		}
		if have[e.ID] || c.p.Seen(e.ID) {
			continue
		}
		out = append(out, memory.Pick{ID: e.ID, AddedAt: c.now})
	}
	return out
}

// store is §7.3 step 5: the memory record, then the picks record the keeper
// reads. Both are written by compare-and-swap, the memory with the turn's
// change made again on the record as it stands, since a settling of the
// person's pools may have written another row meanwhile.
func (c *Case) store(ctx context.Context, changed ...string) error {
	pv, tv := versions()
	// An entry is what happened since the last one of this collection:
	// its own tool calls, tokens and seconds, at the time it is written.
	at := c.h.now()
	since := c.began
	if !c.journaledAt.IsZero() {
		since = c.journaledAt
	}
	entry := memory.Turn{
		At: at.UTC(), Kind: c.turn.Kind, Collection: c.d.Name, Reasons: c.turn.Reasons,
		Tools: c.tools - c.journaledTools, Changed: changed,
		Tokens: c.tokens - c.journaledTokens, Seconds: at.Sub(since).Seconds(), PromptVer: pv, TasteVer: tv,
	}
	// The rows beside Top picks are formed again whenever the model ordered
	// them or Top picks moved, so a title is on one row only.
	var fr *rowsOut
	if c.rowsWanted() && (c.change.hasTop || len(c.change.near) > 0) {
		fr = c.finalRows()
	}
	var watched map[string]int
	touched := c.toucher()
	if _, err := c.h.Memory.Update(ctx, c.turn.Account, func(r *memory.Record) error {
		r.MergeNotes()
		c.change.apply(r, c.now)
		c.applyFarMemory(r, c.now)
		c.p.Remember(r)
		watched = nil
		if fr != nil {
			// The rows beside Top picks are formed again: what stood on them
			// and was watched is gone with them, and counted.
			watched = rows.Watched(r, c.d.UID, touched)
			rows.Remember(r, c.d.UID, fr.res, fr.modelled, c.now)
		}
		r.AddTurn(entry)
		r.Normalise(c.now)
		return nil
	}); err != nil {
		return err
	}
	c.journaledAt, c.journaledTools, c.journaledTokens = at, c.tools, c.tokens
	// The notes' hits were found when the turn opened and are written with
	// its first store: every ask stores, and a note is firm at two hits.
	c.change.hits = nil
	for row, n := range watched {
		metrics.RecommendPicksWatchedTotal.WithLabelValues(row).Add(float64(n))
	}
	// What Top picks lost to the person's watching and to being ignored was
	// found when the turn opened; it is counted once, when stored.
	if !c.counted {
		c.counted = true
		metrics.RecommendPicksWatchedTotal.WithLabelValues("top").Add(float64(c.change.watched))
		metrics.RecommendPicksIgnoredTotal.WithLabelValues("top").Add(float64(len(c.change.ignored)))
	}
	if !c.change.hasTop && fr == nil && !c.farSet() {
		return nil
	}
	picks := c.picks()
	standing, rowsStored := len(picks), 0
	_, err := recommend.UpdatePicks(ctx, c.h.Picks, c.d.UID, func(p *recommend.Picks) error {
		if fr != nil {
			p.Rows = fr.rows
			p.Account = c.turn.Account
			rowsStored = len(fr.rows)
		}
		c.farOnPicks(p)
		if !c.change.hasTop {
			if p.BuiltAt.IsZero() && len(p.Picks) == 0 {
				return errNoAnswer
			}
			standing = len(p.Picks)
			return nil
		}
		p.BuiltAt = c.h.now().UTC()
		p.Model = c.modelName
		if c.change.fallback {
			p.Model = ""
		}
		p.Picks = picks
		p.Inputs = pv + "/" + tv
		p.Account = 0
		if len(c.d.Accounts) == 1 {
			p.Account = c.turn.Account
		}
		return nil
	})
	if errors.Is(err, errNoAnswer) {
		// Top picks has not been answered yet; the rows are written with it.
		return nil
	}
	if err != nil {
		return err
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: picks written", "collection", c.d.Name,
		"picks", standing, "rows", rowsStored, "tools", c.tools, "changed", len(changed))
	return nil
}

// picks are the shelf's Top picks as the keeper reads them.
func (c *Case) picks() []recommend.Pick { return c.picksOf(c.change.top) }

// picksOf are memory picks as the keeper reads them.
func (c *Case) picksOf(mps []memory.Pick) []recommend.Pick {
	var out []recommend.Pick
	for i, pk := range mps {
		t, ok := c.p.Title(pk.ID)
		if !ok {
			continue
		}
		p := recommend.Pick{
			Kind: t.Kind, Title: t.Title, Year: t.Year, TmdbID: t.TmdbID, TvdbID: t.TvdbID,
			Poster: t.Poster, Reason: pk.Reason, Rank: i + 1,
		}
		for _, b := range pk.Basis {
			if _, _, ok := recommend.ParseTitleID(b); ok {
				if bt, ok := c.p.Title(b); ok {
					p.Because = append(p.Because, strings.TrimSpace(bt.Title))
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// toucher says whether the person played, finished, marked or rated a title.
func (c *Case) toucher() func(id string) bool {
	rec := c.p.Record()
	return func(id string) bool {
		e, ok := rec.Entry(id)
		return ok && e.Touched()
	}
}
