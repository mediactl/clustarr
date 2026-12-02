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
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/workqueue"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// dueRows is a DueReader over keys and their due times; a key's pass is
// its removal (its next due flushed beyond the window).
type dueRows struct {
	mu   sync.Mutex
	dues map[Key]time.Time
}

func (d *dueRows) DueAt(_ context.Context, until time.Time, limit int) ([]Key, []time.Time, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var keys []Key
	for k, at := range d.dues {
		if !at.After(until) {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if !d.dues[keys[i]].Equal(d.dues[keys[j]]) {
			return d.dues[keys[i]].Before(d.dues[keys[j]])
		}
		return keys[i].Name < keys[j].Name
	})
	if len(keys) > limit {
		keys = keys[:limit]
	}
	times := make([]time.Time, len(keys))
	for i, k := range keys {
		times[i] = d.dues[k]
	}
	return keys, times, nil
}

func (d *dueRows) pass(keys ...Key) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, k := range keys {
		delete(d.dues, k)
	}
}

// dueQueue records each AddAfter, in order.
type dueQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	adds []dueAdd
}

type dueAdd struct {
	key   Key
	after time.Duration
}

func (q *dueQueue) AddAfter(k Key, d time.Duration) { q.adds = append(q.adds, dueAdd{k, d}) }

func (q *dueQueue) take() []dueAdd {
	out := q.adds
	q.adds = nil
	return out
}

func gaugeValue(t *testing.T, g prometheus.Gauge) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, g.Write(&m))
	return m.GetGauge().GetValue()
}

// TestTheLoaderQueuesOnlyTheNextTwoMinutes (C2): a read takes the keys due
// within the window, each added at its due time; a key due later waits for
// the read that reaches it.
func TestTheLoaderQueuesOnlyTheNextTwoMinutes(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	now := t0
	soon, later, far := Key{Kind: KindEpisode, Name: "soon"}, Key{Kind: KindEpisode, Name: "later"}, Key{Kind: KindEpisode, Name: "far"}
	rows := &dueRows{dues: map[Key]time.Time{soon: t0.Add(30 * time.Second), later: t0.Add(90 * time.Second), far: t0.Add(10 * time.Minute)}}
	s := &dueSource{reader: rows, now: func() time.Time { return now }}
	q := &dueQueue{}

	s.tick(context.Background(), q)
	assert.Equal(t, []dueAdd{{soon, 30 * time.Second}, {later, 90 * time.Second}}, q.take(), "only the next two minutes, each at its due time")
	rows.pass(soon, later)

	now = t0.Add(8 * time.Minute)
	s.tick(context.Background(), q)
	assert.Equal(t, []dueAdd{{far, 2 * time.Minute}}, q.take(), "the later key once the window reaches it")
}

// TestOverdueKeysAreReleasedAtTheDueRate (C2, A1-8; Review Focus 6): a
// backlog of overdue keys -- an outage, or many keys given one due time --
// is released at most dueRate a second, in due order, a minute's worth a
// read, and the lag gauge falls as it drains: never one burst.
func TestOverdueKeysAreReleasedAtTheDueRate(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	now := t0
	rows := &dueRows{dues: map[Key]time.Time{}}
	for i := range 3000 {
		rows.dues[Key{Kind: KindAlbum, Namespace: "media", Name: fmt.Sprintf("a%04d", i)}] = t0.Add(-time.Hour + time.Duration(i)*time.Second)
	}
	s := &dueSource{reader: rows, now: func() time.Time { return now }}
	q := &dueQueue{}
	lag := metrics.RemediationDueLagSeconds.WithLabelValues()

	s.tick(context.Background(), q)
	first := q.take()
	require.Len(t, first, dueBatch, "a minute at the due rate")
	for i, a := range first {
		assert.Equal(t, time.Duration(i)*time.Second/dueRate, a.after, "the %d-th overdue key is paced at the due rate", i)
	}
	assert.Equal(t, "a0000", first[0].key.Name, "earliest due first")
	firstLag := gaugeValue(t, lag)
	assert.InDelta(t, time.Hour.Seconds(), firstLag, 1)

	for _, a := range first {
		rows.pass(a.key)
	}
	now = t0.Add(dueEvery)
	s.tick(context.Background(), q)
	second := q.take()
	require.Len(t, second, 1500, "the rest, in the next minute")
	assert.Equal(t, "a1500", second[0].key.Name)
	assert.Less(t, gaugeValue(t, lag), firstLag, "the lag falls as the backlog drains")
}
