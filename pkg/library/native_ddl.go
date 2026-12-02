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
	"fmt"
	"os"
	"strings"
)

// Storage is how a store keeps a library kind: as JSON rows (ADR-0024),
// or in native columns (the native-columns design). It is a setting until
// the cutover's window, and the JSON storage goes a day after it (the
// native-columns plan, N12 and N14).
type Storage string

const (
	// StorageJSON keeps each object in body, status and managed jsonb
	// columns: today's storage, and the default until the window.
	StorageJSON Storage = ""
	// StorageNative keeps each object in its layout's typed tables.
	StorageNative Storage = "native"
)

// EnvStorage names the environment variable holding the storage every
// process that links the library opens it with: json (the default) or
// native. The cutover sets it on every workload at once.
const EnvStorage = "CLUSTARR_LIBRARY_STORAGE"

// ParseStorage is a storage by its setting's name: "" or json, or native.
func ParseStorage(name string) (Storage, error) {
	switch strings.TrimSpace(name) {
	case "", "json":
		return StorageJSON, nil
	case "native":
		return StorageNative, nil
	}
	return StorageJSON, fmt.Errorf("library: the storage %q is neither json nor native", name)
}

// StorageFrom is the storage a process opens the library with: setting
// (its --library-storage flag), else $CLUSTARR_LIBRARY_STORAGE, else json.
func StorageFrom(setting string) (Storage, error) {
	if strings.TrimSpace(setting) == "" {
		setting = os.Getenv(EnvStorage)
	}
	return ParseStorage(setting)
}

// ApplySemanticsOf is ApplySemanticsVersion under storage: the native
// storage computes an apply's result by its own code (static ownership), so
// a memory of applies made under the JSON one is not its.
func ApplySemanticsOf(storage Storage) int {
	if storage == StorageNative {
		return ApplySemanticsVersion + 1
	}
	return ApplySemanticsVersion
}

