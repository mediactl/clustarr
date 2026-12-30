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
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/postgres"
	"github.com/mediactl/clustarr/pkg/postgres/script"
)

// Store is the library database.
type Store struct {
	db *sql.DB
	// listener makes the feed's listener's connection, outside the pool
	// and at the address the pool's are made at.
	listener *postgres.Dialer
	schemas  Schemas
	now      func() time.Time
	observer Observer

	// closing ends with the store: the feed's listener runs under it.
	closing context.Context
	close   context.CancelFunc
	notify  notifier
	// PollInterval is how often a watcher reads the feed with no
	// notification to prompt it; zero is DefaultPollInterval.
	PollInterval time.Duration

	// order is what the manager's wiring tells the feed's readers (H1).
	order hooks

	// scripting is set on the store [Script] writes the schema down with:
	// it has no database, and what it sends is not a migration to report.
	scripting bool
}

// EnvDSN names the environment variable holding the store's Postgres
// address. The address carries a password, so it is read from the
// environment and never defaulted into a flag, whose default would print in
// --help.
const EnvDSN = "CLUSTARR_LIBRARY_DSN"

// EnvDSNFile names the environment variable holding the path of a file
// that holds the store's address: the Secret's key, mounted. A process
// given it reads the address there for every connection it opens
// (postgres.File), so a password that is rotated is followed with no
// restart, and EnvDSN's address stands while the file holds none.
const EnvDSNFile = "CLUSTARR_LIBRARY_DSN_FILE"

// DefaultPollInterval is a watcher's fallback read of the feed: what bounds
// a change's delay when its notification is lost.
const DefaultPollInterval = 15 * time.Second

// DefaultMaxConns is the connections a store opens at most: a reader's six
// lists at start, with room. No operation of the store holds one connection
// while it waits for another, so a caller past the bound waits and cannot
// deadlock. The feed's listener is one more, outside the pool.
const DefaultMaxConns = 8

// ManagerMaxConns is the manager's bound: its remediation workers each
// write under a transaction of their own.
const ManagerMaxConns = 24

// Options configures [Open].
type Options struct {
	// Schemas are the library kinds; nil is [Embedded].
	Schemas Schemas
	// Observer is told of every write before it is made (observe.go); nil
	// is none.
	Observer Observer
	// Migrate creates the schema, the tables and the triggers. Only the
	// manager's role may: every other process opens what the manager made.
	Migrate bool
	// Scripted says the schema may have come with the database: made by
	// [Script], which a CloudNativePG Cluster runs when it creates the
	// database (pkg/postgres/cnpg). With Migrate, a database that holds
	// this build's schema ([Revision]) is then sent no schema statement,
	// only the grants; one that does not -- an older build's, or a
	// database nobody ran the script in -- is migrated as it is without
	// Scripted. Without it every start sends the migration, which is how a
	// schema someone altered by hand is put right.
	Scripted bool
	// Lazy opens without connecting: the first read connects, and a watcher
	// retries until the database answers. The ui opens so, because it
	// starts whether or not the database is up yet and must fill its pages
	// when it comes, not serve empty ones for the rest of its life. A
	// process that would rather exit and be started again leaves it false.
	// It cannot be set with Migrate.
	Lazy bool
	// MaxConns bounds the store's connections; zero is DefaultMaxConns. The
	// database's own limit (a CNPG Cluster's max_connections, 100 by
	// default) is shared by every process of the install and by the release
	// index, and an unbounded pool opens a connection for every caller that
	// finds none free: a start that lists six kinds at once in every
	// process must not be able to spend it.
	MaxConns int
	// UIRole and ReadRole name database roles a migration grants their
	// share of the library to, when they exist: ReadRole may read every
	// table and write none (the agents', cluster-plex's, a person's);
	// UIRole may also create and delete an object and change its spec and
	// metadata, and never its status -- the status column is not granted
	// to it, so the database holds the ui to what its code is held to
	// (TestUINeverWrites). Empty grants nothing: every process then
	// connects as the manager's role, which is how a small install runs.
	UIRole, ReadRole string
	// Name is what pg_stat_activity shows the store's connections as
	// (application_name), the feed's listener with "-feed" after it; empty
	// is the binary's name.
	Name string
}

// feedName is the feed's listener's application_name.
func feedName(name string) string {
	if name == "" {
		name = filepath.Base(os.Args[0])
	}
	return name + "-feed"
}

