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

package schema

import "time"

// ModelHold is one caller's need of a served model (model host design
// §5.3), in clustarr-progress at events.HoldKey(model, id): rewritten every
// 30 s while the need lasts, deleted when it ends. It is telemetry, not a
// record; the manager's model controller watches it.
type ModelHold struct {
	Model string `json:"model"`
	// ID is this hold's own, never used again: a caller that lets go and
	// takes another is another hold.
	ID string `json:"id"`
	// Who is the kind of caller ("recommend agent") and Why what it needs
	// the model for ("a recommendation turn"). Both are shown on the Model's
	// status, so neither names a person or a title.
	Who string    `json:"who"`
	Why string    `json:"why"`
	// Ahead is a hold taken before the work it is for.
	Ahead bool      `json:"ahead,omitempty"`
	At    time.Time `json:"at"`
}

// Schema implements Payload.
func (ModelHold) Schema() string { return "model.Hold.v1" }
