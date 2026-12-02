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
package readwrite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// What lets a manager that starts pass only what changed, written by one
// writer (ADR-0025, parts 1 to 3; the resumable-reconcile design §3.3,
// §3.4). Three things are recorded as the loop works, and all of one flush
// are one transaction:
//
//   - progress: what a key's pass left -- when it is next due, the keys its
//     map functions named (its refs, which a replay with no old object wakes
//     too), the planners it was passed by;
//   - owed: a key asked for by something that cannot be replayed from a
//     floor (a custom resource's event, a leader-local book), until a pass
//     of it that began after the asking has ended;
//   - cursor: each ordered source's floor, and for a custom resource the
//     resourceVersion whose event's wakes are durable (handled_rv).
//
// The rule the one transaction keeps (the architect's, 2026-11-28): a
// cursor advances only past events whose wakes are durable. A floor or a
// handled_rv is told to the writer after the progress and owed rows it
// stands on, so it is written with them or after them, never before; a
// flush that fails writes none of it and all of it stays owed to the next.

// Key names one reconciled key: the remediation loop's, without its type.
type Key struct{ Kind, Namespace, Name string }

// PassRecord is what a key's pass left.
type PassRecord struct {
	// UID is the object's, so a row can be told from one of an object made
	// again under its name.
	UID string
	// NextDue is the earliest time a planner asked to be run again; zero is
	// none.
	NextDue time.Time
	// PlannersVersion names the planners that passed it.
	PlannersVersion string
	// Audited marks the pacer's pass: the key's audited_at is this flush's
	// time.
	Audited bool
	// Parents are the keys ("<kind>/<namespace>/<name>") the loop wakes for
	// the object: a delete found by an anti-join wakes them (the ADR-0025
	// batch, A1-2).
	Parents []string
}

// Cursor is one source's floor: every event at or below it has had its
// wakes passed or written down. Created names the source's incarnation.
type Cursor struct {
	Floor   int64
	Created string
}

// OwedKey is a key asked for and not yet passed, and what asked.
type OwedKey struct {
	Key
	Trigger string
}

// progressFlushEvery is the least time between two flushes; progressBatch
// the rows one statement carries.
const (
	progressFlushEvery = time.Second
	progressBatch      = 200
)

// Progress is that writer. Run flushes what it is told; the reads are for
// a start.
type Progress struct {
	// DB is the library store's database.
	DB *sql.DB
	// FlushEvery is progressFlushEvery when zero; Now time.Now when nil.
	FlushEvery time.Duration
	Now        func() time.Time
	// LastWrite, when set, is asked once Run's context has ended, before the
	// last write. It returns when what tells the writer has stopped, and
	// says whether that write is still this process's to make: a process
	// that no longer leads writes nothing, since another may be writing
	// the same rows.
	LastWrite func() bool

	mu      sync.Mutex
	passes  map[Key]PassRecord
	refs    map[Key][]Key    // the keys an object's events wake, as last seen
	owe     map[Key]string   // owed rows to write, by trigger
	settle  map[Key]struct{} // owed rows to delete
	forget  map[Key]struct{} // keys whose rows go: the object is gone
	handled map[Key]string
	floors  map[string]Cursor
	// live is the generation of each key's standing owe, written or about
	// to be; gen the last one given. A pass settles an owe only when the
	// owe's generation is the one the pass began with.
	live map[Key]uint64
	gen  uint64
	wake chan struct{}
}

func (p *Progress) init() {
	if p.passes != nil {
		return
	}
	p.passes, p.owe, p.settle, p.forget = map[Key]PassRecord{}, map[Key]string{}, map[Key]struct{}{}, map[Key]struct{}{}
	p.handled, p.floors, p.live, p.refs = map[Key]string{}, map[string]Cursor{}, map[Key]uint64{}, map[Key][]Key{}
	p.wake = make(chan struct{}, 1)
}

// Named records the keys k's events wake, as its sources named them for
// the event just dealt with: what a replay of k with no old object -- a
// delete seen only as a missing row, a file moved to another item while no
// manager ran -- wakes beside what the object names now.
func (p *Progress) Named(k Key, refs []Key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	p.refs[k] = refs
	delete(p.forget, k)
	p.signal()
}

func (p *Progress) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Begin is called as a pass of k begins: its answer is handed to Passed,
// which settles k's owe only if nothing has asked for k since.
func (p *Progress) Begin(k Key) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	return p.live[k]
}

