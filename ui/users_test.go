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
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
)

// The Users page (docs/superpowers/specs/2026-12-02-plex-users-design.md).

const usersNS = "clustarr-system"

func usersServer(t *testing.T, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexUser{}, &catalogv1.PlexSharing{}).Build()
	srv := ui.NewServer(t.Context(), ui.Options{Data: dataOf(t, c, usersNS), Actions: acts(t, c, usersNS), Namespace: usersNS})
	return srv, c
}

// sharing is a PlexSharing the manager has reported a catalog into: a
// movie library rated G to R, a show library rated TV-G to TV-MA, and a
// music library.
func sharing() *catalogv1.PlexSharing {
	return &catalogv1.PlexSharing{
		ObjectMeta: metav1.ObjectMeta{Namespace: usersNS, Name: actions.PlexSharingName, Generation: 1},
		Status: catalogv1.PlexSharingStatus{
			Server: &catalogv1.PlexServerIdentity{Name: "Clustarr Plex", MachineIdentifier: "abc"},
			Libraries: []catalogv1.PlexSharedLibrary{
				{Key: "1", ID: 101, Title: "Movies", Type: "movie", Ratings: []string{"G", "PG", "PG-13", "R"}},
				{Key: "2", ID: 102, Title: "TV Shows", Type: "show", Ratings: []string{"TV-G", "TV-14", "TV-MA"}, Labels: []string{"kids"}},
				{Key: "3", ID: 103, Title: "Music", Type: "artist"},
			},
			Unmanaged: []catalogv1.PlexUnmanagedUser{{
				ID: 9, Username: "oldfriend", Title: "Old Friend", State: catalogv1.PlexUserActive,
				Share: catalogv1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true},
			}},
			Conditions: []metav1.Condition{{
				Type: catalogv1.PlexSharingConditionSynced, Status: metav1.ConditionTrue, Reason: "Synced",
				LastTransitionTime: metav1.Now(),
			}},
		},
	}
}

// fullShare names a library, two features and a rule for each type.
func fullShare() catalogv1.PlexShare {
	return catalogv1.PlexShare{
		Libraries:      []string{"Movies", "TV Shows"},
		AllowDownloads: true, AllowLiveTV: true,
		Restrictions: &catalogv1.PlexRestrictions{
			Movies:     &catalogv1.PlexContentFilter{AllowRatings: []string{"G", "PG"}},
			Television: &catalogv1.PlexContentFilter{ExcludeRatings: []string{"TV-MA"}, ExcludeLabels: []string{"private"}},
			Music:      &catalogv1.PlexContentFilter{AllowLabels: []string{"family", "kids"}},
		},
	}
}

func plexUser(name string, spec catalogv1.PlexUserSpec) *catalogv1.PlexUser {
	return &catalogv1.PlexUser{ObjectMeta: metav1.ObjectMeta{Namespace: usersNS, Name: name, Generation: 1}, Spec: spec}
}

func TestUsersPageOffersSetUpUntilSharingExists(t *testing.T) {
	srv, c := usersServer(t)
	rec := get(t, srv, "/plex/users")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "data-sharing-missing")
	assert.NotContains(t, rec.Body.String(), `data-action="invite-user"`, "nothing to invite into yet")

	rec = post(t, srv, "/plex/users/setup", url.Values{})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var ps catalogv1.PlexSharing
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: actions.PlexSharingName}, &ps))

	rec = get(t, srv, "/plex/users")
	assert.NotContains(t, rec.Body.String(), "data-sharing-missing")
	assert.Contains(t, rec.Body.String(), `data-action="invite-user"`)
}

