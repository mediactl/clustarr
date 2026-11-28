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

package relay

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/offheap"
)

// packetSize is an MPEG-TS packet's length.
const packetSize = 188

// errSlow ends a viewer that fell a whole buffer behind the upstream: the
// bytes it would read next have been overwritten. The relay logs and counts
// it (Relay.dropped).
var errSlow = errors.New("relay: viewer fell a buffer behind")

// errIdle ends a ReadIdle that waited its idle time with nothing to read.
var errIdle = errors.New("relay: nothing to read")

// ring is one channel's fan-out buffer: the upstream writes, every viewer
// reads at its own cursor, and the writer never waits for a reader. A
// paced ring (setHold) lets viewers read only up to its release point,
// which its pacer moves at real time by the stream's clock.
//
// The buffer is mapped outside the Go heap (pkg/offheap): at 64 MiB a
// channel it was a fifth of the manager's live heap on talos (2026-11-03),
// and under GOGC a fifth of the headroom the collector kept beside it. It
// goes back to the kernel once the ring is closed and its last viewer has
// left (Leave), never at a collector's cycle; a viewer still draining a
// closed ring keeps it mapped. While it streams, only what a viewer may
// still read stays resident (trimLocked): the pages behind the slowest
// viewer and behind where a new one would start are given back as the
// stream moves on (owner, 2026-11-27: "minimize the buffer retained as
// much as possible making it ephemeral outside a failure correction
// timeframe"), so a paced ring holds its hold and a GOP, not its capacity;
// the capacity is the cap a slow first viewer reading the opening backlog
// may fill.
type ring struct {
	mu       sync.Mutex
	buf      []byte // nil once released
	capacity int
	mapped   bool                 // buf is offheap's, not the heap's
	readers  map[*reader]struct{} // between Join and Leave
	written  int64                // total bytes ever written
	// trimmed is how far the buffer's pages have been given back: no
	// byte before it is resident or readable.
	trimmed int64
	align   int64         // where the current upstream connection began
	index   tsIndex       // the current connection's tables and keyframes
	notify  chan struct{} // closed and replaced on every write
	err     error         // set by close
	// lastPTS is the latest video presentation time any connection has
	// delivered (-1 for none), what a reopened connection catches up to.
	lastPTS int64
	// catch is set while a reopened connection's bytes are being dropped
	// until they pass lastPTS (catchUp); onSplice is told how that ended.
	catch    *catchUp
	onSplice func(dropped int64, aligned bool)
	// onSyncLost is told when the current connection loses MPEG-TS sync,
	// with how far into the connection; onResume when a stream that ran
	// dry with a viewer reading holds a cushion again, with how long it
	// was dry. Both are called with r.mu held: they must not call the ring.
	onSyncLost func(at int64)
	onResume   func(dry time.Duration)
	// pace moves the release point, how far viewers may read; keys are
	// the keyframes still in the buffer, oldest first, across
	// connections, where a viewer may start behind the release point.
	pace  pacer
	keys  []keyMark
	now   func() time.Time
	onDry func()
	// mediaAt is when the current connection last delivered a PCR, stored
	// or caught up; zero until a stream has shown one (mediaSilence).
	mediaAt time.Time
}

// maxKeys bounds a ring's keyframe history: a GOP of half a second keeps
// two minutes, more than any hold.
const maxKeys = 256

// trimChunk is the least a trim gives back, so a stream makes about one
// madvise call a second, not one a write.
const trimChunk = 1 << 20

// reader is one viewer's place in a ring, from its Join to its Leave.
type reader struct {
	pos int64 // the next byte it reads
}

// catchUp drops a reopened upstream connection's bytes until a keyframe
// later than the previous connection's last video time, so a viewer
// reading across the reopen sees a forward gap, never time stepping back.
// A provider opens every connection with its own burst of backlog
// (iptv.example: about a minute, 34 MB, in 2-3 s), and spliced in as it came
// the burst's earlier timestamps reached PMS's recorder and cluster-plex's
// conversion, whose TS muxer refused the step ("non monotonically
// increasing dts", talos 2026-11-05 05:00Z) and ended the session as
// "Recording failed". A connection that shows no TS tables within
// catchUpProbe bytes is passed through as it came; one that shows no
// eligible keyframe within the ring's capacity is passed through from its
// next keyframe.
type catchUp struct {
	index   tsIndex
	pkt     [packetSize]byte
	filled  int
	dropped int64
	lastPTS int64
	budget  int64
	lapsed  bool // the budget is spent: the next keyframe splices, eligible or not
}

// catchUpProbe is how far into a reopened connection TS tables must appear
// for it to be caught up at all.
const catchUpProbe = 1 << 20

