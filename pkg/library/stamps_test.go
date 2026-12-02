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

package library_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestAStoreRefusesAStampThatIsOff: a kind's table whose stamp trigger is
// disabled (a hand repair that failed between turning it off and on)
// refuses every process's start: a write would take no version and the
// feed would tell nothing.
func TestAStoreRefusesAStampThatIsOff(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	st, err := library.Open(t.Context(), dsn, library.Options{Migrate: true})
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	_, err = st.DB().ExecContext(t.Context(), `ALTER TABLE library.issue DISABLE TRIGGER stamp`)
	require.NoError(t, err)
	_, err = library.Open(t.Context(), dsn, library.Options{})
	require.ErrorContains(t, err, "the stamp trigger of issue is missing or disabled")
}