// Passed records the end of a pass of k that asks for no pass at once (one
// that failed, or asks to run again, records nothing: what it was owed
// stands). began is Begin's answer for this pass.
func (p *Progress) Passed(k Key, began uint64, r PassRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	p.passes[k] = r
	delete(p.forget, k)
	if gen, owed := p.live[k]; owed && gen == began {
		delete(p.live, k)
		delete(p.owe, k)
		p.settle[k] = struct{}{}
	}
	p.signal()
}

// Owe records that trigger asked for each of keys in a way no floor
// replays. It stands until a pass that began after this call has ended.
//
// Owe is called BEFORE the add it accompanies, as a wake-table note is. An
// add made first lets a worker begin the key's pass before the owe lands:
// that pass began with no owe to settle, the owe that follows outlives it,
// and nothing queues another pass, so the row sits until the next start
// passes the key for nothing. Rows left that way over a settled week undo
// what a resumable start is for.
func (p *Progress) Owe(trigger string, keys ...Key) {
	if len(keys) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	for _, k := range keys {
		p.gen++
		p.live[k] = p.gen
		p.owe[k] = trigger
		delete(p.settle, k)
	}
	p.signal()
}

// Handled records that the wakes of the event that carried a custom
// resource's resourceVersion rv are durable: call it after the Owe of the
// keys that event woke. It is written with them or after them.
func (p *Progress) Handled(k Key, rv string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	p.handled[k] = rv
	delete(p.forget, k)
	p.signal()
}

// Floor records a source's floor. A floor only moves forward within one
// incarnation; another created starts the source over.
func (p *Progress) Floor(source string, c Cursor) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	if cur, ok := p.floors[source]; ok && cur.Created == c.Created && cur.Floor >= c.Floor {
		return
	}
	p.floors[source] = c
	p.signal()
}

// Forget drops everything recorded of k: its object is gone.
func (p *Progress) Forget(k Key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	delete(p.passes, k)
	delete(p.refs, k)
	delete(p.owe, k)
	delete(p.settle, k)
	delete(p.handled, k)
	delete(p.live, k)
	p.forget[k] = struct{}{}
	p.signal()
}

// lastWriteWithin bounds a writer's last write as the manager stops.
const lastWriteWithin = 10 * time.Second

