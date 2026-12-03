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
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// How a RowQuery reads a path that has a typed column (typed.go). The answer
// of every clause is the one the JSON read of the same path gave: the column
// is that read, computed once at the write. Where the two could differ for a
// value the CRD allows, the clause reads the JSON.
//
//   - A column behind a selectable field is COALESCEd to '' (absent reads as
//     ''), so an order or a value list naming '' read the JSON, and OrAbsent
//     tests col = '' (the index) and the JSON read (told apart from a
//     stored '').
//   - A number or boolean column is NULL for a value of another type, which
//     the JSON text read would have compared as text; the CRD admits none.

// typedAt is the typed column that reads path, or nil when none does (or
// when the schema reads JSON only, for tests that hold the two against each
// other).
func (s *Schema) typedAt(path string) *typedColumn {
	if s.jsonReads {
		return nil
	}
	for i := range s.typed {
		if s.typed[i].Path == path {
			return &s.typed[i]
		}
	}
	return nil
}

// searchExpr is the text a Search reads at path.
func (s *Schema) searchExpr(path string) (string, error) {
	if c := s.typedAt(path); c != nil && c.Type == TypeText {
		return pgIdent(c.Name), nil
	}
	return pathExpr(path, true)
}

// canonicalInt is v as the integer the database holds, when v is exactly the
// text a JSON integer reads as (no sign, zeros or space a number does not
// have): any other value never equalled a JSON number's text.
func canonicalInt(v string) (int64, bool) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != v {
		return 0, false
	}
	return n, true
}

// whereExpr is the condition of one RowMatch.
func (s *Schema) whereExpr(m RowMatch, args *sqlArgs) (string, error) {
	jsonExpr, err := pathExpr(m.Path, true)
	if err != nil {
		return "", err
	}
	c := s.typedAt(m.Path)
	var any []string
	if len(m.Values) > 0 {
		switch {
		case c == nil || (c.selector && slices.Contains(m.Values, "")):
			any = append(any, `(`+jsonExpr+`) IN (`+marks(args, m.Values, "")+`)`)
		case c.Type == TypeText:
			any = append(any, pgIdent(c.Name)+` IN (`+marks(args, m.Values, "")+`)`)
		case c.Type == TypeBoolean:
			var vals []string
			for _, v := range m.Values {
				if v == "true" || v == "false" {
					vals = append(vals, v)
				}
			}
			if len(vals) == 0 {
				any = append(any, `false`)
				break
			}
			ph := make([]string, len(vals))
			for i, v := range vals {
				ph[i] = args.add(v == "true")
			}
			any = append(any, pgIdent(c.Name)+` IN (`+strings.Join(ph, ", ")+`)`)
		default: // integer, bigint
			var ph []string
			for _, v := range m.Values {
				if n, ok := canonicalInt(v); ok {
					ph = append(ph, args.add(n)+`::bigint`)
				}
			}
			if len(ph) == 0 {
				any = append(any, `false`)
				break
			}
			any = append(any, pgIdent(c.Name)+` IN (`+strings.Join(ph, ", ")+`)`)
		}
	}
	if m.OrAbsent {
		switch {
		case c == nil:
			any = append(any, `(`+jsonExpr+`) IS NULL`)
		case c.selector:
			// The column reads '' for absent, and for a stored '' too: the
			// JSON read tells them apart, after the index has narrowed.
			any = append(any, `(`+pgIdent(c.Name)+` = '' AND (`+jsonExpr+`) IS NULL)`)
		default:
			any = append(any, pgIdent(c.Name)+` IS NULL`)
		}
	}
	if len(any) == 0 {
		return "", apierrors.NewBadRequest(fmt.Sprintf("library: a match of %s names no value", m.Path))
	}
	return `(` + strings.Join(any, ` OR `) + `)`, nil
}

func marks(args *sqlArgs, vals []string, cast string) string {
	ph := make([]string, len(vals))
	for i, v := range vals {
		ph[i] = args.add(v) + cast
	}
	return strings.Join(ph, ", ")
}

// numericOf reads text expr as a number; a value that is no number is none.
func numericOf(expr string) string {
	return `(CASE WHEN (` + expr + `) ~ '^-?[0-9]+(\.[0-9]+)?$' THEN (` + expr + `)::numeric END)`
}

// orderExpr is the expression an OrderBy sorts by.
func (s *Schema) orderExpr(o RowOrder) (string, error) {
	jsonExpr, err := pathExpr(o.Path, true)
	if err != nil {
		return "", err
	}
	c := s.typedAt(o.Path)
	switch {
	case c == nil || c.selector || (c.Type == TypeBoolean && o.Numeric):
		// Absent is NULL, last, in the JSON read; the coalesced column
		// would put it first.
		if o.Numeric {
			return numericOf(jsonExpr), nil
		}
		return jsonExpr, nil
	case c.Type == TypeInteger || c.Type == TypeBigint:
		if o.Numeric {
			return pgIdent(c.Name), nil // the column itself: its index orders it
		}
		return pgIdent(c.Name) + `::text`, nil // as the text the JSON read gave
	case o.Numeric:
		return numericOf(pgIdent(c.Name)), nil
	default:
		return pgIdent(c.Name), nil
	}
}

func pgIdent(name string) string { return pgx.Identifier{name}.Sanitize() }
