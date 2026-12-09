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

package natsbus

import (
	"context"
	"time"
)

// HoldWholeRead takes b's read gate as a whole read would, for a test.
func HoldWholeRead(ctx context.Context, b *Bus) (release func(), err error) {
	return b.reads.enter(ctx, "test")
}

// SetWholeReadHold sets how long a whole read holds b's gate at most, for
// a test; set it before the bus reads.
func SetWholeReadHold(b *Bus, d time.Duration) { b.reads.hold = d }
