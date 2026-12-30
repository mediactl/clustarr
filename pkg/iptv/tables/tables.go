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

// Package tables is Live TV's playlists and guides as rows of Postgres
// (docs/superpowers/specs/2026-12-03-livetv-rows-design.md; owner,
// 2026-12-03: "batch it and possibly store it in native postgresql"): the
// executor replaces a provider's rows of a kind in one transaction when
// what it fetched moved, and the data service reads them a page at a time.
package tables

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/postgres/script"
)

// EnvDSN names the environment variable holding the executor's Postgres
// address (its role writes the livetv schema alone).
const EnvDSN = "CLUSTARR_LIVETV_DSN"

// EnvDSNFile names the environment variable holding the path of a file
// that holds that address (the Secret's key, mounted): the executor reads
// it there for every connection it opens (postgres.File), so a password
// that is rotated is followed with no restart, EnvDSN's address standing
// while the file holds none.
const EnvDSNFile = "CLUSTARR_LIVETV_DSN_FILE"

// migrationLock keeps two migrations from interleaving.
const migrationLock = 0x6c69766574760a // "livetv"

// PostgresSchema is the schema [Migrate] makes and keeps its tables in. It
// is named for who declares it ahead of the migration (pkg/postgres/cnpg):
// the statements below write it out.
const PostgresSchema = "livetv"

const ddl = `
CREATE SCHEMA IF NOT EXISTS livetv;
-- One row per provider and kind: what the rows of that kind were made from.
CREATE TABLE IF NOT EXISTS livetv.source (
  namespace text NOT NULL,
  provider text NOT NULL,
  kind text NOT NULL,
  digest text NOT NULL,
  account text NOT NULL DEFAULT '',
  fetched_at timestamptz,
  row_count integer NOT NULL DEFAULT 0,
  PRIMARY KEY (namespace, provider, kind)
);
CREATE TABLE IF NOT EXISTS livetv.playlist_entry (
  namespace text NOT NULL,
  provider text NOT NULL,
  key text NOT NULL,
  name text NOT NULL,
  grp text NOT NULL DEFAULT '',
  tvg_id text NOT NULL DEFAULT '',
  guide_id text NOT NULL DEFAULT '',
  tvg_name text NOT NULL DEFAULT '',
  logo text NOT NULL DEFAULT '',
  url text NOT NULL,
  user_agent text NOT NULL DEFAULT '',
  PRIMARY KEY (namespace, provider, key)
);
CREATE INDEX IF NOT EXISTS playlist_entry_group ON livetv.playlist_entry (namespace, provider, grp);
CREATE INDEX IF NOT EXISTS playlist_entry_name ON livetv.playlist_entry (namespace, provider, lower(name));
CREATE TABLE IF NOT EXISTS livetv.guide_channel (
  namespace text NOT NULL,
  provider text NOT NULL,
  id text NOT NULL,
  display_name text NOT NULL DEFAULT '',
  icon text NOT NULL DEFAULT '',
  PRIMARY KEY (namespace, provider, id)
);
CREATE INDEX IF NOT EXISTS guide_channel_name ON livetv.guide_channel (namespace, provider, lower(display_name));
-- The guide index's channels, by the number Plex is given, and their
-- programmes.
CREATE TABLE IF NOT EXISTS livetv.guide_number (
  namespace text NOT NULL,
  provider text NOT NULL,
  number text NOT NULL,
  name text NOT NULL DEFAULT '',
  logo text NOT NULL DEFAULT '',
  ord integer NOT NULL,
  PRIMARY KEY (namespace, provider, number)
);
CREATE TABLE IF NOT EXISTS livetv.programme (
  namespace text NOT NULL,
  provider text NOT NULL,
  channel text NOT NULL,
  start timestamptz NOT NULL,
  stop timestamptz NOT NULL,
  title text NOT NULL DEFAULT '',
  sub_title text NOT NULL DEFAULT '',
  descr text NOT NULL DEFAULT '',
  episode text NOT NULL DEFAULT '',
  image text NOT NULL DEFAULT '',
  poster text NOT NULL DEFAULT '',
  backdrop text NOT NULL DEFAULT '',
  still text NOT NULL DEFAULT '',
  plex_guid text NOT NULL DEFAULT '',
  categories text[] NOT NULL DEFAULT '{}',
  live boolean NOT NULL DEFAULT false,
  new boolean NOT NULL DEFAULT false,
  PRIMARY KEY (namespace, provider, channel, start)
);
CREATE INDEX IF NOT EXISTS programme_window ON livetv.programme (namespace, provider, start);
`

// The kinds of rows a source names.
const (
	KindPlaylist      = "playlist"
	KindGuideChannels = "guide-channels"
	KindGuide         = "guide"
)

// Migrate makes the livetv schema and its tables, and grants writer -- the
// executor's role, when it exists -- the writes it makes: the manager
// migrates, as it migrates the library store.
func Migrate(ctx context.Context, db *sql.DB, writer string) error {
	return migrate(ctx, db, writer, false)
}

// Scripted is [Migrate] for a database the schema may have come with, made
// by [Script] when a CloudNativePG Cluster created the database
// (pkg/postgres/cnpg): one that holds this build's schema ([Revision]) is
// sent the grant alone, and any other is migrated.
func Scripted(ctx context.Context, db *sql.DB, writer string) error {
	return migrate(ctx, db, writer, true)
}

// Script is the SQL that makes the livetv schema in a database that holds
// none of it: what [Migrate] sends, and then the schema's [Revision]. It
// grants nothing; a start of the manager does.
func Script() string {
	return script.Text([]string{ddl, script.Mark(PostgresSchema, Revision())})
}

// Revision names the schema this build makes: the hash of its statements,
// which a migration writes as the comment of the livetv schema.
func Revision() string { return script.Revision([]string{ddl}) }

func migrate(ctx context.Context, db *sql.DB, writer string, scripted bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("livetv tables: migrate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, migrationLock); err != nil {
		return fmt.Errorf("livetv tables: migrate: %w", err)
	}
	made := false
	if scripted {
		if made, err = script.Marked(ctx, tx, PostgresSchema, Revision()); err != nil {
			return fmt.Errorf("livetv tables: migrate: %w", err)
		}
	}
	if !made {
		if _, err := tx.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("livetv tables: migrate: %w", err)
		}
		if err := script.MarkIn(ctx, tx, PostgresSchema, Revision()); errors.Is(err, script.ErrNotMarked) {
			// The tables are migrated all the same; a start that trusts
			// the revision (Scripted) migrates them again.
			logging.FromContext(ctx).WarnContext(ctx, "the Live TV tables are migrated and their schema holds no revision", "err", err)
		} else if err != nil {
			return fmt.Errorf("livetv tables: migrate: %w", err)
		}
	}
	if writer != "" {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, writer).Scan(&exists); err != nil {
			return fmt.Errorf("livetv tables: grant to %s: %w", writer, err)
		}
		if exists {
			r := pgx.Identifier{writer}.Sanitize()
			for _, stmt := range []string{
				`GRANT USAGE ON SCHEMA livetv TO ` + r,
				`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA livetv TO ` + r,
			} {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("livetv tables: grant to %s: %w", writer, err)
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("livetv tables: migrate: %w", err)
	}
	return nil
}
