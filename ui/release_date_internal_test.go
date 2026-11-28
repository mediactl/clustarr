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


package ui

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestAReleaseDateReadsAtItsPrecision: a provider that knows only the year
// files it as January 1, which reads as the year; any other date is a date.
func TestAReleaseDateReadsAtItsPrecision(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	require.Equal(t, "1922", releaseDateLabel(time.Date(1922, 1, 1, 0, 0, 0, 0, time.UTC), now))
	require.Equal(t, "Mar 1, 1973", releaseDateLabel(time.Date(1973, 3, 1, 0, 0, 0, 0, time.UTC), now))
	require.Equal(t, "Yesterday", releaseDateLabel(time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC), now))
}
