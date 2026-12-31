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

package views

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHeadlineReadsARelease(t *testing.T) {
	head, sub := headline("One.Piece.S17.REPACK.1080p.CR.WEB-DL.DUAL.DDP2.0.H.264-Kitsune", "series")
	require.Equal(t, "One Piece", head)
	require.Contains(t, sub, "Season 17")
	head, sub = headline("not a release at all", "")
	require.NotEmpty(t, head)
	_ = sub
}
