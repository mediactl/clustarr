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

package libfeed

import (
	"context"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// TestAMemoKeepsEachKeptValueInASlotAndSharesEqualOnes: a row's kept values
// are a slice parallel to the kept projections (a hashed one takes no slot),
// read back by projection, and two equal values of one row are one string.
func TestAMemoKeepsEachKeptValueInASlotAndSharesEqualOnes(t *testing.T) {
	long := "movie/default/a-movie-with-a-name\nmovie/default/another"
	val := func(s string) func(client.Object) string { return func(client.Object) string { return s } }
	// Built per call so the equal values are two allocations, as two
	// projections' keysString calls are.
	dup := func(client.Object) string { return string(append([]byte(nil), long...)) }
	projs := []Projection{
		{Name: "a", Keep: true, Of: dup},
		{Name: "hashed", Of: val("h")},
		{Name: "b", Keep: true, Of: dup},
		{Name: "c", Keep: true, Of: val("other")},
		{Name: "empty", Keep: true, Of: val("")},
	}
	s := Source(SourceOptions[string]{Projections: projs}).(*feedSource[string])
	m := s.memoOf(context.Background(), &catalogv1.MediaFile{}, false)

	require.Len(t, m.kept, 4, "one slot per kept projection, none for the hashed one")
	require.Len(t, m.hashes, 5)
	got := map[string]string{}
	for i, p := range projs {
		if p.Keep {
			got[p.Name] = m.keptOf(s.slot[i])
		}
	}
	assert.Equal(t, map[string]string{"a": long, "b": long, "c": "other", "empty": ""}, got)
	assert.Empty(t, m.keptOf(s.slot[1]), "a hashed projection has no kept value")
	assert.Same(t, unsafe.StringData(m.kept[0]), unsafe.StringData(m.kept[1]), "equal kept values share one string")
	assert.NotSame(t, unsafe.StringData(m.kept[0]), unsafe.StringData(m.kept[2]))
}
