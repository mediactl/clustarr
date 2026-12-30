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

package postgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// The SQLSTATEs a server refuses a connection's credentials with: the
// password is wrong (invalid_password), or the role may not sign in as it
// tried to (invalid_authorization_specification).
const (
	codeInvalidPassword      = "28P01"
	codeInvalidAuthorization = "28000"
)

// How long a connection waits for an address that changes to change, once
// the server refuses it, and how often it looks. A kubelet rewrites a
// Secret's file at its next sync of the pod: with the default sync period
// of a minute that took 86 s and 89 s on a kind cluster (2026-12-30), where
// CloudNativePG had set the role's new password within one.
const followEvery = time.Second

var followFor = 2 * time.Minute

// A Dialer makes connections to the database at an [Address], which it asks
// for each one. A connection that is open is not touched by a change:
// Postgres checks a password when a session starts and never again, so the
// connections a pool holds outlive a rotation, and the ones it opens after
// it are made with what the address holds then.
//
// The address and the server do not change at the same instant. Where the
// address is a mounted Secret, a role's new password is in the file once
// the kubelet has synced it and in the server once the operator has set
// it, in either order:
//
//   - The server first, which is the order CloudNativePG and a kubelet
//     give: the file still holds the old password and nothing here knows
//     the new one. A connection the server refuses waits for the address
//     to change and is made with what it holds then; one whose caller
//     gives up first, or that has waited followFor, fails as refused.
//   - The file first: the server refuses the new password. The Dialer
//     connects with the settings its last connection was made with, which
//     the server still takes, and goes on asking the address for the next.
//
// An address that is refused and never changes (a wrong password in the
// Secret) costs that wait once: followFor after its first refusal a
// connection fails at once, until the address changes or one is made. An
// address that cannot change ([Fixed]) is never waited for.
//
// The same fallback keeps a process that has connected before on the
// address that worked while the address cannot be read or parsed at all.
type Dialer struct {
	at   Address
	name string

	mu sync.Mutex
	// now is the address last read, parsed; good is the one the last
	// connection was made with.
	now, good settings
	// denied is the address the server last refused, and since is when
	// it first did.
	denied string
	since  time.Time
}

// settings are an address and what it parses into.
type settings struct {
	raw string
	cfg *pgx.ConnConfig
}

// NewDialer answers a Dialer for the database at, whose connections are
// named name ([Config]). It reads the address once and connects to
// nothing: an address that is not there or does not parse fails here, as it
// would at the first connection.
func NewDialer(at Address, name string) (*Dialer, error) {
	if at == nil {
		return nil, errNoAddress
	}
	d := &Dialer{at: at, name: name}
	if _, err := d.current(); err != nil {
		return nil, err
	}
	return d, nil
}

// Connect opens one connection, outside any pool: a listener's.
func (d *Dialer) Connect(ctx context.Context) (*pgx.Conn, error) {
	var conn *pgx.Conn
	err := d.dial(ctx, func(cfg *pgx.ConnConfig) error {
		var err error
		conn, err = pgx.ConnectConfig(ctx, cfg.Copy())
		return err
	})
	return conn, err
}

// current is the address as it stands, parsed; parsed again only when it
// changed.
func (d *Dialer) current() (settings, error) {
	raw, err := d.at.Read()
	if err != nil {
		return settings{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.now.cfg != nil && d.now.raw == raw {
		return d.now, nil
	}
	cfg, err := Config(raw, d.name)
	if err != nil {
		return settings{}, err
	}
	d.now = settings{raw: raw, cfg: cfg}
	return d.now, nil
}

// dial connects with the address as it stands; where the server refuses it,
// with the settings of the last connection, and failing that with the
// address once it has changed. connect is called with settings it must not
// change.
func (d *Dialer) dial(ctx context.Context, connect func(*pgx.ConnConfig) error) error {
	d.mu.Lock()
	good := d.good
	d.mu.Unlock()

	now, err := d.current()
	if err != nil {
		if good.cfg == nil {
			return err
		}
		logging.FromContext(ctx).WarnContext(ctx, "postgres: the database's address cannot be read; connecting at the last one that worked",
			"name", d.name, "err", err)
		return connect(good.cfg)
	}
	err = connect(now.cfg)
	if err == nil {
		d.worked(ctx, now, good)
		return nil
	}
	if !refused(err) {
		return err
	}
	if good.cfg != nil && good.raw != now.raw && connect(good.cfg) == nil {
		logging.FromContext(ctx).WarnContext(ctx, "postgres: the server refuses the database's new address; connected at the one before, until it takes the new",
			"name", d.name, "err", err)
		return nil
	}
	// Neither is taken. The error of the address as it stands is the one
	// that says what is wrong now, unless the address changes in time.
	next, ok := d.await(ctx, now.raw)
	if !ok {
		return err
	}
	if err := connect(next.cfg); err != nil {
		return err
	}
	d.worked(ctx, next, good)
	return nil
}

// await waits for the address to be another than raw, which the server
// refused, and answers it; false when it cannot change, when ctx ends, or
// followFor after raw was first refused.
func (d *Dialer) await(ctx context.Context, raw string) (settings, bool) {
	if !d.at.Changes() {
		return settings{}, false
	}
	d.mu.Lock()
	if d.denied != raw {
		d.denied, d.since = raw, time.Now()
	}
	until := d.since.Add(followFor)
	d.mu.Unlock()
	if !time.Now().Before(until) {
		return settings{}, false
	}
	logging.FromContext(ctx).WarnContext(ctx, "postgres: the server refuses the database's address; waiting for the address to change",
		"name", d.name, "until", until.UTC().Format(time.RFC3339))
	for {
		wait := time.NewTimer(followEvery)
		select {
		case <-ctx.Done():
			wait.Stop()
			return settings{}, false
		case <-wait.C:
		}
		// An address that cannot be read just now is one that has not
		// changed yet.
		if next, err := d.current(); err == nil && next.raw != raw {
			return next, true
		}
		if !time.Now().Before(until) {
			return settings{}, false
		}
	}
}

// worked records the settings a connection was just made with.
func (d *Dialer) worked(ctx context.Context, now, before settings) {
	d.mu.Lock()
	d.good, d.denied, d.since = now, "", time.Time{}
	d.mu.Unlock()
	if before.cfg != nil && before.raw != now.raw {
		logging.FromContext(ctx).InfoContext(ctx, "postgres: the database's address changed; connections are made at the new one from here",
			"name", d.name)
	}
}

// refused reports whether err is a server refusing a connection's
// credentials, as against not being reached or refusing something else.
func refused(err error) bool {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	return ok && (pe.Code == codeInvalidPassword || pe.Code == codeInvalidAuthorization)
}

// connector is database/sql's way into a Dialer: a pool's every connection
// is one the Dialer made.
type connector struct{ d *Dialer }

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	var conn driver.Conn
	err := c.d.dial(ctx, func(cfg *pgx.ConnConfig) error {
		var err error
		conn, err = stdlib.GetConnector(*cfg).Connect(ctx)
		return err
	})
	return conn, err
}

func (connector) Driver() driver.Driver { return stdlib.GetDefaultDriver() }
