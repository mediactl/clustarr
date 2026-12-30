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

// Package childsync is the memo a container item key -- a Series, an
// Artist, an Author, a Comic -- keeps of its last complete child fan-out
// (2026-11-10 design D2, D14; owner, 2026-10-28: every Series pass asked
// the metadata gateway for its whole list). A pass that moved none of the
// fan-out's inputs lists the children it already has instead of fetching
// the provider's list again.
//
// It is kept in the process, and behind that in a Store when one is given
// (the library store, ADR-0025): a memo that died with the process had
// every container ask the gateway for its list again at each manager
// start, 5 to 10 seconds a Series with the loop's workers all waiting on
// it -- 5,823 worker-seconds of a start on talos, 2026-11-28, and most of
// the ten minutes it took to settle.
//
// It is a leaf package the item packages import (app/catalog/controller/
// series, artist, author, comic); app/remediation itself imports those
// packages for their indexes, so the memo cannot live there without a
// cycle.
package childsync

import (
	"context"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/daily"
)

// Key is what decides a fan-out's outcome besides the provider's list: the
// spec (generation) and the metadata refresh it read. Whether the add
// options were applied (the first fan-out's monitoring) is no input,
// though each container's Desired* reads it: the memo records only a
// complete fan-out, the first of which applies the add-time mode and flips
// the flag in the same pass, and a pass reading the flag before that flip
// reaches the cache (a child's own Create wakes its container at once)
// would refetch to create nothing. Until 2026-11-10 the Key carried the
// flag, and the Series, Artist and Author (308f974c) and then the Comic
// (bc4987f7) each keyed every fan-out under it true, so it was retired.
type Key struct {
	Generation  int64
	RefreshedAt time.Time
}

// KeyAt is a Key over the inputs, the refresh time normalised to UTC and to
// the apiserver's precision: metav1.Time round-trips through time.Local and
// is stored to the second (RFC 3339), so a refresh carried in memory at
// nanoseconds -- a record just incorporated -- must compare equal to the
// same refresh read back, else the pass after the incorporation refetches
// once more. Truncate also drops a monotonic reading, which == would see.
func KeyAt(generation int64, refreshedAt time.Time) Key {
	return Key{Generation: generation, RefreshedAt: refreshedAt.UTC().Truncate(time.Second)}
}

// Store keeps the memo's records beyond the process. It answers from what
// the last manager wrote; a Store that cannot answer says there is none,
// which costs one fan-out.
type Store interface {
	// Last is the Key of uid's last recorded fan-out and when it was
	// recorded.
	Last(uid types.UID) (k Key, at time.Time, ok bool)
	// Record keeps that uid's fan-out under k was complete at at.
	Record(uid types.UID, k Key, at time.Time)
}

// StoreValidity is how long a fan-out stands in for the next one. The memo
// is not exact: it says the last complete fan-out under this Key left every
// child in place, and a child removed since, outside a fan-out, is put back
// only by the next one. So a fan-out is good for a day from its making,
// whether this process made it or the Store holds the last manager's (the
// architect, 2026-11-28; step 2.3's pacer passes take over the repair, and
// this validity goes with them), and the container names its end as a due
// time (In): the architect's ruling on set 17's kill start, 2026-12-01,
// where a manager up 2.5 days held no record younger than a day, a start
// fanned every container out at once -- the burst MusicBrainz's limiter
// turned away -- and no due time had said so. A process and a start now
// plan the same: each container fans out a day after its last, at its own
// time of day (daily.After, the ADR-0025 batch, C5: a start's fan-outs come
// due spread across the next day and stay spread). The pacer's audit visit
// fans out whatever the memo says (WithAudit), so a child removed since is
// put back then too, and counted as drift.
const StoreValidity = daily.Period

