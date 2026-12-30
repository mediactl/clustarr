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

package cnpg

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Connect opens a connection to the named database of the Cluster's
// server; the empty name is the database the caller's own address names.
// Any role that can log in will do: what is read is in the catalogs every
// role may read.
type Connect func(ctx context.Context, database string) (*pgx.Conn, error)

// Connector is a [Connect] on the server cfg names, as cfg's role.
func Connector(cfg *pgx.ConnConfig) Connect {
	return func(ctx context.Context, database string) (*pgx.Conn, error) {
		to := cfg.Copy()
		if database != "" {
			to.Database = database
		}
		return pgx.ConnectConfig(ctx, to)
	}
}

const (
	// heldRoles reads each named role's attributes and memberships. A
	// password that never expires is null or infinity; either is no
	// validUntil.
	heldRoles = `
select r.rolname::text, r.rolcanlogin, r.rolsuper, r.rolcreatedb, r.rolcreaterole, r.rolinherit,
       r.rolreplication, r.rolbypassrls, r.rolconnlimit::bigint,
       case when r.rolvaliduntil is null or not isfinite(r.rolvaliduntil) then ''
            else to_char(r.rolvaliduntil at time zone 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') end,
       coalesce(shobj_description(r.oid, 'pg_authid'), ''),
       coalesce((select array_agg(distinct g.rolname::text order by g.rolname::text)
                   from pg_auth_members m join pg_roles g on g.oid = m.roleid
                  where m.member = r.oid), '{}')::text[]
  from pg_roles r
 where r.rolname = any($1)`
	heldDatabases = `
select d.datname::text, pg_get_userbyid(d.datdba)::text
  from pg_database d
 where d.datname = any($1)`
	heldSchemas = `
select n.nspname::text, pg_get_userbyid(n.nspowner)::text
  from pg_namespace n
 where n.nspname = any($1)`
	heldExtensions = `
select e.extname::text, n.nspname::text
  from pg_extension e join pg_namespace n on n.oid = e.extnamespace
 where e.extname = any($1)`
)

// hold reads from the server what a asks for.
func hold(ctx context.Context, connect Connect, a asks) (*Held, error) {
	held := &Held{Roles: map[string]HeldRole{}, Databases: map[string]HeldDatabase{}}
	err := connected(ctx, connect, "", func(conn *pgx.Conn) error {
		rows, err := conn.Query(ctx, heldRoles, a.roles)
		if err != nil {
			return err
		}
		var name string
		var r HeldRole
		if _, err := pgx.ForEachRow(rows, []any{
			&name, &r.Login, &r.Superuser, &r.CreateDB, &r.CreateRole, &r.Inherit,
			&r.Replication, &r.BypassRLS, &r.ConnectionLimit, &r.ValidUntil, &r.Comment, &r.InRoles,
		}, func() error {
			held.Roles[name] = r
			r = HeldRole{}
			return nil
		}); err != nil {
			return err
		}
		owners, err := pairs(ctx, conn, heldDatabases, a.databases)
		for db, owner := range owners {
			held.Databases[db] = HeldDatabase{Owner: owner}
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("cnpg: read what PostgreSQL holds: %w", err)
	}
	for name, in := range a.inside {
		db, there := held.Databases[name]
		if !there {
			continue
		}
		err := connected(ctx, connect, name, func(conn *pgx.Conn) error {
			var err error
			if db.Schemas, err = pairs(ctx, conn, heldSchemas, in.Schemas); err != nil {
				return err
			}
			var extensions []string
			for _, e := range in.Extensions {
				extensions = append(extensions, e.Name)
			}
			db.Extensions, err = pairs(ctx, conn, heldExtensions, extensions)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("cnpg: read what database %s holds: %w", name, err)
		}
		held.Databases[name] = db
	}
	return held, nil
}

// connected runs do on a connection to database, closed after.
func connected(ctx context.Context, connect Connect, database string, do func(*pgx.Conn) error) error {
	conn, err := connect(ctx, database)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return do(conn)
}

// pairs is a two-column query's rows about names, the second column by
// the first.
func pairs(ctx context.Context, conn *pgx.Conn, query string, names []string) (map[string]string, error) {
	out := map[string]string{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := conn.Query(ctx, query, names)
	if err != nil {
		return nil, err
	}
	var key, value string
	_, err = pgx.ForEachRow(rows, []any{&key, &value}, func() error {
		out[key] = value
		return nil
	})
	return out, err
}
