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

package library_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestTheStoreKeepsTheConnectionsItOpened is the manager's pool on talos
// (2026-12-08): it allowed 24 connections and kept 4 idle, so every burst
// of remediation writes closed the rest as they were put back -- 85,399 in
// 2.6 hours -- and each new one was a TLS handshake, a password exchange
// and an empty statement cache. A store's pool keeps every connection it
// opened, and names them and the feed's listener so pg_stat_activity
// tells whose they are.
func TestTheStoreKeepsTheConnectionsItOpened(t *testing.T) {
	const conns = 6
	st := librarytest.Start(t).StoreWith(t, library.Options{Name: "clustarr-test", MaxConns: conns})
	ctx := t.Context()

	// A burst: every connection of the pool in use at once.
	held := make([]*sql.Conn, conns)
	pids := map[int]bool{}
	for i := range held {
		c, err := st.DB().Conn(ctx)
		require.NoError(t, err)
		held[i] = c
		var pid int
		var name string
		require.NoError(t, c.QueryRowContext(ctx, `SELECT pg_backend_pid(), application_name FROM pg_stat_activity WHERE pid = pg_backend_pid()`).Scan(&pid, &name))
		require.Equal(t, "clustarr-test", name)
		pids[pid] = true
	}
	for _, c := range held {
		require.NoError(t, c.Close())
	}
	stats := st.DB().Stats()
	require.Equal(t, conns, stats.Idle, "every connection of the burst is kept")
	require.Zero(t, stats.MaxIdleClosed, "none is closed for being one idle too many")

	// The next burst runs on the same backends.
	for i := range held {
		c, err := st.DB().Conn(ctx)
		require.NoError(t, err)
		held[i] = c
		var pid int
		require.NoError(t, c.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
		require.True(t, pids[pid], "backend %d is a new connection", pid)
	}
	for _, c := range held {
		require.NoError(t, c.Close())
	}

	// The feed's listener, outside the pool, is named after the store.
	_, stop := st.Subscribe("Issue")
	defer stop()
	require.Eventually(t, func() bool {
		var n int
		err := st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE application_name = 'clustarr-test-feed'`).Scan(&n)
		return err == nil && n == 1
	}, 10*time.Second, 50*time.Millisecond, "the listener is clustarr-test-feed")
}
