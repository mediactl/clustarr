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

package librarycli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/internal/cli/librarycli"
	"github.com/mediactl/clustarr/pkg/library"
)

// TestTheStorageIsTheFlagElseTheEnvironmentElseJSON: --library-storage
// wins, then $CLUSTARR_LIBRARY_STORAGE, then json; a name neither json nor
// native refuses the start.
func TestTheStorageIsTheFlagElseTheEnvironmentElseJSON(t *testing.T) {
	t.Setenv(library.EnvStorage, "")
	got, err := librarycli.StorageOf("")
	require.NoError(t, err)
	assert.Equal(t, library.StorageJSON, got)
	t.Setenv(library.EnvStorage, "native")
	got, err = librarycli.StorageOf("")
	require.NoError(t, err)
	assert.Equal(t, library.StorageNative, got)
	got, err = librarycli.StorageOf("json")
	require.NoError(t, err)
	assert.Equal(t, library.StorageJSON, got, "the flag wins")
	_, err = librarycli.StorageOf("columns")
	require.Error(t, err)
	assert.Equal(t, library.ApplySemanticsVersion+1, library.ApplySemanticsOf(library.StorageNative), "the native storage's applies are its own")
}
