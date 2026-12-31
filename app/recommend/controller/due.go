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
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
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

// Waker has the model the turns are held with awake: *ahead.Model.
type Waker interface {
	// Lead is how long before a turn the model is wanted.
	Lead(ctx context.Context) time.Duration
	// Ready holds the model and says whether it answers now.
	Ready(ctx context.Context) bool
	// Idle lets it go.
	Idle()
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
	// Arrived is when the newest title on the server arrived, as the
	// catalog pass last wrote it (Catalog.Arrived); zero is unknown, and
	// counts as no arrival. A week on, a rebuild is published only when
	// the person's signals changed since the last one; when only titles
	// arrived, an update is.
	Arrived func() time.Time
	// Lists is Models.Stamps. A person whose libraries' stamps differ from
	// those they were last settled at is settled, at most once in
	// StampSettleEvery: a new model and a title added to or gone from a
	// library are no events of theirs. Written is clustarr-recommend-lists,
	// read at most once in listLook a person: a list of theirs that is not
	// there, or was written a week ago, settles them too. Nil settles for
	// neither.
	Lists   func(ctx context.Context) (map[string]string, error)
	Written events.KV
	// Model, when set, is the model clustarr serves the turns with (model
	// host design §5.6): it is woken Lead before a turn is due, and a turn is
	// published once it answers, so that no delivery is spent on a model that
	// sleeps. Until then the person stays due. A turn whose collections all
	// name another model does not wait, and neither does a packet's: the
	// agent alone sees whether it has anything to ask, and wakes the model if
	// so. Nil is a server that is always up.
	Model Waker
	Clock func() time.Time

	mu sync.Mutex
	// seen are the due records read this process, by account.
	seen map[int64]*dueRecord
	// stamps is each library's stamp and since when it has stood. Once alone
	// reads and writes it.
	stamps map[string]stamped
	// looked is when each person's lists were last read. Once alone.
	looked map[int64]time.Time
	// waited is, for each person whose turn waits for the model, what it
	// waits for: their settle goes out once for it. Once alone.
	waited map[int64]string
	// wake is the pass's look at Model. Once alone.
	wake struct {
		lead          time.Duration
		wanted, ready bool
	}
}

// stamped is a library's stamp, when a pass first saw it, and the last stamp
// of the library that stood.
type stamped struct {
	stamp string
	since time.Time
	stood string
}

// StampSettleEvery is the least between two settles of one person for their
// libraries' stamps: a scan that adds titles pass after pass settles once, and
// what arrives meanwhile is settled when the time is up.
const StampSettleEvery = 30 * time.Minute

// listLook is how often a person's lists are read for their age.
const listLook = time.Hour

// stampStands is how long a stamp stands before anyone is settled for it: the
// agent keeps a read of the catalog that long, and one taken before the change
// would be listed and then taken as done.
const stampStands = profile.CatalogTTL + 30*time.Second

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
	// Profile is the digest of the person's declared profile
	// (recommend.ProfileDigest) the last rebuild was made under; "" for
	// none. It is a digest and never the profile.
	Profile string `json:"profile,omitempty"`
	// Checked is when a weekly rebuild was last looked at and left unmade
	// because nothing had changed: the weekly mark is the later of it and
	// LastRebuild.
	Checked time.Time `json:"checked,omitzero"`
	// Listed is the digest of the stamps of their libraries they were last
	// settled at for their lists, and StampedAt when a change of it last
	// settled them.
	Listed    string    `json:"listed,omitempty"`
	StampedAt time.Time `json:"stampedAt,omitzero"`
	// Settled is when the last settle that no packet's turn has followed went
	// out; Packeted when the last such turn did.
	Settled  time.Time `json:"settled,omitzero"`
	Packeted time.Time `json:"packeted,omitzero"`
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
	d.settle(ctx, account, cols, latest)
}

