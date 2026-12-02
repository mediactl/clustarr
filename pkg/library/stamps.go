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
	"fmt"
	"strings"
)

// checkStamps refuses a kind's table that is there without its stamp
// trigger enabled, without it a write takes no
// version and the feed tells nothing, and nothing else shows it (a hand
// repair that failed between turning it off and on).
func (s *Store) checkStamps(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `
SELECT c.relname, coalesce(t.tgenabled::text, '')
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'library'
LEFT JOIN pg_trigger t ON t.tgrelid = c.oid AND t.tgname = 'stamp'
WHERE c.relkind = 'r'`)
	if err != nil {
		return fmt.Errorf("library: check the stamps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	stamp := map[string]string{}
	for rows.Next() {
		var table, enabled string
		if err := rows.Scan(&table, &enabled); err != nil {
			return fmt.Errorf("library: check the stamps: %w", err)
		}
		stamp[table] = enabled
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var off []string
	for _, sch := range s.schemas.Sorted() {
		if enabled, there := stamp[sch.Table]; there && enabled != "O" {
			off = append(off, sch.Table)
		}
	}
	if len(off) > 0 {
		return fmt.Errorf("library: the stamp trigger of %s is missing or disabled: a write would take no version", strings.Join(off, ", "))
	}
	return nil
}
