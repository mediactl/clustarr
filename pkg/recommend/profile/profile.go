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

// Package profile composes one person's taste with no model (the
// recommender design, 2026-12-16, §4 and §5): their signals weighed by
// package taste, grouped into pools by package pool over the likeness of
// package likeness, and scored by package score. A *Profile is a
// recommend.Taste; the model-free parts of every row, the MCP server's
// resources and the harness read it.
//
// The work is lazy where it is large: pairs are measured when asked and
// cached, a candidate's fit and score when asked for.
package profile

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/likeness"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/pool"
	"github.com/mediactl/clustarr/pkg/recommend/score"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
)

// LedgerLimit is how many of the strongest unrated titles the ledger holds
// beside every rated one (§4.5).
const LedgerLimit = 150

type state struct {
	entry signals.Entry
	// ev is the evidence after the trend's lift.
	ev    taste.Evidence
	w     recommend.Weighted
	trend float64
}

// Profile is one person's worked-out taste.
type Profile struct {
	rec    signals.Record
	now    time.Time
	scale  taste.Scale
	titles []recommend.Title
	byID   map[string]int
	ix     *likeness.Index

	st      map[string]*state
	order   []recommend.Weighted // heaviest lasting pull first
	pools   []recommend.Pool     // every pool, heaviest first per section and kind
	dislike []recommend.Weighted
	// dislikes push fits down; ruling are the rated ones, which can rule
	// a title out.
	dislikes []pool.Dislike
	ruling   []string
	seeds    []string
	habits   taste.Habits

	// registry bookkeeping for Remember.
	repaired bool
	nextPool int
	names    map[string]memory.Pool

	watchedSet *likeness.Subset

	mu     sync.Mutex
	scores map[string]recommend.Scored
	ruled  map[string]bool
	cands  map[string][]string
}

var _ recommend.Taste = (*Profile)(nil)

// Build works one person's taste out with no model. mem may be nil. titles
// is the whole catalog.
func Build(rec signals.Record, titles []recommend.Title, mem *memory.Record, now time.Time) *Profile {
	p := &Profile{
		rec: rec, now: now, titles: titles,
		byID:   make(map[string]int, len(titles)),
		st:     map[string]*state{},
		scores: map[string]recommend.Scored{},
		ruled:  map[string]bool{},
		cands:  map[string][]string{},
		names:  map[string]memory.Pool{},
	}
	for i, t := range titles {
		if t.ID != "" {
			p.byID[t.ID] = i
		}
	}
	p.ix = likeness.New(titles)
	p.weigh(now)
	standing, o := p.registry(mem, now)
	p.group(standing, o, mem, now)
	p.finish(mem)
	return p
}

// weigh is §4.2 and §4.3: every entry's evidence, before the trend.
func (p *Profile) weigh(now time.Time) {
	var ratings []int32
	for _, e := range p.rec.Entries {
		if e.Rated {
			ratings = append(ratings, e.Rating)
		}
	}
	p.scale = taste.NewScale(ratings)
	for _, e := range p.rec.Entries {
		if e.ID == "" || !e.Evidence() {
			continue
		}
		if _, dup := p.st[e.ID]; dup {
			continue
		}
		ev := taste.Weigh(e, p.scale, now)
		p.st[e.ID] = &state{entry: e, ev: ev, w: taste.Settle(e, ev, 0, p.scale, now)}
	}
}

// homeSections is the section most of a person's watched titles of each kind
// are in, which a title the server lacks is pooled with.
func (p *Profile) homeSections() map[recommend.Kind]string {
	count := map[recommend.Kind]map[string]int{}
	for id := range p.st {
		if t, ok := p.title(id); ok && t.Section != "" {
			if count[t.Kind] == nil {
				count[t.Kind] = map[string]int{}
			}
			count[t.Kind][t.Section]++
		}
	}
	home := map[recommend.Kind]string{}
	for k, m := range count {
		best, bn := "", 0
		for s, n := range m {
			if n > bn || (n == bn && s < best) {
				best, bn = s, n
			}
		}
		home[k] = best
	}
	return home
}