// settle publishes account's settle task, stamped at so one cause is one
// task. It needs no model; one that is not published is logged and the
// next cause publishes another. It reports whether it went out.
func (d *Due) settle(ctx context.Context, account int64, cols []recommend.Declared, at time.Time) bool {
	// Before the publish: the list the settle writes is no older than this.
	began := d.now().UTC()
	id := "recommend-settle:" + strconv.FormatInt(account, 10) + ":" + strconv.FormatInt(at.UnixNano(), 10)
	if err := d.publish(ctx, events.WorkRecommendSettleSubject(strconv.FormatInt(account, 10)), "catalog.RecommendSettleTask", id,
		schema.RecommendSettleTask{Account: account, Collections: cols}); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "recommend: the settle task was not published", "account", account, "err", err)
		return false
	}
	metrics.RecommendDueTotal.WithLabelValues("settle").Inc()
	if d.Written != nil && len(listable(cols)) > 0 {
		if err := d.update(ctx, account, func(r *dueRecord) { r.Settled = began }); err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: a packet's turn was not marked due", "account", account, "err", err)
		}
	}
	return true
}

// listable are the collections a person's list may order: one person's, with
// no prompt. Whether their library has a model is the agent's to see.
func listable(cols []recommend.Declared) []recommend.Declared {
	var out []recommend.Declared
	for _, c := range cols {
		if len(c.Accounts) == 1 && !c.Prompted() {
			out = append(out, c)
		}
	}
	return out
}

// packet publishes the packet's turn (the recommendation engine design,
// section 8) that follows the settle at settled. It is published at most once
// a person in packet.Floor, since one that waits holds a place on the turns'
// consumer: the settles of a floor are followed by one turn, once it ends. The
// agent waits for the list of the settle and asks the model only where the
// list's packet is not the one last answered.
func (d *Due) packet(ctx context.Context, account int64, cols []recommend.Declared, settled time.Time) error {
	var published time.Time
	if cols = listable(cols); len(cols) > 0 {
		published = d.now()
		subject := events.WorkRecommendTurnSubject(strconv.FormatInt(account, 10))
		id := "recommend-packet:" + strconv.FormatInt(account, 10) + ":" + strconv.FormatInt(settled.UnixNano(), 10)
		if err := d.publish(ctx, subject, "catalog.RecommendTurnTask", id, schema.RecommendTurnTask{
			Account: account, Kind: recommend.TurnUpdate, Packet: true, Settled: settled, Collections: cols,
		}); err != nil {
			return err
		}
		metrics.RecommendDueTotal.WithLabelValues("packet").Inc()
	}
	return d.update(ctx, account, func(r *dueRecord) {
		if !published.IsZero() {
			r.Packeted = published
		}
		// A settle published meanwhile is still to be followed.
		if r.Settled.Equal(settled) {
			r.Settled = time.Time{}
		}
	})
}

// stand reads the stamps and returns those that have stood for stampStands.
func (d *Due) stand(ctx context.Context) (map[string]string, error) {
	if d.Lists == nil {
		return nil, nil
	}
	now, err := d.Lists(ctx)
	if err != nil {
		return nil, err
	}
	if d.stamps == nil {
		d.stamps = map[string]stamped{}
	}
	out := map[string]string{}
	for library, stamp := range now {
		was, ok := d.stamps[library]
		if !ok || was.stamp != stamp {
			was = stamped{stamp: stamp, since: d.now(), stood: was.stood}
		}
		if d.now().Sub(was.since) >= stampStands {
			was.stood = was.stamp
		}
		d.stamps[library] = was
		if was.stood != "" {
			out[library] = was.stood
		}
	}
	return out, nil
}