// Open connects to the library database at dsn.
func Open(ctx context.Context, dsn string, o Options) (*Store, error) {
	return OpenAt(ctx, postgres.Fixed(dsn), o)
}

// OpenAt is [Open] for a database whose address may change while the store
// is open (postgres.Address): the pool's connections and the feed's
// listener's are each made with what at answers then.
func OpenAt(ctx context.Context, at postgres.Address, o Options) (*Store, error) {
	if o.Lazy && o.Migrate {
		return nil, errors.New("library: open: a migration needs the connection, so it cannot be lazy")
	}
	schemas := o.Schemas
	if schemas == nil {
		var err error
		if schemas, err = Embedded(); err != nil {
			return nil, err
		}
	}
	maxConns := o.MaxConns
	if maxConns <= 0 {
		maxConns = DefaultMaxConns
	}
	// The pool keeps every connection it opened until it idles (pkg/postgres):
	// a statement is prepared and planned once per connection.
	db, err := postgres.OpenAt(at, postgres.Options{Name: o.Name, MaxConns: maxConns})
	if err != nil {
		return nil, fmt.Errorf("library: open: %w", err)
	}
	listen, err := postgres.NewDialer(at, feedName(o.Name))
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("library: open: %w", err)
	}
	s := &Store{db: db, listener: listen, schemas: schemas, now: time.Now, observer: o.Observer}
	// The store outlives the context it was opened under; Close ends it.
	s.closing, s.close = context.WithCancel(context.WithoutCancel(ctx))
	if o.Lazy {
		return s, nil
	}
	if err := db.PingContext(ctx); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("library: connect: %w", err)
	}
	if o.Migrate {
		if err := s.migrate(ctx, o.Scripted, o.UIRole, o.ReadRole); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if err := s.checkStamps(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// Close ends the feed's listener and closes the store's connections.
func (s *Store) Close() error {
	s.close()
	return s.db.Close()
}

// DB is the store's connection pool, for what reads the tables themselves:
// the copy tool of a cutover, a sweep, a test. A write to an object goes
// through the store's own methods, never a statement of the caller's.
func (s *Store) DB() *sql.DB { return s.db }

// Schemas are the kinds the store holds.
func (s *Store) Schemas() Schemas { return s.schemas }

// migrationLock is the advisory lock a migration holds, so two managers
// starting together do not race the DDL.
const migrationLock = 0x636c7573746172 // "clustar"

// PostgresSchema is the schema a migration makes and keeps every table of
// the store in. It is named for who declares it ahead of the migration
// (pkg/postgres/cnpg): the statements below write it out.
const PostgresSchema = "library"

const baseDDL = `
CREATE SCHEMA IF NOT EXISTS library;
-- One row per kind: the kind's sequence, and the floor below which its
-- change entries have been trimmed. A write updates its kind's row to take
-- its sequence number and so holds the row until it commits: writes to one
-- kind commit in the order of their numbers, and the feed has no late entry.
CREATE TABLE IF NOT EXISTS library.head (
	kind  text PRIMARY KEY,
	seq   bigint NOT NULL DEFAULT 0,
	floor bigint NOT NULL DEFAULT 0
);

-- copied: one row per kind and namespace the cutover's copy
-- (hack/librarycopy, ADR-0030) finished: the kind, the namespace ('' is
-- every namespace: a copy made with no --namespace), when, and how many
-- rows it left. The manager of the build that holds Movie, Series, Artist,
-- Author and Comic as rows refuses to start while the apiserver still
-- serves a custom resource of one of them in a namespace no row here covers
-- (internal/cli/manager's start guard): an empty table at that start would
-- be swept as if its objects were gone.
CREATE TABLE IF NOT EXISTS library.copied (
	kind      text NOT NULL,
	namespace text NOT NULL DEFAULT '',
	at        timestamptz NOT NULL DEFAULT now(),
	rows      bigint NOT NULL,
	PRIMARY KEY (kind, namespace)
);
-- The first build of the table keyed it by kind alone: its rows are copies
-- of every namespace, which is what '' says.
ALTER TABLE library.copied ADD COLUMN IF NOT EXISTS namespace text NOT NULL DEFAULT '';
DO $$
BEGIN
	IF (SELECT count(*) FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY (i.indkey)
		WHERE i.indrelid = 'library.copied'::regclass AND i.indisprimary) < 2 THEN
		ALTER TABLE library.copied DROP CONSTRAINT copied_pkey;
		ALTER TABLE library.copied ADD PRIMARY KEY (kind, namespace);
	END IF;
END $$;

-- The manager's memory of its own status applies (ADR-0025, part 5): for
-- an object and a field manager, the digest of the declaration last applied
-- and the version that apply left, so a manager that starts does not send
-- every item's unchanged declaration to learn that. The row uid '' holds,
-- as its version, the schemas the memory was made under. digest is 32
-- bytes whose meaning the row's manager defines: a declaration's digest
-- for a field manager, and for sync/children (the containers' child
-- fan-out memo, kept here too) the time the fan-out was recorded. It is the
-- manager's alone: no other role is granted it, and it is no part of what
-- another reader of the library may rely on. Truncate it after a restore
-- of this database or of the apiserver's.
CREATE TABLE IF NOT EXISTS library.applied (
	uid     text  NOT NULL,
	manager text  NOT NULL,
	version text  NOT NULL,
	digest  bytea NOT NULL,
	PRIMARY KEY (uid, manager)
);

-- What lets a manager that starts pass only what changed (ADR-0025, parts
-- 1 to 3; the resumable-reconcile design §3.3, §3.4). All three are the
-- manager's alone, as library.applied is.
--
-- cursor: for each ordered source of events (a library kind's versions, a
-- record bucket's stream), the floor below which every event's wakes have
-- been passed or written down as owed; created names the source's
-- incarnation (a bucket made again starts over).
CREATE TABLE IF NOT EXISTS library.cursor (
	source  text   PRIMARY KEY,
	floor   bigint NOT NULL,
	created text   NOT NULL DEFAULT ''
);

-- owed: a key that was asked for by something that cannot be replayed from
-- a floor (a custom resource's event, a leader-local book), until its pass
-- has run.
CREATE TABLE IF NOT EXISTS library.owed (
	kind      text NOT NULL,
	namespace text NOT NULL,
	name      text NOT NULL,
	trigger   text NOT NULL,
	since     timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (kind, namespace, name)
);

-- progress: one row per reconciled key. next_due is the earliest time a
-- planner asked to be run again; audited_at when the pacer last passed it;
-- handled_rv, for a custom resource, the resourceVersion whose event's
-- wakes are durable; refs the keys its map functions named at its last
-- pass, which a replay with no old object wakes too.
CREATE TABLE IF NOT EXISTS library.progress (
	kind             text NOT NULL,
	namespace        text NOT NULL,
	name             text NOT NULL,
	uid              text NOT NULL DEFAULT '',
	next_due         timestamptz,
	audited_at       timestamptz,
	planners_version text NOT NULL DEFAULT '',
	handled_rv       text NOT NULL DEFAULT '',
	refs             jsonb,
	PRIMARY KEY (kind, namespace, name)
);
CREATE INDEX IF NOT EXISTS progress_next_due ON library.progress (next_due) WHERE next_due IS NOT NULL;
-- The ADR-0025 batch, C1: the keys the loop wakes for an object (a delete
-- found by an anti-join wakes them), and the audit lane's order.
ALTER TABLE library.progress ADD COLUMN IF NOT EXISTS parents text[] NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS progress_audited ON library.progress (audited_at NULLS FIRST);
-- passed_at: when a pass of the key was last recorded (the flush's time): an
-- audit pass that writes tells a key no pass reached since the latest start
-- from one an event mapping missed in steady state (the architect's
-- condition B, 2026-12-02).
ALTER TABLE library.progress ADD COLUMN IF NOT EXISTS passed_at timestamptz;

-- audit_request: the on-demand audit (the ADR-0025 batch, C9). One row:
-- 'manager library audit' writes requested_at; the leader's pacer reads it
-- once a minute, passes every key once and stamps done_at.
CREATE TABLE IF NOT EXISTS library.audit_request (
	one          boolean PRIMARY KEY DEFAULT true CHECK (one),
	requested_at timestamptz NOT NULL,
	done_at      timestamptz
);
-- Where the walk stands, a few pages behind it: a restart resumes there.
ALTER TABLE library.audit_request ADD COLUMN IF NOT EXISTS after_kind text NOT NULL DEFAULT '';
ALTER TABLE library.audit_request ADD COLUMN IF NOT EXISTS after_namespace text NOT NULL DEFAULT '';
ALTER TABLE library.audit_request ADD COLUMN IF NOT EXISTS after_name text NOT NULL DEFAULT '';

-- The change feed: one entry per write. body is the object as it was, kept
-- for a delete only (the row is gone).
CREATE TABLE IF NOT EXISTS library.change (
	kind      text   NOT NULL,
	seq       bigint NOT NULL,
	namespace text   NOT NULL,
	name      text   NOT NULL,
	op        "char" NOT NULL,
	body      jsonb,
	at        timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (kind, seq)
);

-- stamp runs before every write to a kind's table, whoever makes it: it
-- drops an update that changes nothing, takes the kind's next sequence
-- number as the row's version, records the change and wakes the listeners.
-- It runs as its owner (the manager's role), so a role that may write a
-- kind's table and nothing else still moves the head and the feed.
CREATE OR REPLACE FUNCTION library.stamp() RETURNS trigger LANGUAGE plpgsql
	SECURITY DEFINER SET search_path = library, pg_temp AS $$
DECLARE
	s bigint;
BEGIN
	IF TG_OP = 'UPDATE' AND NEW.body IS NOT DISTINCT FROM OLD.body AND NEW.status IS NOT DISTINCT FROM OLD.status
		AND NEW.managed IS NOT DISTINCT FROM OLD.managed
		AND NEW.namespace = OLD.namespace AND NEW.name = OLD.name THEN
		RETURN NULL;
	END IF;
	UPDATE library.head SET seq = seq + 1 WHERE kind = TG_ARGV[0] RETURNING seq INTO s;
	IF s IS NULL THEN
		RAISE EXCEPTION 'library.head has no row for kind %', TG_ARGV[0];
	END IF;
	IF TG_OP = 'DELETE' THEN
		INSERT INTO library.change (kind, seq, namespace, name, op, body)
			VALUES (TG_ARGV[0], s, OLD.namespace, OLD.name, 'D',
				CASE WHEN OLD.status IS NULL THEN OLD.body ELSE OLD.body || jsonb_build_object('status', OLD.status) END);
		PERFORM pg_notify('library', TG_ARGV[0]);
		RETURN OLD;
	END IF;
	NEW.version := s;
	INSERT INTO library.change (kind, seq, namespace, name, op)
		VALUES (TG_ARGV[0], s, NEW.namespace, NEW.name, CASE TG_OP WHEN 'INSERT' THEN 'A' ELSE 'M' END);
	PERFORM pg_notify('library', TG_ARGV[0]);
	RETURN NEW;
END $$;
`

// kindDDL is one kind's table: the object in three columns. body is the
// object without its status, its resourceVersion and its ownership records;
// status is its status, apart so that a role may be granted the one and not
// the other (the ui writes spec and metadata, never status); managed is the
// ownership records.
const kindDDL = `
CREATE TABLE IF NOT EXISTS library.%[1]s (
	namespace text   NOT NULL,
	name      text   NOT NULL,
	version   bigint NOT NULL DEFAULT 0,
	body      jsonb  NOT NULL,
	status    jsonb,
	managed   jsonb  NOT NULL DEFAULT '[]'::jsonb,
	PRIMARY KEY (namespace, name)
);
INSERT INTO library.head (kind) VALUES ('%[2]s') ON CONFLICT DO NOTHING;
CREATE OR REPLACE TRIGGER stamp BEFORE INSERT OR UPDATE OR DELETE ON library.%[1]s
	FOR EACH ROW EXECUTE FUNCTION library.stamp('%[2]s');
`

// migrate makes the store's schema and grants the roles their share of it,
// in one transaction under the migration lock. With scripted, a database
// that holds this build's schema already is sent the grants alone.
func (s *Store) migrate(ctx context.Context, scripted bool, uiRole, readRole string) error {
	start := time.Now()
	revision, err := Revision(s.schemas)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("library: migrate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(migrationLock)); err != nil {
		return fmt.Errorf("library: migrate: %w", err)
	}
	made := false
	if scripted {
		if made, err = script.Marked(ctx, tx, PostgresSchema, revision); err != nil {
			return fmt.Errorf("library: migrate: %w", err)
		}
	}
	if !made {
		if err := s.schema(ctx, tx); err != nil {
			return err
		}
		if err := script.MarkIn(ctx, tx, PostgresSchema, revision); errors.Is(err, script.ErrNotMarked) {
			// The schema is migrated all the same; a start that trusts
			// the revision (Options.Scripted) migrates it again.
			logging.FromContext(ctx).WarnContext(ctx, "the library store's schema is migrated and holds no revision", "err", err)
		} else if err != nil {
			return fmt.Errorf("library: migrate: %w", err)
		}
	}
	for _, g := range []struct {
		role  string
		write bool
	}{{readRole, false}, {uiRole, true}} {
		if err := s.grant(ctx, tx, g.role, g.write); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("library: migrate: %w", err)
	}
	if made {
		logging.FromContext(ctx).InfoContext(ctx, "the library store's schema came with the database; nothing is migrated", "revision", revision)
		return nil
	}
	// A start that makes an index builds it here, with writes to its table
	// held: how long says whether one did.
	logging.FromContext(ctx).InfoContext(ctx, "the library store is migrated", "seconds", time.Since(start).Seconds(), "revision", revision)
	return nil
}

// schema sends what the store's schema lacks of the registry's: on a
// database that holds none of it, all of it, which is what [Script] writes
// down. Every statement it executes takes no argument, for that reason.
func (s *Store) schema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, baseDDL); err != nil {
		return fmt.Errorf("library: migrate: %w", err)
	}
	if _, err := tx.ExecContext(ctx, ixStateDDL); err != nil {
		return fmt.Errorf("library: migrate: %w", err)
	}
	if _, err := tx.ExecContext(ctx, eventDDL); err != nil {
		return fmt.Errorf("library: migrate: %w", err)
	}
	for _, sch := range s.schemas.Sorted() {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(kindDDL, sch.Table, sch.GVK.Kind)); err != nil {
			return fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
		}
		// Its typed columns, in one ALTER when they changed (typed.go).
		if err := s.migrateTyped(ctx, tx, sch); err != nil {
			return fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
		}
		// Its event trigger, from the columns that name an event.
		if err := s.migrateEvents(ctx, tx, sch); err != nil {
			return fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
		}
		// Its index table (the ADR-0025 batch, B2), which the leader's
		// indexer fills from the feed.
		for _, stmt := range sch.ixDDL() {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("library: migrate %s: index table: %w", sch.GVK.Kind, err)
			}
		}
		// One index per selectable field, so a list by one reads the rows
		// it answers with (selectableIndexes). The first migration of a
		// full table builds them, a few seconds for the largest; after
		// that the statement finds them there.
		for _, ix := range sch.selectableIndexes() {
			stmt := `CREATE INDEX IF NOT EXISTS ` + pgx.Identifier{ix.name}.Sanitize() + ` ON library.` + sch.Table + ` ((` + ix.expr + `))`
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("library: migrate %s: index %s: %w", sch.GVK.Kind, ix.name, err)
			}
		}
		// One over the kind's versions: a start reads the rows written
		// since its floor (WHERE version > $1), however long ago that was.
		vstmt := `CREATE INDEX IF NOT EXISTS ` + pgx.Identifier{sch.VersionIndexName()}.Sanitize() + ` ON library.` + sch.Table + ` (version)`
		if _, err := tx.ExecContext(ctx, vstmt); err != nil {
			return fmt.Errorf("library: migrate %s: index %s: %w", sch.GVK.Kind, sch.VersionIndexName(), err)
		}
		// And one over the owners each object names, so that the objects
		// of a deleted owner are looked up (OwnedBySQL, the collector's).
		stmt := `CREATE INDEX IF NOT EXISTS ` + pgx.Identifier{sch.OwnersIndexName()}.Sanitize() + ` ON library.` + sch.Table +
			` USING gin ((` + OwnersExpr + `) jsonb_path_ops)`
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("library: migrate %s: index %s: %w", sch.GVK.Kind, sch.OwnersIndexName(), err)
		}
	}
	return nil
}

