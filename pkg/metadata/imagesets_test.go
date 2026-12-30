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

package metadata_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/metadata"
)

// MediUX moved to mediux.io and kept every asset's id: a link to one of
// the two hosts it retired is the asset's JPG copy on the host that serves
// images now (each address below checked live on 2026-12-30: the old ones
// answer nothing, the new ones the image).
func TestMediUXAssetURLIsWhereARetiredLinkIsServedNow(t *testing.T) {
	t.Parallel()
	const now = "https://img.mediux.io/assets/jpg/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.jpg"
	for name, tc := range map[string]struct {
		raw   string
		want  string
		moved bool
	}{
		"the provider's optimized link":    {"https://images.mediux.io/assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3?v=20261016195509&key=jpg", now, true},
		"the provider's original":          {"https://images.mediux.io/assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3?v=20261016195509", now, true},
		"the old export's link":            {"https://api.mediux.pro/assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3", now, true},
		"only the host renamed":            {"https://img.mediux.io/assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3?key=jpg", now, true},
		"written in capitals, with spaces": {"  HTTPS://IMAGES.MEDIUX.IO/assets/EA39F814-5CC8-4F3B-91DC-891E4C681CF3 ", now, true},
		"the JPG copy already":             {now, now, false},
		"an original on the new host":      {"https://img.mediux.io/assets/original/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.webp", "https://img.mediux.io/assets/original/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.webp", false},
		"a path that is no asset":          {"https://images.mediux.io/graphql", "https://images.mediux.io/graphql", false},
		"an asset whose id is no id":       {"https://images.mediux.io/assets/p?key=jpg", "https://images.mediux.io/assets/p?key=jpg", false},
		"another host with the same path":  {"https://example.org/assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3", "https://example.org/assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3", false},
		"ThePosterDB":                      {"https://theposterdb.com/api/assets/12345", "https://theposterdb.com/api/assets/12345", false},
		"no URL":                           {"", "", false},
		"not http":                         {"file:///assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3", "file:///assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3", false},
	} {
		got, moved := metadata.MediUXAssetURL(tc.raw)
		assert.Equal(t, tc.want, got, name)
		assert.Equal(t, tc.moved, moved, name)
	}
	assert.Equal(t, "https://mediux.io/sets/41471", metadata.MediUXSetURL("41471"))
}