// listedDigest is the stamps there are of the libraries of cols, "" with none.
func listedDigest(cols []recommend.Declared, stamps map[string]string) string {
	var parts []string
	for _, c := range cols {
		if stamp, ok := stamps[c.Section]; ok {
			parts = append(parts, c.Section+"="+stamp)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	slices.Sort(parts)
	sum := sha256.Sum256([]byte(strings.Join(slices.Compact(parts), "\n")))
	return hex.EncodeToString(sum[:8])
}

// old says a list of account's, of a library that has a stamp, is not written
// or was written a week ago. It reads them at most once in listLook.
func (d *Due) old(ctx context.Context, account int64, cols []recommend.Declared, stamps map[string]string, now time.Time) (bool, error) {
	if d.Written == nil {
		return false, nil
	}
	if at, ok := d.looked[account]; ok && now.Sub(at) < listLook {
		return false, nil
	}
	for _, c := range cols {
		// A collection for several people has no list.
		if _, ok := stamps[c.Section]; !ok || len(c.Accounts) != 1 {
			continue
		}
		if d.looked == nil {
			d.looked = map[int64]time.Time{}
		}
		d.looked[account] = now
		rec, ok, err := list.Read(ctx, d.Written, account, c.Section)
		if err != nil {
			return false, err
		}
		if !ok || now.Sub(rec.BuiltAt) >= d.weekly() {
			return true, nil
		}
	}
	return false, nil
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
	if d.Model != nil {
		defer d.Model.Idle()
	}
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
	stamps, err := d.stand(ctx)
	if err != nil {
		// The turns do not wait on the lists' stamps.
		logging.FromContext(ctx).WarnContext(ctx, "recommend: the libraries' stamps were not read", "err", err)
	}
	d.wake.wanted, d.wake.ready = false, false
	if d.Model != nil {
		d.wake.lead = d.Model.Lead(ctx)
	}
	var errs []error
	for account, cols := range by {
		if err := d.person(ctx, account, cols, stamps); err != nil {
			errs = append(errs, fmt.Errorf("account %d: %w", account, err))
		}
	}
	// A pass that did not read everyone does not know that nobody is near.
	if d.Model != nil && !d.wake.wanted && len(errs) == 0 {
		d.Model.Idle()
	}
	return errors.Join(errs...)
}

// awake has the model awake for a turn of cols and says whether it may be
// published now. The model is asked once a pass.
func (d *Due) awake(ctx context.Context, cols []recommend.Declared) bool {
	if d.Model == nil || !slices.ContainsFunc(cols, func(c recommend.Declared) bool { return c.URL == "" && c.Model == "" }) {
		return true
	}
	if !d.wake.wanted {
		d.wake.wanted, d.wake.ready = true, d.Model.Ready(ctx)
	}
	return d.wake.ready
}

// near says a turn is due for what rec has pending within the model's lead.
func (d *Due) near(rec dueRecord, now time.Time) bool {
	if d.Model == nil || !rec.pending() || d.wake.lead <= 0 {
		return false
	}
	at := rec.Last.Add(d.quiet())
	if last := rec.First.Add(d.maxWait()); last.Before(at) {
		at = last
	}
	return at.Sub(now) <= d.wake.lead
}

// person publishes account's turn, and their settle, if due. stamps are the
// libraries' that stand.
func (d *Due) person(ctx context.Context, account int64, cols []recommend.Declared, stamps map[string]string) error {
	now := d.now()
	listed := listedDigest(cols, stamps)
	rec, err := d.read(ctx, account)
	if err != nil {
		return err
	}
	if !rec.Settled.IsZero() && (rec.Packeted.IsZero() || now.Sub(rec.Packeted) >= packet.Floor) {
		if err := d.packet(ctx, account, cols, rec.Settled); err != nil {
			return err
		}
	}
	spec := fingerprint(cols)
	// The profile the person declares, as the feed last wrote it to their
	// record; a person with no record yet keeps the digest they had.
	profile := rec.Profile
	if sig, ok, err := signals.Read(ctx, d.Signals, account); err != nil {
		return err
	} else if ok {
		profile = recommend.ProfileDigest(sig.Profile)
	}
	var rebuild string
	arrivals, week := false, false
	switch {
	case rec.LastRebuild.IsZero():
		rebuild = "first turn"
	case rec.Spec != spec:
		rebuild = "a collection changed"
	case profile != rec.Profile:
		// Nothing they did changed, so no event woke this: what they
		// declared did (§4.3). Their first turn is not one of these.
		rebuild = "the person's profile changed"
	case now.Sub(laterOf(rec.LastRebuild, rec.Checked)) >= d.weekly():
		// A week on, the shelf is chosen again only if there is something
		// new to learn: talos, 2026-12-29, three people with no history had
		// a weekly turn that cost minutes of GPU for nothing. Titles that
		// arrived are something new to choose from and nothing to learn:
		// they are an update's work, whose window holds places for them.
		learned, err := d.learnedSince(ctx, account, rec.LastRebuild)
		if err != nil {
			return err
		}
		week = true
		if learned {
			rebuild = "weekly"
			break
		}
		if arrivals = d.arrivedSince(laterOf(rec.LastRebuild, rec.Checked)); arrivals {
			// The week is looked at when the update is out, below: a
			// publish that fails is tried again on the next pass.
			break
		}
		metrics.RecommendDueTotal.WithLabelValues("skipped").Inc()
		if err := d.update(ctx, account, func(r *dueRecord) { r.Checked = now }); err != nil {
			return err
		}
	}
	// What needs no model is worked out again at each week's look and with
	// each rebuild: the rows and the wants (§10) follow the library and the
	// provider's lists as well as the person, and a person who watches
	// nothing for a month is sent no settle by Note. A first turn's, or a
	// new version's, is what first writes a person's wants.
	// One settle carries every cause a pass finds.
	changed := listed != "" && listed != rec.Listed && now.Sub(rec.StampedAt) >= StampSettleEvery
	old, err := d.old(ctx, account, cols, stamps, now)
	if err != nil {
		// Read again on a later pass; the turn does not wait on it.
		logging.FromContext(ctx).WarnContext(ctx, "recommend: a person's lists were not read", "account", account, "err", err)
	}
	settle := week || rebuild != "" || changed || old
	send := func() error {
		if !settle || !d.settle(ctx, account, cols, now) || listed == "" {
			return nil
		}
		return d.update(ctx, account, func(r *dueRecord) {
			if changed {
				r.StampedAt = now
			}
			r.Listed = listed
		})
	}
	update := arrivals || (rec.pending() && (now.Sub(rec.Last) >= d.quiet() || now.Sub(rec.First) >= d.maxWait()))
	if rebuild == "" && !update {
		if d.near(rec, now) {
			d.awake(ctx, cols)
		}
		delete(d.waited, account)
		return send()
	}
	// The turn may wait for its model over many passes. Its settle needs none
	// and goes out at once, and only once.
	waitsFor := rebuild + "\n" + spec + "\n" + profile
	settled := d.waited[account] == waitsFor && !changed && !old
	if !d.awake(ctx, cols) {
		if d.waited == nil {
			d.waited = map[int64]string{}
		}
		d.waited[account] = waitsFor
		if settled {
			return nil
		}
		return send()
	}
	turn := recommend.Turn{Account: account, Kind: recommend.TurnUpdate, Collections: cols, Reasons: slices.Clone(rec.Reasons)}
	if arrivals {
		turn.Reasons = append(turn.Reasons, ReasonArrivals)
	}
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
	delete(d.waited, account)
	if !settled {
		if err := send(); err != nil {
			return err
		}
	}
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
			r.LastRebuild, r.Spec, r.Profile = now, spec, profile
		}
		if arrivals {
			r.Checked = now
		}
	})
}

