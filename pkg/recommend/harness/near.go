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
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
)

// The near ask (§7.3): the rows beside Top picks are formed with no model
// (pkg/recommend/rows); the model orders each, gives every pick a reason and
// may leave a title out or bring in one a tool showed it. It is asked before
// top on an update turn and after it on a rebuild.
var (
	nearBefore = Ask{
		Name: media.AskNear, Rows: []string{"next", "seed", "pool"},
		When:   func(c *Case) bool { return c.turn.Kind == recommend.TurnUpdate && c.nearWanted() },
		Schema: nearSchema, Apply: applyNear,
	}
	nearAfter = Ask{
		Name: media.AskNear, Rows: []string{"next", "seed", "pool"},
		When:   func(c *Case) bool { return c.turn.Kind == recommend.TurnRebuild && c.nearWanted() },
		Schema: nearSchema, Apply: applyNear,
	}
)

// MaxPoolNameWords is the longest name the model gives a pool's own panel.
const MaxPoolNameWords = 5

// nearPlan is the rows formed for the turn: what the model is shown.
type nearPlan struct {
	res      rows.Result
	formed   []recommend.Row
	modelled rows.Modelled
	// asked are the keys of the rows the model orders this turn.
	asked map[string]bool
	// rowOf is the row each formed title is on.
	rowOf map[string]string
}

func (p *nearPlan) askedRows() []recommend.Row {
	var out []recommend.Row
	for _, r := range p.formed {
		if p.asked[r.Key] {
			out = append(out, r)
		}
	}
	return out
}

// rowsWanted says the person's collection has rows beside Top picks: more
// than one row, for one managed person (§5.10).
func (c *Case) rowsWanted() bool {
	return c.d.Rows > 1 && len(c.d.Accounts) == 1 && c.d.Accounts[0] == c.turn.Account && c.p.Record().Managed
}

// nearWanted says there is a row to order.
func (c *Case) nearWanted() bool {
	if !c.rowsWanted() {
		return false
	}
	p := c.plan()
	return p != nil && len(p.asked) > 0
}

// topClaim is Top picks as it stands this turn: the rows leave its titles to
// it.
func (c *Case) topClaim() []recommend.Pick {
	if c.listed != nil {
		return c.claim
	}
	if c.change.hasTop {
		return c.picksOf(c.change.top)
	}
	if c.change.stale && !c.change.chose {
		return c.standing
	}
	return c.picksOf(c.kept)
}

// formRows forms the rows beside Top picks with no model, with the model's
// earlier order and reasons put back (§5.9).
func (c *Case) formRows() (rows.Result, []recommend.Row, rows.Modelled) {
	in := rows.Input{
		Taste: c.p, Declared: c.d, Top: c.topClaim(), Managed: c.p.Record().Managed,
		Was: rows.StandingOf(c.mem.Rows[c.d.UID]), Passed: c.mem.IsPassed, Answer: c.answer, Beside: c.beside,
		Now: c.now,
	}
	var res rows.Result
	if c.listed != nil {
		res = rows.FromList(in, *c.listed)
	} else {
		res = rows.Make(in)
		res.Source = rows.SourceTurn
	}
	kept := c.mem.Rows[c.d.UID]
	if c.listed != nil {
		// Of a list's rows only Up next is the model's to order.
		kept = map[string][]memory.Pick{rows.NextKey: kept[rows.NextKey]}
	}
	formed, modelled := rows.Order(res.Rows, kept)
	return res, formed, modelled
}

// plan forms the turn's rows once, and says which the model orders: every
// row on a rebuild; on an update Up next and the panels the turn's reasons
// touch, or all of them when the reasons name no title.
func (c *Case) plan() *nearPlan {
	if c.near != nil {
		return c.near
	}
	if !c.rowsWanted() {
		return nil
	}
	res, formed, modelled := c.formRows()
	p := &nearPlan{res: res, formed: formed, modelled: modelled, asked: map[string]bool{}, rowOf: map[string]string{}}
	var touched []string
	for _, reason := range c.turn.Reasons {
		for f := range strings.FieldsSeq(reason) {
			if _, _, ok := recommend.ParseTitleID(f); ok {
				touched = append(touched, f)
			}
		}
	}
	for _, row := range formed {
		for _, pk := range row.Picks {
			p.rowOf[recommend.TitleID(pk.Kind, pk.TmdbID)] = row.Key
		}
		if len(row.Picks) < recommend.MinRowPicks {
			continue
		}
		switch {
		case c.listed != nil && row.Kind != recommend.RowNext:
			// The panels of a shelf the list orders are the list's.
		case c.turn.Kind == recommend.TurnRebuild, len(touched) == 0, row.Kind == recommend.RowNext:
			p.asked[row.Key] = true
		case row.Seed != "" && slices.Contains(touched, row.Seed), c.poolHolds(row.Pool, touched):
			p.asked[row.Key] = true
		}
	}
	c.near = p
	return p
}

