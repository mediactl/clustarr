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

package measure

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

// Result is one model's row.
type Result struct {
	Name string
	// Test and Validation hold a cell a fold, in the order of Report.Folds.
	// Validation is nil when there were no validation people.
	Test, Validation []Cell
}

// Report is the table of one evaluation; its first row is popularity.
type Report struct {
	Folds []Fold
	Rows  []Result
}

// column is the fold whose cover and mean rank a table prints: k=5 over
// everything, else k=5 over the library, else the first.
func (r Report) column() int {
	for _, f := range []Fold{{K: 5}, {K: 5, Library: true}} {
		if i := slices.Index(r.Folds, f); i >= 0 {
			return i
		}
	}
	return 0
}

// String is the table: a header, then for each model the test cells as
// nDCG@10/recall@100, the cover and mean rank of the k=5 fold, and the
// validation nDCG@10 of the k=5 and 80% folds. Under popularity, the first
// row, is the number of test people each fold scored.
func (r Report) String() string {
	var b strings.Builder
	_, _ = r.WriteTo(&b)
	return b.String()
}

// WriteTo writes String's table.
func (r Report) WriteTo(w io.Writer) (int64, error) {
	var b strings.Builder
	col := r.column()
	var validated []int
	if len(r.Rows) > 0 && r.Rows[0].Validation != nil {
		for _, f := range []Fold{{K: 5}, {}} {
			if i := slices.Index(r.Folds, f); i >= 0 {
				validated = append(validated, i)
			}
		}
	}

	fmt.Fprintf(&b, "%-30s", "model")
	for _, f := range r.Folds {
		fmt.Fprintf(&b, " %11s", f)
	}
	b.WriteString("  cover meanrank")
	if len(validated) > 0 {
		names := make([]string, len(validated))
		for i, f := range validated {
			names[i] = r.Folds[f].String()
		}
		fmt.Fprintf(&b, " val(%s)", strings.Join(names, ","))
	}
	b.WriteByte('\n')

	for n, row := range r.Rows {
		fmt.Fprintf(&b, "%-30s", row.Name)
		for _, c := range row.Test {
			fmt.Fprintf(&b, " %.3f/%.3f", c.NDCG, c.Recall)
		}
		if len(row.Test) > col {
			fmt.Fprintf(&b, "  %5d %7.0f", row.Test[col].Cover, row.Test[col].MeanRank)
		}
		for i, f := range validated {
			sep := ","
			if i == 0 {
				sep = "  "
			}
			fmt.Fprintf(&b, "%s%.3f", sep, row.Validation[f].NDCG)
		}
		b.WriteByte('\n')
		if n == 0 {
			fmt.Fprintf(&b, "%-30s", "  test users in the scenario")
			for _, c := range row.Test {
				fmt.Fprintf(&b, " %11d", c.People)
			}
			b.WriteByte('\n')
		}
	}
	written, err := io.WriteString(w, b.String())
	return int64(written), err
}
