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

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProfileRate(t *testing.T) {
	const current = 512 * 1024
	for _, tc := range []struct {
		name, godebug string
		want          int
	}{
		{name: "no GODEBUG", want: heapSampleRate},
		{name: "other settings", godebug: "gctrace=1,madvdontneed=1", want: heapSampleRate},
		{name: "GODEBUG names a rate", godebug: "memprofilerate=524288", want: current},
		{name: "among others", godebug: "gctrace=1, memprofilerate=1", want: current},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, profileRate(tc.godebug, current))
		})
	}
}
