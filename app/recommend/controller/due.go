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

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/version"
)

// When a person is due (the recommender design, 2026-12-16, §8).
const (
	// DueQuiet is how long a person must be quiet before their turn is
	// published, and DueMaxWait the longest after the first pending event
	// (agents.recommend.settle, maxWait): an evening's episodes are one
	// turn that lists them all.
	DueQuiet   = 10 * time.Minute
	DueMaxWait = 60 * time.Minute
	// DueWeekly is how often a person's turn is a rebuild with the ledger.
	DueWeekly = 7 * 24 * time.Hour
	// dueEvery is how often Run looks at who is due.
	dueEvery = 30 * time.Second
	// maxReasons caps the reasons a turn carries.
	maxReasons = 40
	// dueKeyPrefix names a person's due record in the signals bucket; it is
	// not all digits, so signals.All skips it.
	dueKeyPrefix = "due."
)

// Declarer is the recommended collections as the recommend agent needs
// them: *Collections.
type Declarer interface {
	Declared(ctx context.Context) ([]recommend.Declared, error)
}

// Toucher wakes the keeper for a person's collections: *Collections.
type Toucher interface {
	Touch(account int64)
}

// Due decides when each person's turn with the model is published (§8). The
// feed calls Note with what a rebuild of a person's signals found changed:
// Note publishes the settle task at once, which needs no model, and
// remembers the person is due. Run publishes the turn after DueQuiet of
// quiet, or DueMaxWait after the first pending event, weekly as a rebuild,
// and as a rebuild the first time and when a collection that names them
// changes. What is pending lives in the signals bucket under
// "due.<account>", so a manager restart drops nothing.
type Due struct {
	Bus events.Publisher
	// Signals is clustarr-recommend-signals, which holds the due records.
	Signals events.KV
	// Collections names the recommended collections and the people they
	// are for.
	Collections Declarer
	// Keeper, when set, is told of a person's events so a watched title
	// leaves their collections within a minute.
	Keeper Toucher
	// Quiet, MaxWait and Weekly override DueQuiet, DueMaxWait and
	// DueWeekly.
	Quiet, MaxWait, Weekly time.Duration
	// Ready is whether the catalog a turn chooses from is whole
	// (Catalog.Ready): no turn is published until it is, and what is due
	// stays due. Nil is ready.
	Ready func() bool
	Clock func() time.Time

	mu sync.Mutex
	// seen are the due records read this process, by account.
	seen map[int64]*dueRecord
}

// dueRecord is a person's due state.
type dueRecord struct {
	Account int64 `json:"account"`
	// First and Last are the first and the latest pending event's time;
	// both are zero with nothing pending.
	First   time.Time `json:"first,omitzero"`
	Last    time.Time `json:"last,omitzero"`
	Reasons []string  `json:"reasons,omitempty"`
	// LastRebuild is when a rebuild was last published and Spec the
	// fingerprint of the collections it was for.
	LastRebuild time.Time `json:"lastRebuild,omitzero"`
	Spec        string    `json:"spec,omitempty"`
}

func (r *dueRecord) pending() bool { return !r.First.IsZero() }

// Note records that account's signals changed: the settle task goes out at
// once and the person is due. evs are what changed; with none there is
// nothing to do.
func (d *Due) Note(ctx context.Context, account int64, evs []signals.Event) {
	if len(evs) == 0 || account <= 0 {
		return
	}
	ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.controller"), "recommend.due.Note")
	defer span.End()
	log := logging.FromContext(ctx)
	if d.Keeper != nil {
		d.Keeper.Touch(account)
	}
	var latest time.Time
	for _, e := range evs {
		if e.At.After(latest) {
			latest = e.At
		}
	}
	if latest.IsZero() {
		latest = d.now()
	}
	if err := d.update(ctx, account, func(r *dueRecord) {
		now := d.now()
		if !r.pending() {
			r.First = now
		}
		r.Last = now
		for _, e := range evs {
			r.Reasons = append(r.Reasons, reasonOf(e))
		}
		if over := len(r.Reasons) - maxReasons; over > 0 {
			r.Reasons = slices.Clone(r.Reasons[over:])
		}
	}); err != nil {
		log.WarnContext(ctx, "recommend: a person could not be marked due", "account", account, "err", err)
	}
	cols, err := d.collectionsOf(ctx, account)
	if err != nil {
		log.WarnContext(ctx, "recommend: the collections of a person were not read", "account", account, "err", err)
		return
	}
	if len(cols) == 0 {
		return
	}
	id := "recommend-settle:" + strconv.FormatInt(account, 10) + ":" + strconv.FormatInt(latest.UnixNano(), 10)
	if err := d.publish(ctx, events.WorkRecommendSettleSubject(strconv.FormatInt(account, 10)), "catalog.RecommendSettleTask", id,
		schema.RecommendSettleTask{Account: account, Collections: cols}); err != nil {
		log.WarnContext(ctx, "recommend: the settle task was not published", "account", account, "err", err)
		return
	}
	metrics.RecommendDueTotal.WithLabelValues("settle").Inc()
}

