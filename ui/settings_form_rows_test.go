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
	"os"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui/forms"
)

// A list of objects in a settings sheet (owner, 2026-12-14: "The quality
// profile settings modal doesn't look right for nested tiers";
// R6-owner-tiers): each item is one inset group -- no card, no card
// footer, no group inside a group -- whose first row names it with its
// destructive Remove trailing on that line (remove ruling, 2026-12-14: the
// owner did not find a last-row Remove under a tall tier); a section that
// is the list alone does not
// title it twice, and holds its Add on its own header line. Add, Remove and
// the live header are settings.js's, proved in a browser; these guard the
// markup and the script and style text they rest on.

// TestSettingsFormRowDrawsNoCard: formRow's source composes no card.Card
// and no card.Footer (the cards in cards the owner saw), and draws its
// header row with its Remove in it.
func TestSettingsFormRowDrawsNoCard(t *testing.T) {
	src, err := os.ReadFile("views/settings_form.templ")
	require.NoError(t, err)
	body := string(src)
	start := strings.Index(body, "templ formRow(")
	require.Positive(t, start, "formRow is a templ component")
	end := strings.Index(body[start:], "\n}\n")
	require.Positive(t, end)
	row := body[start : start+end]
	require.NotContains(t, row, "card.Card", "an item is a group, not a card")
	require.NotContains(t, row, "card.Footer", "Remove is the group's last row, not a footer band")
	require.NotContains(t, row, "card.Content", "no platter inside the item")
	require.Contains(t, row, "data-row-head")
	require.Contains(t, row, "removeRowAttrs(c, number, title)")
	require.Contains(t, body, `"data-row-remove": true`)
}

// TestSettingsTiersAreOneGroupEach: Edit on a custom profile -- the Tiers
// section draws no second "Tiers", its Add is on the section's header line,
// each tier is one group headed "1 · hd" with "Remove" trailing that header
// (named "Remove tier 1, hd"), and the template's header reads "New tier". The section's content is a
// column of groups, not one platter.
func TestSettingsTiersAreOneGroupEach(t *testing.T) {
	srv, _ := settingsServer(t, profile("hd", true), profile("mine", false))
	doc := parse(t, get(t, srv, "/settings/edit/qualityprofiles/-/mine").Body.String()).Selection
	sec := doc.Find(`[data-settings-form] > [data-slot="card"][data-section="Tiers"]`)
	require.Equal(t, 1, sec.Length())
	header := sec.Find(`[data-slot="card-header"]`)
	require.Equal(t, "tiers", attr(header.Find(`[data-slot="card-action"][data-rows-add] [data-add-row]`), "data-add-row"), "Add on the section's header line")
	content := sec.Find(`[data-slot="card-content"]`)
	_, split := content.Attr("data-split-groups")
	require.True(t, split, "the section's content is groups, not one platter")
	content.Find(`[data-slot="field-label"]`).Each(func(_ int, l *goquery.Selection) {
		require.NotEqual(t, "Tiers", strings.TrimSpace(l.Text()), "the section's title drawn again")
	})
	box := sec.Find(`[data-rows="tiers"]`)
	require.Equal(t, "tier", attr(box, "data-row-noun"))
	rows := box.Find(`[data-rows-list] > [data-row]`)
	require.Equal(t, 1, rows.Length())
	requireOneGroup(t, rows.First(), "1 · hd", "Remove tier 1, hd")
	tpl := box.Find(`template[data-row-template] [data-row]`)
	requireOneGroup(t, tpl, "· New tier", "")
	require.Equal(t, "name", attr(tpl, "data-row-title-field"))
}

