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
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// lanes is a PacerReader over a library of n keys: behind are behind their
// kind's version until passed; the audit visits them oldest audit first,
// and every pass (any lane: both stamp audited_at) moves its key to the
// back, as the store's flush does.
type lanes struct {
	n      int
	behind int
	passed map[Key]bool
	// visited is how many keys were passed: the audit order starts there.
	visited int
	// requested and finished are the on-demand audit's request and the
	// last request recorded as run (C9); mark is its stored position.
	requested, finished time.Time
	mark                Key
	// containers of the keys, from containersAt on, are Artists.
	containersAt, containers int
}

func (l *lanes) key(i int) Key {
	kind := KindEpisode
	if i >= l.containersAt && i < l.containersAt+l.containers {
		kind = KindArtist
	}
	return Key{Kind: kind, Namespace: "media", Name: fmt.Sprintf("e%06d", i)}
}

func (l *lanes) VersionBehind(_ context.Context, _ map[KeyKind]string, after Key, limit int) ([]Key, error) {
	var out []Key
	for i := 0; i < l.behind && len(out) < limit; i++ {
		if k := l.key(i); k.Name > after.Name && !l.passed[k] {
			out = append(out, k)
		}
	}
	return out, nil
}

func (l *lanes) AuditNext(_ context.Context, limit int) ([]Key, error) {
	var out []Key
	for i := 0; i < l.n && len(out) < limit; i++ {
		out = append(out, l.key((l.visited+i)%l.n))
	}
	return out, nil
}

func (l *lanes) AuditStats(context.Context) (time.Time, int, error) { return time.Time{}, l.n, nil }

func (l *lanes) AuditRequested(context.Context) (time.Time, bool, error) {
	return l.requested, !l.requested.IsZero() && l.finished.Before(l.requested), nil
}

func (l *lanes) AuditFinished(_ context.Context, at time.Time) error {
	l.finished = at
	return nil
}

func (l *lanes) AuditResumeAt(_ context.Context, at time.Time) (Key, error) {
	if !at.Equal(l.requested) {
		return Key{}, nil
	}
	return l.mark, nil
}

func (l *lanes) AuditMark(_ context.Context, at time.Time, after Key) error {
	if at.Equal(l.requested) {
		l.mark = after
	}
	return nil
}

func (l *lanes) KeysAfter(_ context.Context, after Key, limit int) ([]Key, error) {
	var out []Key
	for i := 0; i < l.n && len(out) < limit; i++ {
		if k := l.key(i); k.Name > after.Name {
			out = append(out, k)
		}
	}
	return out, nil
}

// addQueue counts each Add; a pass of the key follows it at once.
type addQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	added []Key
	lanes *lanes
}

// Len is the keys waiting: none, since each Add's pass follows at once.
func (q *addQueue) Len() int { return 0 }

func (q *addQueue) Add(k Key) {
	q.added = append(q.added, k)
	if q.lanes != nil {
		if q.lanes.passed == nil {
			q.lanes.passed = map[Key]bool{}
		}
		q.lanes.passed[k] = true
		q.lanes.visited++
	}
}

// run ticks p once a simulated second for d and answers each lane's
// releases, counted by clustarr_pacer_passes_total, and the most one second
// released.
func run(t *testing.T, p *Pacer, q *addQueue, start time.Time, d time.Duration) (version, audit float64, peak int) {
	t.Helper()
	v0 := counterValue(t, metrics.PacerPassesTotal.WithLabelValues(laneVersion))
	a0 := counterValue(t, metrics.PacerPassesTotal.WithLabelValues(laneAudit))
	for s := range int(d / time.Second) {
		now := start.Add(time.Duration(s) * time.Second)
		p.now = func() time.Time { return now }
		before := len(q.added)
		p.tick(context.Background(), q)
		peak = max(peak, len(q.added)-before)
	}
	return counterValue(t, metrics.PacerPassesTotal.WithLabelValues(laneVersion)) - v0,
		counterValue(t, metrics.PacerPassesTotal.WithLabelValues(laneAudit)) - a0, peak
}

