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

package manager_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
)

type stoppingLoop struct {
	asked chan struct{}
	ended chan struct{}
}

func (l *stoppingLoop) Stop() <-chan struct{} {
	select {
	case l.asked <- struct{}{}:
	default:
	}
	return l.ended
}

// The loop's writers make their last write once the loop's passes have
// ended, and only in a manager that was asked to stop and still leads.
func TestTheLastWriteIsMadeAfterThePassesAndOnlyByALeader(t *testing.T) {
	answer := func(e *remediationmanager.LoopEnd) <-chan bool {
		out := make(chan bool, 1)
		go func() { out <- e.LastWrite() }()
		return out
	}
	stoppedProcess := func() context.Context {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		return ctx
	}
	newLoop := func() *stoppingLoop {
		return &stoppingLoop{asked: make(chan struct{}, 1), ended: make(chan struct{})}
	}

	t.Run("it waits for the passes to end", func(t *testing.T) {
		loop := newLoop()
		e := &remediationmanager.LoopEnd{Process: stoppedProcess(), Leads: func(context.Context) bool { return true }}
		e.Loop(loop)
		got := answer(e)
		select {
		case <-loop.asked:
		case <-time.After(5 * time.Second):
			t.Fatal("the loop was never told to stop")
		}
		select {
		case <-got:
			t.Fatal("the last write was allowed while a pass still ran")
		case <-time.After(100 * time.Millisecond):
		}
		close(loop.ended)
		assert.True(t, <-got)
		assert.True(t, e.LastWrite(), "every writer gets the one answer")
	})

	t.Run("the lease is read after the passes have ended, not before", func(t *testing.T) {
		loop := newLoop()
		read := make(chan struct{}, 1)
		e := &remediationmanager.LoopEnd{Process: stoppedProcess(), Leads: func(context.Context) bool {
			read <- struct{}{}
			return false
		}}
		e.Loop(loop)
		got := answer(e)
		select {
		case <-read:
			t.Fatal("the lease was read while a pass still ran: it can be lost before the write")
		case <-time.After(100 * time.Millisecond):
		}
		close(loop.ended)
		assert.False(t, <-got, "a manager that no longer holds its lease made its last write")
		require.Len(t, read, 1)
	})

	t.Run("a manager stopping without being asked writes nothing, and waits for nothing", func(t *testing.T) {
		// Its lease lost, or a runnable failed: the process's own context
		// still runs.
		loop := newLoop()
		e := &remediationmanager.LoopEnd{Process: t.Context(), Leads: func(context.Context) bool {
			t.Error("the lease was read by a manager that was not asked to stop")
			return true
		}}
		e.Loop(loop)
		select {
		case ok := <-answer(e):
			assert.False(t, ok)
		case <-time.After(5 * time.Second):
			t.Fatal("a manager that lost its lease waited for its passes")
		}
		assert.Empty(t, loop.asked)
	})

	t.Run("passes that do not end are not waited for past the bound", func(t *testing.T) {
		loop := newLoop()
		e := &remediationmanager.LoopEnd{Process: stoppedProcess(), Wait: 50 * time.Millisecond}
		e.Loop(loop)
		select {
		case ok := <-answer(e):
			assert.True(t, ok, "a manager that elects no leader, asked to stop")
		case <-time.After(5 * time.Second):
			t.Fatal("the last write waited past its bound")
		}
	})

	t.Run("a manager with no loop", func(t *testing.T) {
		e := &remediationmanager.LoopEnd{Process: stoppedProcess()}
		assert.True(t, e.LastWrite())
	})
}
