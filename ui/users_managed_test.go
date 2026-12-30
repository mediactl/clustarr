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
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	plexusers "github.com/mediactl/clustarr/app/catalog/controller/plex/users"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
)

// Add Managed User (owner, 2026-12-30: "the user page does not have an
// option to add managed users - only to manage existing ones. We should be
// able to add managed users from this page").

const (
	managedPath   = "/plex/users/managed"
	createManaged = "POST /api/v2/home/users/restricted"
)

// managedServer is a ui whose data service reaches plex.tv (the fake) the
// way the manager's does: through the Plex users reconciler's own
// CreateManaged. refuse, when it is not nil, is the error every create of
// a PlexUser meets.
func managedServer(t *testing.T, refuse error, objs ...client.Object) (*ui.Server, client.Client, *sharingtest.Fake) {
	t.Helper()
	b := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexUser{}, &catalogv1.PlexSharing{})
	if refuse != nil {
		b = b.WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				// The data service writes an object as its JSON said it.
				if obj.GetObjectKind().GroupVersionKind().Kind == "PlexUser" {
					return refuse
				}
				return c.Create(ctx, obj, opts...)
			},
		})
	}
	c := b.Build()
	f := sharingtest.New(t)
	r := &plexusers.Reconciler{TV: f.TV()}
	dc := datatest.Serve(t, c, datatest.Options{Namespace: usersNS, Origin: "ui", PlexAccounts: &dataserver.PlexAccounts{
		CreateManaged: r.CreateManaged,
	}})
	srv := ui.NewServer(t.Context(), ui.Options{Data: dc, Actions: actions.New(actions.DataOf(dc)), Namespace: usersNS})
	return srv, c, f
}

func plexUsers(t *testing.T, c client.Client) []catalogv1.PlexUser {
	t.Helper()
	var list catalogv1.PlexUserList
	require.NoError(t, c.List(t.Context(), &list, client.InNamespace(usersNS)))
	return list.Items
}

func madeOnPlexTV(f *sharingtest.Fake) int {
	method, path, _ := strings.Cut(createManaged, " ")
	return f.Count(method, path)
}

// One save makes the member on plex.tv under the profile chosen and
// declares it: a PlexUser of the owner's Plex Home with the share the form
// held. What a managed member cannot be (an admin, the user of an invite)
// is not taken from the form.
func TestAddManagedUserMakesTheMemberAndDeclaresIt(t *testing.T) {
	srv, c, f := managedServer(t, nil, sharing())
	rec := post(t, srv, managedPath, url.Values{
		"account": {" Ava "}, "restriction": {"teen"}, "share.all": {"1"}, "share.allowDownloads": {"1"},
		"admin": {"1"}, "invite": {"invite-x"}, "expires": {"2030-01-01"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/plex/users", rec.Header().Get("Location"))

	f.Lock()
	require.Len(t, f.Users, 1)
	made := f.Users[0]
	f.Unlock()
	assert.Equal(t, "Ava", made.Title)
	assert.True(t, made.Home)
	assert.Empty(t, made.Username, "a managed member has no account of their own")
	assert.Equal(t, "teen", made.RestrictionProfile)
	assert.Equal(t, 1, madeOnPlexTV(f))

	var got catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: actions.PlexUserName("Ava")}, &got))
	assert.Equal(t, catalogv1.PlexUserSpec{Account: "Ava", Home: true, Share: catalogv1.PlexShare{AllowDownloads: true}}, got.Spec)

	// None is no profile at all, as Plex Web sends none.
	rec = post(t, srv, managedPath, url.Values{"account": {"Ben"}, "restriction": {"none"}, "share.all": {"1"}})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	f.Lock()
	require.Len(t, f.Users, 2)
	assert.Empty(t, f.Users[1].RestrictionProfile)
	f.Unlock()
}

// Nothing plex.tv made is taken back from here, so everything that can be
// refused without it is refused before it is asked.
func TestAddManagedUserRefusesBeforePlexTVIsAsked(t *testing.T) {
	declared := plexUser(actions.PlexUserName("Kid"), catalogv1.PlexUserSpec{Account: "Kid", Home: true})
	for name, tc := range map[string]struct {
		form url.Values
		want string
	}{
		"no name":                  {url.Values{"account": {"  "}, "share.all": {"1"}}, "name"},
		"a profile Plex has not":   {url.Values{"account": {"Ava"}, "restriction": {"adult"}, "share.all": {"1"}}, "none Plex has"},
		"a share with no library":  {url.Values{"account": {"Ava"}, "share.listed": {"1"}}, "choose at least one library"},
		"a user of the name":       {url.Values{"account": {"Kid"}, "share.all": {"1"}}, "Kid is a user already"},
		"a profile and a rule too": {url.Values{"account": {"Ava"}, "restriction": {"little_kid"}, "share.all": {"1"}, "share.movies.mode": {"exclude"}, "share.movies.ratings": {"R"}}, "Plex sets the restrictions itself"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, c, f := managedServer(t, nil, sharing(), declared.DeepCopy())
			rec := post(t, srv, managedPath, tc.form)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			doc, err := goquery.NewDocumentFromReader(strings.NewReader(rec.Body.String()))
			require.NoError(t, err)
			assert.Contains(t, doc.Find(`[role="alert"]`).Text(), tc.want)
			assert.Equal(t, "Add Managed User", strings.TrimSpace(doc.Find("h1").Text()), "the form again, with what was typed")
			assert.Equal(t, strings.TrimSpace(tc.form.Get("account")), doc.Find(`input[name="account"]`).AttrOr("value", ""))
			assert.Zero(t, madeOnPlexTV(f), "plex.tv was asked for nothing")
			assert.Len(t, plexUsers(t, c), 1, "and nothing was declared")
		})
	}
}