// Version names the fan-outs' own code in the Store: a record made by
// another version is forgotten (the manager opens the Store under it).
//
// RAISE IT with any change to what a container's fan-out writes for the
// same inputs: a new field on a child, another name for one, another rule
// for which children exist. The fan-out's code is an input the Key does not
// name. While the memo was the process's, a deploy restarted the process,
// emptied it, and so every container fanned out under the new code; stored,
// such a change reaches a container only when its Key moves or its record
// passes StoreValidity, unless this moves (the architect, 2026-11-28).
const Version = "1"

// Memo remembers, per item UID, the Key of its last complete fan-out. The
// zero value is ready to use. What this process has not fanned out it
// asks the Store, when its caller has one: without a Store a restart
// forgets everything, and each container fans out once per process.
type Memo struct {
	mu   sync.Mutex
	last map[types.UID]fanned
}

// fanned is a remembered fan-out: its Key and when it was made.
type fanned struct {
	k  Key
	at time.Time
}

// Due reports whether uid's children must be fetched: never fanned out --
// in this process, nor by a record of store's -- an input moved since, or
// the last fan-out is StoreValidity old. store may be nil. A container with no
// metadata yet has no Key to compare and is always due; callers pass
// hasMetadata false for it -- or, as the Artist and Author do, list no
// children until the metadata is cached, since D2 keys the fan-out on its
// refresh and the first fan-out's monitor rules read it. now is the pass's
// moment (itempass.Now): a stored record is read against it, never against
// the process's clock.
func (m *Memo) Due(store Store, uid types.UID, k Key, hasMetadata bool, now time.Time) bool {
	if !hasMetadata {
		return true
	}
	m.mu.Lock()
	last, seen := m.last[uid]
	m.mu.Unlock()
	if seen {
		return last.k != k || !now.Before(dueAfter(uid, last.at))
	}
	if store == nil {
		return true
	}
	stored, at, ok := store.Last(uid)
	if !ok || stored != k || !now.Before(dueAfter(uid, at)) {
		return true
	}
	// The last manager's fan-out stands: this process holds it from here,
	// as it holds its own, until the day from its making ends.
	m.remember(uid, k, at)
	return false
}

// In is how long until uid's last fan-out stops standing in for the next
// (StoreValidity from its making), at least a second; zero when the memo
// holds none for uid. The container's pass is owed then, and returns it
// beside its other due times.
func (m *Memo) In(uid types.UID, now time.Time) time.Duration {
	m.mu.Lock()
	last, seen := m.last[uid]
	m.mu.Unlock()
	if !seen {
		return 0
	}
	return max(dueAfter(uid, last.at).Sub(now), time.Second)
}

// dueAfter is when a fan-out made at is next due: a day on, at the
// container's own time of day (daily.After; the ADR-0025 batch, C5), so the
// fan-outs a start made at once come due spread across the next day.
func dueAfter(uid types.UID, at time.Time) time.Time { return daily.After(string(uid), at) }

// auditKey marks an audit pass's context.
type auditKey struct{}

// WithAudit marks ctx as the pacer's audit pass of a container (C5): the
// container fans out whatever its memo says, since that read is the audit,
// and a write it makes is drift.
func WithAudit(ctx context.Context) context.Context { return context.WithValue(ctx, auditKey{}, true) }

// Audited reports an audit pass's context (WithAudit).
func Audited(ctx context.Context) bool {
	v, _ := ctx.Value(auditKey{}).(bool)
	return v
}

// Synced records a complete fan-out of uid under k, in store too when
// there is one. A container with no metadata records nothing: its next
// pass is due regardless.
func (m *Memo) Synced(store Store, uid types.UID, k Key, hasMetadata bool, now time.Time) {
	if !hasMetadata {
		return
	}
	m.remember(uid, k, now)
	if store != nil {
		store.Record(uid, k, now)
	}
}

func (m *Memo) remember(uid types.UID, k Key, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.last == nil {
		m.last = map[types.UID]fanned{}
	}
	m.last[uid] = fanned{k: k, at: at}
}

// Forget drops uid's record (a deleted item), so the memo does not grow
// with the library's churn. A Store's record of it stays: a uid is never
// another item's, and the row is small.
func (m *Memo) Forget(uid types.UID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.last, uid)
}
