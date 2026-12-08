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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/postgres"
	"github.com/mediactl/clustarr/test/librarytest"
)

func TestConfig(t *testing.T) {
	for _, tc := range []struct {
		name, dsn, appName string
		wantName           string
		wantCache          int
	}{
		{name: "the pool's name and cache", dsn: "postgres://u:p@db:5432/clustarr", appName: "clustarr-manager", wantName: "clustarr-manager", wantCache: postgres.StatementCache},
		{name: "no name is the binary's", dsn: "postgres://u:p@db:5432/clustarr", wantName: filepath.Base(os.Args[0]), wantCache: postgres.StatementCache},
		{name: "an address's own name is kept", dsn: "postgres://u:p@db:5432/clustarr?application_name=psql-repair", appName: "clustarr-manager", wantName: "psql-repair", wantCache: postgres.StatementCache},
		{name: "an address's own cache is kept", dsn: "postgres://u:p@db:5432/clustarr?statement_cache_capacity=32", appName: "x", wantName: "x", wantCache: 32},
		{name: "keyword form", dsn: "host=db user=u password=p dbname=clustarr", appName: "clustarr-livetv", wantName: "clustarr-livetv", wantCache: postgres.StatementCache},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := postgres.Config(tc.dsn, tc.appName)
			require.NoError(t, err)
			require.Equal(t, tc.wantName, cfg.RuntimeParams["application_name"])
			require.Equal(t, tc.wantCache, cfg.StatementCacheCapacity)
		})
	}
}

// TestNoErrorQuotesTheAddress: an address carries the database's password,
// and an error is logged.
func TestNoErrorQuotesTheAddress(t *testing.T) {
	const secret = "s3cret-Pa55"
	for _, dsn := range []string{
		"postgres://clustarr:" + secret + "@db:notaport/clustarr",
		"postgres://clustarr:" + secret + "@db:5432/clustarr?statement_cache_capacity=many",
		"postgres://clustarr:" + secret + "@[db/clustarr",
		"host=db password=" + secret + " port=notaport",
	} {
		_, err := postgres.Config(dsn, "x")
		require.Error(t, err, dsn)
		require.NotContains(t, err.Error(), secret)
		require.NotContains(t, err.Error(), "db:", "the address is not quoted")
		_, err = postgres.Open(dsn, postgres.Options{})
		require.Error(t, err)
		require.NotContains(t, err.Error(), secret)
	}
}

// TestAPoolKeepsItsConnectionsAndTheirStatements: a burst's connections are
// kept, and a statement prepared on one is prepared once.
func TestAPoolKeepsItsConnectionsAndTheirStatements(t *testing.T) {
	db, err := postgres.Open(librarytest.Start(t).DSN(t), postgres.Options{Name: "clustarr-test", MaxConns: 3})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()

	c, err := db.Conn(ctx)
	require.NoError(t, err)
	for range 3 {
		var n int
		require.NoError(t, c.QueryRowContext(ctx, `SELECT $1::int + 1`, 41).Scan(&n))
		require.Equal(t, 42, n)
	}
	var prepared int
	require.NoError(t, c.QueryRowContext(ctx, `SELECT count(*) FROM pg_prepared_statements WHERE statement = 'SELECT $1::int + 1'`).Scan(&prepared))
	require.Equal(t, 1, prepared, "the statement is prepared once on its connection")
	require.NoError(t, c.Close())

	var held []any
	for range 3 {
		c, err := db.Conn(ctx)
		require.NoError(t, err)
		held = append(held, c)
		require.NoError(t, c.PingContext(ctx))
	}
	for _, c := range held {
		require.NoError(t, c.(interface{ Close() error }).Close())
	}
	require.Equal(t, 3, db.Stats().Idle)
	require.Zero(t, db.Stats().MaxIdleClosed)
	require.Equal(t, 3, db.Stats().MaxOpenConnections)
}
