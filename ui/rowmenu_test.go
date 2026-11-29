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

package ui_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A list's rows have one context menu (style guide §4.5.7): the list names
// it (data-row-menu), the page renders it once, and its items say what
// they do for the row pressed (ui/static/rowmenu.js) -- here a Settings
// category's: Edit…, Enable or Disable (the kind has the switch) through
// the category's bulk route, Select, and Delete… naming the kind.
func TestASettingsCategoryRowHasAContextMenu(t *testing.T) {
	srv, _ := settingsServer(t, bulkIndexer("nyaasi"))
	page := get(t, srv, "/settings/indexers").Body.String()

	requireTag(t, page, `data-row-menu="menu-indexers"`, `data-select-scope`)
	assert.Equal(t, 1, strings.Count(page, `data-rm-menu="menu-indexers"`), "one menu for the list")
	requireTag(t, page, `data-rm-act="edit"`)
	enable := requireTag(t, page, `data-rm-when="data-enabled=false"`, `data-rm-act="post"`, `data-rm-url="/settings/bulk/indexers"`)
	assert.Contains(t, enable, `&#34;enabled&#34;:&#34;true&#34;`)
	requireTag(t, page, `data-rm-when="data-enabled=true"`, `data-rm-act="post"`)
	requireTag(t, page, `data-rm-act="select"`, `data-rm-toggle="[data-pick-toggle]"`)
	del := requireTag(t, page, `data-rm-act="delete"`, `data-rm-url="/settings/bulk/indexers"`, `data-rm-noun="Indexer"`)
	require.Contains(t, del, `data-variant="destructive"`, "Delete… is red")
	require.Less(t, strings.Index(page, `data-rm-act="select"`), strings.Index(page, `data-rm-act="delete"`), "Delete… is last")

	rec := get(t, srv, "/static/rowmenu.js")
	require.Equal(t, 200, rec.Code)
	for _, hook := range []string{"data-row-menu", "data-rm-act", "data-templ-context-menu-trigger", "contextmenu-open-change", "pointerdown"} {
		assert.Contains(t, rec.Body.String(), hook)
	}
}
