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

package remediation

import (
	"context"
	"time"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The pacer (the ADR-0025 batch, C3; R§3.5, A1-13): what no event, due or
// version can bring, at a bounded rate. It has three jobs and no other:
//
//   - the version lane re-passes the keys a deploy's code has not passed
//     (planners_version behind their kind's), at min(1/s, keys/24 h)
//     whatever the audit period, once per process;
//   - the audit lane visits every key once per audit period, the longest
//     unaudited first: its writes are drift (C4);
//   - the on-demand lane (C9) runs every passed key once, at the fan-out's
//     live rate, when `manager library audit` asks: a deliberate start's
//     evidence the same hour. It goes ahead of the other two, which wait.
//
// The version and audit lanes together run at most a key a second, the version lane first;
// a lane's credit is capped, so a start never bursts and time the pacer did
// not run is never made up. It yields to the fan-out.
const (
	pacerTick    = time.Second
	pacerPage    = 120
	versionSpan  = 24 * time.Hour
	pacerMaxRate = 1.0
	// pacerRecent is how long a released key is not released again: its
	// pass and its progress flush move it out of a lane's next read.
	pacerRecent = 10 * time.Minute
	// pacerStatsEvery is how often the pacer reads the key count and the
	// oldest audit.
	pacerStatsEvery = time.Minute
	// DefaultAuditPeriod is the audit lane's period (--audit-period): every
	// key once a day; the audit-age line is 1.5 periods.
	DefaultAuditPeriod = 24 * time.Hour
	// onDemandRate is the on-demand lane's keys a second: the fan-out's
	// live rate (about 50 minutes at talos's size).
	onDemandRate = fanOutRate
	// onDemandContainerRate is how many of a second's keys may be
	// containers (KeyKind.Container): an audit pass of one asks its
	// provider for the listing of its children, whatever the child-sync
	// memo holds, and a provider admits about one request a second
	// (MusicBrainz). At the lane's own rate rev 345's audit sent 387
	// Artists' listings to it in about 15 s and 32 were throttled (the
	// architect, 2026-12-02); at one a second talos's 1,200 containers
	// add about 20 minutes to an audit.
	onDemandContainerRate = 1
	// onDemandQueueMax is the queue depth above which the on-demand lane
	// pauses: its keys wait behind events and dues already, and a deep
	// queue is not lengthened by an audit (the architect, on C9).
	onDemandQueueMax = 250
	// onDemandResumeLag is how many pages behind its walk the lane's stored
	// position stands: a restart replays them, covering the keys released
	// but not yet passed (at most onDemandQueueMax and a second's rate).
	onDemandResumeLag = 3
)

// Pacer lane labels (clustarr_pacer_passes_total's lane).
const (
	laneVersion  = "version"
	laneAudit    = "audit"
	laneOnDemand = "ondemand"
	// pacerStuckAfter is how many releases of one key within half a period
	// the audit lane makes before it leaves the key a whole period: a key
	// whose pass keeps failing keeps its old audited_at, stays first in the
	// order and is retried by the error path already (the architect, on C3).
	pacerStuckAfter = 3
)

// laneTrigger is each lane's trigger: the audit lane's passes are the
// drift line's (C4); the version lane's write by design.
var laneTrigger = map[string]string{laneVersion: TriggerVersion, laneAudit: TriggerPacer, laneOnDemand: TriggerAudit}

// PacerReader is what the pacer reads of the progress rows (the manager's
// storeStart).
type PacerReader interface {
	// VersionBehind is up to limit keys after after, in key order, whose
	// last pass ran other code than their kind's version.
	VersionBehind(ctx context.Context, versions map[KeyKind]string, after Key, limit int) ([]Key, error)
	// AuditNext is up to limit passed keys, the longest unaudited first.
	AuditNext(ctx context.Context, limit int) ([]Key, error)
	// AuditStats is the oldest audit and the estimated number of keys.
	AuditStats(ctx context.Context) (oldest time.Time, keys int, err error)
	// AuditRequested is the latest on-demand audit request (`manager
	// library audit`) and whether it is still to run: no finish recorded
	// at or after it.
	AuditRequested(ctx context.Context) (at time.Time, pending bool, err error)
	// AuditFinished records the on-demand audit requested at at as run.
	AuditFinished(ctx context.Context, at time.Time) error
	// AuditResumeAt is where the walk of the request at at stands (the
	// zero key: from the start); AuditMark stores it, a few pages behind
	// the walk, so a restart resumes rather than starts over.
	AuditResumeAt(ctx context.Context, at time.Time) (Key, error)
	AuditMark(ctx context.Context, at time.Time, after Key) error
	// KeysAfter is up to limit passed keys after after, in key order: the
	// on-demand lane's walk.
	KeysAfter(ctx context.Context, after Key, limit int) ([]Key, error)
}

// Pacer is the loop's pacer: a source tagged TriggerPacer.
type Pacer struct {
	reader PacerReader
	period time.Duration
	fanOut *FanOut
	// w tags each lane's adds with its trigger; nil adds untagged.
	w *wakeTable
	// now is the clock; nil is time.Now.
	now func() time.Time
	// audits is, per key the audit lane released, its releases and the
	// last; stuck is when a key it left alone may be released again.
	audits map[Key]auditRelease
	stuck  map[Key]time.Time

	keys          int
	versionAfter  Key
	versionDone   bool
	versionBuf    []Key
	auditBuf      []Key
	credit        [2]float64
	recent        map[Key]time.Time
	statsAt       time.Time
	versionsByKey map[KeyKind]string
	// od is the on-demand audit in progress: zero at, none.
	od onDemand
}

// onDemand is one on-demand audit's walk: the request it runs, where its
// key-order walk is, and how many it released of the keys there were.
type onDemand struct {
	at       time.Time
	after    Key
	buf      []Key
	walked   bool
	released int
	total    int
	// starts is each page's start (the after it was read from), the last
	// onDemandResumeLag+1 of them: the oldest is the stored position.
	starts []Key
}

var _ source.TypedSource[Key] = (*Pacer)(nil)

// NewPacer is a pacer over r with an audit period (zero: the default) that
// yields to fanOut (nil: to nothing).
func NewPacer(r PacerReader, period time.Duration, fanOut *FanOut) *Pacer {
	if period <= 0 {
		period = DefaultAuditPeriod
	}
	return &Pacer{
		reader: r, period: period, fanOut: fanOut, recent: map[Key]time.Time{}, versionsByKey: PlannersVersions(),
		audits: map[Key]auditRelease{}, stuck: map[Key]time.Time{},
	}
}

// auditRelease is the audit lane's account of one key.
type auditRelease struct {
	n    int
	last time.Time
}

// Start implements source.TypedSource: the pacer runs until ctx ends.
func (p *Pacer) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	metrics.AuditPeriodSeconds.WithLabelValues().Set(p.period.Seconds())
	go func() {
		// A resumed start's pacer runs once its plan is queued (D3).
		if p.w != nil && p.w.gate.Wait(ctx) != nil {
			return
		}
		ticker := time.NewTicker(pacerTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p.tick(ctx, q)
			}
		}
	}()
	return nil
}