// ReasonArrivals is the reason of an update published a week on because
// titles arrived and nothing else changed.
const ReasonArrivals = "titles arrived in the library"

// learnedSince says the person's signals record changed after since.
func (d *Due) learnedSince(ctx context.Context, account int64, since time.Time) (bool, error) {
	sig, ok, err := signals.Read(ctx, d.Signals, account)
	if err != nil {
		return false, err
	}
	return ok && sig.ChangedAt.After(since), nil
}

// arrivedSince says the catalog gained a title on the server after since.
func (d *Due) arrivedSince(since time.Time) bool {
	if d.Arrived == nil {
		return false
	}
	at := d.Arrived()
	return !at.IsZero() && at.After(since)
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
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
//	4 (2026-12-29): the order rows are filled in changed (the score moves
//	  with a person's record where it ran against it, likeness is read on
//	  the library's own scale, a title marked as watched counts), and a
//	  shelf chosen under the old order would stand until its person's
//	  record next changed.
//	5 (2026-12-30): evidence, watchlists, profiles and the reason gate: a
//	  person's collections are made only from what they touched or want,
//	  and a title needs a reason in them, so every shelf is chosen again
//	  once under the new rules.
//	6 (2026-12-31): a list no crowd places a title of orders no shelf, and
//	  such a list had filled Top picks with the most voted films for people
//	  with no liked film. They may watch nothing for weeks, so only a new
//	  version has their own turn choose again now.
const rebuildVersion = 6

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
