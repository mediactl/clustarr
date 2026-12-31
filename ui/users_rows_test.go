// Copyright (C) 2026 The Clustarr Authors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package ui_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui/views"
)

// The Users list on a phone (owner, 2026-12-30: "the buttons go off the
// screen and do not fit nicely in the containers"; the designer's ruling
// of that day, style guide §7.1): a row is one target, its editor, with
// everything else in the list's one row menu behind a trailing "…". A
// wider page keeps the row's buttons, so both are in the markup and the
// stylesheet picks by width.
func TestAUsersRowIsOneTargetWithItsActionsInTheRowMenu(t *testing.T) {
	inv := &catalogv1.PlexInvite{}
	inv.Namespace, inv.Name, inv.Generation = usersNS, "invite-x", 1
	inv.Spec = catalogv1.PlexInviteSpec{Code: "Abcdefgh23456789", MaxUses: 2}
	srv, _ := usersServer(t, append(avatarUsers(), ownedSharing(), inv)...)
	doc := usersDoc(t, srv)

	users := doc.Find(`[data-users-section="users"]`)
	assert.Equal(t, "users-menu", users.AttrOr("data-row-menu", ""))
	menu := doc.Find(`#users-menu[data-rm-menu="users-menu"]`)
	require.Equal(t, 1, menu.Length(), "one menu for every row of the list")
	type entry struct{ label, act, when, target string }
	entries := func(menu *goquery.Selection) []entry {
		var out []entry
		menu.Find(`[role="menuitem"]`).Each(func(_ int, s *goquery.Selection) {
			out = append(out, entry{strings.TrimSpace(s.Text()), s.AttrOr("data-rm-act", ""), s.AttrOr("data-rm-when", ""), s.AttrOr("data-rm-target", "")})
		})
		return out
	}
	assert.Equal(t, []entry{
		{"Edit", "open", "data-user-edit=user", ""},
		{"Edit Profile", "open", "data-user-edit=owner", ""},
		{"Change Image…", "proxy", "", `[data-action="change-image"] input[type="file"]`},
		{"Remove…", "proxy", "", `[data-user-remove]`},
	}, entries(menu))
	_, danger := menu.Find(`[data-rm-target="[data-user-remove]"]`).Attr("data-rm-danger")
	assert.True(t, danger)

	owner := users.Find(`[data-user="owner"]`)
	kid := users.Find(`[data-user="` + usersNS + `/kid"]`)
	alice := users.Find(`[data-user="` + usersNS + `/alice"]`)
	for name, tc := range map[string]struct {
		row              *goquery.Selection
		edit, href       string
		image, removable bool
	}{
		"the owner":        {owner, "owner", views.OwnerProfilePath, true, false},
		"a managed member": {kid, "user", "/plex/users/" + usersNS + "/kid/edit", true, true},
		"a friend":         {alice, "user", "/plex/users/" + usersNS + "/alice/edit", false, true},
	} {
		require.Equal(t, 1, tc.row.Length(), name)
		_, isRow := tc.row.Attr("data-rm-row")
		assert.True(t, isRow, name)
		assert.Equal(t, tc.edit, tc.row.AttrOr("data-user-edit", ""), name)
		assert.Equal(t, tc.href, tc.row.AttrOr("data-rm-href", ""), name)
		assert.NotEmpty(t, tc.row.AttrOr("data-rm-title", ""), name)
		// The name is the row's link: on a phone its hit area is the row.
		assert.Equal(t, tc.href, tc.row.Find(`[data-slot="item-title"] a`).AttrOr("href", ""), name)
		assert.Equal(t, 1, tc.row.Find(`[data-user-more] > [data-rm-more]`).Length(), "%s: the row's …", name)
		assert.Equal(t, 1, tc.row.Find(`[data-user-actions]`).Length(), "%s: a wide row's buttons", name)
		// What the menu's proxies press is in the row, or the item hides.
		assert.Equal(t, tc.image, tc.row.Find(`[data-action="change-image"] input[type="file"]`).Length() == 1, "%s: Change Image", name)
		assert.Equal(t, tc.removable, tc.row.Find(`[data-user-remove]`).Length() == 1, "%s: Remove", name)
	}
	assert.Contains(t, kid.Find(`[data-slot="item-description"]`).Text(), "Managed", "a managed member says so where a friend has an account")
	assert.Equal(t, "All libraries", strings.TrimSpace(kid.Find(`[data-user-share]`).Text()), "the share in words, for the row a phone draws")
	_, indented := kid.Attr("data-user-member")
	assert.True(t, indented)

	invites := doc.Find(`[data-users-section="invites"]`)
	assert.Equal(t, "invites-menu", invites.AttrOr("data-row-menu", ""))
	assert.Equal(t, []entry{
		{"Copy Link", "copy", "", ""},
		{"Edit", "open", "", ""},
		{"Delete…", "proxy", "", `[data-invite-delete]`},
	}, entries(doc.Find(`#invites-menu[data-rm-menu="invites-menu"]`)))
	row := invites.Find(`[data-invite="` + usersNS + `/invite-x"]`)
	require.Equal(t, 1, row.Length())
	assert.Equal(t, "/plex/invites/"+usersNS+"/invite-x/edit", row.AttrOr("data-rm-href", ""))
	assert.Equal(t, 1, row.Find(`[data-user-more] > [data-rm-more]`).Length())
	assert.Equal(t, 1, row.Find(`[data-invite-delete]`).Length())
}

