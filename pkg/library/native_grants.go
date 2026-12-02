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

package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mediactl/clustarr/pkg/library/contract"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// uiCreateMeta and uiChangeMeta are the parent's metadata columns the ui's
// role writes besides its share: what a create names, and what a spec
// change, a touch and a delete set (the version is the trigger's on every
// write; a touch names it).
var (
	uiCreateMeta = []string{"uid", "namespace", "name", "generate_name", "generation", "creation_timestamp"}
	uiChangeMeta = []string{"generation", "version", "deleted_seq", "deletion_timestamp", "deletion_grace_period_seconds"}
)

// UIGrants are the columns of each of the layout's tables the ui's role
// may insert and update, and the child tables it may replace rows of: the
// ui's share by the ownership table, and the metadata a create, a change
// and a delete set. The labels and annotations tables are granted whole --
// the ui's keyed annotations stay enforced in Go.
type UIGrants struct {
	Insert, Update []string // the parent's columns
	Children       []string // child tables, rows inserted and deleted
}

// UIGrantsOf derives the ui's grants on a kind's layout from the table.
func UIGrantsOf(tab *ownership.Table, l *Layout) UIGrants {
	var g UIGrants
	var share []string
	for _, c := range l.Parent.Columns {
		switch c.Role {
		case RoleLeaf, RolePresence, RoleLength, RoleHolders:
			if r, ok := tab.Rule(l.Kind, c.Path); ok && r.Class != ownership.Keyed && r.Allows(ownership.UI) {
				share = append(share, c.Name)
			}
		}
	}
	g.Insert = append(append([]string{}, uiCreateMeta...), share...)
	g.Update = append(append([]string{}, uiChangeMeta...), share...)
	labels, annotations := false, false
	for _, r := range tab.Rules(l.Kind) {
		if r.Class != ownership.Keyed || !r.Allows(ownership.UI) {
			continue
		}
		labels = labels || strings.HasPrefix(r.Path, "metadata.labels[")
		annotations = annotations || strings.HasPrefix(r.Path, "metadata.annotations[")
	}
	for _, t := range l.Tables() {
		switch {
		case t == l.Parent:
		case t.Name == l.Parent.Name+"__labels":
			if labels {
				g.Children = append(g.Children, t.Name)
			}
		case t.Name == l.Parent.Name+"__annotations":
			if annotations {
				g.Children = append(g.Children, t.Name)
			}
		default:
			if r, ok := tab.Rule(l.Kind, t.Path); ok && r.Class != ownership.Keyed && r.Allows(ownership.UI) {
				g.Children = append(g.Children, t.Name)
			}
		}
	}
	sort.Strings(g.Insert)
	sort.Strings(g.Update)
	sort.Strings(g.Children)
	return g
}

// roleExists reports whether role is there; a role that is not is skipped
// with a warning: the operator has not made it, and the manager cannot.
func roleExists(ctx context.Context, tx *sql.Tx, role string) (bool, error) {
	if role == "" {
		return false, nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&exists); err != nil {
		return false, fmt.Errorf("library: grant to %s: %w", role, err)
	}
	if !exists {
		logging.FromContext(ctx).Warn("the library store's role does not exist; nothing is granted to it", "role", role)
	}
	return exists, nil
}

// grantNative gives role its share of the native library: every table to
// read and, with write, the ui's columns and tables (UIGrantsOf). What it
// held before is revoked first, so a column that leaves the share leaves
// the grant.
func (s *Store) grantNative(ctx context.Context, tx *sql.Tx, role string, write bool) error {
	ok, err := roleExists(ctx, tx, role)
	if err != nil || !ok {
		return err
	}
	r := pgx.Identifier{role}.Sanitize()
	stmts := []string{
		`REVOKE ALL ON ALL TABLES IN SCHEMA library FROM ` + r,
		`GRANT USAGE ON SCHEMA library TO ` + r,
		`GRANT SELECT ON library.head, library.change, library.meta TO ` + r,
	}
	for _, sch := range s.schemas.Sorted() {
		l, err := sch.Layout()
		if err != nil {
			return err
		}
		for _, t := range l.Tables() {
			stmts = append(stmts, `GRANT SELECT ON library.`+t.Name+` TO `+r)
		}
		if !write {
			continue
		}
		g := UIGrantsOf(ownershipTable, l)
		p := `library.` + l.Parent.Name
		stmts = append(stmts,
			`GRANT INSERT (`+quoteAll(g.Insert)+`) ON `+p+` TO `+r,
			`GRANT UPDATE (`+quoteAll(g.Update)+`) ON `+p+` TO `+r)
		for _, c := range g.Children {
			stmts = append(stmts, `GRANT INSERT, DELETE ON library.`+c+` TO `+r)
		}
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("library: grant to %s: %w", role, err)
		}
	}
	return nil
}

// contractLimits are the contract role's: a few connections, no statement
// longer than a minute, no transaction idle for two (a held repeatable-read
// snapshot holds back vacuum for the whole database), and reads only.
var contractLimits = []string{
	`CONNECTION LIMIT 4`,
	`SET statement_timeout = '60s'`,
	`SET idle_in_transaction_session_timeout = '120s'`,
	`SET default_transaction_read_only = on`,
}

// grantContract makes library_v1 and gives role it alone: usage of the
// schema and its views, nothing in library. Its limits are set when the
// manager's role may alter it; when it may not, the operator sets them.
func (s *Store) grantContract(ctx context.Context, tx *sql.Tx, role string) error {
	// The views read the MediaFile and Episode tables: a store of other
	// kinds (a test's) has no contract.
	var both bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('library.mediafile') IS NOT NULL AND to_regclass('library.episode') IS NOT NULL`).Scan(&both); err != nil {
		return fmt.Errorf("library: the %s contract: %w", contract.Schema, err)
	}
	if !both {
		return nil
	}
	if err := contract.Apply(ctx, tx); err != nil {
		return err
	}
	ok, err := roleExists(ctx, tx, role)
	if err != nil || !ok {
		return err
	}
	r := pgx.Identifier{role}.Sanitize()
	for _, stmt := range []string{
		`GRANT USAGE ON SCHEMA ` + contract.Schema + ` TO ` + r,
		`GRANT SELECT ON ALL TABLES IN SCHEMA ` + contract.Schema + ` TO ` + r,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("library: grant to %s: %w", role, err)
		}
	}
	for _, limit := range contractLimits {
		if _, err := tx.ExecContext(ctx, `SAVEPOINT contract_limit`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `ALTER ROLE `+r+` `+limit)
		var pg *pgconn.PgError
		switch {
		case err == nil:
			_, err = tx.ExecContext(ctx, `RELEASE SAVEPOINT contract_limit`)
		case errors.As(err, &pg) && pg.Code == "42501": // insufficient privilege
			logging.FromContext(ctx).Warn("the manager's role cannot set a limit of the library contract's role; the operator sets it", "role", role, "limit", limit)
			_, err = tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT contract_limit`)
		}
		if err != nil {
			return fmt.Errorf("library: limit %s: %w", role, err)
		}
	}
	return nil
}