func TestUsersPageShowsStatesFeaturesAndRatingsPerLibrary(t *testing.T) {
	active := plexUser("alice", catalogv1.PlexUserSpec{Account: "alice@example.com", Share: fullShare()})
	active.Status = catalogv1.PlexUserStatus{
		ObservedGeneration: 1, State: catalogv1.PlexUserActive, Title: "Alice", Username: "alice", Email: "alice@example.com",
		Libraries: []catalogv1.PlexUserLibrary{
			{Title: "Movies", Type: "movie", Ratings: []string{"G", "PG"}},
			{Title: "TV Shows", Type: "show", Ratings: []string{"TV-G", "TV-14"}},
		},
	}
	pending := plexUser("bob", catalogv1.PlexUserSpec{Account: "bob"})
	declined := plexUser("carol", catalogv1.PlexUserSpec{Account: "carol"})
	declined.Status = catalogv1.PlexUserStatus{ObservedGeneration: 1, State: catalogv1.PlexUserDeclined, Conditions: []metav1.Condition{{
		Type: catalogv1.PlexUserConditionSynced, Status: metav1.ConditionFalse, Reason: catalogv1.PlexUserReasonDeclined,
		Message: "the invite is gone without a share", LastTransitionTime: metav1.Now(),
	}}}
	inv := &catalogv1.PlexInvite{
		ObjectMeta: metav1.ObjectMeta{Namespace: usersNS, Name: "invite-x", Generation: 1},
		Spec:       catalogv1.PlexInviteSpec{Code: "Abcdefgh23456789", MaxUses: 2, Share: catalogv1.PlexShare{AllowLiveTV: true}},
	}
	joined := plexUser("dave", catalogv1.PlexUserSpec{Account: "dave", Invite: "invite-x"})
	srv, _ := usersServer(t, sharing(), active, pending, declined, inv, joined)

	rec := get(t, srv, "/plex/users")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, want := range []string{
		"Clustarr Plex", "Alice", `data-user-state="Active"`, `data-user-state="Pending"`, `data-user-state="Declined"`,
		"the invite is gone without a share",
		"Downloads", "Live TV",
		"Movies: only G, PG", "TV: hides TV-MA; hides labelled private", "Music: only labelled family, kids",
		"sees G, PG", "sees TV-G, TV-14",
		"Abcdefgh23456789", "1 of 2 used", "http://example.com/join/Abcdefgh23456789",
		`data-unmanaged="oldfriend"`, `href="/plex/users/new?adopt=oldfriend"`,
	} {
		assert.Contains(t, body, want)
	}
}

func TestUserEditorSavesWhatItShows(t *testing.T) {
	spec := catalogv1.PlexUserSpec{
		Account: "alice@example.com", Share: fullShare(),
		Expires: &metav1.Time{Time: time.Date(2027, 3, 1, 23, 59, 59, 0, time.UTC)},
	}
	srv, c := usersServer(t, sharing(), plexUser("alice", spec))

	rec := get(t, srv, "/plex/users/"+usersNS+"/alice/edit")
	require.Equal(t, http.StatusOK, rec.Code)
	values := formValues(t, rec.Body.String(), "user-editor")

	rec = post(t, srv, "/plex/users/"+usersNS+"/alice", values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: "alice"}, &got))
	assert.Equal(t, spec.Share, got.Spec.Share)
	assert.Equal(t, spec.Account, got.Spec.Account)
	require.NotNil(t, got.Spec.Expires)
	assert.True(t, spec.Expires.Equal(got.Spec.Expires), "expires %v", got.Spec.Expires)
}

// TestAnEditOfAUserChangedSinceIsRefused: the editor posts the generation
// it read; one the user has moved past is refused with the reason, and
// nothing is written over the newer settings.
func TestAnEditOfAUserChangedSinceIsRefused(t *testing.T) {
	spec := catalogv1.PlexUserSpec{Account: "alice@example.com", Share: fullShare()}
	srv, c := usersServer(t, sharing(), plexUser("alice", spec))
	rec := get(t, srv, "/plex/users/"+usersNS+"/alice/edit")
	require.Equal(t, http.StatusOK, rec.Code)
	values := formValues(t, rec.Body.String(), "user-editor")
	values.Set("generation", "2")
	values.Del("share.allowDownloads")

	rec = post(t, srv, "/plex/users/"+usersNS+"/alice", values)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "the user was edited since this editor opened it")
	var got catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: "alice"}, &got))
	assert.True(t, got.Spec.Share.AllowDownloads, "the refused edit wrote nothing")
}

