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

package remediation

import "context"

// PassReport is what the loop holds an ended pass to at a start: the
// judge's own account of whether it wrote (shadow.go, floors.go). A pass
// wrote when a status apply of it moved a version or an effect of it left
// the process; the time test holds every kind's pass to the same account,
// so the test and the start's comparison cannot disagree about what a
// write is.
type PassReport struct {
	// Wrote is whether the pass changed anything outside the process; By
	// names the writer (a field manager, or a stage or planner whose
	// effect it was).
	Wrote bool
	By    string
	// PacedOnly is whether all it wrote were requests through the record
	// pacer.
	PacedOnly bool
	// Fields are the top-level status fields its apply moved, by name.
	Fields []string
}

// Reported returns ctx carrying a fresh record of one pass, as the loop's
// own Reconcile gives each pass, and the function that reads it once the
// pass has ended. It is for a test that runs a pass itself.
func Reported(ctx context.Context) (context.Context, func() PassReport) {
	info := &passInfo{}
	return context.WithValue(ctx, passInfoKey{}, info), func() PassReport {
		return PassReport{Wrote: info.wrote, By: info.by, PacedOnly: info.pacedOnly, Fields: info.fields}
	}
}