func newRing(size int) *ring {
	r := &ring{capacity: size, readers: map[*reader]struct{}{}, index: newTSIndex(0), notify: make(chan struct{}), lastPTS: -1, pace: newPacer(0), now: time.Now}
	if buf, err := offheap.Map(size); err == nil {
		r.buf, r.mapped = buf, true
	} else {
		// The heap is the fallback, never a refusal to stream.
		r.buf = make([]byte, size)
	}
	return r
}

// setHold paces the ring: viewers read up to hold behind the newest PCR,
// released at real time (pacer). onDry is told each time the release
// catches up with the upstream while a viewer reads. Set before the first
// write.
func (r *ring) setHold(hold time.Duration, onDry func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pace = newPacer(hold)
	r.onDry = onDry
	r.pace.ranDry = func() {
		if len(r.readers) > 0 && r.onDry != nil {
			r.onDry() // r.mu is held: it must not call the ring
		}
	}
	r.pace.refilled = func(dry time.Duration) {
		if len(r.readers) > 0 && r.onResume != nil {
			r.onResume(dry)
		}
	}
}

// Write appends p, overwriting the oldest bytes, and wakes every reader. A
// released ring takes nothing; a ring catching a reopened connection up
// drops p's packets until the splice (catchUp).
func (r *ring) Write(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.buf == nil {
		return
	}
	if r.catch != nil {
		p = r.catchLocked(p)
		if len(p) == 0 {
			return
		}
	}
	r.appendLocked(p)
}

// appendLocked stores p and wakes the readers; r.mu is held.
func (r *ring) appendLocked(p []byte) {
	synced := !r.index.lost
	r.index.write(p)
	if synced && r.index.lost && r.onSyncLost != nil {
		r.onSyncLost(r.index.lostAt - r.align)
	}
	if r.index.pts >= 0 {
		r.lastPTS = r.index.pts
	}
	if len(r.index.pcrs) > 0 {
		r.mediaAt = r.now()
	}
	for _, m := range r.index.pcrs {
		r.pace.pcr(m.pos, m.base)
	}
	r.keys = append(r.keys, r.index.keys...)
	r.index.pcrs, r.index.keys = r.index.pcrs[:0], r.index.keys[:0]
	size := int64(len(r.buf))
	for len(p) > 0 {
		off := r.written % size
		n := copy(r.buf[off:], p)
		r.written += int64(n)
		p = p[n:]
	}
	gone := 0
	for gone < len(r.keys) && (r.written-r.keys[gone].pos > size || len(r.keys)-gone > maxKeys) {
		gone++
	}
	r.keys = append(r.keys[:0], r.keys[gone:]...)
	if r.index.lost {
		// A connection that lost sync is no place to start.
		for len(r.keys) > 0 && r.keys[len(r.keys)-1].pos >= r.align {
			r.keys = r.keys[:len(r.keys)-1]
		}
	}
	r.advanceLocked(r.now())
	close(r.notify)
	r.notify = make(chan struct{})
}

// advanceLocked moves the release point to now, gives back what no viewer
// can read any more, and returns the release point: all that is written
// once the ring is closed, so its viewers drain at once; never so far back
// that half the ring's bytes are held. r.mu is held.
func (r *ring) advanceLocked(now time.Time) int64 {
	if r.err != nil {
		return r.written
	}
	rel := r.pace.release(now, r.written, r.written-int64(r.capacity)/2)
	r.trimLocked(rel)
	return rel
}

// trimLocked gives the buffer's pages back to the kernel up to the oldest
// byte any viewer may still read: the slowest viewer's next byte, or where
// a viewer joining now would start (startLocked), whichever is earlier.
// Only a mapped buffer whose size is whole pages is trimmed, so stream
// positions and buffer offsets share page boundaries. r.mu is held.
func (r *ring) trimLocked(rel int64) {
	page := int64(os.Getpagesize())
	size := int64(len(r.buf))
	if !r.mapped || size%page != 0 {
		return
	}
	floor, _ := r.startLocked(rel)
	for v := range r.readers {
		floor = min(floor, v.pos)
	}
	floor &^= page - 1
	from := max(r.trimmed, r.written-size)
	if floor-from < trimChunk {
		return
	}
	for from < floor {
		off := from % size
		n := min(floor-from, size-off)
		if err := offheap.Discard(r.buf, int(off), int(n)); err != nil {
			return // kept resident, as before trimming
		}
		from += n
	}
	r.trimmed = floor
}