// TestTheAuditRateFollowsItsPeriod (C3, A1-14): at 72,000 keys the audit
// lane runs keys per period -- 0.83/s at 24 h, 0.42/s at 48 h -- the
// version lane 0.83/s whatever the period, and the two together never
// more than a key a second, the version lane first.
func TestTheAuditRateFollowsItsPeriod(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	hour := time.Hour
	for _, tc := range []struct {
		period         time.Duration
		behind         int
		version, audit float64 // keys an hour
	}{
		{period: 24 * hour, behind: 0, version: 0, audit: 3000},
		{period: 48 * hour, behind: 0, version: 0, audit: 1500},
		{period: 24 * hour, behind: 72000, version: 3000, audit: 600},
		{period: 48 * hour, behind: 72000, version: 3000, audit: 600},
	} {
		t.Run(fmt.Sprintf("%s-%d-behind", tc.period, tc.behind), func(t *testing.T) {
			l := &lanes{n: 72000, behind: tc.behind}
			p := NewPacer(l, tc.period, nil)
			version, audit, peak := run(t, p, &addQueue{lanes: l}, t0, hour)
			assert.InDelta(t, tc.version, version, 5, "the version lane's keys an hour")
			assert.InDelta(t, tc.audit, audit, 5, "the audit lane's keys an hour")
			assert.LessOrEqual(t, peak, 1, "never more than a key a second")
		})
	}
}

// TestThePacerStartsAtItsRate (C3, A1-13): a start with 72,000 keys behind
// the version passes at most a key a second from its first second -- no
// burst for the time no manager ran -- and the first key only once the
// lane's credit reaches one.
func TestThePacerStartsAtItsRate(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	p := NewPacer(&lanes{n: 72000, behind: 72000}, 0, nil)
	q := &addQueue{}
	_, _, peak := run(t, p, q, t0, time.Second)
	assert.Empty(t, q.added, "nothing in the first second: the credit starts at zero")
	_, _, peak = run(t, p, q, t0.Add(time.Second), 10*time.Second)
	assert.LessOrEqual(t, peak, 1)
	assert.InDelta(t, 9, len(q.added), 1, "0.83 keys a second plus the audit's share, at most one a second")
}

// TestThePacerYieldsToTheFanOut (C3, A1-13): while the fan-out holds keys
// the pacer releases none and earns no credit; the fan-out releases 25 a
// second in the order named.
func TestThePacerYieldsToTheFanOut(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	fq := &addQueue{}
	f := &FanOut{q: fq}
	var keys []Key
	for i := range 60 {
		keys = append(keys, Key{Kind: KindMediaFile, Namespace: "media", Name: fmt.Sprintf("f%02d", i)})
	}
	f.Add("S10'/QualityProfile", keys)
	p := NewPacer(&lanes{n: 72000, behind: 72000}, 0, f)
	pq := &addQueue{}

	run(t, p, pq, t0, 10*time.Second)
	assert.Empty(t, pq.added, "the pacer yields while the fan-out holds keys")
	f.release(fanOutRate)
	assert.Equal(t, keys[:25], fq.added, "25 a second, in the order named")
	f.release(fanOutRate)
	f.release(fanOutRate)
	require.Zero(t, f.Pending())
	_, _, peak := run(t, p, pq, t0.Add(10*time.Second), 3*time.Second)
	assert.LessOrEqual(t, peak, 1)
	assert.LessOrEqual(t, len(pq.added), 2, "no credit was earned while it yielded")
}

