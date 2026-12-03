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

package manager_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	k8sevents "k8s.io/client-go/tools/events"

	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestEveryItemWatchOnTheFiveKindsIsAProjector holds every watch of Movie,
// Series, Artist, Author or Comic that the item reconcilers declare to a
// predicate the loop's feed can derive a projection from (ADR-0030): the five
// are watched through the library change feed, which holds no old object, so
// a hand-written predicate.Funcs would be refused there.
func TestEveryItemWatchOnTheFiveKindsIsAProjector(t *testing.T) {
	items := manager.Items(nil, runtime.NewScheme(), func(string) k8sevents.EventRecorder { return nil }, nil, &remediation.Env{}, nil)
	require.NotEmpty(t, items)

	five := map[string]bool{"Movie": true, "Series": true, "Artist": true, "Author": true, "Comic": true}
	seen := 0
	for kind, it := range items {
		for _, w := range it.Watches() {
			name := fmt.Sprintf("%T", w.Object)
			if !five[kindOf(name)] {
				continue
			}
			seen++
			_, ok := k8s.ProjectorOf(w.Predicates)
			assert.True(t, ok, "item %s's watch on %s has a predicate that is no projector", kind, name)
		}
	}
	// Each of the five is watched by its own reconciler, and Series, Artist,
	// Author and Comic by their children's (Episode, Album, Book,
	// Audiobook, Issue).
	assert.GreaterOrEqual(t, seen, 9, "the test must reach the watches it is about")
}

// kindOf is the Go type name of a "*v1alpha1.Movie".
func kindOf(typ string) string {
	for i := len(typ) - 1; i >= 0; i-- {
		if typ[i] == '.' {
			return typ[i+1:]
		}
	}
	return typ
}