// String implements fmt.Stringer for the controller's logs.
func (*Pacer) String() string { return "remediation pacer" }

func (p *Pacer) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// rates are the version and audit lanes' keys a second: the version lane
// at min(1, keys/24 h) while keys are behind, the audit lane at keys per
// period, the two together at most pacerMaxRate.
func (p *Pacer) rates() (version, audit float64) {
	if p.keys <= 0 {
		return 0, 0
	}
	if !p.versionDone {
		version = min(pacerMaxRate, float64(p.keys)/versionSpan.Seconds())
	}
	audit = min(float64(p.keys)/p.period.Seconds(), max(0, pacerMaxRate-version))
	return version, audit
}

// tick credits each lane its second's rate and releases at most one key,
// the version lane's first: together the lanes never pass more than a key
// a second, and each lane's long-run rate is its own. A lane's credit is
// capped at two keys, so time the pacer did not run (a start, a yield to
// the fan-out) is never made up in a burst.
func (p *Pacer) tick(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) {
	now := p.clock()
	if p.statsAt.IsZero() || now.Sub(p.statsAt) >= pacerStatsEvery {
		p.stats(ctx, now)
		// An entry older than half a period counts as none (stuckAudit
		// starts its count again), so keep only the ones that still count.
		// Once a minute: the map holds every key an audit released, and
		// the manager walking it each second is CPU it does not have.
		for k, a := range p.audits {
			if _, stuck := p.stuck[k]; !stuck && now.Sub(a.last) >= p.period/2 {
				delete(p.audits, k)
			}
		}
	}
	for k, at := range p.recent {
		if now.Sub(at) >= pacerRecent {
			delete(p.recent, k)
		}
	}
	for k, until := range p.stuck {
		if !now.Before(until) {
			delete(p.stuck, k)
			delete(p.audits, k)
		}
	}
	metrics.AuditStuckKeys.WithLabelValues().Set(float64(len(p.stuck)))
	if p.fanOut.Pending() > 0 {
		return
	}
	if !p.od.at.IsZero() {
		// The on-demand audit goes first; the other lanes wait and earn no
		// credit meanwhile.
		p.onDemandTick(ctx, q, now)
		return
	}
	version, audit := p.rates()
	p.credit[0] = min(p.credit[0]+version, 2)
	p.credit[1] = min(p.credit[1]+audit, 2)
	if p.credit[0] >= 1 {
		if k, ok := p.nextVersion(ctx); ok {
			p.release(q, k, laneVersion, now)
			p.credit[0]--
			return
		}
		p.credit[0] = 0
	}
	if p.credit[1] >= 1 {
		k, ok := p.nextAudit(ctx)
		if !ok {
			p.credit[1] = 0
			return
		}
		if p.stuckAudit(k, now) {
			return // left a period from now; the next tick takes the next key
		}
		p.release(q, k, laneAudit, now)
		p.credit[1]--
	}
}