func TestInviteUserCreatesAPlexUser(t *testing.T) {
	srv, c := usersServer(t, sharing())
	rec := post(t, srv, "/plex/users", url.Values{
		"account": {" Friend@Example.com "}, "share.all": {"1"}, "share.allowDownloads": {"1"},
		"share.movies.mode": {"exclude"}, "share.movies.ratings": {"R"},
		"share.television.mode": {"none"}, "share.television.ratings": {"TV-MA"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: actions.PlexUserName("Friend@Example.com")}, &got))
	assert.Equal(t, catalogv1.PlexUserSpec{Account: "Friend@Example.com", Share: catalogv1.PlexShare{
		AllowDownloads: true,
		Restrictions:   &catalogv1.PlexRestrictions{Movies: &catalogv1.PlexContentFilter{ExcludeRatings: []string{"R"}}},
	}}, got.Spec, "every library, and TV's ratings dropped with its rule set to none")
}

func TestASaveRefusesAShareWithNoLibrary(t *testing.T) {
	srv, c := usersServer(t, sharing())
	rec := post(t, srv, "/plex/users", url.Values{"account": {"friend"}, "share.listed": {"1"}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "choose at least one library")
	var list catalogv1.PlexUserList
	require.NoError(t, c.List(t.Context(), &list))
	assert.Empty(t, list.Items)
}

func TestShareSectionShowsTheRatingsEachLibraryLeaves(t *testing.T) {
	srv, _ := usersServer(t, sharing())
	rec := post(t, srv, "/plex/share", url.Values{
		"share.libraries": {"Movies"}, "share.listed": {"1"},
		"share.movies.mode": {"allow"}, "share.movies.ratings": {"G", "PG"},
		"share.television.mode": {"exclude"}, "share.television.ratings": {"TV-MA"},
	})
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, want := range []string{"— shows G, PG", "— shows TV-G, TV-14", "data-share-type-preview"} {
		assert.Contains(t, body, want)
	}
	// A library row is its checkbox and title only (R4-collections-users-5):
	// the Restrictions preview is the one place ratings and types show.
	for _, gone := range []string{"data-library-type", "data-libraries-footer", "data-library-ratings", "data-rating-visible", "data-rating-hidden"} {
		assert.NotContains(t, body, gone)
	}
}

// An optional field says what empty means in its own box, as the label
// fields under Libraries do (R5-collections-users-5): Uses reads "Any
// number" and Access for "No end", their help saying the rest; the date
// keeps its native placeholder and "Empty: always.".
func TestInviteOptionalFieldsSayWhatEmptyMeans(t *testing.T) {
	srv, _ := usersServer(t, sharing())
	body := get(t, srv, "/plex/invites/new").Body.String()
	requireTag(t, body, `id="invite-maxUses"`, `placeholder="Any number"`)
	requireTag(t, body, `id="invite-accessDays"`, `placeholder="No end"`)
	assert.NotContains(t, tagWith(t, body, `id="invite-expires"`), "placeholder=", "the date keeps its native one")
	for _, help := range []string{"How many people may join.<", "From joining.<", "Empty: always."} {
		assert.Contains(t, body, help)
	}
	for _, gone := range []string{"Empty: any number", "Empty: no end"} {
		assert.NotContains(t, body, gone)
	}
}

var codeInLink = regexp.MustCompile(`/join/([A-Za-z0-9]+)`)

func TestAnInviteLinkMakesUsersUntilItIsUsedUp(t *testing.T) {
	srv, c := usersServer(t, sharing())
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	ui.SetNowForTest(srv, func() time.Time { return now })

	rec := post(t, srv, "/plex/invites", url.Values{
		"maxUses": {"1"}, "accessDays": {"30"}, "share.libraries": {"Movies"}, "share.listed": {"1"},
		"share.allowLiveTV": {"1"}, "share.movies.mode": {"allow"}, "share.movies.ratings": {"G"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var invites catalogv1.PlexInviteList
	require.NoError(t, c.List(t.Context(), &invites))
	require.Len(t, invites.Items, 1)
	inv := invites.Items[0]
	assert.Regexp(t, `^[A-Za-z0-9]{16}$`, inv.Spec.Code)

	page := get(t, srv, "/plex/users").Body.String()
	m := codeInLink.FindStringSubmatch(page)
	require.NotNil(t, m, "the page shows the link")
	require.Equal(t, inv.Spec.Code, m[1])

	rec = get(t, srv, "/join/"+inv.Spec.Code)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `data-join-state="open"`)
	assert.Contains(t, rec.Body.String(), "Join Clustarr Plex")
	assert.NotContains(t, rec.Body.String(), "data-sidebar", "the join page carries none of the app's chrome")

	rec = post(t, srv, "/join/"+inv.Spec.Code, url.Values{"account": {"friend@example.com"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `data-join-state="joined"`)
	var u catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: actions.PlexUserName("friend@example.com")}, &u))
	assert.Equal(t, inv.Name, u.Spec.Invite)
	assert.Equal(t, inv.Spec.Share, u.Spec.Share)
	require.NotNil(t, u.Spec.Expires)
	assert.Equal(t, now.Add(30*24*time.Hour), u.Spec.Expires.UTC())

	rec = post(t, srv, "/join/"+inv.Spec.Code, url.Values{"account": {"another"}})
	assert.Equal(t, http.StatusGone, rec.Code)
	assert.Contains(t, rec.Body.String(), `data-join-state="UsedUp"`)
	assert.Contains(t, get(t, srv, "/plex/users").Body.String(), "1 of 1 used")
}

func TestJoinRefusesWhatAnInviteDoesNotAllow(t *testing.T) {
	expired := &catalogv1.PlexInvite{
		ObjectMeta: metav1.ObjectMeta{Namespace: usersNS, Name: "invite-old"},
		Spec: catalogv1.PlexInviteSpec{
			Code:    "Oldoldoldold2345",
			Expires: &metav1.Time{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		},
	}
	open := &catalogv1.PlexInvite{
		ObjectMeta: metav1.ObjectMeta{Namespace: usersNS, Name: "invite-open"},
		Spec:       catalogv1.PlexInviteSpec{Code: "Openopenopen2345"},
	}
	srv, _ := usersServer(t, sharing(), expired, open, plexUser(actions.PlexUserName("taken"), catalogv1.PlexUserSpec{Account: "taken"}))

	assert.Equal(t, http.StatusNotFound, get(t, srv, "/join/Nosuchcode234567").Code)
	assert.Equal(t, http.StatusNotFound, post(t, srv, "/join/Nosuchcode234567", url.Values{"account": {"x"}}).Code)
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/join/openopenopen2345").Code, "a code is matched exactly")

	rec := post(t, srv, "/join/Oldoldoldold2345", url.Values{"account": {"x"}})
	assert.Equal(t, http.StatusGone, rec.Code)
	assert.Contains(t, rec.Body.String(), "has expired")

	rec = post(t, srv, "/join/Openopenopen2345", url.Values{"account": {"has space"}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = post(t, srv, "/join/Openopenopen2345", url.Values{"account": {"taken"}})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "access or an invitation already")
}

func TestManageStartsFromTheShareAPlexUserHas(t *testing.T) {
	srv, _ := usersServer(t, sharing())
	rec := get(t, srv, "/plex/users/new?adopt=oldfriend")
	require.Equal(t, http.StatusOK, rec.Code)
	values := formValues(t, rec.Body.String(), "user-editor")
	assert.Equal(t, "oldfriend", values.Get("account"))
	assert.Equal(t, []string{"Movies"}, values["share.libraries"])
	assert.Equal(t, "1", values.Get("share.allowDownloads"))
	assert.Empty(t, values.Get("share.allowLiveTV"))
	assert.Empty(t, values.Get("share.all"))
}

// homeSharing is sharing() with a Plex Home member that has no username:
// the Home's name for it is the title.
func homeSharing() *catalogv1.PlexSharing {
	ps := sharing()
	ps.Status.Unmanaged = append(ps.Status.Unmanaged, catalogv1.PlexUnmanagedUser{
		ID: 11, Title: "Kiddo", Home: true, State: catalogv1.PlexUserActive,
		Share: catalogv1.PlexShare{Libraries: []string{"Movies"}},
	})
	return ps
}

func TestManageAHomeMemberCarriesItsTitleAndHome(t *testing.T) {
	srv, c := usersServer(t, homeSharing())
	rec := get(t, srv, "/plex/users")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `href="/plex/users/new?adopt=Kiddo&amp;home=1"`)
	assert.Contains(t, rec.Body.String(), `href="/plex/users/new?adopt=oldfriend"`, "a non-Home row is unchanged")

	rec = get(t, srv, "/plex/users/new?adopt=Kiddo&home=1")
	require.Equal(t, http.StatusOK, rec.Code)
	values := formValues(t, rec.Body.String(), "user-editor")
	assert.Equal(t, "Kiddo", values.Get("account"))
	assert.Equal(t, "1", values.Get("home"))
	assert.Equal(t, []string{"Movies"}, values["share.libraries"])

	rec = post(t, srv, "/plex/users", values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: actions.PlexUserName("Kiddo")}, &got))
	assert.True(t, got.Spec.Home)

	// A plain account never gets the flag, with or without the query.
	rec = get(t, srv, "/plex/users/new?adopt=oldfriend&home=1")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, formValues(t, rec.Body.String(), "user-editor").Get("home"))
}

