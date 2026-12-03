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

// Package maintenance is the manager's maintenance loop over the bus's
// object stores (ADR-0019: maintenance is the manager's; ADR-0020 §5,
// ADR-0021 §3). It is leader-only and imports no agent code.
package maintenance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/lastrun"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// Audit is one object store's metadata audit, run on every sweep: it
// backfills, with SetMeta and never by re-uploading bytes, the objects
// written under an older meta-version (ADR-0021 §3). It returns how many
// objects it changed.
type Audit struct {
	// Name labels the audit in logs: the store it audits.
	Name string
	Run  func(ctx context.Context) (changed int, err error)
}

// Reap is one object store's reap of the objects nothing the library holds
// names any more, run on every sweep after the audits; grace is the sweep's.
// It returns how many objects it deleted.
type Reap struct {
	// Name is the store it reaps: the log's label and the metric's bucket.
	Name string
	Run  func(ctx context.Context, grace time.Duration) (removed int, err error)
}

// ObjectStores is the manager's object-store maintenance loop (ADR-0020 §5):
// every Interval it purges the orphaned blobs and hollow records of every
// object store of Topology through the one shared purge
// (events.PurgeOrphans, ADR-0029), so a store
// added to the topology later is never forgotten, then runs every Audit. Its
// cadence and grace are the artwork reaper's.
type ObjectStores struct {
	// Admin purges; nil purges nothing.
	Admin events.ObjectStoreAdmin
	// Topology names the object stores: the manager's ensured topology.
	Topology events.Topology
	// Audits run after the purge, each on its own store.
	Audits []Audit
	// Reaps run after the audits, each on its own store.
	Reaps []Reap
	// Stores binds a store of Topology by name, for the fill check
	// (fill.go); nil checks nothing.
	Stores func(bucket string) events.ObjectStore
	// FillInterval is how often every store's size is read against its
	// limit; it defaults to DefaultFillInterval.
	FillInterval time.Duration
	// Interval defaults to DefaultInterval, Grace to
	// artwork.DefaultReapGrace: a Put's blob precedes its record, and the
	// grace covers one in progress.
	Interval, Grace time.Duration
	// LastRun remembers when a sweep last finished whole, so a manager
	// that restarts waits out the rest of the Interval before its first
	// sweep; nil sweeps at every start.
	LastRun *lastrun.Mark

	fill fillState
}

// NeedLeaderElection makes the loop a cluster singleton: the stores are
// shared, and two sweepers would only race each other's purges.
func (m *ObjectStores) NeedLeaderElection() bool { return true }

// DefaultInterval is how often the object stores are swept when Interval
// is unset: the artwork reaper's old cadence, which the purge kept when the
// reaper's delete became an event (the ADR-0025 batch, E7).
const DefaultInterval = 6 * time.Hour

// Start sweeps once the Interval since the last whole sweep has passed (at
// once without LastRun, or when none is recorded) and then every Interval
// until ctx ends. A failed sweep is logged and retried on the next tick, and
// is not recorded, so the next start sweeps at once.
func (m *ObjectStores) Start(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "maintenance.objectstores")
	interval := m.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	// The fill check has its own, shorter cadence and does not wait for
	// the sweep's: a store that fills between two sweeps is evicted, or
	// reported, within one FillInterval.
	go m.fillLoop(ctx)
	if wait := m.LastRun.Wait(ctx, time.Now(), interval); wait > 0 {
		logging.FromContext(ctx).Info("maintenance: the object stores were swept within the interval; waiting",
			"next", wait.Round(time.Second).String())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		err := m.Sweep(ctx)
		switch {
		case err == nil:
			if err := m.LastRun.Done(ctx, time.Now()); err != nil && ctx.Err() == nil {
				logging.FromContext(ctx).Warn("maintenance: the sweep's time was not recorded", "err", err)
			}
		case ctx.Err() == nil:
			logging.FromContext(ctx).Warn("maintenance: object-store sweep incomplete", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Sweep runs one pass: the purge over every object store, then the audits.
// Its error joins every failure; the pass carries on past each.
func (m *ObjectStores) Sweep(ctx context.Context) error {
	ctx, span := tracing.Start(ctx, "maintenance.ObjectStores.Sweep")
	defer span.End()
	log := logging.FromContext(ctx)
	grace := m.Grace
	if grace <= 0 {
		grace = artwork.DefaultReapGrace
	}
	var errs []error
	if m.Admin != nil {
		purged, err := events.PurgeOrphans(ctx, m.Admin, m.Topology.ObjectStoreNames(), grace)
		for _, p := range purged {
			if p.Blobs > 0 || p.Records > 0 {
				log.Info("maintenance: purged orphans", "bucket", p.Bucket,
					"blobs", p.Blobs, "bytes", p.Bytes, "records", p.Records)
			}
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	for _, a := range m.Audits {
		if a.Run == nil {
			continue
		}
		n, err := a.Run(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("maintenance: audit %s: %w", a.Name, err))
		}
		if n > 0 {
			log.Info("maintenance: backfilled object metadata", "store", a.Name, "objects", n)
		}
	}
	for _, r := range m.Reaps {
		if r.Run == nil {
			continue
		}
		n, err := r.Run(ctx, grace)
		if err != nil {
			errs = append(errs, fmt.Errorf("maintenance: reap %s: %w", r.Name, err))
		}
		if n > 0 {
			metrics.ObjectsEvictedTotal.WithLabelValues(r.Name, EvictUnreferenced).Add(float64(n))
			log.Info("maintenance: reaped objects nothing names any more", "store", r.Name, "objects", n)
		}
	}
	err := errors.Join(errs...)
	if err != nil {
		tracing.RecordError(span, err)
	}
	return err
}
