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

package linear

import "errors"

// What Load, New and NewTable refuse. Match with errors.Is.
var (
	// ErrTooLarge: the file is longer than the caller's cap.
	ErrTooLarge = errors.New("linear: model exceeds the size cap")
	// ErrMagic: the file does not start with "CRLM".
	ErrMagic = errors.New("linear: not a model file")
	// ErrVersion: the format version is not 1.
	ErrVersion = errors.New("linear: unknown format version")
	// ErrLength: the file is shorter or longer than its header says, or the
	// parts given to New disagree about the number of titles.
	ErrLength = errors.New("linear: wrong length")
	// ErrReserved: a reserved field is not zero.
	ErrReserved = errors.New("linear: reserved field not zero")
	// ErrIDOrder: the TMDB ids do not strictly ascend.
	ErrIDOrder = errors.New("linear: ids not strictly ascending")
	// ErrIndex: a neighbour index is at or past the number of titles.
	ErrIndex = errors.New("linear: neighbour index out of range")
	// ErrTableName: a table name is empty, longer than 16 bytes, not
	// printable ASCII or not zero-padded.
	ErrTableName = errors.New("linear: bad table name")
	// ErrTables: a model has more than MaxTables tables.
	ErrTables = errors.New("linear: too many tables")
	// ErrDuplicateTable: two tables have one name.
	ErrDuplicateTable = errors.New("linear: duplicate table")
	// ErrNeighbours: a table's K is zero or above MaxK, or a row holds more
	// than K neighbours.
	ErrNeighbours = errors.New("linear: bad neighbour count")
	// ErrWeight: a weight is NaN, infinite or negative.
	ErrWeight = errors.New("linear: weight not finite and non-negative")
	// ErrRowOrder: a row's weights do not descend.
	ErrRowOrder = errors.New("linear: row not descending")
)
