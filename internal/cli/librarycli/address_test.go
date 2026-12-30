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

package librarycli

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestAStoreFollowsItsSecretThroughARotation is a pod's process as the
// chart starts one: the library store's address in the environment
// (CLUSTARR_LIBRARY_DSN, what the Secret held when the container started)
// and the Secret's key mounted beside it (CLUSTARR_LIBRARY_DSN_FILE). The
// file is not there at first, as it is not in the manager's pod whose own
// init container had the Secret made: the store opens on the
// environment's. Then the role's password is rotated, every session of the
// role is ended (what a connection's lifetime does within half an hour),
// and the same store's pool and its feed's listener are back on the new
// password with nothing restarted.
func TestAStoreFollowsItsSecretThroughARotation(t *testing.T) {
	const one, two = "pw-one-73ac", "pw-two-e0b4"
	admin := librarytest.Start(t).DSN(t)
	ctx := t.Context()
	root, err := sql.Open("pgx", admin)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	// The store's owner makes its schema; a superuser stands in for the
	// database's owner here.
	_, err = root.ExecContext(ctx, `CREATE ROLE keeper LOGIN SUPERUSER PASSWORD '`+one+`'`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = root.ExecContext(context.Background(), `DROP ROLE IF EXISTS keeper`) })
	as := func(password string) string {
		u, err := url.Parse(admin)
		require.NoError(t, err)
		u.User = url.UserPassword("keeper", password)
		return u.String()
	}
	file := filepath.Join(t.TempDir(), "uri")
	t.Setenv(library.EnvDSN, as(one))
	t.Setenv(library.EnvDSNFile, file)

	st, err := Open(ctx, k8s.Options{}, library.Options{Migrate: true, Name: "rotating"})
	require.NoError(t, err, "the file is not there yet: the environment's address")
	t.Cleanup(func() { _ = st.Close() })
	_, stop := st.Subscribe("Issue")
	defer stop()
	sessions := func(name string) (pids []int) {
		rows, err := root.QueryContext(ctx, `SELECT pid FROM pg_stat_activity WHERE usename = 'keeper' AND application_name = $1`, name)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var pid int
			require.NoError(t, rows.Scan(&pid))
			pids = append(pids, pid)
		}
		require.NoError(t, rows.Err())
		return pids
	}
	require.Eventually(t, func() bool { return len(sessions("rotating-feed")) == 1 }, 10*time.Second, 50*time.Millisecond, "the feed listens")
	require.NoError(t, st.DB().PingContext(ctx))
	listenedOn := sessions("rotating-feed")[0]

	// The rotation: the Secret's new value reaches the server and the file.
	_, err = root.ExecContext(ctx, `ALTER ROLE keeper PASSWORD '`+two+`'`)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, []byte(as(two)+"\n"), 0o600))
	_, err = root.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = 'keeper'`)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return st.DB().PingContext(ctx) == nil }, 10*time.Second, 50*time.Millisecond,
		"the pool is back, on the password the file holds")
	var who string
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT current_user`).Scan(&who))
	require.Equal(t, "keeper", who)
	require.Eventually(t, func() bool {
		now := sessions("rotating-feed")
		return len(now) == 1 && now[0] != listenedOn
	}, 15*time.Second, 50*time.Millisecond, "and the feed's listener, on a new session")
}

// With neither an address nor a file there is no store, and the error says
// both ways to give one.
func TestNoAddressIsNoStore(t *testing.T) {
	t.Setenv(library.EnvDSN, "")
	t.Setenv(library.EnvDSNFile, "")
	require.Nil(t, Address(k8s.Options{}))
	_, err := Open(t.Context(), k8s.Options{}, library.Options{})
	require.ErrorContains(t, err, library.EnvDSN)
	require.ErrorContains(t, err, library.EnvDSNFile)

	// A flag is an address as the environment's is, and wins over it.
	t.Setenv(library.EnvDSN, "postgres://u:env@db/clustarr")
	got, err := Address(k8s.Options{LibraryDSN: " postgres://u:flag@db/clustarr "}).Read()
	require.NoError(t, err)
	require.Equal(t, "postgres://u:flag@db/clustarr", got)
}