// reasonOf is an event as a journal line: "finished m603", "rated s1396 8".
func reasonOf(e signals.Event) string {
	if e.What == signals.Rated {
		return fmt.Sprintf("rated %s %d", e.ID, e.Rating)
	}
	return e.What + " " + e.ID
}

// Run publishes the turns that are due every half minute until ctx ends.
func (d *Due) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.controller")
	t := time.NewTicker(dueEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if err := d.Once(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: due turns were not all published", "err", err)
		}
	}
}

// Once publishes every turn that is due now.
func (d *Due) Once(ctx context.Context) (err error) {
	ctx, span := tracing.Start(ctx, "recommend.due.Once")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	if d.Ready != nil && !d.Ready() {
		return nil
	}
	declared, err := d.Collections.Declared(ctx)
	if err != nil {
		return err
	}
	by := map[int64][]recommend.Declared{}
	for _, c := range declared {
		for _, a := range c.Accounts {
			by[a] = append(by[a], c)
		}
	}
	var errs []error
	for account, cols := range by {
		if err := d.person(ctx, account, cols); err != nil {
			errs = append(errs, fmt.Errorf("account %d: %w", account, err))
		}
	}
	return errors.Join(errs...)
}

// person publishes account's turn if it is due.
func (d *Due) person(ctx context.Context, account int64, cols []recommend.Declared) error {
	now := d.now()
	rec, err := d.read(ctx, account)
	if err != nil {
		return err
	}
	spec := fingerprint(cols)
	var rebuild string
	switch {
	case rec.LastRebuild.IsZero():
		rebuild = "first turn"
	case rec.Spec != spec:
		rebuild = "a collection changed"
	case now.Sub(rec.LastRebuild) >= d.weekly():
		rebuild = "weekly"
	}
	update := rec.pending() && (now.Sub(rec.Last) >= d.quiet() || now.Sub(rec.First) >= d.maxWait())
	if rebuild == "" && !update {
		return nil
	}
	turn := recommend.Turn{Account: account, Kind: recommend.TurnUpdate, Collections: cols, Reasons: slices.Clone(rec.Reasons)}
	stamp := now
	if rec.pending() {
		stamp = rec.First
	}
	if rebuild != "" {
		turn.Kind = recommend.TurnRebuild
		turn.Reasons = append(turn.Reasons, rebuild)
	}
	id := "recommend-turn:" + strconv.FormatInt(account, 10) + ":" + turn.Kind + ":" + strconv.FormatInt(stamp.UnixNano(), 10)
	if err := d.publish(ctx, events.WorkRecommendTurnSubject(strconv.FormatInt(account, 10)), "catalog.RecommendTurnTask", id,
		schema.RecommendTurnTask{Turn: turn}); err != nil {
		return err
	}
	metrics.RecommendDueTotal.WithLabelValues(turn.Kind).Inc()
	logging.FromContext(ctx).InfoContext(ctx, "recommend: a turn was published", "account", account,
		"kind", turn.Kind, "reasons", len(turn.Reasons), "collections", len(cols))
	return d.update(ctx, account, func(r *dueRecord) {
		// An event that arrived while the task went out stays pending.
		if r.Last.Equal(rec.Last) {
			r.First, r.Last, r.Reasons = time.Time{}, time.Time{}, nil
		} else if n := min(len(rec.Reasons), len(r.Reasons)); n > 0 {
			// What arrived meanwhile is pending alone: the turn carried the
			// reasons before it.
			r.Reasons = slices.Clone(r.Reasons[n:])
			r.First = r.Last
		}
		if turn.Kind == recommend.TurnRebuild {
			r.LastRebuild, r.Spec = now, spec
		}
	})
}

