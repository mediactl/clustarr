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

package source

import (
	"math"
	"slices"
)

// Top appends to keys[:0] the depth best positions of values among those mask
// allows and whose value is above 0: the higher value first and ties by the
// lower position. With sorted false they are the same positions in no order.
// keys needs room for every position to allocate nothing. Read a position
// with Position and its value in values.
func Top(values []float32, mask []bool, depth int, keys []uint64, sorted bool) []uint64 {
	keys = keys[:0]
	for i, v := range values {
		if mask[i] && v > 0 {
			keys = append(keys, Key(v, i))
		}
	}
	if depth < len(keys) {
		partition(keys, depth)
		keys = keys[:max(depth, 0)]
	}
	if sorted {
		slices.Sort(keys)
	}
	return keys
}

// Key packs a value of 0 or more and a position so that ascending keys are
// descending values, ties by the lower position.
func Key(v float32, position int) uint64 {
	return uint64(^math.Float32bits(v))<<32 | uint64(uint32(position))
}

// Position is a key's position.
func Position(key uint64) int { return int(uint32(key)) }

// partition moves the k smallest of the keys, which are distinct, to the
// front.
func partition(keys []uint64, k int) {
	lo, hi := 0, len(keys)-1
	for lo < hi && k > 0 {
		mid := lo + (hi-lo)/2
		a, b, c := keys[lo], keys[mid], keys[hi]
		pivot := max(min(a, b), min(max(a, b), c))
		i, j := lo, hi
		for i <= j {
			for keys[i] < pivot {
				i++
			}
			for keys[j] > pivot {
				j--
			}
			if i <= j {
				keys[i], keys[j] = keys[j], keys[i]
				i, j = i+1, j-1
			}
		}
		switch {
		case k-1 <= j:
			hi = j
		case k-1 >= i:
			lo = i
		default:
			return
		}
	}
}
