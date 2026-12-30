/*
Copyright (C) 2026 The Clustarr Authors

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

	"github.com/mediactl/clustarr/pkg/postgres/script"
)

// Script is the SQL that makes the store's schema in a database that holds
// none of it: every statement a migration sends to an empty database, in its
// order, and then the schema's [Revision]. It is the migration's own
// statements, written down by running it against nothing (pkg/postgres/script),
// so it cannot say anything the migration does not.
//
// It is for what makes the database to run instead of the manager's start: a
// CloudNativePG Cluster's bootstrap.initdb.postInitApplicationSQLRefs
// (pkg/postgres/cnpg). It runs once, as the role that is to own the store,
// in a database that holds no library schema; it grants nothing, because the
// roles a grant names are the install's and a start of the manager gives
// them their share ([Options.UIRole]). A database it was not run in, or was
// run in by an older build, is migrated by a start as it always was
// ([Options.Scripted]).
func Script(schemas Schemas) (string, error) {
	statements, err := statements(schemas)
	if err != nil {
		return "", err
	}
	return script.Text(append(statements, script.Mark(PostgresSchema, script.Revision(statements)))), nil
}

// Revision names the schema this build makes of schemas: the hash of
// [Script]'s statements. A migration writes it as the comment of the
// library schema, and a database that holds it holds this build's schema.
func Revision(schemas Schemas) (string, error) {
	statements, err := statements(schemas)
	if err != nil {
		return "", err
	}
	return script.Revision(statements), nil
}

// statements are what [Store.schema] sends to a database that holds nothing.
func statements(schemas Schemas) ([]string, error) {
	if schemas == nil {
		var err error
		if schemas, err = Embedded(); err != nil {
			return nil, err
		}
	}
	// No logger and no deadline: nothing is waited for, and what a real
	// migration reports (an ALTER's seconds) is not news here.
	out, err := script.Record(context.Background(), func(ctx context.Context, db *sql.DB) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		s := &Store{db: db, schemas: schemas, scripting: true}
		if err := s.schema(ctx, tx); err != nil {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		return nil, fmt.Errorf("library: write the schema down: %w", err)
	}
	return out, nil
}
