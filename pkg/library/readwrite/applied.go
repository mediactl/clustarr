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
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The manager's memory of its own status applies, kept in the library
// store (ADR-0025, part 5; the resumable-reconcile design §3.2). The item
// path's memory of what its catalog apply last left on each item lived as
// long as the process, so every start sent every item's declaration to
// learn that nothing had changed: 26,240 applies sent and merged to no
// write in a start that changed 200 rows (talos, 2026-11-28). The rule it
// answers by is the in-memory one's: an item still at the version an apply
// of this declaration left is exactly what that declaration made it. A
// memory that is behind (a crash before a write of it, a row that was
// never written) costs one apply sent; it is never ahead, because a row is
// written only after its apply has landed.

const (
	// appliedCacheMax bounds the entries held in memory; a full cache is
	// emptied, and what it held is read back as it is asked for.
	appliedCacheMax = 1 << 16
	// appliedFlushEvery is the least time between two writes of what was
	// applied since the last; appliedBatch the rows one statement carries.
	appliedFlushEvery = time.Second
	appliedBatch      = 500
	// appliedSchemasUID is the row holding, as its version, the schemas the
	// memory was made under.
	appliedSchemasUID = ""
)

// Applied is that memory for one field manager. It is an itempass.Applies.
// Run writes what Applied was told; without Run nothing is persisted.
//
// The table also keeps, under a name that is no field manager's
// (sync/children), the containers' child fan-out memo
// (app/remediation/childsync): the same rows by uid, written behind and
// read by primary key. What a row's 32 bytes mean is its manager's to say:
// a declaration's digest for a field manager's applies, the time a fan-out
// was recorded for sync/children. Nothing reads the column but through
// this type.
type Applied struct {
	// DB is the library store's database.
	DB *sql.DB
	// Manager is the field manager whose applies are remembered.
	Manager string
	// Schemas names the schemas every remembered apply was made under: the
	// library kinds' and the custom resources'. A memory made under others
	// is forgotten when Open finds it, since the same declaration under
	// another schema may leave another object (a field pruned then is kept
	// now).
	Schemas string
	// FlushEvery is appliedFlushEvery when zero.
	FlushEvery time.Duration
	// LastWrite, when set, is asked once Run's context has ended, before the
	// last write, as Progress.LastWrite is.
	LastWrite func() bool

	mu      sync.Mutex
	cache   map[types.UID]appliedEntry
	pending map[types.UID]appliedEntry
	wake    chan struct{}
	// usable is false until Open has matched the stored schemas to
	// Schemas: before it, or after it failed, nothing is read or written
	// and every apply is sent.
	usable bool
}

type appliedEntry struct {
	version string
	digest  [sha256.Size]byte
	// known is false for an entry that records the store holds no row.
	known bool
}