// nativeBaseDDL is the base of the native storage: the head, the cursors,
// the owed keys and the progress as the JSON storage has them (progress's
// refs a text array), the change feed with each change's uid and no body,
// and the stamp trigger the parent tables run.
const nativeBaseDDL = `
CREATE SCHEMA IF NOT EXISTS library;
-- The storage this library is in (json or native): every process reads it
-- before anything else and refuses a mismatch (a pod whose settings drifted).
CREATE TABLE IF NOT EXISTS library.meta (storage text NOT NULL);

CREATE TABLE IF NOT EXISTS library.head (
	kind  text PRIMARY KEY,
	seq   bigint NOT NULL DEFAULT 0,
	floor bigint NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS library.applied (
	uid     text  NOT NULL,
	manager text  NOT NULL,
	version text  NOT NULL,
	digest  bytea NOT NULL,
	PRIMARY KEY (uid, manager)
);

CREATE TABLE IF NOT EXISTS library.cursor (
	source  text   PRIMARY KEY,
	floor   bigint NOT NULL,
	created text   NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS library.owed (
	kind      text NOT NULL,
	namespace text NOT NULL,
	name      text NOT NULL,
	trigger   text NOT NULL,
	since     timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (kind, namespace, name)
);

CREATE TABLE IF NOT EXISTS library.progress (
	kind             text NOT NULL,
	namespace        text NOT NULL,
	name             text NOT NULL,
	uid              text NOT NULL DEFAULT '',
	next_due         timestamptz,
	audited_at       timestamptz,
	planners_version text NOT NULL DEFAULT '',
	handled_rv       text NOT NULL DEFAULT '',
	refs             text[],
	PRIMARY KEY (kind, namespace, name)
);
CREATE INDEX IF NOT EXISTS progress_next_due ON library.progress (next_due) WHERE next_due IS NOT NULL;
ALTER TABLE library.progress ADD COLUMN IF NOT EXISTS parents text[] NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS progress_audited ON library.progress (audited_at NULLS FIRST);

-- The change feed: one entry per write, with the object's uid. A delete's
-- last state is the deleted row itself, kept (deleted_seq set) until the
-- feed's trim passes it.
CREATE TABLE IF NOT EXISTS library.change (
	kind      text   NOT NULL,
	seq       bigint NOT NULL,
	namespace text   NOT NULL,
	name      text   NOT NULL,
	uid       uuid   NOT NULL,
	op        "char" NOT NULL,
	at        timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (kind, seq)
);

-- stamp runs before every write to a kind's parent table, whoever makes
-- it: it takes the kind's next sequence number as the row's version (the
-- head row, held until commit, orders a kind's commits), records the
-- change and wakes the listeners. Setting deleted_seq is the delete: a D,
-- deleted_seq the delete's own sequence. A deleted row takes no write, and
-- a live row is never deleted outright; the trim's purge of a deleted row
-- is no change. Whether a write changed anything is the writer's to
-- decide: a parent is written (touched) only when its object changed. It
-- runs as its owner, the manager's role.
CREATE OR REPLACE FUNCTION library.stamp_native() RETURNS trigger LANGUAGE plpgsql
	SECURITY DEFINER SET search_path = library, pg_temp AS $$
DECLARE
	s bigint;
BEGIN
	IF TG_OP = 'DELETE' THEN
		IF OLD.deleted_seq IS NOT NULL THEN
			RETURN OLD;
		END IF;
		RAISE EXCEPTION 'library: % %/% is live: a delete sets deleted_seq', TG_ARGV[0], OLD.namespace, OLD.name;
	END IF;
	IF TG_OP = 'UPDATE' AND OLD.deleted_seq IS NOT NULL THEN
		RAISE EXCEPTION 'library: % %/% (%) is deleted', TG_ARGV[0], OLD.namespace, OLD.name, OLD.uid
			USING ERRCODE = 'object_not_in_prerequisite_state';
	END IF;
	UPDATE library.head SET seq = seq + 1 WHERE kind = TG_ARGV[0] RETURNING seq INTO s;
	IF s IS NULL THEN
		RAISE EXCEPTION 'library.head has no row for kind %', TG_ARGV[0];
	END IF;
	NEW.version := s;
	IF NEW.deleted_seq IS NOT NULL THEN
		NEW.deleted_seq := s;
		INSERT INTO library.change (kind, seq, namespace, name, uid, op)
			VALUES (TG_ARGV[0], s, NEW.namespace, NEW.name, NEW.uid, 'D');
	ELSE
		INSERT INTO library.change (kind, seq, namespace, name, uid, op)
			VALUES (TG_ARGV[0], s, NEW.namespace, NEW.name, NEW.uid, CASE TG_OP WHEN 'INSERT' THEN 'A' ELSE 'M' END);
	END IF;
	PERFORM pg_notify('library', TG_ARGV[0]);
	RETURN NEW;
END $$;
`

// migrateNative makes the native storage: the base, each kind's layout,
// its head row and its trigger.
func (s *Store) migrateNative(ctx context.Context, tx *sql.Tx) (concurrent []string, err error) {
	if _, err := tx.ExecContext(ctx, nativeBaseDDL); err != nil {
		return nil, fmt.Errorf("library: migrate: %w", err)
	}
	if err := markStorage(ctx, tx, StorageNative); err != nil {
		return nil, fmt.Errorf("library: migrate: %w", err)
	}
	if concurrent, err = s.evolveNative(ctx, tx); err != nil {
		return nil, err
	}
	for _, sch := range s.schemas.Sorted() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library.head (kind) VALUES ($1) ON CONFLICT DO NOTHING`, sch.GVK.Kind); err != nil {
			return nil, fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
		}
		trigger := fmt.Sprintf(`CREATE OR REPLACE TRIGGER stamp BEFORE INSERT OR UPDATE OR DELETE ON library.%s
	FOR EACH ROW EXECUTE FUNCTION library.stamp_native('%s')`, sch.Table, sch.GVK.Kind)
		if _, err := tx.ExecContext(ctx, trigger); err != nil {
			return nil, fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
		}
	}
	return concurrent, nil
}
