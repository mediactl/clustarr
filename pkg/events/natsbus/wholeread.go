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

package natsbus

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// A whole read of a bucket -- a watch that replays the keys a wildcard
// matches, Entries, Keys -- is an ordered push consumer with flow control,
// and nats-server sends each up to its flow-control window ahead of the
// client's reading (JsFlowControlMaxPending, 32 MiB). It buffers at most
// 64 MiB for one client (MAX_PENDING_SIZE) and cuts a client past that as
// a slow consumer, losing every request it had in flight. Two whole reads
// of large buckets at once, to a process too busy to drain them, reach it:
// the manager on talos at each start until 2026-12-08, replaying the
// artwork index (about 52 MiB) while its fill check read every object
// store's index, cut 3-6 s after the lease every time.
//
// So the bus makes one whole read at a time on its connection. The gate is
// held from the consumer's creation until its last initial value has come
// off the wire -- the watch's end-of-initial-values marker reaching the
// pump, which drains nats.go at once whatever the reader's pace, so a
// reader that leaves its replay unread holds no one up -- or until the
// read ends. wholeReadHold bounds the hold: a replay the broker never
// finishes lets the next read through rather than stop every other.

// wholeReadHold is how long one whole read holds the gate at most.
const wholeReadHold = time.Minute

// readGate lets one whole read through at a time.
type readGate struct {
	slot chan struct{}
	hold time.Duration
}

func newReadGate() *readGate {
	return &readGate{slot: make(chan struct{}, 1), hold: wholeReadHold}
}

// enter waits for the gate, or for ctx. release lets the next read
// through; calling it again does nothing. Past the gate's hold the next
// goes through anyway, logged.
func (g *readGate) enter(ctx context.Context, what string) (release func(), err error) {
	select {
	case g.slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err() //nolint:wrapcheck // the caller's own context; the caller names the read
	}
	var once sync.Once
	t := time.AfterFunc(g.hold, func() {
		once.Do(func() {
			logging.FromContext(ctx).WarnContext(ctx, "natsbus: a whole read held the bus's read gate past its bound; the next goes through",
				"read", what, "hold", g.hold.String())
			<-g.slot
		})
	})
	return func() {
		once.Do(func() {
			t.Stop()
			<-g.slot
		})
	}, nil
}

// replaysMany reports whether a watch of pattern under these options is a
// whole read: one that replays the current values of a wildcard's keys. A
// key holds neither '*' nor '>' (events.ValidKVKey), so a pattern without
// one names a single key.
func replaysMany(pattern string, updatesOnly bool) bool {
	return !updatesOnly && strings.ContainsAny(pattern, "*>")
}
