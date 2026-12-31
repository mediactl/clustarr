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
	"time"

	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
)

// The far ask (§5.8, §7.3): Something different, the complements. The
// harness takes each of the person's heaviest sources (a pool, or a lone
// seed) and, with no model, the titles of the library in the complement band
// of its seeds (rows.Far); the model writes each source's ethos, which no
// pool has until it is first asked, and chooses among the candidates, saying
// what each shares with the ethos and how it differs from the seeds. It is
// asked after the other asks on a rebuild turn, and on an update turn only
// when a source's seeds are not those the row was last made from.
var farAsk = Ask{
	Name: media.AskFar, Rows: []string{recommend.FarKey},
	When:   func(c *Case) bool { return c.farWanted() },
	Schema: farSchema, Apply: applyFar,
}

// FarSeenKey is the memory's pseudo-row of what the far row was made from:
// one pick for each source it answered, "<source>@<its seeds>". An update
// turn asks again only for a source that is not in it.
const FarSeenKey = "far-seen"

// MaxEthosWords is the longest ethos the model writes (§5.8), and
// MaxEthosKeywords the most keywords it marks.
const (
	MaxEthosWords    = 30
	MaxEthosKeywords = 6
)

// farState is the far ask's: the sources formed for the turn, and what the
// answer decided.
type farState struct {
	sources []recommend.FarSource
	// owner is the source each candidate is for.
	owner map[string]string
	ids   []string
	// ethos is each source's ethos the answer gave, by pool id.
	ethos map[string]farEthos
	// picks are the row the answer made; set says it made one.
	picks []memory.Pick
	set   bool
	seen  []memory.Pick
}

type farEthos struct {
	text     string
	keywords []string
}

// farSig is a source's seeds as the far-seen row remembers them.
func farSig(src recommend.FarSource) string {
	seeds := slices.Clone(src.Seeds)
	slices.Sort(seeds)
	return src.Key + "@" + strings.Join(seeds, ",")
}

// farWanted says the turn makes the far ask.
func (c *Case) farWanted() bool {
	if !c.rowsWanted() || c.d.Rows < rows.FarFromRows {
		return false
	}
	st := c.farPlan()
	if len(st.sources) == 0 {
		return false
	}
	if c.turn.Kind == recommend.TurnRebuild {
		return true
	}
	seen := map[string]bool{}
	for _, pk := range c.mem.Rows[c.d.UID][FarSeenKey] {
		seen[pk.ID] = true
	}
	for _, src := range st.sources {
		if !seen[farSig(src)] {
			return true
		}
	}
	return false
}