// Run flushes what the writer is told, at most once every FlushEvery and
// only when there is something, until ctx ends, and then once more if
// LastWrite allows it. It is a runnable under the lease, which the manager waits for
// before it releases the lease: the last write is made while this process
// still leads.
func (p *Progress) Run(ctx context.Context) error {
	p.mu.Lock()
	p.init()
	p.mu.Unlock()
	every := p.FlushEvery
	if every <= 0 {
		every = progressFlushEvery
	}
	log := logging.FromContext(ctx)
	for {
		select {
		case <-ctx.Done():
			if p.LastWrite != nil && !p.LastWrite() {
				log.Info("the loop's progress is not written as the manager stops: the write is no longer this process's to make; the next start passes what it does not know to be passed")
				return nil
			}
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastWriteWithin)
			defer cancel()
			if err := p.Flush(last); err != nil {
				log.Warn("the loop's progress was not written as the manager stopped; the next start passes what it does not know to be passed", "err", err)
			}
			return nil
		case <-p.wake:
		}
		if err := p.Flush(ctx); err != nil && ctx.Err() == nil {
			log.Warn("the loop's progress was not written; it is tried again", "err", err)
			p.signal()
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
}

// progressBatchState is one flush's share of what the writer holds.
type progressBatchState struct {
	passes  map[Key]PassRecord
	refs    map[Key][]Key
	owe     map[Key]string
	settle  map[Key]struct{}
	forget  map[Key]struct{}
	handled map[Key]string
	floors  map[string]Cursor
}

// Flush writes everything told since the last flush in one transaction:
// progress and owed rows, then the cursors that stand on them. If it fails
// nothing is written and everything stays owed, but for what was told again
// meanwhile, which is newer.
func (p *Progress) Flush(ctx context.Context) error {
	p.mu.Lock()
	p.init()
	b := progressBatchState{passes: p.passes, refs: p.refs, owe: p.owe, settle: p.settle, forget: p.forget, handled: p.handled, floors: p.floors}
	p.passes, p.owe, p.settle, p.forget = map[Key]PassRecord{}, map[Key]string{}, map[Key]struct{}{}, map[Key]struct{}{}
	p.handled, p.floors, p.refs = map[Key]string{}, map[string]Cursor{}, map[Key][]Key{}
	p.mu.Unlock()
	if len(b.passes)+len(b.refs)+len(b.owe)+len(b.settle)+len(b.forget)+len(b.handled)+len(b.floors) == 0 {
		return nil
	}
	start := time.Now()
	err := p.write(ctx, b)
	metrics.ProgressFlushSeconds.WithLabelValues().Add(time.Since(start).Seconds())
	if err == nil {
		metrics.ProgressFlushesTotal.WithLabelValues("ok").Inc()
		for rows, n := range map[string]int{
			"progress": len(b.passes), "refs": len(b.refs), "owed": len(b.owe), "settled": len(b.settle),
			"forgotten": len(b.forget), "handled": len(b.handled), "cursor": len(b.floors),
		} {
			metrics.ProgressFlushRowsTotal.WithLabelValues(rows).Add(float64(n))
		}
		return nil
	}
	metrics.ProgressFlushesTotal.WithLabelValues("error").Inc()
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, v := range b.passes {
		_, newer := p.passes[k]
		if _, gone := p.forget[k]; !newer && !gone {
			p.passes[k] = v
		}
	}
	for k, v := range b.refs {
		_, newer := p.refs[k]
		if _, gone := p.forget[k]; !newer && !gone {
			p.refs[k] = v
		}
	}
	for k, v := range b.owe {
		// Still standing: neither settled nor asked again since.
		_, newer := p.owe[k]
		_, settled := p.settle[k]
		if _, gone := p.forget[k]; !newer && !settled && !gone {
			p.owe[k] = v
		}
	}
	for k := range b.settle {
		if _, asked := p.owe[k]; !asked {
			p.settle[k] = struct{}{}
		}
	}
	for k := range b.forget {
		_, passed := p.passes[k]
		_, handled := p.handled[k]
		_, named := p.refs[k]
		if !passed && !handled && !named {
			p.forget[k] = struct{}{}
		}
	}
	for k, v := range b.handled {
		_, newer := p.handled[k]
		if _, gone := p.forget[k]; !newer && !gone {
			p.handled[k] = v
		}
	}
	for s, c := range b.floors {
		if cur, ok := p.floors[s]; !ok || (cur.Created == c.Created && cur.Floor < c.Floor) {
			p.floors[s] = c
		}
	}
	return err
}

func (p *Progress) write(ctx context.Context, b progressBatchState) error {
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	at := now().UTC()
	tx, err := p.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("library: write the loop's progress: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	exec := func(what, stmt string, args ...any) error {
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return fmt.Errorf("library: write the loop's progress: %s: %w", what, err)
		}
		return nil
	}

	// Keys whose objects are gone, first: a key forgotten and then seen
	// again in this batch is written below.
	if err := chunked(keysOf(b.forget), func(keys []Key) error {
		where, args := keyTuples(keys, 0)
		if err := exec("forget", `DELETE FROM library.progress WHERE (kind, namespace, name) IN (`+where+`)`, args...); err != nil {
			return err
		}
		return exec("forget", `DELETE FROM library.owed WHERE (kind, namespace, name) IN (`+where+`)`, args...)
	}); err != nil {
		return err
	}

	// Progress and owed rows, before any cursor that stands on them.
	passed := make([]Key, 0, len(b.passes))
	for k := range b.passes {
		passed = append(passed, k)
	}
	if err := chunked(passed, func(keys []Key) error {
		var stmt strings.Builder
		stmt.WriteString(`INSERT INTO library.progress (kind, namespace, name, uid, next_due, audited_at, planners_version, parents, passed_at) VALUES `)
		args := make([]any, 0, 9*len(keys))
		for i, k := range keys {
			r := b.passes[k]
			var due, audited any
			if !r.NextDue.IsZero() {
				due = r.NextDue.UTC()
			}
			if r.Audited {
				audited = at
			}
			if i > 0 {
				stmt.WriteString(", ")
			}
			n := len(args)
			parents := r.Parents
			if parents == nil {
				parents = []string{}
			}
			fmt.Fprintf(&stmt, "($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)", n+1, n+2, n+3, n+4, n+5, n+6, n+7, n+8, n+9)
			args = append(args, k.Kind, k.Namespace, k.Name, r.UID, due, audited, r.PlannersVersion, parents, at)
		}
		stmt.WriteString(` ON CONFLICT (kind, namespace, name) DO UPDATE SET uid = EXCLUDED.uid, next_due = EXCLUDED.next_due,
			audited_at = COALESCE(EXCLUDED.audited_at, library.progress.audited_at),
			planners_version = EXCLUDED.planners_version, parents = EXCLUDED.parents, passed_at = EXCLUDED.passed_at`)
		return exec("progress", stmt.String(), args...)
	}); err != nil {
		return err
	}
	named := make([]Key, 0, len(b.refs))
	for k := range b.refs {
		named = append(named, k)
	}
	if err := chunked(named, func(keys []Key) error {
		var stmt strings.Builder
		stmt.WriteString(`INSERT INTO library.progress (kind, namespace, name, refs) VALUES `)
		args := make([]any, 0, 4*len(keys))
		for i, k := range keys {
			refs, err := json.Marshal(b.refs[k])
			if err != nil {
				return fmt.Errorf("library: write the loop's progress: refs: %w", err)
			}
			if i > 0 {
				stmt.WriteString(", ")
			}
			n := len(args)
			fmt.Fprintf(&stmt, "($%d, $%d, $%d, $%d::jsonb)", n+1, n+2, n+3, n+4)
			args = append(args, k.Kind, k.Namespace, k.Name, string(refs))
		}
		stmt.WriteString(` ON CONFLICT (kind, namespace, name) DO UPDATE SET refs = EXCLUDED.refs`)
		return exec("refs", stmt.String(), args...)
	}); err != nil {
		return err
	}
	if err := chunked(keysOf(b.settle), func(keys []Key) error {
		where, args := keyTuples(keys, 0)
		return exec("settle owed", `DELETE FROM library.owed WHERE (kind, namespace, name) IN (`+where+`)`, args...)
	}); err != nil {
		return err
	}
	owed := make([]Key, 0, len(b.owe))
	for k := range b.owe {
		owed = append(owed, k)
	}
	if err := chunked(owed, func(keys []Key) error {
		var stmt strings.Builder
		stmt.WriteString(`INSERT INTO library.owed (kind, namespace, name, trigger, since) VALUES `)
		args := make([]any, 0, 5*len(keys))
		for i, k := range keys {
			if i > 0 {
				stmt.WriteString(", ")
			}
			n := len(args)
			fmt.Fprintf(&stmt, "($%d, $%d, $%d, $%d, $%d)", n+1, n+2, n+3, n+4, n+5)
			args = append(args, k.Kind, k.Namespace, k.Name, b.owe[k], at)
		}
		// The first asking stands: since is how long the key has been owed.
		stmt.WriteString(` ON CONFLICT (kind, namespace, name) DO NOTHING`)
		return exec("owed", stmt.String(), args...)
	}); err != nil {
		return err
	}

	// The cursors, last.
	handled := make([]Key, 0, len(b.handled))
	for k := range b.handled {
		handled = append(handled, k)
	}
	if err := chunked(handled, func(keys []Key) error {
		var stmt strings.Builder
		stmt.WriteString(`INSERT INTO library.progress (kind, namespace, name, handled_rv) VALUES `)
		args := make([]any, 0, 4*len(keys))
		for i, k := range keys {
			if i > 0 {
				stmt.WriteString(", ")
			}
			n := len(args)
			fmt.Fprintf(&stmt, "($%d, $%d, $%d, $%d)", n+1, n+2, n+3, n+4)
			args = append(args, k.Kind, k.Namespace, k.Name, b.handled[k])
		}
		stmt.WriteString(` ON CONFLICT (kind, namespace, name) DO UPDATE SET handled_rv = EXCLUDED.handled_rv`)
		return exec("handled", stmt.String(), args...)
	}); err != nil {
		return err
	}
	for source, c := range b.floors {
		// Forward only within an incarnation; another incarnation starts over.
		if err := exec("cursor", `
INSERT INTO library.cursor (source, floor, created) VALUES ($1, $2, $3)
ON CONFLICT (source) DO UPDATE SET
	floor = CASE WHEN library.cursor.created = EXCLUDED.created THEN GREATEST(library.cursor.floor, EXCLUDED.floor) ELSE EXCLUDED.floor END,
	created = EXCLUDED.created`, source, c.Floor, c.Created); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("library: write the loop's progress: %w", err)
	}
	return nil
}

