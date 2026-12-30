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

// Package postgres opens clustarr's connection pools to Postgres -- the
// library store's, the release index's and the Live TV executor's -- under
// one policy.
//
// A connection is what Postgres caches on: pgx prepares a statement once per
// connection and Postgres keeps its plan there, with the catalog it looked
// up. A pool that closes connections as soon as they are idle throws all of
// that away and pays a TLS handshake and a password exchange on both sides
// for the next one: the manager's pool, which kept 4 of its 24 idle, closed
// 85,399 connections in its first 2.6 hours on talos (2026-12-08), and the
// library database had opened 1.6 million sessions in 34 days, 14 seconds
// each on average. So a pool here keeps every connection it opened until
// it has sat unused for IdleTimeout.
//
// A connection kept is also memory in its Postgres backend, which never
// gives back a plan it cached but by exiting: the Plex database's primary
// was killed at its limit by backends holding 512 cached statements each,
// up to 285 MB apiece (2026-11-18). So a connection here caches at most
// StatementCache statements and is closed after Lifetime, whatever it
// holds.
//
// A pool asks where its database is for every connection it opens
// ([Address], [Dialer]): a process given its address as a file -- a
// Secret's key, mounted -- follows a password that is rotated with no
// restart, the connections it holds staying open and each new one made
// with what the file holds then.
package postgres

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// StatementCache is the prepared statements a connection keeps (pgx's
	// own default is 512): enough for the statements a process repeats, and
	// a bound on the plans its backend holds. An address may set its own
	// with statement_cache_capacity.
	StatementCache = 128
	// IdleTimeout closes a connection nobody has used for this long.
	IdleTimeout = 5 * time.Minute
	// Lifetime closes a connection this long after it was opened, so no
	// backend holds its caches for the life of the process.
	Lifetime = 30 * time.Minute
)

// Options configures [Open].
type Options struct {
	// Name is the connections' application_name, what pg_stat_activity
	// shows them as; empty is the binary's own name. An address that names
	// one keeps its own.
	Name string
	// MaxConns bounds the pool's connections, and the pool keeps as many
	// idle; zero is DefaultMaxConns. Every pool of an install shares the
	// database's max_connections, so none is unbounded.
	MaxConns int
}

// DefaultMaxConns is a pool's bound when its options give none.
const DefaultMaxConns = 8

// errAddress is an address that does not parse. No error of this package
// quotes the address: it carries the password.
var errAddress = errors.New("postgres: the address does not parse")

// Config parses dsn into a connection's settings under the policy: its
// application_name and its statement cache. It connects to nothing.
func Config(dsn, name string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, parseError(err)
	}
	if name == "" {
		name = filepath.Base(os.Args[0])
	}
	if cfg.RuntimeParams["application_name"] == "" {
		cfg.RuntimeParams["application_name"] = name
	}
	// pgx takes statement_cache_capacity out of the settings it parsed, so
	// the address is where to see whether it set one.
	if !strings.Contains(dsn, "statement_cache_capacity") {
		cfg.StatementCacheCapacity = StatementCache
	}
	return cfg, nil
}

// Open answers a pool of connections to dsn under the policy. Like
// sql.Open it connects to nothing: the first use does.
func Open(dsn string, o Options) (*sql.DB, error) {
	return OpenAt(Fixed(dsn), o)
}

// OpenAt is [Open] for a database whose address may change while the pool
// is open: every connection the pool opens is made with what at answers
// then ([Dialer]). The address is read once here, so one that is not there
// or does not parse fails the open.
func OpenAt(at Address, o Options) (*sql.DB, error) {
	d, err := NewDialer(at, o.Name)
	if err != nil {
		return nil, err
	}
	n := o.MaxConns
	if n <= 0 {
		n = DefaultMaxConns
	}
	db := sql.OpenDB(connector{d: d})
	db.SetMaxOpenConns(n)
	// database/sql's own default keeps two idle, and closes every other
	// connection the moment it is put back.
	db.SetMaxIdleConns(n)
	db.SetConnMaxIdleTime(IdleTimeout)
	db.SetConnMaxLifetime(Lifetime)
	return db, nil
}

// parseError keeps what was wrong with an address and drops the address:
// pgconn quotes it with the password redacted at best effort, and a URL's
// error quotes it whole.
func parseError(err error) error {
	pe, ok := errors.AsType[*pgconn.ParseConfigError](err)
	if !ok || pe.Unwrap() == nil {
		return errAddress
	}
	inner := pe.Unwrap()
	if ue, ok := errors.AsType[*url.Error](inner); ok {
		inner = ue.Err
	}
	return fmt.Errorf("%w: %w", errAddress, inner)
}
