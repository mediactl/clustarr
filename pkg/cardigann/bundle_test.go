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

package cardigann_test

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/cardigann"
)

// bundleDef is a minimal valid definition with the given id.
func bundleDef(id string) []byte {
	return []byte(strings.Replace(fmt.Sprintf(defHeader, "UTF-8"), "id: feature", "id: "+id, 1) + `search:
  path: search
  rows:
    selector: tr
` + htmlRowFields)
}

func TestLoadBundleLoadsEveryGoodFileAndReportsEveryBadOne(t *testing.T) {
	fsys := fstest.MapFS{
		"alpha.yml":        {Data: bundleDef("alpha")},
		"beta.yaml":        {Data: bundleDef("beta")},
		"alpha-copy.yml":   {Data: bundleDef("alpha")}, // sorts first, but alpha.yml is named after the id and wins
		"broken.yml":       {Data: []byte("id: broken\nname: broken\n")},
		"huge.yml":         {Data: append(bundleDef("huge"), []byte("# "+strings.Repeat("x", cardigann.MaxDefinitionBytes)+"\n")...)},
		"README.md":        {Data: []byte("not a definition")},
		"nested/inner.yml": {Data: bundleDef("inner")},
	}

	defs, issues, err := cardigann.LoadBundle(fsys)
	require.NoError(t, err)

	var loaded []string
	for _, d := range defs {
		loaded = append(loaded, d.File+"="+d.ID())
		assert.NotEmpty(t, d.YAML)
	}
	assert.Equal(t, []string{"alpha.yml=alpha", "beta.yaml=beta"}, loaded, "name order; nested directories and non-YAML files ignored")

	byFile := map[string]error{}
	for _, i := range issues {
		byFile[i.File] = i.Err
	}
	require.Len(t, byFile, 3)
	assert.ErrorIs(t, byFile["alpha-copy.yml"], cardigann.ErrDuplicateID)
	assert.ErrorIs(t, byFile["broken.yml"], cardigann.ErrInvalidDefinition)
	assert.ErrorIs(t, byFile["huge.yml"], cardigann.ErrDefinitionTooLarge)
}

// TestLoadBundleKeepsTheFileNamedAfterTheID: a renamed upstream definition
// leaves its old file declaring the same id (Prowlarr's btsate.yml beside
// btstate.yml). The file named after the id loads whichever sorts first;
// with none so named, name order decides.
func TestLoadBundleKeepsTheFileNamedAfterTheID(t *testing.T) {
	fsys := fstest.MapFS{
		"btsate.yml":  {Data: bundleDef("btstate")},
		"btstate.yml": {Data: bundleDef("btstate")},
		"one.yml":     {Data: bundleDef("shared")},
		"two.yml":     {Data: bundleDef("shared")},
	}
	defs, issues, err := cardigann.LoadBundle(fsys)
	require.NoError(t, err)
	var loaded []string
	for _, d := range defs {
		loaded = append(loaded, d.File)
	}
	assert.Equal(t, []string{"btstate.yml", "one.yml"}, loaded)
	require.Len(t, issues, 2)
	assert.Equal(t, "btsate.yml", issues[0].File)
	assert.ErrorIs(t, issues[0], cardigann.ErrDuplicateID)
	assert.Contains(t, issues[0].Error(), "provided by btstate.yml")
	assert.Equal(t, "two.yml", issues[1].File)
}

// unreadableFS is a bundle whose directory cannot be listed.
type unreadableFS struct{}

func (unreadableFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }

func TestLoadBundleFailsOnlyWhenTheDirectoryCannotBeRead(t *testing.T) {
	defs, issues, err := cardigann.LoadBundle(unreadableFS{})
	require.ErrorIs(t, err, fs.ErrPermission)
	assert.Empty(t, defs)
	assert.Empty(t, issues)
}

// TestObjectName pins the IndexerDefinition name a bundled definition gets:
// hack/sync-cardigann's manifests and index's bundle loader both name
// objects through it, so they converge on one object per definition.
func TestObjectName(t *testing.T) {
	for in, want := range map[string]string{
		"1337x":           "1337x",
		"Bittorrentfiles": "bittorrentfiles",
		"a_b.c":           "a-b.c",
		"--x--":           "x",
		"___":             "",
	} {
		if got := cardigann.ObjectName(in); got != want {
			t.Errorf("ObjectName(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("a", 300)
	if got := cardigann.ObjectName(long); len(got) != 253 {
		t.Errorf("ObjectName of a 300-character id is %d characters, want 253", len(got))
	}
}

// TestScanBundleChoosesTheFilesLoadBundleLoads (the architect, 2026-12-02:
// the bundle loader parsed and validated all 752 definitions at every
// manager start, 24% of a start's CPU on talos): ScanBundle reads each
// file's id from its top-level id line, parsing nothing, and keeps the file
// LoadBundle would for each id -- the one named after the id, else the first
// in name order -- counting the others as duplicates. A file whose id line
// it cannot read says ok false, and LoadBundle decides. Falsify by keeping
// the first file of an id, or by reading an indented id.
func TestScanBundleChoosesTheFilesLoadBundleLoads(t *testing.T) {
	quoted := append([]byte("---\n# a comment\n"), bundleDef("quoted")...)
	quoted = []byte(strings.Replace(string(quoted), "id: quoted", "id: \"quoted\" # the id", 1))
	fsys := fstest.MapFS{
		"btsate.yml":       {Data: bundleDef("btstate")},
		"btstate.yml":      {Data: bundleDef("btstate")},
		"one.yml":          {Data: bundleDef("shared")},
		"two.yml":          {Data: bundleDef("shared")},
		"quoted.yml":       {Data: quoted},
		"README.md":        {Data: []byte("not a definition")},
		"nested/inner.yml": {Data: bundleDef("inner")},
	}
	scanned, dups, ok, err := cardigann.ScanBundle(fsys)
	require.NoError(t, err)
	require.True(t, ok)
	var got []string
	for _, d := range scanned {
		got = append(got, d.File+"="+d.ID)
	}
	assert.Equal(t, []string{"btstate.yml=btstate", "one.yml=shared", "quoted.yml=quoted"}, got)
	assert.Equal(t, 2, dups)
	assert.Equal(t, fsys["btstate.yml"].Data, scanned[0].YAML)

	// An id only a parse would find: nested under another key, or absent.
	for name, data := range map[string]string{
		"indented.yml": "settings:\n  id: nested\nname: x\n",
		"none.yml":     "name: x\n",
	} {
		_, _, ok, err := cardigann.ScanBundle(fstest.MapFS{name: {Data: []byte(data)}})
		require.NoError(t, err)
		assert.False(t, ok, name)
	}
}
