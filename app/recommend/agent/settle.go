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
	"sync"
	"time"

	"github.com/jonboulle/clockwork"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/serve"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// Profiles works one person's taste out.
type Profiles interface {
	Load(ctx context.Context, account int64, now time.Time) (*profile.Profile, error)
}

var _ Profiles = (*profile.Loader)(nil)

// Settler is the list task (the recommendation engine design, ADR-0034,
// section 7): the settle task of the recommender design, grown, and the
// handler of events.ConsumerRecommendSettle. For each library a person's
// collections are of it builds their list and writes it to
// clustarr-recommend-lists, then forms each collection's Top picks and rows
// from it. It asks no model. It alone orders a collection's Picks.Picks; the
// model's turn adds reasons to them (pkg/recommend/harness).
//
// A collection the list does not order (list.Orders: one with a prompt, or one
// of a library whose list was made with no model) is the turn's: its Top picks
// are left as the turn answered them, and its rows are formed beside them once
// it has.
//
// A thin forming empties nothing: standing Top picks and rows stay, less what
// may no longer be shown.
type Settler struct {
	// Picks is clustarr-recommend, which Settler writes Picks, Rows and
	// Account of; Memory is clustarr-recommend-memory, where it keeps what
	// each row holds and when each title came on it.
	Picks  events.KV
	Memory memory.Store
	// Lists is clustarr-recommend-lists, which Settler writes, and Signals
	// clustarr-recommend-signals, read for the record's revision.
	Lists   events.KV
	Signals events.KV
	// Models holds each library's current model.
	Models *Holders
	// Profiles builds the taste the lists and rows are made from.
	Profiles Profiles
	Clock    clockwork.Clock
	// Catalog is the whole catalog, which a list's titles and the wants are
	// chosen from. Wants is clustarr-recommend-wants; nil leaves wants unkept
	// (§10). Leads looks up the titles outside the catalog they are also
	// chosen from; nil chooses from the catalog alone.
	Catalog Catalog
	Wants   wants.Store
	Leads   Leads

	mu sync.Mutex
	// libraries are the last source.Library built of each library.
	libraries map[libraryKey]cachedLibrary
}

// Handle is the consumer's handler.
func (s *Settler) Handle(ctx context.Context, m events.Message) error {
	ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.agent"), "recommend.agent.Settle")
	defer span.End()
	env := m.Envelope()
	if env.Schema != (schema.RecommendSettleTask{}).Schema() {
		return events.Discard("not a recommendation settle", fmt.Errorf("schema %q", env.Schema))
	}
	var task schema.RecommendSettleTask
	if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
		return events.Discard("undecodable recommendation settle", err)
	}
	err := s.Settle(ctx, task.Settle)
	tracing.RecordError(span, err)
	return err
}

// settled is one collection's rows as formed.
type settled struct {
	uid      string
	res      rows.Result
	modelled rows.Modelled
	// top is Top picks as written, from the list of source.
	top    []recommend.Pick
	source string
	// stood says the standing Top picks were kept, the list giving too few.
	stood bool
	// far is Something different as the picks record holds it after the
	// rows beside it were formed; hadFar says the record held one before.
	far    *recommend.Row
	hadFar bool
}

// errNoAnswer is a collection of the turn's with no answer yet: its Top picks come
// first, and the turn that writes them settles the rows after.
var errNoAnswer = errors.New("recommend: no answer yet")

