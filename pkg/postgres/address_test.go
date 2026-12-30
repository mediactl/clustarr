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

package postgres_test

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/postgres"
	"github.com/mediactl/clustarr/test/librarytest"
)

// A file's address is what the file holds when it is asked, not when the
// process started: a mounted Secret's key, which the kubelet rewrites. The
// address given beside it stands while the file holds none, which is a
// pod's first minute when its Secret was made after it.
func TestAFilesAddressIsReadEachTimeItIsAsked(t *testing.T) {
	const first, second, started = "postgres://u:one@db/clustarr", "postgres://u:two@db/clustarr", "postgres://u:env@db/clustarr"
	file := filepath.Join(t.TempDir(), "uri")
	at := postgres.File(file, started)

	got, err := at.Read()
	require.NoError(t, err)
	require.Equal(t, started, got, "no file yet: the address the process started with")

	require.NoError(t, os.WriteFile(file, []byte(first+"\n"), 0o600))
	got, err = at.Read()
	require.NoError(t, err)
	require.Equal(t, first, got, "the file's, less the newline a Secret's value may end with")

	require.NoError(t, os.WriteFile(file, []byte(second), 0o600))
	got, err = at.Read()
	require.NoError(t, err)
	require.Equal(t, second, got, "read again, not remembered")

	require.NoError(t, os.WriteFile(file, []byte(" \n"), 0o600))
	got, err = at.Read()
	require.NoError(t, err)
	require.Equal(t, started, got, "an empty file holds no address")

	// With no address beside it, a file that holds none is an error, which
	// names the file and no address.
	alone := postgres.File(file, "")
	_, err = alone.Read()
	require.ErrorContains(t, err, file)
	_, err = postgres.File(filepath.Join(t.TempDir(), "absent"), "").Read()
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = postgres.OpenAt(alone, postgres.Options{})
	require.Error(t, err, "a pool with no address is not opened")
}

// What a process was given decides how its address is read: a file is read
// for every connection, with the address beside it standing in; an address
// alone is fixed; neither is no database.
func TestTheAddressAProcessWasGiven(t *testing.T) {
	file := filepath.Join(t.TempDir(), "uri")
	require.NoError(t, os.WriteFile(file, []byte("postgres://u:file@db/clustarr"), 0o600))

	require.Nil(t, postgres.From("", ""))
	require.Nil(t, postgres.From(" ", "\n"))

	got, err := postgres.From(" postgres://u:env@db/clustarr\n", "").Read()
	require.NoError(t, err)
	require.Equal(t, "postgres://u:env@db/clustarr", got)

	got, err = postgres.From("postgres://u:env@db/clustarr", file).Read()
	require.NoError(t, err)
	require.Equal(t, "postgres://u:file@db/clustarr", got, "the file's wins")

	require.NoError(t, os.Remove(file))
	got, err = postgres.From("postgres://u:env@db/clustarr", file).Read()
	require.NoError(t, err)
	require.Equal(t, "postgres://u:env@db/clustarr", got)
}

// roleAt is admin's address with role and password in place of its own.
func roleAt(t *testing.T, admin, role, password string) string {
	t.Helper()
	u, err := url.Parse(admin)
	require.NoError(t, err)
	u.User = url.UserPassword(role, password)
	return u.String()
}

// A role's password is rotated under a running process three times over,
// and the process is never restarted: its pool and its listener ask the
// mounted Secret's file for every connection they open. The file and the
// server never change at the same instant, so both orders are here.
//
// A pool given the same address once, as the environment gives it, is the
// control: it is locked out at its next connection and stays so.
func TestAPoolFollowsARotatedPasswordWithNoRestart(t *testing.T) {
	const one, two, three = "pw-one-9f2c", "pw-two-4b7e", "pw-three-d15a"
	r := newRotation(t, "rotated", one, two, three)
	ctx := t.Context()

	db, err := postgres.OpenAt(postgres.File(r.file, ""), postgres.Options{Name: "rotating", MaxConns: 4})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	// A connection put back is closed, so each Conn below is one the pool
	// opens, as it opens one whenever a connection reaches its Lifetime.
	db.SetMaxIdleConns(0)
	listener, err := postgres.NewDialer(postgres.File(r.file, ""), "rotating-feed")
	require.NoError(t, err)
	fixed, err := postgres.Open(r.at(one), postgres.Options{Name: "fixed", MaxConns: 2})
	require.NoError(t, err)
	t.Cleanup(func() { _ = fixed.Close() })
	fixed.SetMaxIdleConns(0)

	listens := func(ctx context.Context) error {
		c, err := listener.Connect(ctx)
		if err != nil {
			return err
		}
		return c.Close(ctx)
	}

	// A session that is open before any of it, and still answers after.
	held, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.Close() })
	stillAnswers := func() {
		t.Helper()
		var n int
		require.NoError(t, held.QueryRowContext(ctx, `SELECT 1`).Scan(&n), "Postgres asks a session for its password once")
	}
	require.NoError(t, r.opens(ctx, db))
	require.NoError(t, listens(ctx))
	require.NoError(t, r.opens(ctx, fixed))

	// The server first, the order an operator and a kubelet give: the role
	// has its new password and the file is not synced. Nothing here knows
	// the new one. The open session is not asked; a caller that gives up
	// before the file changes is refused.
	r.serverTakes(two)
	stillAnswers()
	for _, opens := range []func(context.Context) error{
		func(ctx context.Context) error { return r.opens(ctx, db) },
		listens,
	} {
		short, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		r.refused(opens(short))
		cancel()
	}
	// One that waits is connected once the file has caught up.
	synced := make(chan error, 1)
	time.AfterFunc(2*time.Second, func() { synced <- r.write(two) })
	began := time.Now()
	require.NoError(t, r.opens(ctx, db), "the pool waits for the file, and connects with what it holds then")
	require.NoError(t, <-synced)
	require.GreaterOrEqual(t, time.Since(began), time.Second)
	require.NoError(t, listens(ctx))
	// An address that cannot change is not waited for.
	began = time.Now()
	r.refused(r.opens(ctx, fixed))
	require.Less(t, time.Since(began), time.Second)

	// The file first: it holds a password the server does not take yet,
	// and a connection is made with the settings of the last one.
	r.fileHolds(three)
	began = time.Now()
	require.NoError(t, r.opens(ctx, db), "the server still takes the password before")
	require.Less(t, time.Since(began), time.Second, "and nothing is waited for")
	require.NoError(t, listens(ctx))
	// The server catches up. The password before is refused from here, so
	// a connection that is made is made with the file's.
	r.serverTakes(three)
	require.NoError(t, r.opens(ctx, db))
	require.NoError(t, listens(ctx))
	stillAnswers()
	r.refused(r.opens(ctx, fixed))
}