func counterValue(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

// TestTwoEventsNamingOneKeyReleaseItOnce (the architect, on C3): the
// fan-out holds a set -- a key two events name is released once, at the
// place the first gave it.
func TestTwoEventsNamingOneKeyReleaseItOnce(t *testing.T) {
	q := &addQueue{}
	f := &FanOut{q: q}
	k := func(n string) Key { return Key{Kind: KindMediaFile, Namespace: "media", Name: n} }
	f.Add("S10'/QualityProfile", []Key{k("a"), k("b")})
	f.Add("S13/SubtitleProfile", []Key{k("b"), k("c")})
	assert.Equal(t, 3, f.Pending())
	f.release(fanOutRate)
	assert.Equal(t, []Key{k("a"), k("b"), k("c")}, q.added)
	f.Add("S13/SubtitleProfile", []Key{k("b")})
	assert.Equal(t, 1, f.Pending(), "a key released is held again when an event names it again")
}

// stuckLanes always answers one key first in the audit order: its pass
// never stamps audited_at.
type stuckLanes struct{ lanes }

func (s *stuckLanes) AuditNext(context.Context, int) ([]Key, error) {
	return []Key{{Kind: KindEpisode, Namespace: "media", Name: "stuck"}}, nil
}

// TestAKeyThatKeepsFailingIsLeftAPeriod (the architect, on C3): a key
// whose pass never stamps audited_at stays first in the audit order; the
// lane releases it three times within half a period, then leaves it alone
// for the rest of the period (its retries are the error path's), counted in
// clustarr_audit_stuck_keys.
func TestAKeyThatKeepsFailingIsLeftAPeriod(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	p := NewPacer(&stuckLanes{lanes{n: 72000}}, 0, nil)
	q := &addQueue{}
	run(t, p, q, t0, 2*time.Hour)
	assert.Len(t, q.added, pacerStuckAfter, "released three times, then left")
	assert.Equal(t, 1.0, gaugeValue(t, metrics.AuditStuckKeys.WithLabelValues()))
	run(t, p, q, t0.Add(2*time.Hour), 20*time.Hour)
	assert.Len(t, q.added, pacerStuckAfter, "not again within the period")
}

// TestAnOnDemandAuditPassesEveryKeyFirst (C9): a request (`manager library
// audit`), read at the pacer's next minute, releases every passed key once,
// in key order, 25 a second, tagged the on-demand lane, while the version
// and audit lanes wait; the remaining gauge counts down to 0, the request
// is recorded as run, and the other lanes resume. The same request is
// never run twice.
func TestAnOnDemandAuditPassesEveryKeyFirst(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	l := &lanes{n: 1000, behind: 1000}
	p := NewPacer(l, 0, nil)
	q := &addQueue{}
	od0 := counterValue(t, metrics.PacerPassesTotal.WithLabelValues(laneOnDemand))
	run(t, p, q, t0, 30*time.Second) // the pacer's minute reads its stats at t0

	l.requested = t0.Add(30 * time.Second)
	run(t, p, q, t0.Add(30*time.Second), 30*time.Second)
	assert.Zero(t, counterValue(t, metrics.PacerPassesTotal.WithLabelValues(laneOnDemand))-od0, "the request is read at the pacer's next minute")
	before := len(q.added)
	version, audit, peak := run(t, p, q, t0.Add(60*time.Second), 40*time.Second)
	assert.Equal(t, 1000.0, counterValue(t, metrics.PacerPassesTotal.WithLabelValues(laneOnDemand))-od0, "every key once")
	assert.Equal(t, onDemandRate, peak, "25 a second")
	assert.Zero(t, version+audit, "the other lanes wait")
	require.Len(t, q.added[before:], 1000)
	for i, k := range q.added[before:] {
		require.Equal(t, l.key(i), k, "in key order")
	}
	assert.Zero(t, gaugeValue(t, metrics.AuditOnDemandRemaining.WithLabelValues()), "every key released")

	// The walk's end is found at the next tick: the request is recorded as
	// run, and never run again.
	run(t, p, q, t0.Add(100*time.Second), 200*time.Second)
	assert.Equal(t, l.requested, l.finished, "the request is recorded as run")
	assert.Equal(t, 1000.0, counterValue(t, metrics.PacerPassesTotal.WithLabelValues(laneOnDemand))-od0, "a request run is not run again")

	// Every key passed: the audit lane resumes once they leave its recent
	// window, at its own rate.
	version, audit, peak = run(t, p, q, t0.Add(700*time.Second), 600*time.Second)
	assert.Positive(t, version+audit, "the other lanes resume")
	assert.LessOrEqual(t, peak, 1, "at their own rate")
}

// TestAnOnDemandAuditPassesContainersAtTheirProvidersRate (the architect,
// 2026-12-02): an audit pass of a container asks its provider for the
// listing of its children, and at the lane's 25 keys a second rev 345's
// audit sent 387 Artists into MusicBrainz's one request a second in about
// 15 s; 32 were throttled. The lane releases container keys -- a Series, a
// Comic, an Artist, an Author -- one a second at most, still in key order
// and every key once, and the keys around them at its own rate.
func TestAnOnDemandAuditPassesContainersAtTheirProvidersRate(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	l := &lanes{n: 100, containersAt: 30, containers: 10, requested: t0}
	p := NewPacer(l, 0, nil)
	q := &addQueue{}
	var perTick []int
	for s := 0; len(q.added) < l.n; s++ {
		require.Less(t, s, 60, "the walk ends")
		now := t0.Add(time.Duration(s) * time.Second)
		p.now = func() time.Time { return now }
		before := len(q.added)
		p.tick(context.Background(), q)
		containers := 0
		for _, k := range q.added[before:] {
			if k.Kind.Container() {
				containers++
			}
		}
		assert.LessOrEqual(t, containers, onDemandContainerRate, "second %d", s)
		perTick = append(perTick, len(q.added)-before)
	}
	for i, k := range q.added {
		require.Equal(t, l.key(i), k, "in key order, every key once")
	}
	// 25, then five and the first Artist, an Artist a second for eight,
	// the last with 24 of what follows, and the rest.
	assert.Equal(t, []int{25, 6, 1, 1, 1, 1, 1, 1, 1, 1, 25, 25, 11}, perTick)
}

// TestOnDemandKeysWaitBehindEvents (C9; the architect): the on-demand lane
// adds its keys below every other priority, so an event added during a
// walk is passed before the next on-demand key, and it pauses while the
// queue is deep.
func TestOnDemandKeysWaitBehindEvents(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	l := &lanes{n: 1000, requested: t0}
	p := NewPacer(l, 0, nil)
	q := priorityqueue.New[Key]("ondemand-test")
	t.Cleanup(q.ShutDown)
	p.now = func() time.Time { return t0 }
	p.tick(t.Context(), q) // reads the request and releases the walk's first second
	require.Equal(t, onDemandRate, q.Len())

	event := Key{Kind: KindMediaFile, Namespace: "media", Name: "changed"}
	q.Add(event)
	got, _ := q.Get()
	assert.Equal(t, event, got, "the event, added after them, is passed first")
	q.Done(got)

	for i := range onDemandQueueMax + 1 {
		q.Add(Key{Kind: KindEpisode, Namespace: "media", Name: fmt.Sprintf("busy%04d", i)})
	}
	before := q.Len()
	p.now = func() time.Time { return t0.Add(time.Second) }
	p.tick(t.Context(), q)
	assert.Equal(t, before, q.Len(), "the walk pauses while the queue is deep")
}

// TestAnOnDemandWalkResumesAfterARestart (C9; the architect): the walk's
// position is stored a few pages behind it, so a manager that dies halfway
// resumes there -- replaying at most those pages -- and does not pass every
// key twice.
func TestAnOnDemandWalkResumesAfterARestart(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	l := &lanes{n: 1000, requested: t0}
	q := &addQueue{}
	run(t, NewPacer(l, 0, nil), q, t0, 20*time.Second) // 500 keys, then the manager dies
	require.Len(t, q.added, 500)
	require.NotZero(t, l.mark, "the walk's position was stored")
	assert.Less(t, l.mark.Name, q.added[len(q.added)-1].Name, "behind the walk")

	again := &addQueue{}
	run(t, NewPacer(l, 0, nil), again, t0.Add(30*time.Second), 60*time.Second)
	assert.Equal(t, l.requested, l.finished, "the walk finished")
	// The position is the start of the page onDemandResumeLag pages before
	// the one the walk was in: those pages and the current one's released
	// part are passed twice, never the whole walk.
	assert.LessOrEqual(t, len(again.added), 500+(onDemandResumeLag+1)*pacerPage, "it resumed: at most the lagging pages are passed twice")
	seen := map[Key]bool{}
	for _, k := range append(q.added, again.added...) {
		seen[k] = true
	}
	assert.Len(t, seen, 1000, "every key passed")
}
