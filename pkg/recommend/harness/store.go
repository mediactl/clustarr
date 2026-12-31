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
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/serve"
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

// readList is the person's list for the shelf's library as it stands, and
// Top picks as the list task wrote them. With one, the list task alone orders
// the shelf (the recommendation engine design, section 7): the turn's rows are
// cut from it and its answer only adds reasons. A shelf for several people has
// no list, and a shelf the list does not order (list.Orders) takes nothing
// from it: the turn alone chooses and orders it.
func (c *Case) readList(ctx context.Context) error {
	// What an earlier read set goes: the list may order the shelf no longer.
	c.listed, c.claim, c.answer, c.change.listed = nil, nil, nil, false
	if c.h.Lists == nil || len(c.d.Accounts) != 1 || c.d.Prompted() {
		return nil
	}
	rec, ok, err := list.Read(ctx, c.h.Lists, c.turn.Account, c.d.Section)
	if err != nil {
		return fmt.Errorf("recommend: %s: %w", c.d.Name, err)
	}
	if !ok || rec.Kind != c.d.Kind || !list.Orders(c.d, rec) {
		return nil
	}
	cur, err := c.current(ctx)
	if err != nil {
		return err
	}
	answer, _, err := packet.Read(ctx, c.h.Lists, c.turn.Account, c.d.Section)
	if err != nil {
		return fmt.Errorf("recommend: %s: %w", c.d.Name, err)
	}
	c.listed, c.claim, c.answer = &rec, cur.Picks, answer.Titles
	c.change.listed = true
	return nil
}

// madeByList says a list made these Top picks: only a list's pick has Parts.
func madeByList(picks []recommend.Pick) bool {
	return slices.ContainsFunc(picks, func(p recommend.Pick) bool { return p.Parts != nil })
}

// listStamp tells one writing of a person's list from the next.
func listStamp(l *list.Record) string {
	if l == nil {
		return ""
	}
	return fmt.Sprintf("%d/%d/%s", l.BuiltAt.UnixNano(), l.Signals, l.Model)
}

// shows says a pick may still be shown to the person of the shelf's library.
func (c *Case) shows() func(recommend.Pick) bool {
	rec := c.p.Record()
	v := serve.View{Signals: &rec, Title: c.p.Title, Passed: c.mem.IsPassed}
	return func(p recommend.Pick) bool {
		return v.Shows(c.d.Section, c.d.Kind, recommend.TitleID(p.Kind, p.TmdbID))
	}
}

// explain puts the model's reasons on the standing Top picks, which keep
// their order and their titles. It reports whether any was put.
func (c *Case) explain(picks []recommend.Pick) bool {
	put := false
	for i := range picks {
		id := recommend.TitleID(picks[i].Kind, picks[i].TmdbID)
		a, ok := c.change.answers[id]
		if !ok {
			continue
		}
		picks[i].Reason, picks[i].Because, put = a.reason, c.becauseOf(a.basis), true
	}
	return put
}

// becauseOf are the titles a pick's basis names.
func (c *Case) becauseOf(basis []string) []string {
	var out []string
	for _, b := range basis {
		if _, _, ok := recommend.ParseTitleID(b); ok {
			if bt, ok := c.p.Title(b); ok {
				out = append(out, strings.TrimSpace(bt.Title))
			}
		}
	}
	return out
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
	// Read again: the list task may have written since the turn opened.
	if err := c.readList(ctx); err != nil {
		return err
	}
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
	var watched map[rows.Tally]int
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
	for tally, n := range watched {
		metrics.RecommendPicksWatchedTotal.WithLabelValues(tally.Row, tally.Source).Add(float64(n))
	}
	// What Top picks lost to the person's watching and to being ignored was
	// found when the turn opened; it is counted once, when stored.
	if !c.counted {
		c.counted = true
		for _, source := range c.change.watched {
			metrics.RecommendPicksWatchedTotal.WithLabelValues("top", source).Inc()
		}
		for _, source := range c.change.ignoredSource {
			metrics.RecommendPicksIgnoredTotal.WithLabelValues("top", source).Inc()
		}
	}
	// What the turn takes off a shelf the list orders.
	var dropped map[string]bool
	if c.listed != nil || c.change.stale {
		dropped = c.change.dropped()
	}
	if !c.change.hasTop && fr == nil && !c.farSet() && len(dropped) == 0 {
		return nil
	}
	picks := c.picks()
	standing, rowsStored := len(picks), 0
	// What the rows above were cut from.
	cut := listStamp(c.listed)
	_, err := recommend.UpdatePicks(ctx, c.h.Picks, c.d.UID, func(p *recommend.Picks) error {
		// Again on every attempt: the list task writes its list before its
		// picks, so a list written since this turn read is seen here and its
		// picks and rows are not written over.
		if err := c.readList(ctx); err != nil {
			return err
		}
		if fr != nil && listStamp(c.listed) == cut {
			// A list's thin forming empties no row, as in the list task.
			if c.listed != nil {
				fr.res.Rows = fr.rows
				fr.rows = rows.Keep(fr.res, p.Rows, p.Picks, c.d.Rows, c.shows())
			}
			p.Rows = fr.rows
			p.Account = c.turn.Account
			rowsStored = len(fr.rows)
		}
		c.farOnPicks(p)
		off := func(pk recommend.Pick) bool { return dropped[recommend.TitleID(pk.Kind, pk.TmdbID)] }
		if len(dropped) > 0 {
			// Taking a title off is no reordering.
			p.Picks = rows.Ranked(slices.DeleteFunc(p.Picks, off))
			for i := range p.Rows {
				p.Rows[i].Picks = slices.DeleteFunc(p.Rows[i].Picks, off)
			}
		}
		if c.listed != nil && c.change.hasTop {
			// A list the list task has not yet cut a shelf from has no
			// answer to put reasons on.
			if p.BuiltAt.IsZero() && len(p.Picks) == 0 {
				return errNoAnswer
			}
			if c.explain(p.Picks) {
				p.Model, p.Inputs = c.modelName, pv+"/"+tv
			}
			standing = len(p.Picks)
			return nil
		}
		if !c.change.chose && madeByList(p.Picks) {
			// The turn has chosen no Top picks, so a list's stand, less what
			// was watched. Writing them anew would lose the Parts that have a
			// later turn choose again.
			p.Picks = rows.Ranked(slices.DeleteFunc(p.Picks, func(pk recommend.Pick) bool {
				_, ok := c.change.watched[recommend.TitleID(pk.Kind, pk.TmdbID)]
				return ok
			}))
			standing = len(p.Picks)
			return nil
		}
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
		p.Because = c.becauseOf(pk.Basis)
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
