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
	"time"

	"github.com/jonboulle/clockwork"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// Profiles works one person's taste out.
type Profiles interface {
	Load(ctx context.Context, account int64, now time.Time) (*profile.Profile, error)
}

var _ Profiles = (*profile.Loader)(nil)

// Settler forms a person's pools, Up next and panels again with no model
// (the recommender design, 2026-12-16, §5.9, §8): the handler of
// events.ConsumerRecommendSettle. It writes Picks.Rows of each of the
// person's collections that asks for more than Top picks, and never
// Picks.Picks, which the model's turn writes.
type Settler struct {
	// Picks is clustarr-recommend, which Settler writes Rows and Account
	// of; Memory is clustarr-recommend-memory, where it keeps when each
	// row's titles came on it.
	Picks  events.KV
	Memory memory.Store
	// Profiles builds the taste the rows are read from.
	Profiles Profiles
	Clock    clockwork.Clock
	// Wants is clustarr-recommend-wants and Catalog the whole catalog the
	// wants are chosen from (§10); either nil leaves wants unkept. Leads
	// looks up the titles outside the catalog they are also chosen from;
	// nil chooses from the catalog alone.
	Wants   wants.Store
	Catalog Catalog
	Leads   Leads
}

// errNoAnswer is a collection with no answer yet: its Top picks come first,
// and the turn that writes them settles the rows after.
var errNoAnswer = errors.New("recommend: no answer yet")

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
	// far is Something different as the picks record holds it after the
	// rows beside it were formed; hadFar says the record held one before.
	far    *recommend.Row
	hadFar bool
}

// Settle forms the person's rows for each of their collections with Rows
// above 1 (a collection for several people has none), writes them as
// Picks.Rows and keeps when each title came on its row.
func (s *Settler) Settle(ctx context.Context, task recommend.Settle) error {
	log := logging.FromContext(ctx).With("account", task.Account)
	var want []recommend.Declared
	for _, d := range task.Collections {
		if d.Rows > 1 && len(d.Accounts) == 1 && d.Accounts[0] == task.Account && d.UID != "" {
			want = append(want, d)
		}
	}
	if len(want) == 0 && !s.keepsWants() {
		return nil
	}
	now := s.Clock.Now().UTC()
	prof, err := s.Profiles.Load(ctx, task.Account, now)
	if err != nil {
		return fmt.Errorf("recommend: the taste of %d: %w", task.Account, err)
	}
	// Only managed people are given rows (§5.10).
	if !prof.Record().Managed {
		log.InfoContext(ctx, "recommend: no rows for a person who is not managed")
		// Nor wants: a list that names them stops adding for them.
		if s.keepsWants() {
			return s.Wants.Delete(ctx, task.Account)
		}
		return nil
	}
	// The titles the server lacks that they would be glad of (§10).
	wantsErr := s.keepWants(ctx, prof, now)
	if len(want) == 0 {
		return wantsErr
	}
	mem, _, err := s.Memory.Read(ctx, task.Account)
	if err != nil {
		return err
	}

	var done []settled
	var errs []error
	for _, d := range want {
		was := rows.StandingOf(mem.Rows[d.UID])
		var res rows.Result
		var modelled rows.Modelled
		var far *recommend.Row
		hadFar := false
		_, err := recommend.UpdatePicks(ctx, s.Picks, d.UID, func(p *recommend.Picks) error {
			if p.BuiltAt.IsZero() && len(p.Picks) == 0 {
				return errNoAnswer
			}
			res = rows.Make(rows.Input{Taste: prof, Declared: d, Top: p.Picks, Managed: true, Was: was, Passed: mem.IsPassed, Now: now})
			// What the model ordered stays as it ordered it.
			res.Rows, modelled = rows.Order(res.Rows, mem.Rows[d.UID])
			p.Account = task.Account
			p.Rows = res.Rows
			// Something different is the model's row (harness): it keeps
			// to what no row formed here holds, they have not touched and
			// the library still has.
			hadFar = p.Far != nil
			rows.TrimFar(p, func(id string) bool {
				_, ok := prof.Title(id)
				return !ok || prof.Seen(id)
			})
			far = p.Far
			return nil
		})
		switch {
		case errors.Is(err, errNoAnswer):
			log.InfoContext(ctx, "recommend: rows wait for the first answer", "collection", d.Namespace+"/"+d.Name)
			continue
		case err != nil:
			errs = append(errs, fmt.Errorf("%s/%s: %w", d.Namespace, d.Name, err))
			continue
		}
		done = append(done, settled{uid: d.UID, res: res, modelled: modelled, far: far, hadFar: hadFar})
		log.InfoContext(ctx, "recommend: rows formed", "collection", d.Namespace+"/"+d.Name, "rows", len(res.Rows))
	}
	if len(done) > 0 {
		// What stood on a row and was watched is gone when the row is formed
		// again: it is counted, once, when the record is written.
		var watched map[string]int
		rec := prof.Record()
		touched := func(id string) bool {
			e, ok := rec.Entry(id)
			return ok && e.Touched()
		}
		if _, err := s.Memory.Update(ctx, task.Account, func(r *memory.Record) error {
			prof.Remember(r)
			watched = map[string]int{}
			for _, st := range done {
				for row, n := range rows.Watched(r, st.uid, touched) {
					watched[row] += n
				}
				rows.Remember(r, st.uid, st.res, st.modelled, now)
				if st.hadFar {
					rows.KeepFar(r, st.uid, st.far)
				}
			}
			return nil
		}); err != nil {
			errs = append(errs, err)
		} else {
			for row, n := range watched {
				metrics.RecommendPicksWatchedTotal.WithLabelValues(row).Add(float64(n))
			}
		}
	}
	return errors.Join(append(errs, wantsErr)...)
}