// A Secret that holds a password the server never takes is not a rotation,
// and a process must not hang on it: the wait for the address to change is
// paid once, from the first refusal, and every connection after it fails at
// once. A connection that is made ends that, so the next rotation is waited
// for again.
func TestAnAddressRefusedForGoodCostsTheWaitOnce(t *testing.T) {
	const one, two, three = "pw-one-77aa", "pw-two-88bb", "pw-three-99cc"
	postgres.FollowFor(t, 3*time.Second)
	r := newRotation(t, "stuck", one, two, three)
	ctx := t.Context()

	db, err := postgres.OpenAt(postgres.File(r.file, ""), postgres.Options{Name: "stuck", MaxConns: 4})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxIdleConns(0)
	require.NoError(t, r.opens(ctx, db))

	r.serverTakes(two)
	began := time.Now()
	r.refused(r.opens(ctx, db))
	require.GreaterOrEqual(t, time.Since(began), 2*time.Second, "the first refusal waits for the file")
	began = time.Now()
	r.refused(r.opens(ctx, db))
	require.Less(t, time.Since(began), time.Second, "and no connection after it does")

	// The address changes at last: connected at once, and the next
	// rotation is one more wait.
	r.fileHolds(two)
	require.NoError(t, r.opens(ctx, db))
	r.serverTakes(three)
	synced := make(chan error, 1)
	time.AfterFunc(1500*time.Millisecond, func() { synced <- r.write(three) })
	require.NoError(t, r.opens(ctx, db))
	require.NoError(t, <-synced)
}

// rotation is a role of a real server whose password changes, and the file
// a pod has its Secret's address in.
type rotation struct {
	t         *testing.T
	root      *sql.DB
	admin     string
	role      string
	file      string
	passwords []string
}

func newRotation(t *testing.T, role string, passwords ...string) *rotation {
	t.Helper()
	admin := librarytest.Start(t).DSN(t)
	root, err := postgres.Open(admin, postgres.Options{Name: "admin", MaxConns: 2})
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	_, err = root.ExecContext(t.Context(), `CREATE ROLE `+role+` LOGIN PASSWORD '`+passwords[0]+`'`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = root.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+role) })
	r := &rotation{t: t, root: root, admin: admin, role: role, file: filepath.Join(t.TempDir(), "uri"), passwords: passwords}
	r.fileHolds(passwords[0])
	return r
}

// at is the role's address with password.
func (r *rotation) at(password string) string {
	r.t.Helper()
	return roleAt(r.t, r.admin, r.role, password)
}

// serverTakes is what the operator does when the Secret changes.
func (r *rotation) serverTakes(password string) {
	r.t.Helper()
	_, err := r.root.ExecContext(r.t.Context(), `ALTER ROLE `+r.role+` PASSWORD '`+password+`'`)
	require.NoError(r.t, err)
}

// fileHolds is what the kubelet does, a while before or after.
func (r *rotation) fileHolds(password string) {
	r.t.Helper()
	require.NoError(r.t, r.write(password))
}

// write is fileHolds for another goroutine than the test's.
func (r *rotation) write(password string) error {
	u, err := url.Parse(r.admin)
	if err != nil {
		return err
	}
	u.User = url.UserPassword(r.role, password)
	return os.WriteFile(r.file, []byte(u.String()+"\n"), 0o600)
}

// opens has db open a connection and asks it who it is.
func (r *rotation) opens(ctx context.Context, db *sql.DB) error {
	r.t.Helper()
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	var who string
	if err := c.QueryRowContext(ctx, `SELECT current_user`).Scan(&who); err != nil {
		return err
	}
	require.Equal(r.t, r.role, who)
	return nil
}

// refused holds err to be the server refusing a password, in words that
// quote none.
func (r *rotation) refused(err error) {
	r.t.Helper()
	var pe *pgconn.PgError
	require.ErrorAs(r.t, err, &pe)
	require.Equal(r.t, "28P01", pe.Code, "invalid_password")
	for _, password := range r.passwords {
		require.NotContains(r.t, err.Error(), password)
	}
}