// nextVersion is the next key behind its kind's version, paging the keys
// once; at their end the lane is done for this process (the version moves
// only with a deploy, which restarts it).
func (p *Pacer) nextVersion(ctx context.Context) (Key, bool) {
	for len(p.versionBuf) == 0 {
		if p.versionDone {
			return Key{}, false
		}
		page, err := p.reader.VersionBehind(ctx, p.versionsByKey, p.versionAfter, pacerPage)
		if err != nil {
			logging.FromContext(ctx).Warn("remediation: the pacer could not read the keys behind the planners; read again", "err", err)
			return Key{}, false
		}
		if len(page) == 0 {
			p.versionDone = true
			return Key{}, false
		}
		p.versionAfter = page[len(page)-1]
		for _, k := range page {
			if _, seen := p.recent[k]; !seen {
				p.versionBuf = append(p.versionBuf, k)
			}
		}
	}
	k := p.versionBuf[0]
	p.versionBuf = p.versionBuf[1:]
	if len(p.versionBuf) == 0 {
		p.versionBuf = nil // free the drained page's backing array
	}
	return k, true
}

// nextAudit is the next key the audit visits, skipping one released
// recently (its audit not yet flushed).
func (p *Pacer) nextAudit(ctx context.Context) (Key, bool) {
	if len(p.auditBuf) == 0 {
		page, err := p.reader.AuditNext(ctx, pacerPage)
		if err != nil {
			logging.FromContext(ctx).Warn("remediation: the pacer could not read the keys to audit; read again", "err", err)
			return Key{}, false
		}
		for _, k := range page {
			_, seen := p.recent[k]
			_, stuck := p.stuck[k]
			if !seen && !stuck {
				p.auditBuf = append(p.auditBuf, k)
			}
		}
	}
	if len(p.auditBuf) == 0 {
		return Key{}, false
	}
	k := p.auditBuf[0]
	p.auditBuf = p.auditBuf[1:]
	if len(p.auditBuf) == 0 {
		p.auditBuf = nil
	}
	return k, true
}

// stuckAudit counts one more audit release of k and reports whether k is
// to be left alone: released pacerStuckAfter times within half a period
// (its pass never stamped audited_at, so it came straight back), it is left
// a whole period. A key that comes back only after half a period was
// stamped in between: its count starts again.
func (p *Pacer) stuckAudit(k Key, now time.Time) bool {
	if _, ok := p.stuck[k]; ok {
		return true
	}
	a := p.audits[k]
	if a.n == 0 || now.Sub(a.last) >= p.period/2 {
		a = auditRelease{}
	}
	a.n++
	a.last = now
	p.audits[k] = a
	if a.n > pacerStuckAfter {
		p.stuck[k] = now.Add(p.period)
		return true
	}
	return false
}

func (p *Pacer) release(q workqueue.TypedRateLimitingInterface[Key], k Key, lane string, now time.Time) {
	p.recent[k] = now
	q = p.w.tag(q, laneTrigger[lane])
	priority := handler.LowPriority
	if lane == laneOnDemand {
		priority = PriorityAudit
	}
	if pq, ok := q.(priorityqueue.PriorityQueue[Key]); ok {
		pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(priority)}, k)
	} else {
		q.Add(k)
	}
	metrics.PacerPassesTotal.WithLabelValues(lane).Inc()
}