// catchLocked feeds p to the catch-up and returns what of it is to be
// stored: nothing while the connection is still behind, else the tables
// and the keyframe the splice starts at followed by the rest of p. r.mu is
// held.
func (r *ring) catchLocked(p []byte) []byte {
	c := r.catch
	for len(p) > 0 {
		n := copy(c.pkt[c.filled:], p)
		c.filled += n
		p = p[n:]
		if c.filled < packetSize {
			return nil
		}
		c.filled = 0
		pkt := c.pkt[:]
		key := !c.index.lost && c.index.packet(pkt)
		if len(c.index.pcrs) > 0 {
			r.mediaAt = r.now() // a replay is media too: the connection lives
		}
		c.index.keys, c.index.pcrs = c.index.keys[:0], c.index.pcrs[:0] // nothing dropped is paced
		c.index.pos += packetSize
		switch {
		case key && (c.lapsed || c.index.keyPTS < 0 || ptsAhead(c.index.keyPTS, c.lastPTS)):
			// The splice: the connection's tables, then this keyframe on.
			return r.spliceLocked(bytes.Clone(pkt), p, true)
		case c.index.lost, c.dropped >= catchUpProbe && c.index.pmtPID < 0:
			// Not a TS the index can read: passed through as it came.
			return r.spliceLocked(bytes.Clone(pkt), p, false)
		case c.dropped >= c.budget && !c.lapsed:
			c.lapsed = true
		}
		c.dropped += packetSize
	}
	return nil
}

// spliceLocked ends the catch-up at pkt: what the ring stores next is the
// connection's tables (when it has them), pkt and rest.
func (r *ring) spliceLocked(pkt, rest []byte, aligned bool) []byte {
	c := r.catch
	r.catch = nil
	out := make([]byte, 0, len(c.index.pat)+len(c.index.pmt)+len(pkt)+len(rest))
	out = append(out, c.index.pat...)
	out = append(out, c.index.pmt...)
	out = append(out, pkt...)
	out = append(out, rest...)
	if r.onSplice != nil {
		r.onSplice(c.dropped, aligned)
	}
	return out
}

// Total is the bytes ever written.
func (r *ring) Total() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.written
}

// Realign marks the start of a new upstream connection, which begins a new
// packet wherever the last one was cut off; with a video time delivered
// before, the new connection is caught up to it first (catchUp).
func (r *ring) Realign() {
	r.mu.Lock()
	if !r.mediaAt.IsZero() {
		r.mediaAt = r.now() // the new connection's silence starts now
	}
	r.align = r.written
	r.index = newTSIndex(r.written)
	if r.lastPTS >= 0 && r.buf != nil {
		r.catch = &catchUp{index: newTSIndex(0), lastPTS: r.lastPTS, budget: int64(r.capacity)}
	}
	r.mu.Unlock()
}

// silence is what the current connection sent since its newest PCR, and,
// while it is still being caught up, how far its replay got: whether the
// upstream's own newest media was any later than what the viewers had.
type silence struct {
	quietTally
	catching bool
	dropped  int64 // bytes the catch-up dropped
	// behind is the replay's newest video time behind the last delivered
	// (negative: ahead, short of a keyframe); replayed says the replay
	// showed one.
	behind   time.Duration
	replayed bool
}

// silence reports what the current connection sent since its newest PCR.
func (r *ring) silence() silence {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.catch
	if c == nil {
		return silence{quietTally: r.index.quiet}
	}
	s := silence{quietTally: c.index.quiet, catching: true, dropped: c.dropped}
	if c.index.pts >= 0 {
		d := (c.lastPTS - c.index.pts) & (ptsModulus - 1)
		if d >= ptsModulus/2 {
			d -= ptsModulus
		}
		s.behind, s.replayed = span(d), true
	}
	return s
}

// boundary says whether v's next byte begins a packet of the current
// connection, where a packet the ring never stored may be sent between
// (Relay.ServeWith's padding). A connection's bytes are whole packets from
// align on: its first byte, or its catch-up's tables.
func (r *ring) boundary(v *reader) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return v.pos >= r.align && (v.pos-r.align)%packetSize == 0
}

// mediaSilence is how long the current connection has delivered no PCR,
// and whether the stream has shown any to judge by.
func (r *ring) mediaSilence(now time.Time) (time.Duration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mediaAt.IsZero() {
		return 0, false
	}
	return now.Sub(r.mediaAt), true
}

// connectionStart is how far into a connection a new viewer still starts
// at its first byte (at most half the ring).
const connectionStart = 1 << 20