func keysOf(m map[Key]struct{}) []Key {
	out := make([]Key, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// chunked calls fn with keys in runs of at most progressBatch.
func chunked(keys []Key, fn func([]Key) error) error {
	for len(keys) > 0 {
		n := min(len(keys), progressBatch)
		if err := fn(keys[:n]); err != nil {
			return err
		}
		keys = keys[n:]
	}
	return nil
}

// keyTuples is keys as a list of row values, numbered after skip
// arguments, and their arguments.
func keyTuples(keys []Key, skip int) (string, []any) {
	var b strings.Builder
	args := make([]any, 0, 3*len(keys))
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		n := skip + len(args)
		fmt.Fprintf(&b, "($%d, $%d, $%d)", n+1, n+2, n+3)
		args = append(args, k.Kind, k.Namespace, k.Name)
	}
	return b.String(), args
}

// Cursors is every source's stored floor.
func (p *Progress) Cursors(ctx context.Context) (map[string]Cursor, error) {
	rows, err := p.DB.QueryContext(ctx, `SELECT source, floor, created FROM library.cursor`)
	if err != nil {
		return nil, fmt.Errorf("library: read the cursors: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Cursor{}
	for rows.Next() {
		var (
			source string
			c      Cursor
		)
		if err := rows.Scan(&source, &c.Floor, &c.Created); err != nil {
			return nil, fmt.Errorf("library: read the cursors: %w", err)
		}
		out[source] = c
	}
	return out, rows.Err()
}

// Owed is every key asked for and not yet passed. A start calls it once,
// before anything is told to the writer: each row is then a standing owe,
// which a pass of its key settles.
func (p *Progress) Owed(ctx context.Context) ([]OwedKey, error) {
	rows, err := p.DB.QueryContext(ctx, `SELECT kind, namespace, name, trigger FROM library.owed ORDER BY since, kind, namespace, name`)
	if err != nil {
		return nil, fmt.Errorf("library: read the owed keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OwedKey
	for rows.Next() {
		var o OwedKey
		if err := rows.Scan(&o.Kind, &o.Namespace, &o.Name, &o.Trigger); err != nil {
			return nil, fmt.Errorf("library: read the owed keys: %w", err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	for _, o := range out {
		if _, standing := p.live[o.Key]; !standing {
			p.gen++
			p.live[o.Key] = p.gen
		}
	}
	return out, nil
}

// HandledOf is every custom resource of kind's handled resourceVersion.
func (p *Progress) HandledOf(ctx context.Context, kind string) (map[Key]string, error) {
	rows, err := p.DB.QueryContext(ctx, `SELECT namespace, name, handled_rv FROM library.progress WHERE kind = $1 AND handled_rv <> ''`, kind)
	if err != nil {
		return nil, fmt.Errorf("library: read the handled versions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[Key]string{}
	for rows.Next() {
		k, rv := Key{Kind: kind}, ""
		if err := rows.Scan(&k.Namespace, &k.Name, &rv); err != nil {
			return nil, fmt.Errorf("library: read the handled versions: %w", err)
		}
		out[k] = rv
	}
	return out, rows.Err()
}

// dueQuery reads the keys due by $1, earliest first, at most $2: a range
// of the partial index progress_next_due, so its cost is the keys due, not
// the library (the ADR-0025 batch, A1-7; TestTheDueReadIsAnIndexRange).
const dueQuery = `
SELECT kind, namespace, name, next_due FROM library.progress
WHERE next_due IS NOT NULL AND next_due <= $1 ORDER BY next_due LIMIT $2`

// Due is up to limit keys whose next_due is at or before until, earliest
// first, with when each is due.
func (p *Progress) Due(ctx context.Context, until time.Time, limit int) ([]Key, []time.Time, error) {
	rows, err := p.DB.QueryContext(ctx, dueQuery, until.UTC(), limit)
	if err != nil {
		return nil, nil, fmt.Errorf("library: read the due keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var (
		keys []Key
		due  []time.Time
	)
	for rows.Next() {
		var (
			k Key
			d time.Time
		)
		if err := rows.Scan(&k.Kind, &k.Namespace, &k.Name, &d); err != nil {
			return nil, nil, fmt.Errorf("library: read the due keys: %w", err)
		}
		keys, due = append(keys, k), append(due, d)
	}
	return keys, due, rows.Err()
}

// Refs is the keys k's events woke as last recorded (Named); none for a key
// with no row.
func (p *Progress) Refs(ctx context.Context, k Key) ([]Key, error) {
	var raw []byte
	err := p.DB.QueryRowContext(ctx, `SELECT COALESCE(refs, '[]'::jsonb) FROM library.progress WHERE kind = $1 AND namespace = $2 AND name = $3`,
		k.Kind, k.Namespace, k.Name).Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("library: read a key's refs: %w", err)
	}
	var out []Key
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("library: read a key's refs: %w", err)
	}
	return out, nil
}

// Known reports whether k has a progress row: a pass of it has been
// recorded by a manager that records them.
func (p *Progress) Known(ctx context.Context, k Key) (bool, error) {
	var one int
	err := p.DB.QueryRowContext(ctx, `SELECT 1 FROM library.progress WHERE kind = $1 AND namespace = $2 AND name = $3 AND uid <> ''`,
		k.Kind, k.Namespace, k.Name).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("library: read a key's progress: %w", err)
	}
	return true, nil
}

// RowsSince is the rows of a library kind's table written after floor:
// what a start replays for the kind. table is the kind's table
// (library.Schema.Table), read through its version index.
func (p *Progress) RowsSince(ctx context.Context, table string, floor int64) ([]Key, []int64, error) {
	rows, err := p.DB.QueryContext(ctx, `SELECT namespace, name, version FROM library.`+pgx.Identifier{table}.Sanitize()+` WHERE version > $1 ORDER BY version`, floor)
	if err != nil {
		return nil, nil, fmt.Errorf("library: read the %s rows past a floor: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	var (
		keys     []Key
		versions []int64
	)
	for rows.Next() {
		var (
			k Key
			v int64
		)
		if err := rows.Scan(&k.Namespace, &k.Name, &v); err != nil {
			return nil, nil, fmt.Errorf("library: read the %s rows past a floor: %w", table, err)
		}
		keys, versions = append(keys, k), append(versions, v)
	}
	return keys, versions, rows.Err()
}

// VersionBehind is up to limit keys after after, in key order, whose last
// pass ran other code than their kind's current version (versions, by
// kind; a kind not named is not read): the pacer's version lane (the
// ADR-0025 batch, C3; one version per kind, the architect). It pages the
// primary key once per process; a row only an event made (no uid) has had
// no pass to redo.
func (p *Progress) VersionBehind(ctx context.Context, versions map[string]string, after Key, limit int) ([]Key, error) {
	kinds := make([]string, 0, len(versions))
	current := make([]string, 0, len(versions))
	for kind, v := range versions {
		kinds, current = append(kinds, kind), append(current, v)
	}
	return p.keys(ctx, "the keys behind the planners", `
SELECT g.kind, g.namespace, g.name FROM library.progress g
JOIN unnest($1::text[], $2::text[]) AS v(kind, version) ON v.kind = g.kind
WHERE g.uid <> '' AND g.planners_version <> v.version AND (g.kind, g.namespace, g.name) > ($3, $4, $5)
ORDER BY g.kind, g.namespace, g.name LIMIT $6`, kinds, current, after.Kind, after.Namespace, after.Name, limit)
}

// AuditNext is up to limit passed keys, the longest unaudited first and a
// key never audited before any (progress_audited): the pacer's audit lane.
func (p *Progress) AuditNext(ctx context.Context, limit int) ([]Key, error) {
	return p.keys(ctx, "the keys the audit visits next", `
SELECT kind, namespace, name FROM library.progress
WHERE uid <> '' ORDER BY audited_at NULLS FIRST LIMIT $1`, limit)
}

// AuditStats is the oldest audit of a passed key (zero when none was ever
// audited) and the estimated number of progress rows (the planner's, so no
// read of the table: the pacer's rates need its size, not its count).
func (p *Progress) AuditStats(ctx context.Context) (oldest time.Time, keys int, err error) {
	var at sql.NullTime
	if err := p.DB.QueryRowContext(ctx, `SELECT audited_at FROM library.progress WHERE audited_at IS NOT NULL ORDER BY audited_at LIMIT 1`).Scan(&at); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, 0, fmt.Errorf("library: the oldest audit: %w", err)
	}
	var estimate float64
	if err := p.DB.QueryRowContext(ctx, `SELECT reltuples FROM pg_class WHERE oid = 'library.progress'::regclass`).Scan(&estimate); err != nil {
		return time.Time{}, 0, fmt.Errorf("library: the progress rows' estimate: %w", err)
	}
	if estimate < 0 { // never analyzed: count once
		var n int
		if err := p.DB.QueryRowContext(ctx, `SELECT count(*) FROM library.progress`).Scan(&n); err != nil {
			return time.Time{}, 0, fmt.Errorf("library: count the progress rows: %w", err)
		}
		estimate = float64(n)
	}
	if at.Valid {
		oldest = at.Time
	}
	return oldest, int(estimate), nil
}

// KeysAfter is up to limit passed keys after after, in key order: the
// on-demand audit's walk (C9).
func (p *Progress) KeysAfter(ctx context.Context, after Key, limit int) ([]Key, error) {
	return p.keys(ctx, "the keys the on-demand audit walks", `
SELECT kind, namespace, name FROM library.progress
WHERE uid <> '' AND (kind, namespace, name) > ($1, $2, $3)
ORDER BY kind, namespace, name LIMIT $4`, after.Kind, after.Namespace, after.Name, limit)
}

// RequestAudit asks the leader's pacer for an on-demand audit, now (C9;
// `manager library audit`): a request made while one runs restarts it.
func (p *Progress) RequestAudit(ctx context.Context) error {
	if _, err := p.DB.ExecContext(ctx, `
INSERT INTO library.audit_request (one, requested_at) VALUES (true, clock_timestamp())
ON CONFLICT (one) DO UPDATE SET requested_at = EXCLUDED.requested_at, after_kind = '', after_namespace = '', after_name = ''`); err != nil {
		return fmt.Errorf("library: request an audit: %w", err)
	}
	return nil
}

// AuditRequested is the latest on-demand audit request and whether it is
// still to run: none recorded as run at or after it.
func (p *Progress) AuditRequested(ctx context.Context) (at time.Time, pending bool, err error) {
	var done sql.NullTime
	switch err := p.DB.QueryRowContext(ctx, `SELECT requested_at, done_at FROM library.audit_request`).Scan(&at, &done); {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, false, nil
	case err != nil:
		return time.Time{}, false, fmt.Errorf("library: read the audit request: %w", err)
	}
	return at, !done.Valid || done.Time.Before(at), nil
}

// AuditFinished records the on-demand audit requested at at as run; a
// newer request made meanwhile stays pending.
func (p *Progress) AuditFinished(ctx context.Context, at time.Time) error {
	if _, err := p.DB.ExecContext(ctx, `UPDATE library.audit_request SET done_at = $1 WHERE requested_at = $1`, at); err != nil {
		return fmt.Errorf("library: record the audit as run: %w", err)
	}
	return nil
}

// AuditResumeAt is where the walk of the request at at stands: the zero
// key for a request walked from its start, or one another request replaced.
func (p *Progress) AuditResumeAt(ctx context.Context, at time.Time) (Key, error) {
	var k Key
	switch err := p.DB.QueryRowContext(ctx, `SELECT after_kind, after_namespace, after_name FROM library.audit_request WHERE requested_at = $1`, at).
		Scan(&k.Kind, &k.Namespace, &k.Name); {
	case errors.Is(err, sql.ErrNoRows):
		return Key{}, nil
	case err != nil:
		return Key{}, fmt.Errorf("library: read the audit's position: %w", err)
	}
	return k, nil
}

// AuditMark stores where the walk of the request at at stands; a newer
// request is left as it is.
func (p *Progress) AuditMark(ctx context.Context, at time.Time, after Key) error {
	if _, err := p.DB.ExecContext(ctx, `UPDATE library.audit_request SET after_kind = $2, after_namespace = $3, after_name = $4 WHERE requested_at = $1`,
		at, after.Kind, after.Namespace, after.Name); err != nil {
		return fmt.Errorf("library: store the audit's position: %w", err)
	}
	return nil
}

func (p *Progress) keys(ctx context.Context, what, q string, args ...any) ([]Key, error) {
	rows, err := p.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("library: read %s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Key
	for rows.Next() {
		var k Key
		if err := rows.Scan(&k.Kind, &k.Namespace, &k.Name); err != nil {
			return nil, fmt.Errorf("library: read %s: %w", what, err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RowsGone is the keys of kind that have a progress row and no row in the
// kind's table: deleted while no manager ran to see it.
// RowsReplaced is the kind's keys whose progress row was recorded for
// another object than the live row of their name: deleted and made again
// while no manager ran (the ADR-0025 batch, D2b; the architect). It reads
// the live row's uid alone, never its body.
func (p *Progress) RowsReplaced(ctx context.Context, kind, table string) ([]Key, error) {
	rows, err := p.DB.QueryContext(ctx, `
SELECT g.namespace, g.name FROM library.progress g
JOIN library.`+pgx.Identifier{table}.Sanitize()+` t ON t.namespace = g.namespace AND t.name = g.name
WHERE g.kind = $1 AND g.uid <> '' AND g.uid IS DISTINCT FROM t.body->'metadata'->>'uid'`, kind)
	if err != nil {
		return nil, fmt.Errorf("library: read the %s keys made again: %w", kind, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Key
	for rows.Next() {
		k := Key{Kind: kind}
		if err := rows.Scan(&k.Namespace, &k.Name); err != nil {
			return nil, fmt.Errorf("library: read the %s keys made again: %w", kind, err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// FeedTrim is the oldest sequence the kind's change feed still holds: a
// floor below it was trimmed past while no manager ran (0: none held).
func (p *Progress) FeedTrim(ctx context.Context, kind string) (int64, error) {
	var oldest sql.NullInt64
	if err := p.DB.QueryRowContext(ctx, `SELECT min(seq) FROM library.change WHERE kind = $1`, kind).Scan(&oldest); err != nil {
		return 0, fmt.Errorf("library: the %s feed's oldest change: %w", kind, err)
	}
	return oldest.Int64, nil
}

func (p *Progress) RowsGone(ctx context.Context, kind, table string) ([]Key, error) {
	rows, err := p.DB.QueryContext(ctx, `
SELECT g.namespace, g.name FROM library.progress g
WHERE g.kind = $1 AND NOT EXISTS (
	SELECT 1 FROM library.`+pgx.Identifier{table}.Sanitize()+` t WHERE t.namespace = g.namespace AND t.name = g.name)`, kind)
	if err != nil {
		return nil, fmt.Errorf("library: read the %s keys with no row: %w", kind, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Key
	for rows.Next() {
		k := Key{Kind: kind}
		if err := rows.Scan(&k.Namespace, &k.Name); err != nil {
			return nil, fmt.Errorf("library: read the %s keys with no row: %w", kind, err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RowsUnrecorded is the keys of a library kind's table that have no
// progress row a pass made: keys no pass was ever recorded for. A start
// plans each (reason unrecorded); it reads keys only, by the table's and
// progress's primary keys.
func (p *Progress) RowsUnrecorded(ctx context.Context, kind, table string) ([]Key, error) {
	return p.keysOf(ctx, kind, "the rows with no pass", `
SELECT t.namespace, t.name FROM library.`+pgx.Identifier{table}.Sanitize()+` t
WHERE NOT EXISTS (
	SELECT 1 FROM library.progress g WHERE g.kind = $1 AND g.namespace = t.namespace AND g.name = t.name AND g.uid <> '')
ORDER BY t.namespace, t.name`, kind)
}

// PassedOf is the keys of kind a pass was ever recorded for: a row made by
// a pass carries the uid of the object it read, where one made only by an
// object's event (its refs, its handled version) carries none.
func (p *Progress) PassedOf(ctx context.Context, kind string) (map[Key]struct{}, error) {
	rows, err := p.DB.QueryContext(ctx, `SELECT namespace, name FROM library.progress WHERE kind = $1 AND uid <> ''`, kind)
	if err != nil {
		return nil, fmt.Errorf("library: read the %s keys with a pass: %w", kind, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[Key]struct{}{}
	for rows.Next() {
		k := Key{Kind: kind}
		if err := rows.Scan(&k.Namespace, &k.Name); err != nil {
			return nil, fmt.Errorf("library: read the %s keys with a pass: %w", kind, err)
		}
		out[k] = struct{}{}
	}
	return out, rows.Err()
}

// DueOf is when k is next due as the store holds it, zero for a key with no
// due time or no row.
func (p *Progress) DueOf(ctx context.Context, k Key) (time.Time, error) {
	var due sql.NullTime
	err := p.DB.QueryRowContext(ctx, `SELECT next_due FROM library.progress WHERE kind = $1 AND namespace = $2 AND name = $3`,
		k.Kind, k.Namespace, k.Name).Scan(&due)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, nil
	case err != nil:
		return time.Time{}, fmt.Errorf("library: read a key's due time: %w", err)
	}
	return due.Time, nil
}

// PassedAt is when a pass of k was last recorded, zero for never (or before
// the store kept it).
func (p *Progress) PassedAt(ctx context.Context, k Key) (time.Time, error) {
	var at sql.NullTime
	err := p.DB.QueryRowContext(ctx, `SELECT passed_at FROM library.progress WHERE kind = $1 AND namespace = $2 AND name = $3`,
		k.Kind, k.Namespace, k.Name).Scan(&at)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, nil
	case err != nil:
		return time.Time{}, fmt.Errorf("library: read when a key was last passed: %w", err)
	}
	return at.Time, nil
}

// HasDue reports whether k has a due time on record, whenever it falls.
func (p *Progress) HasDue(ctx context.Context, k Key) (bool, error) {
	var one int
	err := p.DB.QueryRowContext(ctx, `SELECT 1 FROM library.progress WHERE kind = $1 AND namespace = $2 AND name = $3 AND next_due IS NOT NULL`,
		k.Kind, k.Namespace, k.Name).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("library: read a key's due time: %w", err)
	}
	return true, nil
}

// Position is a feed consumer's recorded position in library.cursor (the
// ADR-0025 batch, E7), under its own source name, and whether it has one.
func (p *Progress) Position(ctx context.Context, source string) (int64, bool, error) {
	var floor int64
	err := p.DB.QueryRowContext(ctx, `SELECT floor FROM library.cursor WHERE source = $1`, source).Scan(&floor)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("library: read the position of %s: %w", source, err)
	}
	return floor, true, nil
}

// SetPosition records a feed consumer's position, forward only.
func (p *Progress) SetPosition(ctx context.Context, source string, floor int64) error {
	if _, err := p.DB.ExecContext(ctx, `
INSERT INTO library.cursor (source, floor) VALUES ($1, $2)
ON CONFLICT (source) DO UPDATE SET floor = GREATEST(library.cursor.floor, EXCLUDED.floor)`, source, floor); err != nil {
		return fmt.Errorf("library: record the position of %s: %w", source, err)
	}
	return nil
}
