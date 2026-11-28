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

package readwrite

import (
	"context"
)

// CollectPending is collectPending for a test: the owners reported so far,
// collected now, with no Run and so no sweep before them.
func CollectPending(ctx context.Context, c *Collector) (int, error) { return c.collectPending(ctx) }

// OwnedBySQL and OwnedByCond are the collector's statement for one owner's
// objects and the condition in it the owners index answers.
var OwnedBySQL = ownedBySQL

const OwnedByCond = ownedByCond
