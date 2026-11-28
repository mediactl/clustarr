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

import "sync"

// The loop's end (the resumable-reconcile design §9, "the last write").
// What a pass tells the progress writer as it ends -- its due time, a key
// owed a retry -- must be in the store before the manager gives up the
// lease, or the next start misses it. The manager ends its runnables
// together, so the writer cannot tell from its own context that the passes
// are over: it asks the loop. Stop refuses every pass from then on and
// says when the last one running has ended.

// passGate counts the passes running, so the loop can say when it has
// stopped.
type passGate struct {
	mu      sync.Mutex
	running int
	// stopped is set by stop and closed once no pass runs.
	stopped chan struct{}
}

// enter begins a pass, unless the loop is stopping.
func (g *passGate) enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped != nil {
		return false
	}
	g.running++
	return true
}

// leave ends a pass enter began.
func (g *passGate) leave() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running--; g.running == 0 && g.stopped != nil {
		close(g.stopped)
	}
}

func (g *passGate) stop() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped == nil {
		g.stopped = make(chan struct{})
		if g.running == 0 {
			close(g.stopped)
		}
	}
	return g.stopped
}

// Stop ends the loop's passes: none begins from now on, and the channel it
// returns is closed once none is running. A key whose pass it refuses
// keeps what it held -- its floor, its owed row -- so the next start wakes
// it. It is for the manager's stop, where the passes' context has ended
// and a pass begun could write nothing; it does not stop the controller.
func (r *Reconciler) Stop() <-chan struct{} { return r.passes.stop() }
