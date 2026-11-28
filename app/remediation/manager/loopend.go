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

package manager

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// LoopEndWait is how long the loop's writers wait for its passes to end
// before their last write. The manager waits GracefulShutdownTimeout (60 s)
// for its runnables before it releases the lease: this leaves the lease
// read and the writes themselves their time inside it.
const LoopEndWait = 40 * time.Second

// LoopEndLeaseMargin is how much longer the lease must be this process's
// for the last write to be made: the write's own bound and a little more.
const LoopEndLeaseMargin = 15 * time.Second

// LoopEnd decides the last write of the loop's writers -- its progress, the
// apply memory, the child fan-out memo -- as the manager stops (the
// resumable-reconcile design §9, "the last write"). Each writer is a
// runnable under the lease, and the manager waits for those before it
// releases the lease, so a writer that waits here for the loop's passes to
// end makes its last write after the last pass and while this process
// still leads. Written after the lease was released, a progress row could
// replace the one the next leader had written since.
//
// The write is made only when the stop was asked for and the lease is
// still held. A manager that lost its lease, or is stopping because a
// runnable failed, writes nothing more: that is a crash to the next start,
// which finds the records behind, never ahead.
type LoopEnd struct {
	// Process is the context the manager was started with. It has ended
	// when the stop was asked for; a manager that stops with it still
	// running lost its lease or one of its runnables.
	Process context.Context
	// Leads, when set, says whether this process still holds the lease
	// (k8s.HoldsLease). Nil is a manager that elects no leader.
	Leads func(context.Context) bool
	// Wait is LoopEndWait when zero.
	Wait time.Duration

	loop atomic.Pointer[Stopper]
	once sync.Once
	ok   bool
}

// Stopper is the loop as LoopEnd needs it: remediation.Reconciler.Stop.
type Stopper interface {
	Stop() <-chan struct{}
}

// Loop names the loop whose passes the writers wait for.
func (e *LoopEnd) Loop(l Stopper) { e.loop.Store(&l) }

// HasLoop reports that Loop was called: the writers have passes to wait
// for.
func (e *LoopEnd) HasLoop() bool { return e.loop.Load() != nil }

// LastWrite is a writer's LastWrite: it returns once the loop's passes
// have ended, or Wait has gone by, and says whether the last write is this
// process's to make. Every writer gets the one answer.
func (e *LoopEnd) LastWrite() bool {
	e.once.Do(func() { e.ok = e.decide() })
	return e.ok
}

func (e *LoopEnd) decide() bool {
	ctx := logging.Subsystem(context.WithoutCancel(e.Process), "remediation")
	log := logging.FromContext(ctx)
	if e.Process.Err() == nil {
		log.Warn("the manager is stopping without being asked to: it lost its lease or a runnable failed, and what the loop recorded last is not written")
		return false
	}
	wait := e.Wait
	if wait <= 0 {
		wait = LoopEndWait
	}
	if l := e.loop.Load(); l != nil {
		began := time.Now()
		select {
		case <-(*l).Stop():
			log.Info("the loop's passes have ended; its writers make their last write", "waited", time.Since(began).Round(time.Millisecond).String())
		case <-time.After(wait):
			log.Warn("the loop's passes had not ended when its writers made their last write: what those passes record is not written, and the next start passes them again", "waited", wait.String())
		}
	}
	if e.Leads != nil && !e.Leads(ctx) {
		log.Warn("this manager no longer holds its lease as it stops: what the loop recorded last is not written")
		return false
	}
	return true
}