// collectionsOf are the recommended collections that name account.
func (d *Due) collectionsOf(ctx context.Context, account int64) ([]recommend.Declared, error) {
	all, err := d.Collections.Declared(ctx)
	if err != nil {
		return nil, err
	}
	var out []recommend.Declared
	for _, c := range all {
		if slices.Contains(c.Accounts, account) {
			out = append(out, c)
		}
	}
	return out, nil
}

// rebuildVersion is part of every fingerprint: raise it when everyone's
// shelves are to be chosen again from the start at the next pass.
//
//	2 (2026-12-16): the first turns on talos were published while the
//	  catalog's first pass was a third done (Catalog.Ready holds them now).
//	3 (2026-12-16): the first turns for everyone were answered against a
//	  context the session overran, and Top picks was left as short as the
//	  model named it: rows of 20 places held one or two titles.
const rebuildVersion = 3

// fingerprint is what a rebuild is for: the collections as declared, and
// rebuildVersion.
func fingerprint(cols []recommend.Declared) string {
	cols = slices.Clone(cols)
	slices.SortFunc(cols, func(a, b recommend.Declared) int { return strings.Compare(a.UID, b.UID) })
	b, _ := json.Marshal(cols)
	sum := sha256.Sum256(append([]byte("v"+strconv.Itoa(rebuildVersion)+"\n"), b...))
	return hex.EncodeToString(sum[:8])
}

func (d *Due) publish(ctx context.Context, subject, typ, id string, p schema.Payload) error {
	name, data, err := schema.Encode(p)
	if err != nil {
		return err
	}
	env := &events.Envelope{
		ID: id, Type: typ, Schema: name,
		Source: "catalog@" + version.String(), Key: subject, Time: d.now(), Data: data,
	}
	if _, err := d.Bus.Publish(ctx, subject, env, events.WithMsgID(id)); err != nil {
		return fmt.Errorf("recommend: publish %s: %w", typ, err)
	}
	return nil
}

func dueKey(account int64) string { return dueKeyPrefix + strconv.FormatInt(account, 10) }

// read is account's due record, from memory or the bucket.
func (d *Due) read(ctx context.Context, account int64) (dueRecord, error) {
	d.mu.Lock()
	r, ok := d.seen[account]
	d.mu.Unlock()
	if ok {
		return *r, nil
	}
	rec, _, err := d.get(ctx, account)
	if err != nil {
		return dueRecord{}, err
	}
	d.mu.Lock()
	if d.seen == nil {
		d.seen = map[int64]*dueRecord{}
	}
	d.seen[account] = &rec
	d.mu.Unlock()
	return rec, nil
}

func (d *Due) get(ctx context.Context, account int64) (dueRecord, uint64, error) {
	rec := dueRecord{Account: account}
	e, err := d.Signals.Get(ctx, dueKey(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return rec, 0, nil
	}
	if err != nil {
		return rec, 0, fmt.Errorf("recommend: the due record of %d: %w", account, err)
	}
	if json.Unmarshal(e.Value, &rec) != nil {
		rec = dueRecord{Account: account}
	}
	return rec, e.Revision, nil
}

// update changes account's due record by compare-and-swap.
func (d *Due) update(ctx context.Context, account int64, fn func(*dueRecord)) error {
	for range 5 {
		rec, rev, err := d.get(ctx, account)
		if err != nil {
			return err
		}
		fn(&rec)
		b, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if rev == 0 {
			_, err = d.Signals.Create(ctx, dueKey(account), b)
		} else {
			_, err = d.Signals.Update(ctx, dueKey(account), b, rev)
		}
		if errors.Is(err, events.ErrRevisionMismatch) || errors.Is(err, events.ErrKeyExists) {
			continue
		}
		if err != nil {
			return fmt.Errorf("recommend: write the due record of %d: %w", account, err)
		}
		d.mu.Lock()
		if d.seen == nil {
			d.seen = map[int64]*dueRecord{}
		}
		d.seen[account] = &rec
		d.mu.Unlock()
		return nil
	}
	return fmt.Errorf("recommend: the due record of %d kept changing", account)
}

func (d *Due) now() time.Time {
	if d.Clock != nil {
		return d.Clock()
	}
	return time.Now()
}

func (d *Due) quiet() time.Duration { return orDur(d.Quiet, DueQuiet) }

func (d *Due) maxWait() time.Duration { return orDur(d.MaxWait, DueMaxWait) }

func (d *Due) weekly() time.Duration { return orDur(d.Weekly, DueWeekly) }

func orDur(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}
