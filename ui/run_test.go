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

package ui_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
)

// freeAddr reserves an ephemeral TCP port and immediately releases it, so
// Run can be given a real address the test can dial. There is a small window
// between the Close below and Run's own Listen where another process could
// take the port; that is the standard, widely used way to hand a test server
// a free port without changing Run's signature to expose its listener.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

// TestRunEndsAnOpenSSEStreamOnContextCancel is the regression test for the
// bug the review found: without http.Server.BaseContext tied to Run's own
// ctx, a request's context is only ever cancelled by the client disconnecting,
// so Shutdown (which waits for active connections to finish rather than
// interrupting them) would burn the entire shutdownGrace on any client that
// still has an SSE stream open, and the handler goroutine would outlive
// Run's return. With BaseContext wired to ctx, cancelling ctx cancels every
// in-flight request's context immediately (context.WithCancel propagates a
// parent's cancellation to every context derived from it), so the SSE
// handler's `case <-ctx.Done(): return` fires right away, the connection goes
// idle, and Shutdown returns almost immediately.
//
// It also holds a connection that has sent nothing to the same standard
// (2026-11-10): net/http's Shutdown counts a StateNew connection as active
// until it is 5 s old (Go issue 22682), the whole of Run's grace, so a
// browser's preconnect -- or, as the test found under load, the Go
// client's spare dial for the stream request, left in its pool unused --
// had Run burn the grace and return its deadline error though the stream's
// handler had returned at once; Run now closes silent connections at the
// cancel (silentConns), and the test opens one on purpose.
//
// Either regression is read off Run's error, not its time: Shutdown
// returns its context's deadline error once it has burned the grace, and
// Run passes it up. The waits are bounded only so a hang fails here rather
// than at the test binary's deadline, and generously, since net/http's
// Shutdown polls for the connections to go idle at up to 500 ms a poll and
// under load (-race beside a compile) every goroutine waits its turn.
func TestRunEndsAnOpenSSEStreamOnContextCancel(t *testing.T) {
	addr := freeAddr(t)
	// A scan with one unmatched file, so the stream has a frame to send.
	scan := unmatchedScan("media", "scan", "movies", catalogv1.UnmatchedFile{Path: "Unknown (2019)/file.mkv", Reason: "no_match"})
	data := withData(t, ui.Options{Namespace: "media"}, libraryClient(t, scan), "media")

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()

	runErr := make(chan error, 1)
	go func() {
		runErr <- ui.Run(runCtx, ui.Options{BindAddress: addr, AuthMode: ui.AuthModeAnonymous, Data: data.Data, Actions: data.Actions, Namespace: "media"})
	}()

	// shutdownGrace is ui's: what Shutdown is given for the open stream.
	const shutdownGrace = 5 * time.Second
	// hangBound is how long a wait is given before it reads as a hang,
	// well past the grace a wired-up Run never reaches.
	const hangBound = 3 * shutdownGrace

	// Wait for the listener to come up.
	require.Eventually(t, func() bool {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, hangBound, 10*time.Millisecond, "server never came up on %s", addr)

	// Open the SSE stream and keep draining it in the background so we can
	// tell when the server closes it from its side.
	streamReq, err := http.NewRequest(http.MethodGet, "http://"+addr+"/events/unmatched", nil)
	require.NoError(t, err)
	streamResp, err := http.DefaultClient.Do(streamReq)
	require.NoError(t, err)
	defer func() { _ = streamResp.Body.Close() }()
	require.Equal(t, http.StatusOK, streamResp.StatusCode)

	streamEnded := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, streamResp.Body)
		close(streamEnded)
	}()

	// A connection that never speaks, as a browser's preconnect: open at
	// the cancel, it is Run's to close, not net/http's to wait 5 s for.
	silent, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer func() { _ = silent.Close() }()

	// Give the client a moment to actually be attached to the stream before
	// cancelling, so the test exercises "shutdown with a client connected"
	// rather than racing the connection's own setup.
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	cancelRun()

	select {
	case err := <-runErr:
		require.NoError(t, err, "Shutdown burned its grace: the stream's context was not cancelled (BaseContext) or the silent connection was waited for (silentConns)")
	case <-time.After(hangBound):
		t.Fatal("ui.Run did not return within " + hangBound.String() + " of context cancellation")
	}
	t.Logf("ui.Run returned %s after the cancel", time.Since(start))

	select {
	case <-streamEnded:
	case <-time.After(hangBound):
		t.Fatal("SSE stream was not closed by the server after shutdown")
	}
	// The silent connection was closed by the server's side.
	require.NoError(t, silent.SetReadDeadline(time.Now().Add(hangBound)))
	_, err = silent.Read(make([]byte, 1))
	require.Error(t, err, "the silent connection outlived the shutdown")
	require.False(t, errors.Is(err, os.ErrDeadlineExceeded), "the silent connection was never closed")
}