// farPlan forms the turn's sources once, from what the rows stand as after
// the asks before it: a complement is on no other row.
func (c *Case) farPlan() *farState {
	if c.change.far == nil {
		c.change.far = &farState{owner: map[string]string{}}
		taken := map[string]bool{}
		for id := range c.topIDs() {
			taken[id] = true
		}
		for _, row := range c.finalRows().rows {
			for _, pk := range row.Picks {
				taken[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
			}
		}
		passed := map[string]bool{}
		for _, ps := range c.change.passed {
			passed[ps.ID] = true
		}
		st := c.change.far
		st.sources = rows.Far(rows.FarInput{
			Taste: c.p, Section: c.d.Section, Kind: c.d.Kind,
			Taken:  func(id string) bool { return taken[id] || c.others[id] },
			Passed: func(id string) bool { return c.mem.IsPassed(id) || passed[id] },
		})
		for _, src := range st.sources {
			for _, id := range src.Candidates {
				st.owner[id] = src.Key
				st.ids = append(st.ids, id)
			}
		}
		slices.Sort(st.ids)
	}
	return c.change.far
}

// farSources are the sources the far ask shows.
func (c *Case) farSources() []recommend.FarSource { return c.farPlan().sources }

func farSchema(c *Case, _ []string) map[string]any {
	st := c.farPlan()
	keys := make([]string, len(st.sources))
	for i, src := range st.sources {
		keys[i] = src.Key
	}
	props := commonProps(st.ids)
	props["sources"] = arr(objectSchema([]string{"source", "ethos", "keywords"}, map[string]any{
		"source":   idSchema(keys),
		"ethos":    strSchema(260),
		"keywords": arr(strSchema(40), MaxEthosKeywords),
	}), len(keys))
	props["far"] = arr(objectSchema([]string{"id", "source", "shares", "differs", "reason"}, map[string]any{
		"id":      idSchema(st.ids),
		"source":  idSchema(keys),
		"shares":  strSchema(160),
		"differs": strSchema(160),
		"reason":  strSchema(220),
	}), rows.FarSize)
	return objectSchema([]string{"sources", "far", "notes", "passed"}, props)
}

type farAnswer struct {
	Sources []struct {
		Source   string   `json:"source"`
		Ethos    string   `json:"ethos"`
		Keywords []string `json:"keywords"`
	} `json:"sources"`
	Far []struct {
		ID      string `json:"id"`
		Source  string `json:"source"`
		Shares  string `json:"shares"`
		Differs string `json:"differs"`
		Reason  string `json:"reason"`
	} `json:"far"`
	commonAnswer
}

// applyFar verifies the answer with no model: an ethos is clipped to its
// words and its keywords held to the seeds' own; a complement must be one of
// the candidates shown, pass the checks of any pick, and say what it shares
// and how it differs. A row of fewer than recommend.MinRowPicks is no answer
// and leaves the row as it stands, though an ethos written is kept.
func applyFar(c *Case, raw json.RawMessage) ([]string, error) {
	var a farAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("recommend: the far answer: %w", err)
	}
	st := c.farPlan()
	byKey := map[string]recommend.FarSource{}
	for _, src := range st.sources {
		byKey[src.Key] = src
	}
	allowed := map[string]bool{}
	for _, id := range c.allowed() {
		if st.owner[id] != "" {
			allowed[id] = true
		}
	}
	c.applyCommon(a.commonAnswer, allowed)

	for _, in := range a.Sources {
		src, ok := byKey[in.Source]
		if !ok {
			continue
		}
		text := clipWords(in.Ethos, MaxEthosWords)
		if text == "" {
			continue
		}
		if st.ethos == nil {
			st.ethos = map[string]farEthos{}
		}
		st.ethos[src.Pool] = farEthos{text: text, keywords: c.ethosKeywords(src, in.Keywords)}
	}

	standing := map[string]memory.Pick{}
	for _, pk := range c.mem.Rows[c.d.UID][recommend.FarKey] {
		standing[pk.ID] = pk
	}
	var picks []memory.Pick
	seen := map[string]bool{}
	franchise := map[string]int{}
	for _, in := range a.Far {
		if len(picks) >= min(rows.FarSize, c.d.Limit) {
			break
		}
		t, ok := c.verifyTitle(in.ID, allowed, seen)
		if !ok {
			continue
		}
		if t.Franchise != "" {
			if franchise[t.Franchise] >= MaxPerFranchise {
				continue
			}
			franchise[t.Franchise]++
		}
		shares, differs := c.cleanReason(in.ID, in.Shares), c.cleanReason(in.ID, in.Differs)
		if shares == "" || differs == "" {
			continue
		}
		reason := c.cleanReason(in.ID, in.Reason)
		if reason == "" {
			reason = c.cleanReason(in.ID, "Shares: "+shares+" Differs: "+differs)
		}
		seen[in.ID] = true
		pk := memory.Pick{ID: in.ID, Reason: reason, Basis: []string{st.owner[in.ID]}, AddedAt: c.now, Shares: shares, Differs: differs, Source: rows.SourceTurn}
		if old, ok := standing[in.ID]; ok {
			pk.AddedAt = old.AddedAt
		}
		picks = append(picks, pk)
	}
	var changed []string
	for key, e := range st.ethos {
		changed = append(changed, "ethos "+key+": "+e.text)
	}
	slices.Sort(changed)
	if len(picks) < recommend.MinRowPicks {
		return changed, nil
	}
	st.picks, st.set = picks, true
	for _, src := range st.sources {
		st.seen = append(st.seen, memory.Pick{ID: farSig(src), AddedAt: c.now})
	}
	for _, pk := range picks {
		if _, ok := standing[pk.ID]; !ok {
			changed = append(changed, "+"+pk.ID+" on far via "+c.shown.Source(pk.ID))
			metrics.RecommendPicksTotal.WithLabelValues(c.shown.Source(pk.ID)).Inc()
		}
	}
	for id := range standing {
		if !seen[id] {
			changed = append(changed, "-"+id+" from far")
		}
	}
	return changed, nil
}