// poolHolds says one of ids is a member of the pool.
func (c *Case) poolHolds(pool string, ids []string) bool {
	if pool == "" {
		return false
	}
	for _, pl := range c.p.Pools(c.d.Section, c.d.Kind) {
		if pl.ID != pool {
			continue
		}
		for _, m := range pl.Members {
			if slices.Contains(ids, m.ID) {
				return true
			}
		}
	}
	return false
}

// nearExtra says a title a tool showed may be brought onto a row: shown by
// a tool, on the server in the shelf's library, unwatched, not passed over or
// ruled out, on no other row and not on Top picks.
func (c *Case) nearExtra(p *nearPlan, id string, top map[string]bool) bool {
	switch c.shown.Source(id) {
	case "", "rows", "shelf", "window":
		return false
	}
	if p.rowOf[id] != "" || top[id] {
		return false
	}
	_, ok := c.verifyTitle(id, map[string]bool{id: true}, nil)
	return ok
}

func (c *Case) topIDs() map[string]bool {
	top := map[string]bool{}
	for _, pk := range c.topClaim() {
		top[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
	}
	return top
}

// nearIDs are the ids the answer may name: the asked rows' own titles and
// those a tool showed that pass a row's checks.
func (c *Case) nearIDs() []string {
	p := c.plan()
	if p == nil {
		return nil
	}
	ids := map[string]bool{}
	for _, row := range p.askedRows() {
		for _, pk := range row.Picks {
			ids[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
		}
	}
	top := c.topIDs()
	for _, id := range c.allowed() {
		if !ids[id] && c.nearExtra(p, id, top) {
			ids[id] = true
		}
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func panelLimit(c *Case) int { return min(rows.PanelSize, c.d.Limit) }

func nearSchema(c *Case, _ []string) map[string]any {
	ids := c.nearIDs()
	p := c.plan()
	var seeds, pools []string
	nextMax := 0
	for _, row := range p.askedRows() {
		switch row.Kind {
		case recommend.RowNext:
			nextMax = c.d.Limit
		case recommend.RowSeed:
			seeds = append(seeds, row.Seed)
		case recommend.RowPool:
			pools = append(pools, row.Pool)
		}
	}
	panel := map[string]any{
		"picks": arr(objectSchema([]string{"id", "reason"}, map[string]any{
			"id": idSchema(ids), "reason": strSchema(220),
		}), panelLimit(c)),
		"name": strSchema(60),
	}
	if len(seeds) > 0 {
		panel["seed"] = idSchema(seeds)
	}
	if len(pools) > 0 {
		panel["pool"] = idSchema(pools)
	}
	nextProps := map[string]any{"id": idSchema(ids), "after": strSchema(12), "reason": strSchema(220)}
	props := commonProps(ids)
	props["next"] = arr(objectSchema([]string{"id", "after", "reason"}, nextProps), nextMax)
	props["panels"] = arr(objectSchema([]string{"picks"}, panel), len(p.asked))
	return objectSchema([]string{"next", "panels", "notes", "passed"}, props)
}

type nearAnswer struct {
	Next []struct {
		ID     string `json:"id"`
		After  string `json:"after"`
		Reason string `json:"reason"`
	} `json:"next"`
	Panels []struct {
		Seed  string `json:"seed"`
		Pool  string `json:"pool"`
		Name  string `json:"name"`
		Picks []struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		} `json:"picks"`
	} `json:"panels"`
	commonAnswer
}

// nearRow is one row as the model ordered it.
type nearRow struct {
	picks   []nearPick
	dropped []string
	// name is a pool's own panel's name.
	name string
}

type nearPick struct {
	id, reason, after string
}

// applyNear verifies each pick of each row the model answered (§7.3 step 4),
// and notes the rows with room to spare as the model's. A row left with fewer
// than recommend.MinRowPicks keeps the order and reasons it was formed with.
func applyNear(c *Case, raw json.RawMessage) ([]string, error) {
	var a nearAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("recommend: the near answer: %w", err)
	}
	p := c.plan()
	if p == nil {
		return nil, nil
	}
	allowed := map[string]bool{}
	for _, id := range c.allowed() {
		allowed[id] = true
	}
	top := c.topIDs()
	recent := p.res.Recent
	byKey := map[string]recommend.Row{}
	for _, r := range p.formed {
		byKey[r.Key] = r
	}
	seen := map[string]bool{}
	var changed []string
	if c.change.near == nil {
		c.change.near = map[string]nearRow{}
	}

	// take verifies one pick for row key.
	take := func(key, id, reason string, limit int, n int) (string, bool) {
		if n >= limit || seen[id] || !allowed[id] {
			return "", false
		}
		own := p.rowOf[id] == key
		if !own && !c.nearExtra(p, id, top) {
			return "", false
		}
		if _, ok := c.verifyTitle(id, allowed, nil); !ok {
			return "", false
		}
		seen[id] = true
		return c.cleanReason(id, reason), true
	}
	finish := func(key string, got []nearPick, name string) {
		row := byKey[key]
		if len(got) < recommend.MinRowPicks {
			return
		}
		nr := nearRow{picks: got, name: name}
		have := map[string]bool{}
		for _, g := range got {
			have[g.id] = true
			if p.rowOf[g.id] != key {
				src := c.shown.Source(g.id)
				changed = append(changed, "+"+g.id+" on "+key+" via "+src)
				metrics.RecommendPicksTotal.WithLabelValues(src).Inc()
			}
		}
		for _, pk := range row.Picks {
			if id := recommend.TitleID(pk.Kind, pk.TmdbID); !have[id] {
				nr.dropped = append(nr.dropped, id)
				changed = append(changed, "-"+id+" from "+key)
			}
		}
		c.change.near[key] = nr
	}

	if p.asked[rows.NextKey] {
		var got []nearPick
		for _, in := range a.Next {
			reason, ok := take(rows.NextKey, in.ID, in.Reason, c.d.Limit, len(got))
			if !ok {
				continue
			}
			after := in.After
			if !slices.Contains(recent, after) {
				after = ""
			}
			got = append(got, nearPick{id: in.ID, reason: reason, after: after})
		}
		finish(rows.NextKey, got, "")
	}
	for _, in := range a.Panels {
		key := ""
		switch {
		case in.Seed != "":
			key = "seed-" + in.Seed
		case in.Pool != "":
			key = "pool-" + in.Pool
		}
		row, ok := byKey[key]
		if !ok || !p.asked[key] {
			continue
		}
		var got []nearPick
		for _, pk := range in.Picks {
			reason, ok := take(key, pk.ID, pk.Reason, panelLimit(c), len(got))
			if !ok {
				continue
			}
			got = append(got, nearPick{id: pk.ID, reason: reason})
		}
		name := ""
		if row.Kind == recommend.RowPool {
			name = c.poolName(row.Pool, in.Name)
		}
		finish(key, got, name)
		if name != "" && len(got) >= recommend.MinRowPicks {
			if c.change.poolNames == nil {
				c.change.poolNames = map[string]string{}
			}
			c.change.poolNames[row.Pool] = name
		}
	}
	c.applyCommon(a.commonAnswer, allowed)
	return changed, nil
}

// poolName is the name the model gave a pool's own panel, held to its length;
// empty when the pool has a name or too few seeds to need one (§5.7).
func (c *Case) poolName(pool, name string) string {
	words := strings.Fields(name)
	if len(words) == 0 {
		return ""
	}
	if len(words) > MaxPoolNameWords {
		words = words[:MaxPoolNameWords]
	}
	for _, pl := range c.p.Pools(c.d.Section, c.d.Kind) {
		if pl.ID == pool && pl.Name == "" && len(pl.Seeds()) >= rows.PoolNameFrom {
			return strings.Join(words, " ")
		}
	}
	return ""
}

// rowsOut are the rows as they are stored.
type rowsOut struct {
	res      rows.Result
	rows     []recommend.Row
	modelled rows.Modelled
}

// finalRows forms the rows again with Top picks as it now stands and lays the
// model's answers over them: its order and reasons, the titles it brought
// in, a pool's name. A title it left out is noted so a settling does not put
// it back. A row the model left too short is as it was formed.
func (c *Case) finalRows() *rowsOut {
	res, formed, modelled := c.formRows()
	top := map[string]bool{}
	for _, pk := range c.topClaim() {
		top[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
	}
	onRow := map[string]bool{}
	for _, row := range formed {
		for _, pk := range row.Picks {
			onRow[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
		}
	}
	used := map[string]bool{}
	for i, row := range formed {
		nr, ok := c.change.near[row.Key]
		if !ok {
			continue
		}
		by := map[string]recommend.Pick{}
		for _, pk := range row.Picks {
			by[recommend.TitleID(pk.Kind, pk.TmdbID)] = pk
		}
		var picks []recommend.Pick
		var ids []string
		for _, np := range nr.picks {
			if used[np.id] {
				continue
			}
			pk, ok := by[np.id]
			if !ok {
				// Brought in by the model: it must still be on no other row.
				if onRow[np.id] || top[np.id] {
					continue
				}
				if pk, ok = c.pickFor(np.id); !ok {
					continue
				}
			}
			if np.reason != "" {
				pk.Reason = np.reason
			}
			if np.after != "" {
				if t, ok := c.p.Title(np.after); ok {
					pk.Because = []string{t.Title}
				}
			}
			used[np.id] = true
			ids = append(ids, np.id)
			picks = append(picks, pk)
		}
		if len(picks) < recommend.MinRowPicks {
			continue
		}
		for j := range picks {
			picks[j].Rank = j + 1
		}
		formed[i].Picks = picks
		for _, id := range ids {
			modelled.Mark(row.Key, id)
		}
		for id := range by {
			if !slices.Contains(ids, id) {
				res.Left[row.Key+"/"+id] = c.now
			}
		}
		if nr.name != "" {
			formed[i].Title = nr.name
		}
	}
	return &rowsOut{res: res, rows: formed, modelled: modelled}
}

// pickFor is title id as a row's pick.
func (c *Case) pickFor(id string) (recommend.Pick, bool) {
	ps := c.picksOf([]memory.Pick{{ID: id}})
	if len(ps) == 0 {
		return recommend.Pick{}, false
	}
	return ps[0], true
}
