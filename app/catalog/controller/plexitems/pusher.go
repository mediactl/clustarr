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

package plexitems

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/plexitems"
)

// Receiver is what the pusher needs of plexitems.Client.
type Receiver interface {
	Put(ctx context.Context, items []plexitems.Item, forget []string, replace bool) (plexitems.Result, error)
}

// Retry bounds: how long a full sync that failed waits before the next,
// doubling from the first to the second.
const (
	retryFirst = 5 * time.Second
	retryMost  = 5 * time.Minute
)

// Pusher holds what the receiver was last told, and tells it the
// difference. One per manager, shared by the Movie and the Series
// controller; every push is serialised on it.
//
// Its memory is the process's: a manager that starts knows nothing of what
// the receiver holds, so the first item it is asked about tells everything
// with a replace, which the receiver answers by writing only what differs
// and forgetting what clustarr no longer has. After that an item is told
// only when its document's digest moved.
type Pusher struct {
	// Reader lists the namespace's Movies and Series for a full sync: the
	// manager's cache.
	Reader    client.Reader
	Namespace string
	Receiver  Receiver
	// Now is the clock that times the wait after a failed full sync. It is
	// required (Setup refuses a Pusher without one): the registration
	// hands the process's.
	Now func() time.Time

	mu sync.Mutex
	// synced is set by a full sync that succeeded, and cleared when an
	// answer shows the receiver's store is not what this process left.
	synced bool
	// revision is the receiver's revision as last answered.
	revision int64
	// told is the digest of each item's document as the receiver last
	// accepted it, by ratingKey; keys maps an object to its ratingKey, so
	// a deleted object, which is read no more, can still be forgotten.
	told map[string]string
	keys map[objectKey]string
	// retryAt holds a failed full sync off until then; retryIn is the wait
	// the next failure takes.
	retryAt time.Time
	retryIn time.Duration
}

// objectKey names a Movie or a Series.
type objectKey struct {
	kind, name string
}

// Tell makes the receiver hold item for the object kind/name, or forget
// the object's item when item is nil (the object is gone). It answers how
// long to wait before asking again when a full sync is being held off
// after a failure; an error is a push that failed and is worth retrying.
func (p *Pusher) Tell(ctx context.Context, kind, name string, item *plexitems.Item) (time.Duration, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.synced {
		// Everything, this item with it, as the cache has it now.
		return p.syncLocked(ctx)
	}
	key := objectKey{kind, name}
	if item == nil {
		ratingKey, known := p.keys[key]
		if !known {
			return 0, nil
		}
		res, err := p.Receiver.Put(ctx, nil, []string{ratingKey}, false)
		if err != nil {
			return 0, p.failed("item", err)
		}
		delete(p.keys, key)
		delete(p.told, ratingKey)
		return p.answered(ctx, "item", res)
	}
	d := digest(*item)
	if p.told[item.RatingKey] == d {
		return 0, nil
	}
	res, err := p.Receiver.Put(ctx, []plexitems.Item{*item}, nil, false)
	if err != nil {
		return 0, p.failed("item", err)
	}
	p.keys[key] = item.RatingKey
	p.told[item.RatingKey] = d
	return p.answered(ctx, "item", res)
}

// answered records a push's answer. A Previous other than the revision
// last answered means the receiver's store is not what this process left
// -- its database was restored, or another pusher writes this source -- so
// everything is told again, now.
func (p *Pusher) answered(ctx context.Context, scope string, res plexitems.Result) (time.Duration, error) {
	metrics.PlexItemPushesTotal.WithLabelValues(scope, "ok").Inc()
	if res.ApplyError != "" {
		logging.FromContext(ctx).Warn("the receiver stored the items and could not apply them yet; it applies them on its own", "err", res.ApplyError)
	}
	if scope == "item" && res.Previous != p.revision {
		logging.FromContext(ctx).Warn("the receiver's store is not what was left there; telling everything again",
			"expected", p.revision, "previous", res.Previous)
		p.synced = false
		return p.syncLocked(ctx)
	}
	p.revision = res.Revision
	return 0, nil
}

// failed counts a push that failed and says what kind of failure it was.
func (p *Pusher) failed(scope string, err error) error {
	outcome := "error"
	switch {
	case errors.Is(err, plexitems.ErrUnauthorized):
		outcome = "unauthorized"
	case errors.Is(err, plexitems.ErrRejected):
		outcome = "rejected"
	}
	metrics.PlexItemPushesTotal.WithLabelValues(scope, outcome).Inc()
	return err
}

// syncLocked tells the receiver every Movie and Series of the namespace
// with a replace. While an earlier one's failure is being waited out it
// answers the wait instead, so a start with the receiver down is one
// request per step of the backoff, not one per item.
func (p *Pusher) syncLocked(ctx context.Context) (time.Duration, error) {
	if wait := p.retryAt.Sub(p.Now()); wait > 0 {
		return wait, nil
	}
	items, keys, err := p.everything(ctx)
	if err != nil {
		return 0, err
	}
	res, err := p.Receiver.Put(ctx, items, nil, true)
	if err != nil {
		p.retryIn = min(max(2*p.retryIn, retryFirst), retryMost)
		p.retryAt = p.Now().Add(p.retryIn)
		_ = p.failed("full", err)
		logging.FromContext(ctx).Warn("telling Plex every item failed; trying again", "items", len(items), "in", p.retryIn, "err", err)
		return p.retryIn, nil
	}
	p.retryIn, p.retryAt = 0, time.Time{}
	p.told = make(map[string]string, len(items))
	for _, it := range items {
		p.told[it.RatingKey] = digest(it)
	}
	p.keys = keys
	p.revision = res.Revision
	p.synced = true
	metrics.PlexItemPushesTotal.WithLabelValues("full", "ok").Inc()
	if res.ApplyError != "" {
		logging.FromContext(ctx).Warn("the receiver stored the items and could not apply them yet; it applies them on its own", "err", res.ApplyError)
	}
	logging.FromContext(ctx).Info("told Plex every item", "items", len(items), "stored", res.Stored,
		"unchanged", res.Unchanged, "forgotten", res.Deleted, "rowsWritten", res.Applied, "revision", res.Revision)
	return 0, nil
}

// everything is the namespace's Movies and Series as documents, with the
// ratingKey each object is told under.
func (p *Pusher) everything(ctx context.Context) ([]plexitems.Item, map[objectKey]string, error) {
	var movies catalogv1.MovieList
	if err := p.Reader.List(ctx, &movies, client.InNamespace(p.Namespace)); err != nil {
		return nil, nil, fmt.Errorf("plexitems: list the movies: %w", err)
	}
	var series catalogv1.SeriesList
	if err := p.Reader.List(ctx, &series, client.InNamespace(p.Namespace)); err != nil {
		return nil, nil, fmt.Errorf("plexitems: list the series: %w", err)
	}
	items := make([]plexitems.Item, 0, len(movies.Items)+len(series.Items))
	keys := make(map[objectKey]string, cap(items))
	for i := range movies.Items {
		it := MovieItem(&movies.Items[i])
		items = append(items, it)
		keys[objectKey{KindMovie, movies.Items[i].Name}] = it.RatingKey
	}
	for i := range series.Items {
		it := SeriesItem(&series.Items[i])
		items = append(items, it)
		keys[objectKey{KindSeries, series.Items[i].Name}] = it.RatingKey
	}
	return items, keys, nil
}

// digest is a document's identity: what the receiver would compare.
func digest(it plexitems.Item) string {
	b, _ := json.Marshal(it)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}