// grant gives role its share of the library: every table to read, and with
// write an object's row to insert and delete and its body and ownership
// records to update -- never its status. A role that does not exist is
// skipped: the operator has not made it, and the manager cannot.
func (s *Store) grant(ctx context.Context, tx *sql.Tx, role string, write bool) error {
	if role == "" {
		return nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&exists); err != nil {
		return fmt.Errorf("library: grant to %s: %w", role, err)
	}
	if !exists {
		logging.FromContext(ctx).Warn("the library store's role does not exist; nothing is granted to it", "role", role)
		return nil
	}
	r := pgx.Identifier{role}.Sanitize()
	stmts := []string{
		`GRANT USAGE ON SCHEMA library TO ` + r,
		`GRANT SELECT ON library.head, library.change, library.event TO ` + r,
	}
	for _, sch := range s.schemas.Sorted() {
		t := `library.` + sch.Table
		stmts = append(stmts, `GRANT SELECT ON `+t+` TO `+r)
		if write {
			stmts = append(stmts,
				`GRANT INSERT (namespace, name, body, managed), UPDATE (body, managed), DELETE ON `+t+` TO `+r)
		}
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("library: grant to %s: %w", role, err)
		}
	}
	return nil
}

// objectSQL is the object a row holds, as one JSON document: its body with
// its status laid in. alias is the row's table alias with its dot, or empty.
func objectSQL(alias string) string {
	return `CASE WHEN ` + alias + `status IS NULL THEN ` + alias + `body ELSE ` + alias + `body || jsonb_build_object('status', ` + alias + `status) END`
}