func (p *Profile) title(id string) (recommend.Title, bool) {
	i, ok := p.byID[id]
	if !ok {
		return recommend.Title{}, false
	}
	return p.titles[i], true
}

// registry reads the memory's pools and says whether this is a repair.
func (p *Profile) registry(mem *memory.Record, now time.Time) ([]pool.Standing, pool.Options) {
	var standing []pool.Standing
	o := pool.Options{Repair: true}
	if mem != nil {
		p.nextPool = mem.NextPool
		for _, mp := range mem.Pools {
			p.names[mp.ID] = mp
			standing = append(standing, pool.Standing{ID: mp.ID, Section: mp.Section, Kind: mp.Kind, Members: mp.Members})
			if n, err := strconv.Atoi(strings.TrimPrefix(mp.ID, "p")); err == nil {
				p.nextPool = max(p.nextPool, n)
			}
		}
		o.Standing = standing
		o.Pins = mem.Pins
		if len(mem.Pools) > 0 && !mem.PoolsAt.IsZero() && now.Sub(mem.PoolsAt) < pool.RepairEvery {
			o.Repair = false
			o.PinsAfter = mem.PinsAt
		}
	}
	p.repaired = o.Repair
	return standing, o
}

// group is §5.3's one pass: members settled on their weights without the
// trend, the groups formed, the trend worked out from each, the weights
// lifted by it, then the roles and the pools measured.
func (p *Profile) group(standing []pool.Standing, o pool.Options, mem *memory.Record, now time.Time) {
	home := p.homeSections()
	var items []pool.Item
	for id, s := range p.st {
		if !taste.Positive(s.w.Role) || !p.ix.Known(id) {
			continue
		}
		t, _ := p.title(id)
		sec := t.Section
		if sec == "" {
			sec = home[t.Kind]
		}
		items = append(items, pool.Item{ID: id, Section: sec, Kind: t.Kind, Role: s.w.Role, Share: taste.Share(s.w), Pull: s.w.Pull()})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	groups := pool.Form(items, p.ix.Likeness, o)

	// The trend of a title they are for: its pool's resemblance to it.
	for _, g := range groups {
		for _, id := range g.Members {
			var sum float64
			for _, other := range g.Members {
				if other != id {
					sum += p.ix.Likeness(id, other)
				}
			}
			p.lift(id, taste.TrendOf(sum))
		}
	}
	// The same for what they dropped, by the other dropped and disliked.
	var neg []string
	for id, s := range p.st {
		if s.ev.Has() && (s.ev.Dropped || s.w.Role == recommend.RoleDislike) && p.ix.Known(id) {
			neg = append(neg, id)
		}
	}
	sort.Strings(neg)
	for _, id := range neg {
		if !p.st[id].ev.Dropped {
			continue
		}
		var sum float64
		for _, other := range neg {
			if other != id {
				sum += p.ix.Likeness(id, other)
			}
		}
		p.lift(id, taste.TrendOf(sum))
	}

	// Pool ids: a matched standing pool keeps its id.
	then := now.Add(-pool.TrendWindow)
	in := pool.Inputs{
		Like: p.ix.Likeness,
		Weight: func(id string) (recommend.Weighted, bool) {
			s, ok := p.st[id]
			if !ok {
				return recommend.Weighted{}, false
			}
			return s.w, true
		},
		ThenMoodPull: func(id string) float64 {
			s, ok := p.st[id]
			if !ok || !s.ev.Has() {
				return 0
			}
			if !s.entry.FirstAt.IsZero() && s.entry.FirstAt.After(then) {
				return 0
			}
			return (s.ev.Weight - recommend.Neutral) * taste.Mood(s.ev.Confidence, taste.Age(s.ev.At, then))
		},
	}
	for _, g := range groups {
		id := g.ID
		if id == "" {
			p.nextPool++
			id = "p" + strconv.Itoa(p.nextPool)
		}
		pl := pool.Finish(g, id, in)
		if mp, ok := p.names[id]; ok {
			pl.Name, pl.Ethos, pl.EthosKeywords = mp.Name, mp.Ethos, slices.Clone(mp.EthosKeywords)
		}
		p.pools = append(p.pools, pl)
	}
	sort.SliceStable(p.pools, func(i, j int) bool {
		a, b := p.pools[i], p.pools[j]
		if a.Section != b.Section {
			return a.Section < b.Section
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Weight > b.Weight
	})
}

// lift settles one title again with its trend.
func (p *Profile) lift(id string, trend float64) {
	s := p.st[id]
	s.trend = trend
	s.ev = taste.Lift(s.ev, trend)
	s.w = taste.Settle(s.entry, s.ev, trend, p.scale, p.now)
}

// finish collects what the rest of the interface reads.
func (p *Profile) finish(mem *memory.Record) {
	for _, s := range p.st {
		p.order = append(p.order, s.w)
		switch s.w.Role {
		case recommend.RoleDislike:
			p.dislike = append(p.dislike, s.w)
			if str := taste.Strength(s.w); str > 0 {
				p.dislikes = append(p.dislikes, pool.Dislike{ID: s.w.ID, Strength: str})
				if s.w.Rated && p.ix.Known(s.w.ID) {
					p.ruling = append(p.ruling, s.w.ID)
				}
			}
		case recommend.RoleSeed:
			if p.ix.Known(s.w.ID) {
				p.seeds = append(p.seeds, s.w.ID)
			}
		}
	}
	byPull := func(ws []recommend.Weighted, desc bool) {
		sort.Slice(ws, func(i, j int) bool {
			a, b := ws[i].Pull(), ws[j].Pull()
			if a != b {
				return (a > b) == desc
			}
			return ws[i].ID < ws[j].ID
		})
	}
	byPull(p.order, true)
	byPull(p.dislike, false)
	sort.Slice(p.dislikes, func(i, j int) bool { return p.dislikes[i].ID < p.dislikes[j].ID })
	sort.Strings(p.ruling)
	sort.Strings(p.seeds)

	var read []string
	for _, w := range p.order {
		if w.Lasting > 0 && p.ix.Known(w.ID) {
			read = append(read, w.ID)
		}
	}
	p.watchedSet = p.ix.Subset(read)

	shelf := map[string]time.Time{}
	if mem != nil {
		for _, rows := range mem.Rows {
			for _, picks := range rows {
				for _, pk := range picks {
					if at, ok := shelf[pk.ID]; !ok || pk.AddedAt.Before(at) {
						shelf[pk.ID] = pk.AddedAt
					}
				}
			}
		}
	}
	p.habits = taste.WorkHabits(p.order, p.scale, p.title, shelf)
}

// Remember writes the pool registry back into mem, so pool ids stay stable:
// every pool's members, its section and kind, with the name and ethos the
// model gave it, the counter that numbers the next pool, and when the
// grouping was last done from nothing.
func (p *Profile) Remember(mem *memory.Record) {
	if mem == nil {
		return
	}
	old := map[string]memory.Pool{}
	for _, mp := range mem.Pools {
		old[mp.ID] = mp
	}
	reg := make([]memory.Pool, 0, len(p.pools))
	for _, pl := range p.pools {
		mp := old[pl.ID]
		mp.ID, mp.Section, mp.Kind = pl.ID, pl.Section, pl.Kind
		mp.Members = make([]string, len(pl.Members))
		for i, m := range pl.Members {
			mp.Members[i] = m.ID
		}
		reg = append(reg, mp)
	}
	mem.Pools = reg
	mem.NextPool = max(mem.NextPool, p.nextPool)
	if p.repaired {
		mem.PoolsAt = p.now
	}
	mem.PinsAt = p.now
}

// ---- recommend.Taste ----

// Account is the person's plex.tv account id.
func (p *Profile) Account() int64 { return p.rec.Account }

// Now is when the taste was worked out.
func (p *Profile) Now() time.Time { return p.now }

// Title is the catalog's document for a title.
func (p *Profile) Title(id string) (recommend.Title, bool) { return p.title(id) }

// Record is the signals the taste was worked out from.
func (p *Profile) Record() signals.Record { return p.rec }

// Scale is the person's own centre and spread of rating, and how many
// ratings it rests on (§4.3).
func (p *Profile) Scale() (centre, spread float64, count int) {
	return p.scale.Centre, p.scale.Spread, p.scale.Count
}

// Habits is §4.6's aggregate.
func (p *Profile) Habits() taste.Habits { return p.habits }

// Watched is every title the person touched, heaviest lasting pull first.
func (p *Profile) Watched() []recommend.Weighted { return slices.Clone(p.order) }

// Weight is one watched title's.
func (p *Profile) Weight(id string) (recommend.Weighted, bool) {
	s, ok := p.st[id]
	if !ok {
		return recommend.Weighted{}, false
	}
	return s.w, true
}

// Seen says the person touched the title.
func (p *Profile) Seen(id string) bool { _, ok := p.st[id]; return ok }

// Dislikes are the titles that push others down, the strongest first.
func (p *Profile) Dislikes() []recommend.Weighted { return slices.Clone(p.dislike) }

// DislikeFit is how alike a dislike is to a pool, with no penalty: §5.3's
// "each with its likeness to every pool".
func (p *Profile) DislikeFit(id string, pl recommend.Pool) float64 {
	return pool.FitPlain(id, pl.Members, p.ix.Likeness)
}

// Pools are the person's pools of kind in section, heaviest first.
func (p *Profile) Pools(section string, kind recommend.Kind) []recommend.Pool {
	var out []recommend.Pool
	for _, pl := range p.pools {
		if pl.Kind == kind && (section == "" || pl.Section == section) {
			out = append(out, pl)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Weight > out[j].Weight })
	return out
}

// Titles is every catalog title of kind in section, watched or not.
func (p *Profile) Titles(section string, kind recommend.Kind) []recommend.Title {
	var out []recommend.Title
	for _, t := range p.titles {
		if t.ID != "" && t.Kind == kind && t.Section == section && t.OnServer {
			out = append(out, t)
		}
	}
	return out
}

// Likeness is §5.2's measure between two titles.
func (p *Profile) Likeness(a, b string) float64 { return p.ix.Likeness(a, b) }

// Surface is the measure without the keywords.
func (p *Profile) Surface(a, b string) float64 { return p.ix.Surface(a, b) }

// Fit is §5.4's fit of a title to a pool.
func (p *Profile) Fit(id string, pl recommend.Pool) float64 {
	return pool.Fit(id, pl.Members, p.ix.Likeness, p.dislikes)
}

// Score is §5.4's score of a title: from the watched titles it resembles,
// steadied by its community rating.
func (p *Profile) Score(id string) recommend.Scored {
	p.mu.Lock()
	s, ok := p.scores[id]
	p.mu.Unlock()
	if ok {
		return s
	}
	t, known := p.title(id)
	if !known || !p.ix.Known(id) {
		return recommend.Scored{}
	}
	var near []score.Near
	for _, wid := range p.watchedSet.Related(id) {
		st := p.st[wid]
		if st == nil || st.w.Lasting <= 0 {
			continue
		}
		l := p.ix.Likeness(id, wid)
		if l < score.MinLikeness {
			continue
		}
		near = append(near, score.Near{Likeness: l, Weight: st.w.Weight, Confidence: st.w.Lasting})
	}
	s = score.Lift(score.Compute(near, score.Community(t.Rating, t.Votes)), p.likes(t), p.youth(t))
	p.mu.Lock()
	p.scores[id] = s
	p.mu.Unlock()
	return s
}

// RuledOut says a title is more alike to a rated dislike than to any seed.
func (p *Profile) RuledOut(id string) bool {
	p.mu.Lock()
	r, ok := p.ruled[id]
	p.mu.Unlock()
	if ok {
		return r
	}
	r = len(p.ruling) > 0 && score.RuledOut(id, p.ix.Likeness, p.ruling, p.seeds)
	p.mu.Lock()
	p.ruled[id] = r
	p.mu.Unlock()
	return r
}

// Candidates are §5.10's filters, less the passed-over list: on the server,
// in the section, of the kind, playable under the person's share, not
// touched by them, and not ruled out. In catalog order.
func (p *Profile) Candidates(section string, kind recommend.Kind) []string {
	key := string(kind) + "\x00" + section
	p.mu.Lock()
	c, ok := p.cands[key]
	p.mu.Unlock()
	if ok {
		return slices.Clone(c)
	}
	for _, t := range p.titles {
		if t.ID == "" || !t.OnServer || t.Kind != kind || (section != "" && t.Section != section) {
			continue
		}
		if p.Seen(t.ID) || p.entryTouched(t.ID) {
			continue
		}
		if !p.rec.Access.Plays(t.Kind, t.Section, t.Certification) {
			continue
		}
		if p.RuledOut(t.ID) || p.Avoided(t) {
			continue
		}
		c = append(c, t.ID)
	}
	p.mu.Lock()
	p.cands[key] = c
	p.mu.Unlock()
	return slices.Clone(c)
}

// entryTouched covers an entry that is in the record but not weighed.
func (p *Profile) entryTouched(id string) bool {
	e, ok := p.rec.Entry(id)
	return ok && e.Touched()
}

// ---- the loader ----

// CatalogTTL is how long a read of the catalog bucket is kept.
const CatalogTTL = 60 * time.Second

// Loader reads what Build needs from the buckets. The catalog, about 2,500
// keys, is read whole and kept for CatalogTTL, so two loads in a row do not
// scan twice.
type Loader struct {
	Signals, Catalog, Memory events.KV

	mu     sync.Mutex
	at     time.Time
	titles []recommend.Title
}

// Titles is the whole catalog, as read at most CatalogTTL ago. The slice is
// shared: do not change it.
func (l *Loader) Titles(ctx context.Context, now time.Time) ([]recommend.Title, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.titles != nil && now.Sub(l.at) >= 0 && now.Sub(l.at) < CatalogTTL {
		return l.titles, nil
	}
	entries, err := l.Catalog.Entries(ctx)
	if err != nil {
		return nil, err
	}
	titles := make([]recommend.Title, 0, len(entries))
	for _, e := range entries {
		var t recommend.Title
		if len(e.Value) == 0 || json.Unmarshal(e.Value, &t) != nil || t.ID == "" {
			continue
		}
		titles = append(titles, t)
	}
	sort.Slice(titles, func(i, j int) bool { return titles[i].ID < titles[j].ID })
	l.titles, l.at = titles, now
	return titles, nil
}

// Load builds account's profile from the buckets. A person the feed has no
// record of yet gets an empty profile (BuiltAt zero in Record).
func (l *Loader) Load(ctx context.Context, account int64, now time.Time) (*Profile, error) {
	rec, ok, err := signals.Read(ctx, l.Signals, account)
	if err != nil {
		return nil, err
	}
	if !ok {
		rec = signals.Record{Account: account}
	}
	titles, err := l.Titles(ctx, now)
	if err != nil {
		return nil, err
	}
	var mem *memory.Record
	if l.Memory != nil {
		m, ok, err := memory.Store{KV: l.Memory}.Read(ctx, account)
		if err != nil {
			return nil, err
		}
		if ok {
			mem = &m
		}
	}
	return Build(rec, titles, mem, now), nil
}