// Settle builds the person's list of each library their collections are of,
// and for a managed person writes each collection's Top picks and rows from
// it and keeps what they hold. A collection for several people has no list.
func (s *Settler) Settle(ctx context.Context, task recommend.Settle) error {
	log := logging.FromContext(ctx).With("account", task.Account)
	var want []recommend.Declared
	for _, d := range task.Collections {
		if len(d.Accounts) == 1 && d.Accounts[0] == task.Account && d.UID != "" {
			want = append(want, d)
		}
	}
	if len(want) == 0 && !s.keepsWants() {
		return nil
	}
	now := s.Clock.Now().UTC()
	// Read before the taste is, so that the list never says it saw more than
	// it did.
	revision, err := s.revision(ctx, task.Account)
	if err != nil {
		return err
	}
	prof, err := s.Profiles.Load(ctx, task.Account, now)
	if err != nil {
		return fmt.Errorf("recommend: the taste of %d: %w", task.Account, err)
	}
	// Only managed people are given rows (§5.10) and wants; a list is made
	// for whoever is asked about.
	managed := prof.Record().Managed
	var wantsErr error
	switch {
	case managed:
		// The titles the server lacks that they would be glad of (§10).
		wantsErr = s.keepWants(ctx, prof, now)
	case s.keepsWants():
		log.InfoContext(ctx, "recommend: no rows for a person who is not managed")
		// Nor wants: a list that names them stops adding for them.
		wantsErr = s.Wants.Delete(ctx, task.Account)
	}
	if len(want) == 0 {
		return wantsErr
	}
	lists, err := s.lists(ctx, prof, revision, want, now)
	errs := []error{wantsErr, err}
	if !managed {
		return errors.Join(errs...)
	}
	mem, _, err := s.Memory.Read(ctx, task.Account)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}

	var done []settled
	for _, d := range want {
		rec, listed := lists[libraryKey{d.Section, d.Kind}]
		// With no list there is no saying who orders a prompt-less one: it
		// waits for the settle that writes it.
		if !d.Prompted() && !listed {
			continue
		}
		if !list.Orders(d, rec) {
			st, ok, err := s.besideTurn(ctx, prof, mem, d, task.Account, now)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s/%s: %w", d.Namespace, d.Name, err))
			}
			if ok {
				done = append(done, st)
			}
			continue
		}
		top := mem.Rows[d.UID]["top"]
		st := settled{uid: d.UID, source: rec.Source}
		_, err := recommend.UpdatePicks(ctx, s.Picks, d.UID, func(p *recommend.Picks) error {
			in := rows.Input{
				Taste: prof, Declared: d, Managed: true, Was: rows.StandingOf(mem.Rows[d.UID]),
				Passed: mem.IsPassed, Now: now,
			}
			record := prof.Record()
			view := serve.View{Signals: &record, Title: prof.Title, Passed: mem.IsPassed}
			shows := func(pk recommend.Pick) bool {
				return view.Shows(d.Section, d.Kind, recommend.TitleID(pk.Kind, pk.TmdbID))
			}
			in.Top = rows.TopFromList(in, rec)
			st.stood = false
			if len(in.Top) < min(recommend.MinRowPicks, max(d.Limit, 1)) {
				standing := slices.DeleteFunc(slices.Clone(p.Picks), func(pk recommend.Pick) bool { return !shows(pk) })
				if len(standing) > 0 {
					log.DebugContext(ctx, "recommend: the standing picks are kept", "formed", len(in.Top), "kept", len(standing))
					in.Top, st.stood = rows.Ranked(standing), true
				}
			}
			if !st.stood {
				explained(prof, in.Top, top)
				p.BuiltAt = now
			}
			st.res = rows.FromList(in, rec)
			// What the model ordered of a row stays as it ordered it.
			st.res.Rows, st.modelled = rows.Order(st.res.Rows, mem.Rows[d.UID])
			formed := len(st.res.Rows)
			st.res.Rows = rows.Keep(st.res, p.Rows, in.Top, d.Rows, shows)
			if kept := len(st.res.Rows) - formed; kept > 0 {
				log.DebugContext(ctx, "recommend: standing rows are kept", "formed", formed, "kept", kept)
			}
			p.Account = task.Account
			p.Picks, p.Rows = in.Top, st.res.Rows
			// Something different is the model's row (harness): it keeps
			// to what no row formed here holds, they have not touched and
			// the library still has.
			st.hadFar = p.Far != nil
			rows.TrimFar(p, func(id string) bool {
				_, ok := prof.Title(id)
				return !ok || prof.Seen(id)
			})
			st.far, st.top = p.Far, in.Top
			return nil
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s/%s: %w", d.Namespace, d.Name, err))
			continue
		}
		done = append(done, st)
		log.InfoContext(ctx, "recommend: picks and rows formed", "collection", d.Namespace+"/"+d.Name,
			"picks", len(st.top), "rows", len(st.res.Rows), "source", st.source)
	}
	if len(done) > 0 {
		// What stood on a row and was watched is gone when the row is formed
		// again: it is counted, once, when the record is written.
		var watched map[rows.Tally]int
		rec := prof.Record()
		touched := func(id string) bool {
			e, ok := rec.Entry(id)
			return ok && e.Touched()
		}
		if _, err := s.Memory.Update(ctx, task.Account, func(r *memory.Record) error {
			prof.Remember(r)
			watched = map[rows.Tally]int{}
			for _, st := range done {
				for tally, n := range rows.Watched(r, st.uid, touched) {
					watched[tally] += n
				}
				rows.Remember(r, st.uid, st.res, st.modelled, now)
				// A prompted collection's Top picks are the turn's to keep.
				if st.source != rows.SourceTurn && !st.stood {
					keepTop(r, st, touched, now)
				}
				if st.hadFar {
					rows.KeepFar(r, st.uid, st.far)
				}
			}
			return nil
		}); err != nil {
			errs = append(errs, err)
		} else {
			for tally, n := range watched {
				metrics.RecommendPicksWatchedTotal.WithLabelValues(tally.Row, tally.Source).Add(float64(n))
			}
		}
	}
	return errors.Join(errs...)
}

