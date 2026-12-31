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

import (
	"io"
	"sync/atomic"
)

// Holder keeps one library's current model. The zero Holder holds none. A
// reader takes the model once and works on that one; a swap does not touch it.
type Holder struct {
	current atomic.Pointer[Model]
}

// Model is the current model, nil before the first Swap.
func (h *Holder) Model() *Model { return h.current.Load() }

// Swap loads a file (Load) and, only when it passes every check, makes it the
// current model and returns it. On an error the model that stood stays.
func (h *Holder) Swap(r io.Reader, limit int64) (*Model, error) {
	m, err := Load(r, limit)
	if err != nil {
		return nil, err
	}
	h.current.Store(m)
	return m, nil
}