// row is one object as stored.
type row struct {
	version int64
	body    []byte
	managed []byte
}

// object decodes the row into the object a reader gets: the body with the
// version as its resourceVersion, and the ownership records when asked for.
func (r *row) object(withManaged bool) (*unstructured.Unstructured, error) {
	content := map[string]any{}
	if err := utiljson.Unmarshal(r.body, &content); err != nil {
		return nil, fmt.Errorf("library: decode a row: %w", err)
	}
	u := &unstructured.Unstructured{Object: content}
	u.SetResourceVersion(strconv.FormatInt(r.version, 10))
	if withManaged && len(r.managed) > 0 {
		var managed []any
		if err := utiljson.Unmarshal(r.managed, &managed); err != nil {
			return nil, fmt.Errorf("library: decode a row's ownership records: %w", err)
		}
		if len(managed) > 0 {
			if err := unstructured.SetNestedSlice(u.Object, managed, "metadata", "managedFields"); err != nil {
				return nil, fmt.Errorf("library: %w", err)
			}
		}
	}
	return u, nil
}

// querier is what a row read needs: the database or one transaction of it.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// read is the row of one object, nil when there is none. forUpdate locks it
// to the transaction.
func (s *Store) read(ctx context.Context, q querier, sch *Schema, namespace, name string, forUpdate bool) (*row, error) {
	query := `SELECT version, ` + objectSQL("") + `, managed FROM library.` + sch.Table + ` WHERE namespace = $1 AND name = $2`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	var r row
	err := q.QueryRowContext(ctx, query, namespace, name).Scan(&r.version, &r.body, &r.managed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("library: read %s %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	return &r, nil
}

// errExists is an insert that met a row of the same name.
var errExists = errors.New("library: the row exists")

// stored is an object split into its row's columns.
type stored struct {
	body, status, managed []byte
}

// statusArg is the status column's value: NULL for an object with none.
func (c stored) statusArg() any {
	if len(c.status) == 0 {
		return nil
	}
	return string(c.status)
}

func (s *Store) insert(ctx context.Context, tx *sql.Tx, sch *Schema, namespace, name string, c stored) (int64, error) {
	var version int64
	err := tx.QueryRowContext(ctx,
		// A new object has no status (the main resource never sets one), and
		// the statement names no status column: the ui's role may not.
		`INSERT INTO library.`+sch.Table+` (namespace, name, body, managed) VALUES ($1, $2, $3::jsonb, $4::jsonb) RETURNING version`,
		namespace, name, string(c.body), string(c.managed)).Scan(&version)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return 0, errExists
	}
	if err != nil {
		return 0, fmt.Errorf("library: insert %s %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	return version, nil
}

// update writes a locked row. changed is false when the trigger found the
// write changed nothing; the row's version then stands.
//
// It sets only the columns the write changed: a writer whose role may not
// set status (the ui's) never names that column.
func (s *Store) update(ctx context.Context, tx *sql.Tx, sch *Schema, namespace, name string, c, was stored) (version int64, changed bool, err error) {
	sets, args := []string{}, []any{namespace, name}
	set := func(column string, value any) {
		args = append(args, value)
		sets = append(sets, fmt.Sprintf("%s = $%d::jsonb", column, len(args)))
	}
	if !bytes.Equal(c.body, was.body) {
		set("body", string(c.body))
	}
	if !bytes.Equal(c.status, was.status) {
		set("status", c.statusArg())
	}
	if !bytes.Equal(c.managed, was.managed) {
		set("managed", string(c.managed))
	}
	if len(sets) == 0 {
		return 0, false, nil
	}
	err = tx.QueryRowContext(ctx,
		`UPDATE library.`+sch.Table+` SET `+strings.Join(sets, ", ")+` WHERE namespace = $1 AND name = $2 RETURNING version`,
		args...).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("library: update %s %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	return version, true, nil
}

// remove deletes a locked row and answers the sequence number of the delete.
func (s *Store) remove(ctx context.Context, tx *sql.Tx, sch *Schema, namespace, name string) (int64, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM library.`+sch.Table+` WHERE namespace = $1 AND name = $2`, namespace, name); err != nil {
		return 0, fmt.Errorf("library: delete %s %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	// The transaction holds the kind's head row since the trigger ran, so
	// the sequence it reads is its own delete's.
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT seq FROM library.head WHERE kind = $1`, sch.GVK.Kind).Scan(&seq); err != nil {
		return 0, fmt.Errorf("library: delete %s %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	return seq, nil
}

// Get reads one object. withManaged adds its ownership records.
func (s *Store) Get(ctx context.Context, sch *Schema, namespace, name string, withManaged bool) (*unstructured.Unstructured, error) {
	r, err := s.read(ctx, s.db, sch, namespace, name, false)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, notFound(sch, name)
	}
	return r.object(withManaged)
}

// Raw is one object as its stored JSON and its version: what a reader that
// decodes into its own type wants, with no map in between.
type Raw struct {
	Namespace, Name string
	Version         int64
	Body            []byte
	// Managed is the object's ownership records, when the read asked for
	// them: a read of the store itself answers them as the apiserver does,
	// and a cache's feed leaves them out.
	Managed []byte
}

// content is the object as a map, decoded from Body.
func (r *Raw) content() (map[string]any, error) {
	var content map[string]any
	if err := utiljson.Unmarshal(r.Body, &content); err != nil {
		return nil, fmt.Errorf("library: decode %s/%s: %w", r.Namespace, r.Name, err)
	}
	return content, nil
}

// GetRaw reads one object's stored JSON, with its ownership records.
func (s *Store) GetRaw(ctx context.Context, sch *Schema, namespace, name string) (Raw, error) {
	r, err := s.read(ctx, s.db, sch, namespace, name, false)
	if err != nil {
		return Raw{}, err
	}
	if r == nil {
		return Raw{}, notFound(sch, name)
	}
	return Raw{Namespace: namespace, Name: name, Version: r.version, Body: r.body, Managed: r.managed}, nil
}

// ListRaw reads every object of a kind (of one namespace when it is named)
// in one snapshot, with the kind's sequence at that snapshot: the list's
// resourceVersion, from which a watch continues with nothing lost.
func (s *Store) ListRaw(ctx context.Context, sch *Schema, namespace string) (items []Raw, version int64, err error) {
	version, err = s.scan(ctx, sch, namespace, selection{}, false, func(r Raw) error {
		items = append(items, r)
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	sort.Slice(items, func(i, j int) bool { return listKey(items[i]) < listKey(items[j]) })
	return items, version, nil
}

// Keys answers the keys of the objects of a kind (of one namespace when it
// is named) that the selectors pick, read from the database alone: no body
// or status is read, and a selector the database cannot apply in full is
// refused with ErrNotIndexed rather than read and filtered (the ADR-0025
// batch, B1). They come in the apiserver's order.
func (s *Store) Keys(ctx context.Context, sch *Schema, namespace string, f fields.Selector, l labels.Selector) ([]types.NamespacedName, error) {
	return s.keysOf(ctx, sch, namespace, selection{fields: f, labels: l})
}

// keysOf is Keys of a selection, its index requirements answered from the
// kind's index table (E5).
func (s *Store) keysOf(ctx context.Context, sch *Schema, namespace string, sel selection) ([]types.NamespacedName, error) {
	q, args, err := sch.keysQuery(namespace, sel)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("library: keys of %s: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = rows.Close() }()
	var out []types.NamespacedName
	for rows.Next() {
		var k types.NamespacedName
		if err := rows.Scan(&k.Namespace, &k.Name); err != nil {
			return nil, fmt.Errorf("library: keys of %s: %w", sch.GVK.Kind, err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library: keys of %s: %w", sch.GVK.Kind, err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Namespace+"/"+out[i].Name < out[j].Namespace+"/"+out[j].Name })
	return out, nil
}

// listKey orders a list as the apiserver orders one: by the object's key in
// its storage, "<namespace>/<name>", byte by byte. The database is not
// asked to order (its collation is not that order, and ordering a kind's
// rows there sorts their documents on disk: 159 MB for the MediaFiles of
// talos, 2026-11-26); the reader sorts what it kept.
func listKey(r Raw) string { return r.Namespace + "/" + r.Name }

// scan reads, in one snapshot, the rows of a kind that sel can pick, and
// hands each to visit as it arrives: no row is held here, so what a reader
// keeps is what it chose to. It answers the kind's sequence at the
// snapshot, the list's resourceVersion.
//
// The database applies what it can of sel (Schema.narrow), so visit may see
// a row sel does not match and must ask sel.matches; it sees every row sel
// does match. A list that named a selectable field once read every row of
// the table to keep a handful: the transcode ledger's seven lists by phase
// read all 33,822 MediaFiles of talos each, 205 MB a list, every five
// minutes (2026-11-26).
func (s *Store) scan(ctx context.Context, sch *Schema, namespace string, sel selection, withManaged bool, visit func(Raw) error) (version int64, err error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return 0, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRowContext(ctx, `SELECT seq FROM library.head WHERE kind = $1`, sch.GVK.Kind).Scan(&version); err != nil {
		return 0, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
	}
	managed := `NULL::jsonb`
	if withManaged {
		managed = `managed`
	}
	query := `SELECT namespace, name, version, ` + objectSQL("") + `, ` + managed + ` FROM library.` + sch.Table
	var a sqlArgs
	var conds []string
	if namespace != "" {
		conds = append(conds, `namespace = `+a.add(namespace))
	}
	conds = append(conds, sch.narrow(sel, &a)...)
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	rows, err := tx.QueryContext(ctx, query, a.args...)
	if err != nil {
		return 0, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = rows.Close() }()
	read := 0
	defer func() { metrics.LibraryListRows.WithLabelValues(sch.GVK.Kind).Add(float64(read)) }()
	for rows.Next() {
		var r Raw
		if err := rows.Scan(&r.Namespace, &r.Name, &r.Version, &r.Body, &r.Managed); err != nil {
			return 0, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
		}
		read++
		if err := visit(r); err != nil {
			return 0, err
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
	}
	return version, nil
}

// Snapshot visits every row of sch's kind in namespace ("" for all), with
// no ownership records, in one repeatable-read snapshot, and answers the
// kind's head at it: the start of a reader that holds the kind and then
// follows its feed from that head (libview), so nothing committed between
// the two is missed or applied twice.
func (s *Store) Snapshot(ctx context.Context, sch *Schema, namespace string, visit func(Raw) error) (int64, error) {
	return s.scan(ctx, sch, namespace, selection{}, false, visit)
}

// Decode decodes raw into obj, with raw's version as its resourceVersion.
func Decode(raw Raw, obj client.Object) error { return decodeInto(raw, obj) }

// listObjects is the objects of a kind that sel matches, decoded one row at
// a time and in the apiserver's order, with the kind's sequence at their
// snapshot.
func (s *Store) listObjects(ctx context.Context, sch *Schema, namespace string, sel selection, withManaged bool, decode func(Raw) (client.Object, error)) ([]runtime.Object, int64, error) {
	type keyed struct {
		key string
		obj runtime.Object
	}
	var kept []keyed
	version, err := s.scan(ctx, sch, namespace, sel, withManaged, func(raw Raw) error {
		obj, err := decode(raw)
		if err != nil {
			return err
		}
		ok, err := sel.matches(sch, raw, obj)
		if err != nil {
			return err
		}
		if ok {
			kept = append(kept, keyed{key: listKey(raw), obj: obj})
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].key < kept[j].key })
	items := make([]runtime.Object, len(kept))
	for i := range kept {
		items[i] = kept[i].obj
	}
	return items, version, nil
}