// besideTurn forms the rows of a collection the list does not order beside the Top picks the
// model's turn answered, which it leaves. It reports false with no rows to
// keep: the collection has Top picks alone, or no answer yet.
func (s *Settler) besideTurn(ctx context.Context, prof *profile.Profile, mem memory.Record, d recommend.Declared, account int64, now time.Time) (settled, bool, error) {
	st := settled{uid: d.UID, source: rows.SourceTurn}
	if d.Rows <= 1 {
		return st, false, nil
	}
	log := logging.FromContext(ctx).With("account", account, "collection", d.Namespace+"/"+d.Name)
	_, err := recommend.UpdatePicks(ctx, s.Picks, d.UID, func(p *recommend.Picks) error {
		if p.BuiltAt.IsZero() && len(p.Picks) == 0 {
			return errNoAnswer
		}
		st.res = rows.Make(rows.Input{
			Taste: prof, Declared: d, Top: p.Picks, Managed: true, Was: rows.StandingOf(mem.Rows[d.UID]),
			Passed: mem.IsPassed, Now: now,
		})
		st.res.Source = rows.SourceTurn
		// What the model ordered of a row stays as it ordered it.
		st.res.Rows, st.modelled = rows.Order(st.res.Rows, mem.Rows[d.UID])
		p.Account, p.Rows = account, st.res.Rows
		st.hadFar = p.Far != nil
		rows.TrimFar(p, func(id string) bool {
			_, ok := prof.Title(id)
			return !ok || prof.Seen(id)
		})
		st.far = p.Far
		return nil
	})
	if errors.Is(err, errNoAnswer) {
		log.InfoContext(ctx, "recommend: rows wait for the first answer")
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	log.InfoContext(ctx, "recommend: rows formed beside the turn's picks", "rows", len(st.res.Rows))
	return st, true, nil
}

// modelsReason says whether a memory pick's reason is the model's: one a turn
// chose or marked, or one written before any list was.
func modelsReason(p memory.Pick) bool {
	return p.Reason != "" && (p.Source == "" || p.Source == rows.SourceTurn || slices.Contains(p.Basis, rows.ModelBasis))
}

// explained puts the model's reasons, as the memory holds them, back on the
// list's Top picks.
func explained(taste recommend.Taste, picks []recommend.Pick, kept []memory.Pick) {
	by := map[string]memory.Pick{}
	for _, k := range kept {
		if modelsReason(k) {
			by[k.ID] = k
		}
	}
	for i := range picks {
		k, ok := by[recommend.TitleID(picks[i].Kind, picks[i].TmdbID)]
		if !ok {
			continue
		}
		picks[i].Reason = k.Reason
		for _, b := range k.Basis {
			if _, _, ok := recommend.ParseTitleID(b); ok {
				if t, ok := taste.Title(b); ok {
					picks[i].Because = append(picks[i].Because, t.Title)
				}
			}
		}
	}
}

// keepTop keeps in the memory's Top picks what st wrote, a title already there
// keeping when it came, its basis and a reason the model gave. A title the
// person has since watched stays behind them: the next turn reads what became
// of its picks there, counts it and takes it off (pkg/recommend/harness).
func keepTop(r *memory.Record, st settled, touched func(id string) bool, now time.Time) {
	was := map[string]memory.Pick{}
	for _, p := range r.Rows[st.uid]["top"] {
		was[p.ID] = p
	}
	var next []memory.Pick
	on := map[string]bool{}
	for _, p := range st.top {
		id := recommend.TitleID(p.Kind, p.TmdbID)
		k := memory.Pick{ID: id, Reason: p.Reason, AddedAt: now, Source: st.source}
		if old, ok := was[id]; ok {
			if !old.AddedAt.IsZero() {
				k.AddedAt = old.AddedAt
			}
			k.Basis = old.Basis
			if modelsReason(old) {
				k.Reason = old.Reason
				if !slices.Contains(k.Basis, rows.ModelBasis) {
					k.Basis = append(slices.Clone(k.Basis), rows.ModelBasis)
				}
			}
		}
		on[id] = true
		next = append(next, k)
	}
	for _, p := range r.Rows[st.uid]["top"] {
		if !on[p.ID] && touched(p.ID) {
			next = append(next, p)
		}
	}
	r.SetRow(st.uid, "top", next)
}