// A member the owner added to the Plex Home from a Plex app holds no share
// of the server, and the Plex apps show it no library (owner's talos,
// 2026-12-29). The manager lists it as Unshared; the page says so, and
// Give Access opens the editor on the share a new user starts with, since
// the member has none to start from.
func TestAHomeMemberWithNoLibrariesIsListedAndGivenTheDefaultShare(t *testing.T) {
	ps := homeSharing()
	ps.Spec.Defaults = catalogv1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true}
	ps.Status.Unmanaged = append(ps.Status.Unmanaged, catalogv1.PlexUnmanagedUser{
		ID: 21, Title: "Fred", Home: true, State: catalogv1.PlexUserUnshared,
	})
	srv, c := usersServer(t, ps)
	rec := get(t, srv, "/plex/users")
	require.Equal(t, http.StatusOK, rec.Code)
	page := rec.Body.String()
	assert.Contains(t, page, `data-unmanaged="Fred"`)
	assert.Contains(t, page, `data-unmanaged-state="Unshared"`)
	assert.Contains(t, page, "No libraries")
	assert.Contains(t, page, "sees no library in Plex")
	assert.Contains(t, page, "Give Access")
	assert.Contains(t, page, `href="/plex/users/new?adopt=Fred&amp;home=1"`)
	assert.Contains(t, page, "A member of your Plex Home with no libraries sees none in Plex")
	assert.Contains(t, page, `data-unmanaged-state="Active"`, "a row with a share reads as it did")

	rec = get(t, srv, "/plex/users/new?adopt=Fred&home=1")
	require.Equal(t, http.StatusOK, rec.Code)
	values := formValues(t, rec.Body.String(), "user-editor")
	assert.Equal(t, "Fred", values.Get("account"))
	assert.Equal(t, "1", values.Get("home"))
	assert.Equal(t, []string{"Movies"}, values["share.libraries"], "the defaults, not the nothing the member holds")
	assert.Equal(t, "1", values.Get("share.allowDownloads"))

	rec = post(t, srv, "/plex/users", values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: actions.PlexUserName("Fred")}, &got))
	assert.True(t, got.Spec.Home)
	assert.Equal(t, "Fred", got.Spec.Account)
	assert.Equal(t, []string{"Movies"}, got.Spec.Share.Libraries)
	assert.True(t, got.Spec.Share.AllowDownloads)

	// With nobody unshared the section says nothing of it.
	srv, _ = usersServer(t, homeSharing())
	rec = get(t, srv, "/plex/users")
	assert.NotContains(t, rec.Body.String(), "sees none in Plex")
	assert.NotContains(t, rec.Body.String(), "Give Access")
}

