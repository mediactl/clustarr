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

package embedded_test

import (
	"io/fs"
	"path"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/indexer/bundle/embedded"
	"github.com/mediactl/clustarr/pkg/cardigann"
)

// TestTheEmbeddedArchiveIsAFlatDirectoryOfDefinitions pins the archive's
// shape: cardigann.LoadBundle lists only the root of the fs.FS it is given,
// so a definition packed under a subdirectory would be silently skipped.
func TestTheEmbeddedArchiveIsAFlatDirectoryOfDefinitions(t *testing.T) {
	fsys, err := embedded.FS()
	require.NoError(t, err)

	entries, err := fs.ReadDir(fsys, ".")
	require.NoError(t, err)
	require.Greater(t, len(entries), 500, "the embedded corpus shrank to %d entries", len(entries))
	for _, e := range entries {
		require.False(t, e.IsDir(), "the archive must be flat; %s is a directory", e.Name())
		require.Contains(t, []string{".yml", ".yaml"}, path.Ext(e.Name()), "unexpected entry %s", e.Name())
	}

	data, err := fs.ReadFile(fsys, "1337x.yml")
	require.NoError(t, err, "a known definition must be readable through the zip reader")
	require.Contains(t, string(data), "id: 1337x")
}

// TestEveryEmbeddedDefinitionLoads runs the whole corpus through the loader
// index uses, so a definition the engine refuses is visible here rather
// than as a startup warning on a cluster.
func TestEveryEmbeddedDefinitionLoads(t *testing.T) {
	fsys, err := embedded.FS()
	require.NoError(t, err)

	defs, issues, err := cardigann.LoadBundle(fsys)
	require.NoError(t, err)
	for _, issue := range issues {
		t.Logf("refused: %v", issue)
	}
	entries, err := fs.ReadDir(fsys, ".")
	require.NoError(t, err)
	require.Len(t, defs, len(entries)-len(issues))
	// Every embedded definition validates (the architect, 2026-12-02): a
	// start whose objects already hold the bundle parses none of it
	// (ScanBundle), so a definition the engine refuses must fail here, at
	// build time. The only refusals are an id another file provides.
	for _, issue := range issues {
		require.ErrorIs(t, issue.Err, cardigann.ErrDuplicateID, "%s", issue.File)
	}

	// ScanBundle, reading only the id lines, keeps the same file for each id
	// as LoadBundle, byte for byte, and counts the same duplicates.
	scanned, dups, ok, err := cardigann.ScanBundle(fsys)
	require.NoError(t, err)
	require.True(t, ok, "a definition's id line could not be read without a parse")
	require.Len(t, scanned, len(defs))
	require.Equal(t, len(issues), dups)
	for i, d := range defs {
		require.Equal(t, d.File, scanned[i].File)
		require.Equal(t, d.ID(), scanned[i].ID, d.File)
		require.Equal(t, d.YAML, scanned[i].YAML, d.File)
	}
}
