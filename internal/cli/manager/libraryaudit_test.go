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
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestLibraryAuditRequestsAnAudit (C9): `manager library audit`, run in a
// manager pod, writes the request the leader's pacer reads -- a row, not a
// flag, so no roll is needed -- and says when it was made.
func TestLibraryAuditRequestsAnAudit(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	st, err := library.Open(t.Context(), dsn, library.Options{Migrate: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"library", "audit", "--library-dsn", dsn})
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	assert.Contains(t, out.String(), "on-demand audit requested at")

	at, pending, err := (&readwrite.Progress{DB: st.DB()}).AuditRequested(t.Context())
	require.NoError(t, err)
	assert.True(t, pending, "the pacer finds it pending")
	assert.False(t, at.IsZero())
}