func TestSavingAUserKeepsHomeAndANewUserIsHomeOnlyWhenPosted(t *testing.T) {
	srv, c := usersServer(t, sharing(), plexUser("kiddo", catalogv1.PlexUserSpec{Account: "Kiddo", Home: true, Share: fullShare()}))
	rec := get(t, srv, "/plex/users/"+usersNS+"/kiddo/edit")
	require.Equal(t, http.StatusOK, rec.Code)
	values := formValues(t, rec.Body.String(), "user-editor")
	assert.Equal(t, "1", values.Get("home"), "the editor carries home")
	assert.Contains(t, rec.Body.String(), "A member of your Plex Home")

	rec = post(t, srv, "/plex/users/"+usersNS+"/kiddo", values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: "kiddo"}, &got))
	assert.True(t, got.Spec.Home, "a save does not erase home")

	values.Del("home")
	rec = post(t, srv, "/plex/users/"+usersNS+"/kiddo", values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: "kiddo"}, &got))
	assert.True(t, got.Spec.Home, "home is immutable: the update mask leaves it alone")

	// A new user posted without home is not a Home member.
	rec = post(t, srv, "/plex/users", url.Values{"account": {"plainfriend"}, "share.all": {"1"}})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: actions.PlexUserName("plainfriend")}, &got))
	assert.False(t, got.Spec.Home)
}