// Open readies the memory: one made under other schemas is forgotten. An
// error leaves it unusable, which sends every apply and remembers none.
func (a *Applied) Open(ctx context.Context) error {
	a.mu.Lock()
	a.cache, a.pending, a.wake = map[types.UID]appliedEntry{}, map[types.UID]appliedEntry{}, make(chan struct{}, 1)
	a.mu.Unlock()
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("library: the apply memory: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var stored string
	err = tx.QueryRowContext(ctx, `SELECT version FROM library.applied WHERE uid = $1 AND manager = $2`, appliedSchemasUID, a.Manager).Scan(&stored)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && stored != a.Schemas):
		if _, err := tx.ExecContext(ctx, `DELETE FROM library.applied WHERE manager = $1`, a.Manager); err != nil {
			return fmt.Errorf("library: the apply memory: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library.applied (uid, manager, version, digest) VALUES ($1, $2, $3, '')`,
			appliedSchemasUID, a.Manager, a.Schemas); err != nil {
			return fmt.Errorf("library: the apply memory: %w", err)
		}
		if stored != "" {
			logging.FromContext(ctx).Info("the apply memory was made under other schemas and is forgotten; every item's apply is sent once", "manager", a.Manager)
		}
	case err != nil:
		return fmt.Errorf("library: the apply memory: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("library: the apply memory: %w", err)
	}
	a.mu.Lock()
	a.usable = true
	a.mu.Unlock()
	return nil
}

// Unchanged reports that uid, read at rv, is what the declaration with this
// digest last left: from memory, else from the store (one read by primary
// key, remembered).
func (a *Applied) Unchanged(uid types.UID, rv string, digest [sha256.Size]byte) bool {
	if uid == appliedSchemasUID {
		return false
	}
	a.mu.Lock()
	if !a.usable {
		a.mu.Unlock()
		return false
	}
	e, ok := a.cache[uid]
	a.mu.Unlock()
	if ok {
		metrics.ItemApplyMemoryReadsTotal.WithLabelValues(a.Manager, "memory").Inc()
	} else {
		e = a.read(uid)
		a.mu.Lock()
		// What was applied meanwhile is newer than what was read.
		if cur, raced := a.cache[uid]; raced {
			e = cur
		} else {
			a.remember(uid, e)
		}
		a.mu.Unlock()
	}
	return e.known && e.version == rv && e.digest == digest
}

// Last is what was last recorded for uid: from memory, else from the store
// (one read by primary key, remembered). ok is false when nothing was, or
// the memory is not usable.
func (a *Applied) Last(uid types.UID) (version string, digest [sha256.Size]byte, ok bool) {
	if uid == appliedSchemasUID {
		return "", digest, false
	}
	a.mu.Lock()
	if !a.usable {
		a.mu.Unlock()
		return "", digest, false
	}
	e, held := a.cache[uid]
	a.mu.Unlock()
	if held {
		metrics.ItemApplyMemoryReadsTotal.WithLabelValues(a.Manager, "memory").Inc()
	} else {
		e = a.read(uid)
		a.mu.Lock()
		if cur, raced := a.cache[uid]; raced {
			e = cur
		} else {
			a.remember(uid, e)
		}
		a.mu.Unlock()
	}
	return e.version, e.digest, e.known
}

// read is uid's row; an entry not known when there is none or the store
// cannot say.
func (a *Applied) read(uid types.UID) appliedEntry {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var (
		e      appliedEntry
		digest []byte
	)
	start := time.Now()
	err := a.DB.QueryRowContext(ctx, `SELECT version, digest FROM library.applied WHERE uid = $1 AND manager = $2`, string(uid), a.Manager).Scan(&e.version, &digest)
	metrics.ItemApplyMemoryReadSeconds.WithLabelValues(a.Manager).Add(time.Since(start).Seconds())
	switch {
	case errors.Is(err, sql.ErrNoRows):
		metrics.ItemApplyMemoryReadsTotal.WithLabelValues(a.Manager, "none").Inc()
		return appliedEntry{}
	case err != nil || len(digest) != sha256.Size:
		metrics.ItemApplyMemoryReadsTotal.WithLabelValues(a.Manager, "error").Inc()
		return appliedEntry{}
	}
	metrics.ItemApplyMemoryReadsTotal.WithLabelValues(a.Manager, "store").Inc()
	copy(e.digest[:], digest)
	e.known = true
	return e
}

// remember holds e for uid; a.mu is held.
func (a *Applied) remember(uid types.UID, e appliedEntry) {
	if _, ok := a.cache[uid]; !ok && len(a.cache) >= appliedCacheMax {
		clear(a.cache)
	}
	a.cache[uid] = e
}

// Applied records that applying the declaration left uid at rv. It is
// written by Run, after this returns: the apply has landed by now.
func (a *Applied) Applied(uid types.UID, rv string, digest [sha256.Size]byte) {
	if uid == appliedSchemasUID {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.usable {
		return
	}
	e := appliedEntry{version: rv, digest: digest, known: true}
	a.remember(uid, e)
	a.pending[uid] = e
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Run writes what Applied is told, at most once every FlushEvery and only
// when there is something to write, until ctx ends, and then once more if
// LastWrite allows it.
func (a *Applied) Run(ctx context.Context) error {
	every := a.FlushEvery
	if every <= 0 {
		every = appliedFlushEvery
	}
	log := logging.FromContext(ctx)
	for {
		select {
		case <-ctx.Done():
			if a.LastWrite != nil && !a.LastWrite() {
				log.Info("the apply memory's last write is not made: it is no longer this process's to make; those applies are sent once more by the next manager", "manager", a.Manager)
				return nil
			}
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastWriteWithin)
			defer cancel()
			if err := a.Flush(last); err != nil {
				log.Warn("the apply memory's last write failed; those applies are sent once more by the next manager", "err", err)
			}
			return nil
		case <-a.wake:
		}
		if err := a.Flush(ctx); err != nil && ctx.Err() == nil {
			log.Warn("the apply memory was not written; it is tried again with the next apply", "err", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
}

// Flush writes what was applied since the last Flush. What a failed write
// held stays owed, unless a newer apply of the same object has replaced it.
func (a *Applied) Flush(ctx context.Context) error {
	a.mu.Lock()
	batch := a.pending
	a.pending = map[types.UID]appliedEntry{}
	a.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	uids := make([]types.UID, 0, len(batch))
	for uid := range batch {
		uids = append(uids, uid)
	}
	var failed error
	for len(uids) > 0 && failed == nil {
		n := min(len(uids), appliedBatch)
		if failed = a.write(ctx, uids[:n], batch); failed == nil {
			uids = uids[n:]
		}
	}
	if failed != nil {
		a.mu.Lock()
		for _, uid := range uids {
			if _, newer := a.pending[uid]; !newer {
				a.pending[uid] = batch[uid]
			}
		}
		a.mu.Unlock()
	}
	return failed
}

func (a *Applied) write(ctx context.Context, uids []types.UID, batch map[types.UID]appliedEntry) error {
	var stmt bytes.Buffer
	stmt.WriteString(`INSERT INTO library.applied (uid, manager, version, digest) VALUES `)
	args := make([]any, 0, 1+3*len(uids))
	args = append(args, a.Manager)
	for i, uid := range uids {
		if i > 0 {
			stmt.WriteString(", ")
		}
		e := batch[uid]
		fmt.Fprintf(&stmt, "($%d, $1, $%d, $%d)", len(args)+1, len(args)+2, len(args)+3)
		args = append(args, string(uid), e.version, e.digest[:])
	}
	stmt.WriteString(` ON CONFLICT (uid, manager) DO UPDATE SET version = EXCLUDED.version, digest = EXCLUDED.digest`)
	if _, err := a.DB.ExecContext(ctx, stmt.String(), args...); err != nil {
		return fmt.Errorf("library: write the apply memory: %w", err)
	}
	return nil
}