// The Home's own members are read first: a second member of a name is a
// second profile in every Plex app, and one the owner already made is
// given access from the list instead.
func TestAddManagedUserRefusesANameTheHomeHas(t *testing.T) {
	srv, c, f := managedServer(t, nil, sharing())
	f.Lock()
	f.Users = append(f.Users, sharingtest.User{ID: 31, Title: "Kid", Home: true})
	f.Unlock()
	rec := post(t, srv, managedPath, url.Values{"account": {"kid"}, "share.all": {"1"}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "your Plex Home already has a member named kid")
	assert.Contains(t, body, "give them access from the Users list")
	assert.Zero(t, madeOnPlexTV(f))
	assert.Empty(t, plexUsers(t, c))
}

// A member plex.tv refused is nobody: nothing is declared for it.
func TestAddManagedUserDeclaresNothingWhenPlexTVRefuses(t *testing.T) {
	srv, c, f := managedServer(t, nil, sharing())
	f.Lock()
	f.Fail[createManaged] = http.StatusUnprocessableEntity
	f.Unlock()
	rec := post(t, srv, managedPath, url.Values{"account": {"Ava"}, "share.all": {"1"}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "plex.tv did not make the member")
	assert.Empty(t, plexUsers(t, c))
}

// The member stands once plex.tv has made it. Should its PlexUser then not
// be saved, the page says where the member is and what finishes the work,
// and it is not the form's fault.
func TestAMemberMadeWhoseUserWasNotSavedSaysWhereToFinish(t *testing.T) {
	srv, c, f := managedServer(t, errors.New("the store is away"), sharing())
	rec := post(t, srv, managedPath, url.Values{"account": {"Ava"}, "share.all": {"1"}})
	require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
	body := rec.Body.String()
	assert.Contains(t, body, "Ava is in your Plex Home now, but their libraries were not saved")
	assert.Contains(t, body, "Give Access finishes this")
	assert.Equal(t, 1, madeOnPlexTV(f), "the member was made, once")
	assert.Empty(t, plexUsers(t, c))
}

// The page: Add User on the Users list is a pull-down of the two ways to
// add one, and Add Managed User asks a name and a restriction profile
// where Invite Plex User asks an account.
func TestTheUsersPageOffersBothWaysToAddAUser(t *testing.T) {
	srv, _, _ := managedServer(t, nil, sharing())
	doc := usersDoc(t, srv)
	require.Equal(t, 1, doc.Find(`[data-action="add-user"]`).Length(), "one Add User control")
	assert.Equal(t, "/plex/users/new", doc.Find(`a[data-action="invite-user"]`).AttrOr("href", ""))
	assert.Equal(t, "Invite Plex User", strings.TrimSpace(doc.Find(`a[data-action="invite-user"]`).Text()))
	assert.Equal(t, managedPath+"/new", doc.Find(`a[data-action="add-managed-user"]`).AttrOr("href", ""))
	assert.Equal(t, "Add Managed User", strings.TrimSpace(doc.Find(`a[data-action="add-managed-user"]`).Text()))

	rec := get(t, srv, managedPath+"/new")
	require.Equal(t, http.StatusOK, rec.Code)
	page, err := goquery.NewDocumentFromReader(strings.NewReader(rec.Body.String()))
	require.NoError(t, err)
	assert.Equal(t, "Add Managed User", strings.TrimSpace(page.Find("h1").Text()))
	form := page.Find(`form[action="` + managedPath + `"]`)
	require.Equal(t, 1, form.Length())
	assert.Equal(t, "post", strings.ToLower(form.AttrOr("method", "")))
	name := form.Find(`input[name="account"]`)
	_, required := name.Attr("required")
	assert.True(t, required, "the name is the one thing it cannot do without")
	assert.Equal(t, "none", form.Find(`[name="restriction"]`).AttrOr("value", ""), "no restriction profile until one is chosen")
	var profiles []string
	page.Find(`#user-restriction [data-slot="select-item"]`).Each(func(_ int, s *goquery.Selection) {
		profiles = append(profiles, s.AttrOr("data-templ-value", "")+"="+strings.TrimSpace(s.Text()))
	})
	assert.Equal(t, []string{"none=None", "little_kid=Younger Kid", "older_kid=Older Kid", "teen=Teen"}, profiles)
	for _, absent := range []string{`[name="admin"]`, `[name="expires"]`, `[name="invite"]:not([type="hidden"])`, `[name="home"]:not([type="hidden"])`} {
		assert.Zero(t, form.Find(absent).Length(), "%s is nothing a managed member is asked", absent)
	}
	assert.Equal(t, "Add", strings.TrimSpace(form.Find(`button[type="submit"]`).Text()))
	assert.Equal(t, 1, form.Find(`input[name="share.all"]`).Length(), "the share a new user starts with")
}
