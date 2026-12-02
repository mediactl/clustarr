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

package starttest

import (
	"context"
	"sync"
	"testing"
	"time"
)

// running is a process's Run under one test.
type running struct {
	done chan struct{}
	err  error
}

var (
	runsMu sync.Mutex
	runs   = map[testing.TB][]*running{}
)

// Run runs run -- a binary's Run -- in the background under t until t's
// cleanup, which cancels its context and waits up to 30 s for it to return
// cleanly. A Run that returns before then is a start that failed: every
// wait of t's (WaitFor, WaitForLong, WaitForProbe, WaitUntil, Hold) fails
// at once with its error, where it waited out its deadline before (the
// architect's guard 3 on the ADR-0025 batch's first envtest round: the
// manager stopped 1.35 s after taking its lease, and the test waited 90 s
// for a bundle loader no longer running). Run itself fails t when run
// returns within 100 ms.
func Run(t testing.TB, run func(context.Context) error) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	r := &running{done: make(chan struct{})}
	go func() {
		r.err = run(ctx)
		close(r.done)
	}()
	runsMu.Lock()
	runs[t] = append(runs[t], r)
	runsMu.Unlock()
	t.Cleanup(func() {
		runsMu.Lock()
		delete(runs, t)
		runsMu.Unlock()
		select {
		case <-r.done:
			// It stopped by itself: a wait failed on it, or it stopped
			// after the test's last wait.
			t.Errorf("Run returned while the test ran: %v", r.err)
			stop()
			return
		default:
		}
		stop()
		select {
		case <-r.done:
			if r.err != nil {
				t.Errorf("Run on a clean shutdown: %v", r.err)
			}
		case <-time.After(30 * time.Second):
			t.Error("Run did not return within 30s of its context ending")
		}
	})
	select {
	case <-r.done:
		t.Fatalf("Run returned before serving probes: %v", r.err)
	case <-time.After(100 * time.Millisecond):
	}
}

// stopped fails t at once when a Run of t's has returned, naming what t
// was waiting for.
func stopped(t testing.TB, what string) {
	t.Helper()
	runsMu.Lock()
	rs := runs[t]
	runsMu.Unlock()
	for _, r := range rs {
		select {
		case <-r.done:
			t.Fatalf("Run returned while the test waited for %s: %v", what, r.err)
		default:
		}
	}
}

// Hold waits d, failing t at once if a Run of t's returns meanwhile.
func Hold(t testing.TB, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		stopped(t, "a hold of "+d.String())
		time.Sleep(min(time.Until(deadline), 200*time.Millisecond))
	}
	stopped(t, "a hold of "+d.String())
}
