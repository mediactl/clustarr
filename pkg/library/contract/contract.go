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

// Package contract is library_v1, the views cluster-plex reads the native
// library store through (the native-columns design, section 4).
package contract

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
)

// V1 is library_v1's definition. cluster-plex's tests read this file from
// the sibling checkout.
//
//go:embed v1.sql
var V1 string

// Schema is the contract's schema.
const Schema = "library_v1"

// Apply makes or replaces the views in tx.
func Apply(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, V1); err != nil {
		return fmt.Errorf("library: the %s contract: %w", Schema, err)
	}
	return nil
}