// onDemandTick releases the on-demand audit's next onDemandRate keys in
// key order, no more than onDemandContainerRate of them containers -- the
// second's release ends before a container past that, which the next
// second's begins with -- and at the walk's end records the request as run.
func (p *Pacer) onDemandTick(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key], now time.Time) {
	if q.Len() > onDemandQueueMax {
		return // events and dues first; the walk waits for a shallower queue
	}
	containers := 0
	for n := 0; n < onDemandRate && !p.od.walked; {
		if len(p.od.buf) == 0 {
			p.markOnDemand(ctx)
			page, err := p.reader.KeysAfter(ctx, p.od.after, pacerPage)
			if err != nil {
				logging.FromContext(ctx).Warn("remediation: the on-demand audit could not read its next keys; read again", "err", err)
				return
			}
			if len(page) == 0 {
				p.od.walked = true
				break
			}
			p.od.after = page[len(page)-1]
			p.od.buf = page
		}
		k := p.od.buf[0]
		if k.Kind.Container() {
			if containers == onDemandContainerRate {
				break
			}
			containers++
		}
		p.od.buf = p.od.buf[1:]
		if len(p.od.buf) == 0 {
			p.od.buf = nil
		}
		p.release(q, k, laneOnDemand, now)
		p.od.released++
		n++
	}
	metrics.AuditOnDemandRemaining.WithLabelValues().Set(float64(max(0, p.od.total-p.od.released)))
	if !p.od.walked {
		return
	}
	if err := p.reader.AuditFinished(ctx, p.od.at); err != nil {
		logging.FromContext(ctx).Warn("remediation: the on-demand audit could not record its end; recorded again", "err", err)
		return
	}
	logging.FromContext(ctx).Info("remediation: the on-demand audit released every key; its misses are clustarr_audit_ondemand_misses_total",
		"requestedAt", p.od.at, "keys", p.od.released)
	p.od = onDemand{}
	metrics.AuditOnDemandRemaining.WithLabelValues().Set(0)
}

// markOnDemand notes the page about to be read and stores the walk's
// position onDemandResumeLag pages behind it. A failed store is retried at
// the next page: a restart then replays a little more.
func (p *Pacer) markOnDemand(ctx context.Context) {
	p.od.starts = append(p.od.starts, p.od.after)
	if len(p.od.starts) <= onDemandResumeLag {
		return
	}
	p.od.starts = p.od.starts[len(p.od.starts)-onDemandResumeLag-1:]
	if err := p.reader.AuditMark(ctx, p.od.at, p.od.starts[0]); err != nil {
		logging.FromContext(ctx).Warn("remediation: the on-demand audit could not store its position; stored at the next page", "err", err)
	}
}

// pollAudit starts the on-demand audit a pending request asks for.
func (p *Pacer) pollAudit(ctx context.Context) {
	at, pending, err := p.reader.AuditRequested(ctx)
	if err != nil {
		logging.FromContext(ctx).Warn("remediation: the pacer could not read the on-demand audit request; read again in a minute", "err", err)
		return
	}
	if !pending || at.Equal(p.od.at) {
		return
	}
	// A newer request walks from the first key; the one a restart left
	// half done resumes from its stored position.
	after, err := p.reader.AuditResumeAt(ctx, at)
	if err != nil {
		logging.FromContext(ctx).Warn("remediation: the pacer could not read the on-demand audit's position; read again in a minute", "err", err)
		return
	}
	p.od = onDemand{at: at, after: after, total: p.keys}
	metrics.AuditOnDemandRemaining.WithLabelValues().Set(float64(p.keys))
	logging.FromContext(ctx).Info("remediation: an on-demand audit runs; every key passes at the live rate", "requestedAt", at, "keys", p.keys,
		"resumedAfterKind", after.Kind, "resumedAfterNamespace", after.Namespace, "resumedAfterName", after.Name)
}

// stats reads the key count the rates need and the oldest audit, and the
// on-demand audit's request.
func (p *Pacer) stats(ctx context.Context, now time.Time) {
	p.statsAt = now
	defer p.pollAudit(ctx)
	oldest, keys, err := p.reader.AuditStats(ctx)
	if err != nil {
		logging.FromContext(ctx).Warn("remediation: the pacer could not read its counts; read again in a minute", "err", err)
		return
	}
	p.keys = keys
	age := 0.0
	if !oldest.IsZero() {
		age = now.Sub(oldest).Seconds()
	}
	metrics.AuditOldestSeconds.WithLabelValues().Set(age)
}
