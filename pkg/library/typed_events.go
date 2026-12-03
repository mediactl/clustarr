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
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// The event outbox (design 2026-12-03-library-typed-columns-design.md, phase
// 2): a column of the registry that names an Event is watched. A write that
// moves its value -- an INSERT that gives it one counts as a move from NULL --
// writes one row to library.event in the write's own transaction, and wakes
// the listeners on the channel library_event. The manager's leader relays
// the rows to the bus (pkg/library/librelay) as
// clustarr.library.<kind>.<event>.
//
// The trigger is generated from the registry and kept in step with it by the
// same rule as a column: the function's comment holds the hash of its
// source, and a changed set of evented columns is a CREATE OR REPLACE. A kind
// with none has no trigger and no function.
//
// A DELETE fires no event: the change feed already says an object is gone,
// and a deleted row has no new value to speak of.
//
// Order. Rows of one kind are inserted by AFTER triggers, behind the BEFORE
// stamp trigger that holds the kind's head row locked until the transaction
// ends. So within a kind, seq order is commit order, and a reader that has
// read to seq N has missed nothing below it -- the property that lets the
// relay keep one cursor per kind rather than read a global bigserial, whose
// commit order is not its allocation order.

// eventDDL is the outbox, made before any kind's trigger needs it.
const eventDDL = `
CREATE TABLE IF NOT EXISTS library.event (
	seq       bigserial PRIMARY KEY,
	kind      text   NOT NULL,
	namespace text   NOT NULL,
	name      text   NOT NULL,
	event     text   NOT NULL,
	old       text,
	new       text,
	version   bigint NOT NULL,
	at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS event_kind_seq ON library.event (kind, seq);
CREATE INDEX IF NOT EXISTS event_at ON library.event (at);
`

// eventsPrefix starts the comment of an events function the registry owns.
const eventsPrefix = "clustarr:events:"

// EventColumns are the kind's evented columns: the typed columns that name
// an Event.
func (s *Schema) EventColumns() []TypedColumn {
	var out []TypedColumn
	for _, c := range s.typed {
		if c.Event != "" {
			out = append(out, c.TypedColumn)
		}
	}
	return out
}

func (s *Schema) eventsFunction() string { return "events_" + s.Table }

// eventsSource is the trigger function's source for the kind, or "" when it
// has no evented column.
func (s *Schema) eventsSource() string {
	cols := s.EventColumns()
	if len(cols) == 0 {
		return ""
	}
	kind := "'" + strings.ReplaceAll(s.GVK.Kind, "'", "''") + "'"
	// A text column behind a selectable field is '' when its field is absent
	// (typedExpression): for an event that is no value, so text is compared
	// and carried through NULLIF.
	val := func(row string, c TypedColumn) string {
		v := row + "." + pgIdent(c.Name)
		if c.Type == TypeText {
			return "NULLIF(" + v + ", '')"
		}
		return v
	}
	insert := func(c TypedColumn, old string) string {
		return `INSERT INTO library.event (kind, namespace, name, event, old, new, version)
				VALUES (` + kind + `, NEW.namespace, NEW.name, '` + c.Event + `', ` + old + `, ` + val("NEW", c) + `::text, NEW.version);
				moved := true;`
	}
	var b strings.Builder
	b.WriteString("\nDECLARE\n\tmoved boolean := false;\nBEGIN\n\tIF TG_OP = 'INSERT' THEN\n")
	for _, c := range cols {
		fmt.Fprintf(&b, "\t\tIF %s IS NOT NULL THEN\n\t\t\t%s\n\t\tEND IF;\n", val("NEW", c), insert(c, "NULL"))
	}
	b.WriteString("\tELSE\n")
	for _, c := range cols {
		fmt.Fprintf(&b, "\t\tIF %s IS DISTINCT FROM %s THEN\n\t\t\t%s\n\t\tEND IF;\n",
			val("NEW", c), val("OLD", c), insert(c, val("OLD", c)+"::text"))
	}
	b.WriteString("\tEND IF;\n\tIF moved THEN\n\t\tPERFORM pg_notify('library_event', " + kind + ");\n\tEND IF;\n\tRETURN NULL;\nEND ")
	return b.String()
}

