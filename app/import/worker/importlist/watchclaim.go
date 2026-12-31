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

package importlist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

const (
	// watchClaimFor is how long the watch is a replica's after it last said
	// so: the longest the lists go unwatched when that replica dies.
	watchClaimFor = 30 * time.Second
	// watchClaimEvery is how often the replica that watches says so again.
	watchClaimEvery = 10 * time.Second
)

// watchClaim is the value of importliststate.WatchClaimKey: the replica that
// watches the lists, until when.
type watchClaim struct {
	Holder string    `json:"holder"`
	Until  time.Time `json:"until"`
}

// claim is what a replica knows of its own hold on the watch.
type claim struct {
	rev   uint64
	until time.Time
}

// claimWatch reports whether this replica is the one that watches the lists,
// taking the watch when nobody holds it or its holder has gone quiet, and
// saying again that it is held every watchClaimEvery. The import agent runs
// up to three replicas when downloads wait, and each watching on tokens of
// its own had plex.tv answer 429 (talos, 2026-12-31). A replica that cannot
// reach the bucket keeps the watch until its claim is over and then stops,
// for another may have taken it.
func (w *Worker) claimWatch(ctx context.Context, held *claim) bool {
	now := w.now()
	mine := now.Before(held.until)
	if mine && held.until.Sub(now) > watchClaimFor-watchClaimEvery {
		return true
	}
	next := watchClaim{Holder: w.identity, Until: now.Add(watchClaimFor)}
	rev, taken, err := w.putClaim(ctx, held.rev, next)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "importlist: could not say who watches the import lists", "err", err, "watching", mine)
		}
		return mine
	case !taken:
		*held = claim{}
		return false
	}
	if !mine {
		logging.FromContext(ctx).InfoContext(ctx, "importlist: this replica watches the import lists")
	}
	*held = claim{rev: rev, until: next.Until}
	return true
}

// putClaim writes next over the claim at rev, or when that is not the claim
// there is, over one that is this replica's or over. taken is false when
// another replica holds the watch.
func (w *Worker) putClaim(ctx context.Context, rev uint64, next watchClaim) (_ uint64, taken bool, err error) {
	kv, key := w.Bus.KV(events.BucketImportList), importliststate.WatchClaimKey
	data, err := json.Marshal(next)
	if err != nil {
		return 0, false, fmt.Errorf("importlist: encode the watch's claim: %w", err)
	}
	if rev != 0 {
		got, err := kv.Update(ctx, key, data, rev)
		if !errors.Is(err, events.ErrRevisionMismatch) {
			return got, err == nil, err
		}
	}
	entry, err := kv.Get(ctx, key)
	if errors.Is(err, events.ErrKeyNotFound) {
		got, err := kv.Create(ctx, key, data)
		if errors.Is(err, events.ErrKeyExists) {
			return 0, false, nil
		}
		return got, err == nil, err
	}
	if err != nil {
		return 0, false, err
	}
	// A claim that does not read is nobody's.
	var there watchClaim
	if json.Unmarshal(entry.Value, &there) == nil && there.Holder != w.identity && w.now().Before(there.Until) {
		return 0, false, nil
	}
	got, err := kv.Update(ctx, key, data, entry.Revision)
	if errors.Is(err, events.ErrRevisionMismatch) {
		return 0, false, nil
	}
	return got, err == nil, err
}

// releaseWatch gives the watch up, so that a replica that stays takes it at
// its next tick and not when the claim is over.
func (w *Worker) releaseWatch(ctx context.Context, held claim) {
	if held.rev == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	err := w.Bus.KV(events.BucketImportList).DeleteRevision(ctx, importliststate.WatchClaimKey, held.rev)
	if err != nil && !errors.Is(err, events.ErrRevisionMismatch) {
		logging.FromContext(ctx).WarnContext(ctx, "importlist: could not give up the watch of the import lists", "err", err)
	}
}
