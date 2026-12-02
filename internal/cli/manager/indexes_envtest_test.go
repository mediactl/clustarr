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

package manager

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/test/starttest"
)

// TestEveryLibraryIndexIsInTheStore (the ADR-0025 batch, B3): every field
// index the manager's register asks for on a library kind reaches the
// leader's indexer through the manager's own cache (libindex.NewCache in
// libraryOptions), and the golden file of TestAnIndexVersionMovesWithItsOutput
// names exactly those indexes, so its registration list cannot fall behind
// the manager's.
func TestEveryLibraryIndexIsInTheStore(t *testing.T) {
	env := starttest.StartEnv(t)
	o := testOptions()
	o.Autoscale = false
	bus := membus.New(clockwork.NewRealClock())

	withProgress(t, env.Config, &o)
	recorded, err := newManager(t, env.Config, o)
	require.NoError(t, err)
	rec := newRecordingManager(recorded)
	_, err = register(t.Context(), rec, bus, o, nil)
	require.NoError(t, err)

	plain, err := newManager(t, env.Config, o)
	require.NoError(t, err)
	_, err = register(t.Context(), plain, bus, o, nil)
	require.NoError(t, err)

	schemas, err := library.Embedded()
	require.NoError(t, err)
	var asked []string
	for key := range rec.indexes {
		kind, name, _ := strings.Cut(key, " ")
		gvk := catalogv1alpha1.GroupVersion.WithKind(kind)
		if schemas.For(gvk) == nil {
			continue
		}
		asked = append(asked, kind+"/"+name)
		assert.Contains(t, libindex.Registered(gvk), name, "%s/%s is registered on the cache but not with the leader's indexer", kind, name)
	}
	sort.Strings(asked)
	require.NotEmpty(t, asked)

	raw, err := os.ReadFile(filepath.Join("testdata", "extractors.golden"))
	require.NoError(t, err)
	var golden []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		golden = append(golden, strings.Fields(l)[0])
	}
	sort.Strings(golden)
	assert.Equal(t, asked, golden, "extractors_test.go's libraryIndexes must register what the manager registers: add the missing registration there and run TestAnIndexVersionMovesWithItsOutput with -update")
}