// TestSettingsBuiltInTiersHaveNoAddOrRemove: a record to read draws its
// tiers' headers but no Add, no Remove and no template, and says why where
// Add would stand, with what to do instead (remove ruling, 2026-12-14).
func TestSettingsBuiltInTiersHaveNoAddOrRemove(t *testing.T) {
	srv, _ := settingsServer(t, profile("hd", true))
	doc := parse(t, get(t, srv, "/settings/edit/qualityprofiles/-/hd").Body.String()).Selection
	form := doc.Find("form#config-form")
	require.Zero(t, form.Find("[data-add-row]").Length(), "no Add on a built-in")
	require.Zero(t, form.Find("[data-remove-row]").Length(), "no Remove on a built-in")
	require.Zero(t, form.Find("template[data-row-template]").Length())
	require.Equal(t, "1 · hd", strings.Join(strings.Fields(form.Find(`[data-section="Tiers"] [data-row-head]`).First().Text()), " "))
	locked := form.Find(`[data-section="Tiers"] [data-rows="tiers"] > [data-rows-head] [data-rows-locked]`)
	require.Equal(t, 1, locked.Length(), "the list says why it has no Add or Remove")
	require.Equal(t, "The tiers of a built-in quality profile cannot be changed. To use other tiers, add a quality profile of your own.", strings.TrimSpace(locked.Text()))
	require.Zero(t, locked.Closest(`[data-slot="field-description"]`).Length(), "not field help, which a record to read hides")
	// Every list of the record says it, and an editable record's none.
	require.Equal(t, form.Find("[data-rows]").Length(), form.Find("[data-rows-locked]").Length())
	mine := parse(t, get(t, srv, "/settings/new/qualityprofiles").Body.String()).Selection
	require.Zero(t, mine.Find("[data-rows-locked]").Length())
}

// TestSettingsEveryListOfObjectsIsGroups: every kind's form draws every
// array of objects the same way -- each item one group with a header and a
// Remove row and no card, inside a section of groups; a list that is not
// its section's whole content keeps its title, with Add on the same line.
func TestSettingsEveryListOfObjectsIsGroups(t *testing.T) {
	srv, _ := settingsServer(t, usenetClient())
	seen := 0
	for _, k := range forms.Kinds() {
		doc := parse(t, get(t, srv, "/settings/new/"+k.Slug).Body.String()).Selection
		doc.Find("[data-rows]").Each(func(_ int, box *goquery.Selection) {
			seen++
			name := attr(box, "data-rows")
			require.Equal(t, 1, box.Closest(`[data-slot="card-content"][data-split-groups]`).Length(), "%s %s: in a section of groups", k.Slug, name)
			require.Zero(t, box.Find(`[data-slot="card"], [data-slot="card-footer"]`).Length(), "%s %s: a card in the list", k.Slug, name)
			requireOneGroup(t, box.Find(`template[data-row-template] [data-row]`).First(), "New "+attr(box, "data-row-noun"), "")
			section := attr(box.Closest(`[data-slot="card"][data-section]`), "data-section")
			if head := box.ChildrenFiltered("[data-rows-head]"); head.Find(`[data-slot="field-label"]`).Length() > 0 {
				// A list titled as its section draws no second title, whatever
				// else the section holds (R6-closeout-tiers-1: a subtitle
				// profile's Languages beside "Language equals").
				label := strings.TrimSpace(head.Find(`[data-slot="field-label"]`).First().Text())
				require.False(t, strings.EqualFold(label, section), "%s %s: the section's title %q drawn again over its list", k.Slug, name, section)
				require.Equal(t, name, attr(head.ChildrenFiltered("[data-add-row]"), "data-add-row"), "%s %s: Add beside its title", k.Slug, name)
			} else {
				// Headless: its Add trails the section's own header line.
				require.Equal(t, 1, box.Closest(`[data-slot="card"]`).Find(`[data-slot="card-header"] [data-rows-add] [data-add-row="`+name+`"]`).Length(), "%s %s: Add on the section's header", k.Slug, name)
			}
		})
	}
	require.GreaterOrEqual(t, seen, 8, "tiers, size and bitrate limits, servers, pools, languages, filters, categories")
}