// migrateEvents brings the kind's event trigger to the registry's: the
// function made or replaced when its source's hash differs from the one in
// its comment, the trigger (re)made, and both dropped when no column is
// evented.
func (s *Store) migrateEvents(ctx context.Context, tx *sql.Tx, sch *Schema) error {
	fn := "library." + pgIdent(sch.eventsFunction())
	table := "library." + pgIdent(sch.Table)
	src := sch.eventsSource()
	if src == "" {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS events ON `+table); err != nil {
			return fmt.Errorf("drop the events trigger: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DROP FUNCTION IF EXISTS `+fn+`()`); err != nil {
			return fmt.Errorf("drop the events function: %w", err)
		}
		return nil
	}
	sum := sha256.Sum256([]byte(src))
	stamp := eventsPrefix + hex.EncodeToString(sum[:])
	var have sql.NullString
	if err := tx.QueryRowContext(ctx, `
		SELECT d.description FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace AND n.nspname = 'library'
		LEFT JOIN pg_description d ON d.objoid = p.oid AND d.classoid = 'pg_proc'::regclass AND d.objsubid = 0
		WHERE p.proname = $1`, sch.eventsFunction()).Scan(&have); err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("read the events function: %w", err)
	}
	if !have.Valid || have.String != stamp {
		// SECURITY DEFINER as stamp is: a role that may write the kind's
		// table and nothing else still writes the outbox.
		if _, err := tx.ExecContext(ctx, `CREATE OR REPLACE FUNCTION `+fn+`() RETURNS trigger LANGUAGE plpgsql
			SECURITY DEFINER SET search_path = library, pg_temp AS $fn$`+src+`$fn$`); err != nil {
			return fmt.Errorf("make the events function: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `COMMENT ON FUNCTION `+fn+`() IS '`+stamp+`'`); err != nil {
			return fmt.Errorf("comment the events function: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE OR REPLACE TRIGGER events AFTER INSERT OR UPDATE ON `+table+
		` FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		return fmt.Errorf("make the events trigger: %w", err)
	}
	return nil
}

// OutboxEvent is one row of library.event: a typed column of an object that
// moved. Old and New are the column as text ("true", "Failed"), empty when
// NULL.
type OutboxEvent struct {
	Seq             int64
	Kind            string
	Namespace, Name string
	Event           string
	Old, New        string
	Version         int64
	At              time.Time
}

// Events reads the kind's outbox rows after seq, oldest first, at most
// limit.
func (s *Store) Events(ctx context.Context, kind string, after int64, limit int) ([]OutboxEvent, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, namespace, name, event, COALESCE(old, ''), COALESCE(new, ''), version, at
		FROM library.event WHERE kind = $1 AND seq > $2 ORDER BY seq LIMIT $3`, kind, after, limit)
	if err != nil {
		return nil, fmt.Errorf("library: read the %s events: %w", kind, err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutboxEvent
	for rows.Next() {
		e := OutboxEvent{Kind: kind}
		if err := rows.Scan(&e.Seq, &e.Namespace, &e.Name, &e.Event, &e.Old, &e.New, &e.Version, &e.At); err != nil {
			return nil, fmt.Errorf("library: read the %s events: %w", kind, err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library: read the %s events: %w", kind, err)
	}
	return out, nil
}

// EventHead is the sequence of the kind's newest outbox row, 0 when it has
// none.
func (s *Store) EventHead(ctx context.Context, kind string) (int64, error) {
	var seq int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(max(seq), 0) FROM library.event WHERE kind = $1`, kind).Scan(&seq); err != nil {
		return 0, fmt.Errorf("library: read the %s events' head: %w", kind, err)
	}
	return seq, nil
}

// SubscribeEvents answers a channel signalled after a write that made an
// outbox row of kind commits, and whenever the listener cannot tell; stop
// releases it.
func (s *Store) SubscribeEvents(kind string) (wake <-chan struct{}, stop func()) {
	return s.subscribe(eventWakeKey(kind))
}

// eventWakeKey keeps the event channel's watchers apart from the feed's: a
// kind's name is capitalised, and this key is not one.
func eventWakeKey(kind string) string { return "event/" + kind }