// The stylesheet's half of the phone's row: under 40rem the row's buttons,
// the feature badges and the libraries' disclosure are not drawn and the
// "…" is; a managed member starts where the owner does.
func TestAPhonesUsersRowHidesTheButtonsTheMenuHolds(t *testing.T) {
	css, err := os.ReadFile("static/input.css")
	require.NoError(t, err)
	sheet := string(css)
	start := strings.Index(sheet, "[data-user-more],\n[data-user-share] {\n  display: none;")
	require.GreaterOrEqual(t, start, 0, "wide: neither the … nor the share's words")
	phone := sheet[start:]
	at := strings.Index(phone, "@media (width < 40rem) {")
	require.GreaterOrEqual(t, at, 0)
	phone = phone[at:]
	for _, rule := range []string{
		`> [data-user-actions]`, `[data-user-features]`, `[data-user-libraries]`,
		`[data-user-more] {`, `[data-grouped] > [data-slot="item"][data-user-member] {`,
		`padding-inline-start: var(--platter-pad);`,
	} {
		assert.Contains(t, phone, rule)
	}
}

// Pull to refresh (owner, 2026-12-30: "scrolling up past the top of the
// page refreshes the page without pulling the background down past the
// top bar"; style guide §4.3). The page no longer rubber-bands, so the
// backdrop and the bars stay put; pullrefresh.js opens a gap under the top
// bar and asks #page-refresh for the page in place.
func TestTheShellRefreshesInPlaceOnAPull(t *testing.T) {
	srv, _ := usersServer(t, sharing())
	doc := usersDoc(t, srv)

	refresh := doc.Find(`#page-refresh`)
	require.Equal(t, 1, refresh.Length())
	assert.Regexp(t, regexp.MustCompile(`(^|,\s*)pull-refresh(,|$)`), refresh.AttrOr("hx-trigger", ""), "the pull's own event asks for the page")
	assert.Contains(t, refresh.AttrOr("hx-trigger", ""), "page-changed from:body", "as an action's does")
	assert.Equal(t, "#page-body", refresh.AttrOr("hx-target", ""))
	assert.Equal(t, "Not Refreshed", refresh.AttrOr("data-fail-title", ""))

	spinner := doc.Find(`#pull-refresh`)
	require.Equal(t, 1, spinner.Length())
	_, hidden := spinner.Attr("hidden")
	assert.True(t, hidden, "nothing is drawn until a pull")
	assert.Equal(t, 1, spinner.Find(`[data-slot="spinner"]`).Length())
	assert.Zero(t, doc.Find(`#page-body #pull-refresh`).Length(), "outside what a refresh swaps")

	var scripts []string
	doc.Find(`head script[src]`).Each(func(_ int, s *goquery.Selection) {
		src := s.AttrOr("src", "")
		src = src[strings.LastIndex(src, "/")+1:]
		if i := strings.IndexByte(src, '?'); i >= 0 {
			src = src[:i]
		}
		scripts = append(scripts, src)
	})
	at := func(name string) int {
		for i, s := range scripts {
			if s == name {
				return i
			}
		}
		t.Fatalf("%s is not loaded: %v", name, scripts)
		return -1
	}
	assert.Greater(t, at("pullrefresh.js"), at("feedback.js"), "after the script whose #page-refresh it asks")
	assert.Greater(t, at("pullrefresh.js"), at("sheetdrag.js"), "and after the sheets a pull never starts under")

	css, err := os.ReadFile("static/input.css")
	require.NoError(t, err)
	assert.Regexp(t, regexp.MustCompile(`(?s)html,\s*body\s*\{[^}]*overscroll-behavior-y:\s*none;`), string(css), "the page itself never rubber-bands")
	assert.Contains(t, string(css), "[data-pull-space] {")

	js, err := os.ReadFile("static/pullrefresh.js")
	require.NoError(t, err)
	script := string(js)
	for _, want := range []string{
		`"(pointer: coarse)"`,                                            // a finger's gesture only
		`"pull-refresh"`,                                                 // the event #page-refresh listens for
		`data-pull-space`,                                                // the gap is a spacer: nothing is transformed
		`[data-topbar]`,                                                  // under the top bar, which stays
		`#guide-body`,                                                    // never on the TV Guide's own scroller
		`window.scrollY`,                                                 // only from the top
		`"htmx:afterSettle"`, `"htmx:responseError"`, `"htmx:sendError"`, // every way a request ends
	} {
		assert.Contains(t, script, want)
	}
}
