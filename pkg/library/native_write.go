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

	"github.com/jackc/pgx/v5"
)

// insertRows writes a new object's rows, its parent's first (the trigger
// stamps it), in one batch.
func insertRows(ctx context.Context, tx pgx.Tx, l *Layout, rows Rows) error {
	b := &pgx.Batch{}
	n := 0
	for _, t := range l.Tables() {
		for _, r := range rows[t.Name] {
			var cols, marks []string
			var args []any
			// Every column is sent, NULLs too: a column's DEFAULT is for
			// rows written before it was added, never for an object that
			// left the field out.
			for _, c := range t.Columns {
				v := r[c.Name]
				if t == l.Parent && (c.Name == "version" || c.Name == "deleted_seq") {
					continue
				}
				cols = append(cols, Quote(c.Name))
				args = append(args, v)
				marks = append(marks, fmt.Sprintf("$%d", len(args)))
			}
			b.Queue(`INSERT INTO library.`+t.Name+` (`+strings.Join(cols, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, args...)
			n++
		}
	}
	br := tx.SendBatch(ctx, b)
	defer func() { _ = br.Close() }()
	for range n {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return nil
}