// requireOneGroup: an item is one group whose first child is its header:
// a heading reading head, then its Remove trailing, the word "Remove",
// named remove ("" for a template's, which settings.js names on Add). No
// Remove row stands under the fields, and the heading holds no button.
func requireOneGroup(t *testing.T, row *goquery.Selection, head, remove string) {
	t.Helper()
	require.Equal(t, 1, row.Length())
	_, group := row.Attr("data-row-group")
	require.True(t, group, "an item is a group")
	require.NotEqual(t, "card", attr(row, "data-slot"))
	require.Zero(t, row.Find(`[data-slot="card"], [data-slot="card-footer"], [data-slot="card-content"]`).Length(), "no surface inside the item")
	kids := row.Children()
	first := kids.First()
	require.True(t, first.Is("[data-row-head]"), "the first row names the item")
	title := first.ChildrenFiltered("[data-row-title]")
	require.Equal(t, "heading", attr(title, "role"))
	require.Contains(t, strings.Join(strings.Fields(title.Text()), " "), head)
	require.Zero(t, title.Find("button").Length(), "the heading is the name alone")
	rm := first.ChildrenFiltered("[data-row-remove][data-remove-row]")
	require.Equal(t, 1, rm.Length(), "Remove trails the item's header")
	require.True(t, rm.Prev().Is("[data-row-title]"), "after the name, on its line")
	require.Equal(t, "Remove", strings.TrimSpace(rm.Text()))
	if remove != "" {
		require.Equal(t, remove, attr(rm, "aria-label"))
	}
	own := row.Find("[data-remove-row]").FilterFunction(func(_ int, b *goquery.Selection) bool {
		return b.Closest("[data-row]").IsSelection(row)
	})
	require.Equal(t, 1, own.Length(), "one Remove per item")
	require.False(t, kids.Last().Is("[data-row-remove]"), "no Remove row under the fields")
}

// TestRowNoun: a list's item in the singular, from its label.
func TestRowNoun(t *testing.T) {
	for in, want := range map[string]string{
		"Tiers": "tier", "Size limits": "size limit", "Bitrate limits (bytes/s)": "bitrate limit",
		"Servers": "server", "Connection pools": "connection pool", "Categories": "category",
		"Languages": "language", "Filters": "filter", "Address": "item", "Data": "item",
	} {
		require.Equal(t, want, forms.RowNoun(in), in)
	}
}

// TestSettingsListStyleAndScript: the theme draws an item as a platter and
// its Remove in red on its header line at the row family's height (no
// Remove row is drawn, R6's last row is gone); the section's content as a
// column of groups; settings.js renumbers the headers and follows the title
// field, and finds a header's Add's list by its name.
func TestSettingsListStyleAndScript(t *testing.T) {
	css := readStatic(t, "assets/css/modal.css")
	for _, want := range []string{
		"[data-settings-form] [data-row-group] {",
		`[data-settings-form] > [data-slot="card"] [data-slot="card-content"][data-split-groups] {`,
		"color: var(--red-text); font-weight: 400;",
		"[data-settings-form] [data-row-group] > [data-row-head] > [data-row-remove]",
		"align-self: stretch; height: auto; min-height: var(--row-min); min-width: var(--row-min);",
		"[data-settings-form] [data-rows-head] {\n  display: flex; flex-wrap: nowrap;",
	} {
		require.Contains(t, css, want)
	}
	require.NotContains(t, css, "[data-rows-head] > [data-slot=\"field-content\"] { flex: 1 0 100%", "Add never takes a line of its own")
	require.NotContains(t, css, "[data-row-group] > [data-row-remove]", "Remove is no row of its own under the fields")
	js := readStatic(t, "assets/js/settings.js")
	for _, want := range []string{
		"data-row-number", "data-row-title-field", "data-row-noun", "getAttribute('data-add-row')",
		"[data-row-head] > [data-row-title]", "after.focus({ preventScroll: true })",
	} {
		require.Contains(t, js, want)
	}
}
