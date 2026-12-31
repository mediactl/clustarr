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

package media_test

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// What the library's model holds beside a title to be like comes first, and
// beside one to be unlike last; the rest keep the order of their likeness.
func TestSearchLibraryOrdersByWhatStandsBeside(t *testing.T) {
	seed := recommendtest.ID("crime", 0)
	var near []string
	search := func(rel string, beside func(string) []string) []string {
		p := recommendtest.Profile(false, &memory.Record{}, recommendtest.Loved()...)
		srv := media.New(media.Options{Person: media.Person{
			Taste: p, Signals: p.Record(), Titles: recommendtest.Catalog(), Beside: beside,
		}})
		st, ct := mcp.NewInMemoryTransports()
		ss, err := srv.MCP.Connect(t.Context(), st, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = ss.Close() })
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = cs.Close() })
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "search_library", Arguments: map[string]any{
			"kind": "movie", "genres": []string{"science fiction"}, rel: []string{seed}, "limit": 25,
		}})
		require.NoError(t, err)
		return rowIDs(structured(t, res))
	}
	beside := func(id string) []string {
		if id == seed {
			return near
		}
		return nil
	}

	plain := search("like", nil)
	require.Greater(t, len(plain), 4)
	// The model holds beside the seed the two its likeness puts last.
	near = []string{plain[len(plain)-1], plain[len(plain)-2]}
	rest := func(ids []string) []string {
		var out []string
		for _, id := range ids {
			if id != near[0] && id != near[1] {
				out = append(out, id)
			}
		}
		return out
	}

	like := search("like", beside)
	assert.Equal(t, near, like[:2])
	assert.Equal(t, rest(plain), like[2:])

	unlike := search("unlike", beside)
	assert.Equal(t, []string{near[1], near[0]}, unlike[len(unlike)-2:])
}
