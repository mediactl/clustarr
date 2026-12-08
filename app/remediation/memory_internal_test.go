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
	"fmt"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func retainedHeap() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// TestFanOutKeepsOrderAndFreesItsBacklog: the fan-out releases the keys in
// the order named whatever the chunk (the head moves and the slice is
// compacted), holds nothing once drained, and a 30,000-key backlog leaves
// nothing behind (before: the held set's buckets stayed, about 3 MB).
func TestFanOutKeepsOrderAndFreesItsBacklog(t *testing.T) {
	const n = 30000
	keys := make([]Key, n)
	for i := range keys {
		keys[i] = Key{Kind: KindMediaFile, Namespace: "media", Name: fmt.Sprintf("the-sopranos-1999-s01e01-%05d", i)}
	}
	for _, chunk := range []int{1, 7, fanOutRate, 1000} {
		q := &addQueue{}
		f := &FanOut{q: q}
		f.Add("S10/QualityProfile", keys[:1000])
		for f.Pending() > 0 {
			f.release(chunk)
		}
		require.Equal(t, keys[:1000], q.added, "chunk %d: in the order named", chunk)
		assert.Nil(t, f.pending)
		assert.Nil(t, f.held)
		f.Add("S10/QualityProfile", keys[:3])
		assert.Equal(t, 3, f.Pending(), "held again after a drain")
	}

	q := &addQueue{}
	f := &FanOut{q: q}
	before := retainedHeap()
	f.Add("S10/QualityProfile", keys)
	for f.Pending() > 0 {
		f.release(fanOutRate)
	}
	after := retainedHeap()
	runtime.KeepAlive(f)
	retained := int64(after) - int64(before)
	// q.added holds the released keys' headers, which the fan-out does not.
	var k Key
	queued := int64(n) * int64(reflect.TypeOf(k).Size()) * 2 // append's slack
	t.Logf("a drained fan-out of %d keys: heap grew %d bytes, its queue's slice up to %d", n, retained, queued)
	assert.Less(t, retained-queued, int64(256<<10))
}

// TestThePacerForgetsAuditsThatNoLongerCount: an audit account older than
// half a period counts as none (stuckAudit starts again), so a tick drops
// it; a young one stays.
func TestThePacerForgetsAuditsThatNoLongerCount(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	p := NewPacer(&lanes{n: 72000}, 0, nil)
	q := &addQueue{}
	old := Key{Kind: KindEpisode, Namespace: "media", Name: "old"}
	young := Key{Kind: KindEpisode, Namespace: "media", Name: "young"}
	p.audits[old] = auditRelease{n: 1, last: t0.Add(-p.period)}
	p.audits[young] = auditRelease{n: 1, last: t0.Add(-time.Minute)}
	p.now = func() time.Time { return t0 }
	p.tick(t.Context(), q)
	assert.NotContains(t, p.audits, old)
	assert.Contains(t, p.audits, young)
}

// TestADrainedPacerBufferIsFreed: a buffer the pacer drained holds no
// backing array.
func TestADrainedPacerBufferIsFreed(t *testing.T) {
	p := NewPacer(&lanes{n: 10, behind: 10}, 0, nil)
	p.versionBuf = []Key{{Kind: KindEpisode, Namespace: "media", Name: "a"}}
	p.versionDone = true
	_, ok := p.nextVersion(t.Context())
	require.True(t, ok)
	assert.Nil(t, p.versionBuf)
	p.auditBuf = []Key{{Kind: KindEpisode, Namespace: "media", Name: "a"}}
	_, ok = p.nextAudit(t.Context())
	require.True(t, ok)
	assert.Nil(t, p.auditBuf)
}

// TestEffectFailuresAreLazy: the map exists only while a failure is
// remembered.
func TestEffectFailuresAreLazy(t *testing.T) {
	var s keyState
	assert.Nil(t, s.effectFailures)
	s.setEffectFailure("transcode", outcome{})
	assert.Nil(t, s.effectFailures, "a success remembers nothing")
	s.setEffectFailure("transcode", outcome{reason: failError})
	assert.Len(t, s.effectFailures, 1)
	s.setEffectFailure("transcode", outcome{})
	assert.Nil(t, s.effectFailures, "nil again when emptied")
}