// Join returns a new viewer's cursor and the bytes to send it first, and
// counts the viewer until its Leave. A viewer starts where a decoder can
// (talos, 2026-10-21: one that started at the newest packet began mid-GOP,
// so PMS discarded everything up to the next keyframe, and the first viewer
// missed the tables and keyframe a provider opens its stream with), and no
// later than the release point, so it shares the cushion the others have
// (pacer: one that started at the newest keyframe would get every gap in
// the upstream as its own):
//   - near the connection's start, at its first byte, so the provider's
//     opening burst is the viewer's whole;
//   - else at the latest keyframe released, after copies of the PAT and
//     PMT before it, when it is no more than half the ring back and not
//     before the current connection -- unless the release point is itself
//     still in an earlier one, as it is for a hold after a reopen;
//   - else at the newest packet boundary released.
func (r *ring) Join() (*reader, []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pos, k := r.startLocked(r.advanceLocked(r.now()))
	v := &reader{pos: pos}
	r.readers[v] = struct{}{}
	if k == nil {
		return v, nil
	}
	return v, append(bytes.Clone(k.pat), k.pmt...)
}

// startLocked is where a viewer joining at the release point rel starts,
// and the keyframe whose tables it is sent first, if it starts at one
// (Join). r.mu is held.
func (r *ring) startLocked(rel int64) (int64, *keyMark) {
	half := int64(r.capacity) / 2
	if r.written-r.align <= min(connectionStart, half) && rel >= r.align {
		return r.align, nil
	}
	floor := r.align
	if rel < r.align {
		floor = 0
	}
	for i := len(r.keys) - 1; i >= 0; i-- {
		k := &r.keys[i]
		if k.pos > rel {
			continue
		}
		if k.pos >= floor && r.written-k.pos <= half {
			return k.pos, &r.keys[i]
		}
		break
	}
	if rel < r.written {
		return rel, nil // a PCR packet's start
	}
	return r.written - (r.written-r.align)%packetSize, nil
}

// Leave ends a viewer's reads. The last viewer of a closed ring releases
// its buffer.
func (r *ring) Leave(v *reader) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.readers, v)
	if len(r.readers) == 0 && r.err != nil {
		r.releaseLocked()
	}
}

// Read copies v's next bytes into p and moves v past them, waiting for a
// write, or for the release point to move, when there are none. It returns
// errSlow when v's bytes are gone, the close error once the ring is closed
// and drained (or released), or ctx's error.
func (r *ring) Read(ctx context.Context, v *reader, p []byte) (int, error) {
	return r.ReadIdle(ctx, v, p, 0)
}

// ReadIdle is Read giving up with errIdle once it has waited idle with
// nothing to read; idle zero waits as Read does.
func (r *ring) ReadIdle(ctx context.Context, v *reader, p []byte, idle time.Duration) (int, error) {
	var idled <-chan time.Time
	if idle > 0 {
		t := time.NewTimer(idle)
		defer t.Stop()
		idled = t.C
	}
	cur := &v.pos
	for {
		r.mu.Lock()
		if r.buf == nil {
			err := r.err
			r.mu.Unlock()
			return 0, err
		}
		size := int64(len(r.buf))
		if r.written-*cur > size || *cur < r.trimmed {
			r.mu.Unlock()
			return 0, errSlow
		}
		now := r.now()
		if avail := r.advanceLocked(now) - *cur; avail > 0 {
			n := int(min(int64(len(p)), avail))
			off := int(*cur % size)
			c := copy(p[:n], r.buf[off:])
			if c < n {
				copy(p[c:n], r.buf)
			}
			*cur += int64(n)
			r.mu.Unlock()
			return n, nil
		}
		if r.err != nil {
			err := r.err
			r.mu.Unlock()
			return 0, err
		}
		wait := r.notify
		due, timed := r.pace.due()
		r.mu.Unlock()
		var (
			tick  <-chan time.Time
			timer *time.Timer
		)
		if timed {
			timer = time.NewTimer(max(due.Sub(now), 0))
			tick = timer.C
		}
		var err error
		select {
		case <-wait:
		case <-tick:
		case <-idled:
			err = errIdle
		case <-ctx.Done():
			err = ctx.Err()
		}
		if timer != nil {
			timer.Stop()
		}
		if err != nil {
			return 0, err
		}
	}
}

// close ends the ring: readers drain what is left, then get err. With no
// viewer reading, the buffer is released at once.
func (r *ring) close(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = err
		close(r.notify)
		r.notify = make(chan struct{})
	}
	if len(r.readers) == 0 {
		r.releaseLocked()
	}
}

// releaseLocked gives the buffer back; r.mu is held, and the ring is closed.
func (r *ring) releaseLocked() {
	if r.buf == nil {
		return
	}
	if r.mapped {
		_ = offheap.Unmap(r.buf)
	}
	r.buf = nil
}

// released says whether the buffer has gone back.
func (r *ring) released() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf == nil
}

// size is the ring's capacity in bytes.
func (r *ring) size() int { return r.capacity }
