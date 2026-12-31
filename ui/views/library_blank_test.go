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

package views_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/views"
)

// The empty roots are the manifest's entries the page did not render whole,
// in its order.
func TestBlanksAreTheCardsNotRenderedWhole(t *testing.T) {
	entry := func(name string) *pb.LibraryManifestEntry {
		return &pb.LibraryManifestEntry{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Name: name, Fingerprint: "fp-" + name}
	}
	whole := []views.Card{views.CardOf("ns", &pb.LibraryCard{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Name: "b"})}
	got := views.Blanks("ns", []*pb.LibraryManifestEntry{entry("a"), entry("b"), entry("c")}, whole)
	require.Len(t, got, 2)
	require.Equal(t, "a", got[0].Name)
	require.Equal(t, "c", got[1].Name)
	require.Equal(t, "fp-c", got[1].Fingerprint)
	require.Equal(t, "ns", got[1].Namespace)
}
