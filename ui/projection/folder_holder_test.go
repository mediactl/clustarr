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

package projection_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui/projection"
)

// FolderHolderOf finds the item of the root that pins a folder or resolved
// to it, the folder compared as a path ("Nirvana/" is "Nirvana"); an item
// of another root holds none, and without the root's path only the pins
// are compared.
func TestFolderHolderOf(t *testing.T) {
	pinned := projection.FolderItem{Name: "herbert", Root: "books", Pin: "Frank Herbert/"}
	placed := projection.FolderItem{Name: "dune", Root: "audio", Path: "/data/audio/Frank Herbert/Dune/"}
	otherRoot := projection.FolderItem{Name: "nirvana-2", Root: "music-2", Pin: "Nirvana"}
	items := []projection.FolderItem{otherRoot, pinned, placed}

	got, ok := projection.FolderHolderOf(items, "books", "/data/books", "Frank Herbert")
	require.True(t, ok)
	require.Equal(t, pinned, got)
	got, ok = projection.FolderHolderOf(items, "books", "", "Frank Herbert")
	require.True(t, ok, "a pin needs no root path")
	require.Equal(t, pinned, got)
	got, ok = projection.FolderHolderOf(items, "audio", "/data/audio/", "Frank Herbert/Dune")
	require.True(t, ok)
	require.Equal(t, placed, got)
	_, ok = projection.FolderHolderOf(items, "audio", "", "Frank Herbert/Dune")
	require.False(t, ok, "a resolved path needs the root's")
	_, ok = projection.FolderHolderOf(items, "music", "/data/music", "Nirvana")
	require.False(t, ok, "another root's holds none")
	_, ok = projection.FolderHolderOf(items, "books", "/data/books", "")
	require.False(t, ok)
}
