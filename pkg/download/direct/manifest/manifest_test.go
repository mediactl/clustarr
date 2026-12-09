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

package manifest

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	m := Manifest{
		Name: "Andy Weir - Project Hail Mary (2021).epub", SizeBytes: 817831, MD5: "b11d1e075f7fcecbdc2874254c79ac72",
		Sources: []Source{
			{URL: "https://libgen.li/ads.php?md5=b11d1e075f7fcecbdc2874254c79ac72", Link: `href="(get\.php[^"]+)"`},
			{URL: "https://example.test/file.epub", Referer: "https://example.test/"},
		},
	}
	b, err := Encode(m)
	require.NoError(t, err)
	got, err := Decode(b)
	require.NoError(t, err)
	assert.Equal(t, m, got)
}

func TestValidateRefuses(t *testing.T) {
	ok := Manifest{Name: "a.epub", Sources: []Source{{URL: "https://example.test/a"}}}
	require.NoError(t, ok.Validate())
	many := make([]Source, MaxSources+1)
	for i := range many {
		many[i] = Source{URL: "https://example.test/a"}
	}
	cases := map[string]Manifest{
		"no name":            {Sources: ok.Sources},
		"a path for a name":  {Name: "../a.epub", Sources: ok.Sources},
		"a folder in a name": {Name: "x/a.epub", Sources: ok.Sources},
		"a long name":        {Name: strings.Repeat("a", 256), Sources: ok.Sources},
		"a negative size":    {Name: "a.epub", SizeBytes: -1, Sources: ok.Sources},
		"a short checksum":   {Name: "a.epub", MD5: "abc", Sources: ok.Sources},
		"no source":          {Name: "a.epub"},
		"too many sources":   {Name: "a.epub", Sources: many},
		"a file address":     {Name: "a.epub", Sources: []Source{{URL: "file:///etc/passwd"}}},
		"a hostless address": {Name: "a.epub", Sources: []Source{{URL: "https:///a"}}},
		"a bad pattern":      {Name: "a.epub", Sources: []Source{{URL: "https://example.test/a", Link: "("}}},
		"a bad referer":      {Name: "a.epub", Sources: []Source{{URL: "https://example.test/a", Referer: "javascript:x"}}},
	}
	for name, m := range cases {
		require.ErrorIs(t, m.Validate(), ErrInvalid, name)
		_, err := Encode(m)
		require.ErrorIs(t, err, ErrInvalid, name)
	}
	_, err := Decode([]byte("<nzb/>"))
	require.ErrorIs(t, err, ErrInvalid)
	_, err = Decode(make([]byte, MaxBytes+1))
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestValidateNamesNoMoreThanAnAddressesScheme(t *testing.T) {
	m := Manifest{Name: "a.epub", Sources: []Source{{URL: "ftp://user:SECRET@example.test/a?key=SECRET"}}}
	err := m.Validate()
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "SECRET")
}