func TestRemoveDeletesThePlexUser(t *testing.T) {
	srv, c := usersServer(t, sharing(), plexUser("alice", catalogv1.PlexUserSpec{Account: "alice"}))
	// As the row's Remove button sends it: htmx, into #action-status, from
	// the Users page.
	req := httptest.NewRequest(http.MethodPost, "/plex/users/"+usersNS+"/alice/delete",
		strings.NewReader(url.Values{"return": {"/plex/users"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "action-status")
	req.Header.Set("HX-Current-URL", "http://example.com/plex/users")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "User removed")
	assert.Contains(t, rec.Header().Get("HX-Trigger"), "page-changed", "the list redraws")
	var list catalogv1.PlexUserList
	require.NoError(t, c.List(t.Context(), &list))
	assert.Empty(t, list.Items)
}

func TestTheRatingRuleOffersTheLibrariesRatingsInTheirOrder(t *testing.T) {
	srv, _ := usersServer(t, sharing())
	body := post(t, srv, "/plex/share", url.Values{"share.all": {"1"}, "share.television.mode": {"allow"}}).Body.String()
	g, pg := strings.Index(body, `value="TV-G"`), strings.Index(body, `value="TV-14"`)
	require.Positive(t, g)
	require.Positive(t, pg)
	assert.Less(t, g, pg, "TV-G before TV-14, as the library lists them")
}

func TestTheUsersListGoesBackToTheLibraryAndAnEditorReturnsToIt(t *testing.T) {
	srv, _ := usersServer(t, sharing(), plexUser("alice", catalogv1.PlexUserSpec{Account: "alice"}))
	list := get(t, srv, "/plex/users").Body.String()
	edit := get(t, srv, "/plex/users/"+usersNS+"/alice/edit").Body.String()
	backTo := regexp.MustCompile(`data-back[^>]*href="([^"]*)"|href="([^"]*)"[^>]*data-back`)
	l := backTo.FindStringSubmatch(list)
	require.NotNil(t, l, "Users sits under Library (R4-shell-nav-2): its list goes back to it")
	assert.Equal(t, "/library", l[1]+l[2])
	m := backTo.FindStringSubmatch(edit)
	require.NotNil(t, m, "an editor has a back button")
	assert.Contains(t, m[1]+m[2], "/plex/users")
}