// clipWords is s held to n words.
func clipWords(s string, n int) string {
	w := strings.Fields(s)
	if len(w) > n {
		w = w[:n]
	}
	return strings.Join(w, " ")
}

// ethosKeywords are the keywords the model marked that one of the source's
// seeds holds, each once, as the seed writes it.
func (c *Case) ethosKeywords(src recommend.FarSource, marked []string) []string {
	have := map[string]string{}
	for _, s := range src.Seeds {
		if t, ok := c.p.Title(s); ok {
			for _, k := range t.Keywords {
				have[strings.ToLower(k)] = k
			}
		}
	}
	var out []string
	for _, k := range marked {
		if w, ok := have[strings.ToLower(strings.TrimSpace(k))]; ok && !slices.Contains(out, w) && len(out) < MaxEthosKeywords {
			out = append(out, w)
		}
	}
	return out
}

// farSet says the far answer made the row.
func (c *Case) farSet() bool { return c.change.far != nil && c.change.far.set }

// applyFarMemory writes what the far answer decided into the memory record:
// each ethos on its pool, and the row's picks with what it was made from.
func (c *Case) applyFarMemory(r *memory.Record, now time.Time) {
	st := c.change.far
	if st == nil {
		return
	}
	for id, e := range st.ethos {
		if p, ok := r.Pool(id); ok {
			p.Ethos, p.EthosKeywords, p.NamedAt = e.text, e.keywords, now
		}
	}
	if st.set {
		r.SetRow(c.d.UID, recommend.FarKey, st.picks)
		r.SetRow(c.d.UID, FarSeenKey, st.seen)
	}
}

// farOnPicks puts Something different on the picks record: the row the
// answer made, or the row as it stands, in either case less what is on
// another row now, what they watched and what the library no longer has.
// A row left with fewer than recommend.MinRowPicks is not kept.
func (c *Case) farOnPicks(p *recommend.Picks) {
	if st := c.change.far; st != nil && st.set {
		row := recommend.Row{
			Kind: recommend.RowFar, Key: recommend.FarKey, Title: "Something different",
			Summary: "Titles with the nerve of what you love, in a form you have not tried.",
			Picks:   c.picksOf(st.picks),
		}
		p.Far = &row
	}
	if p.Far == nil {
		return
	}
	taken := map[string]bool{}
	for _, pk := range c.topClaim() {
		taken[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
	}
	for _, row := range p.Rows {
		for _, pk := range row.Picks {
			taken[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
		}
	}
	var keep []recommend.Pick
	for _, pk := range p.Far.Picks {
		id := recommend.TitleID(pk.Kind, pk.TmdbID)
		if taken[id] || !c.candidates[id] {
			continue
		}
		pk.Rank = len(keep) + 1
		keep = append(keep, pk)
	}
	if len(keep) < recommend.MinRowPicks {
		p.Far = nil
		return
	}
	p.Far.Picks = keep
	p.Account = c.turn.Account
}
