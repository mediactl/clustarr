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
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
)

// ownedSharing is sharing() once the manager has read who owns the server,
// with a member of the owner's Plex Home that the owner made and that
// holds no share and no PlexUser.
func ownedSharing() *catalogv1.PlexSharing {
	ps := sharing()
	ps.Status.Owner, ps.Status.OwnerID = "boss", 100
	ps.Status.OwnerTitle, ps.Status.OwnerThumb = "The Boss", "https://plex.tv/users/aaa/avatar?c=1"
	ps.Status.Unmanaged = append(ps.Status.Unmanaged, catalogv1.PlexUnmanagedUser{
		ID: 21, Title: "Fred", Home: true, State: catalogv1.PlexUserUnshared, Thumb: "https://plex.tv/users/fff/avatar?c=1",
	})
	return ps
}

// kid is a managed member of the owner's Plex Home a PlexUser declares,
// adult a member of it with a Plex account of their own, and alice a
// friend.
func avatarUsers() []client.Object {
	kid := plexUser("kid", catalogv1.PlexUserSpec{Account: "Kid", Home: true})
	kid.Status = catalogv1.PlexUserStatus{ObservedGeneration: 1, State: catalogv1.PlexUserActive, ID: 31, Title: "Kid", Home: true, Thumb: "https://plex.tv/users/kkk/avatar?c=1"}
	adult := plexUser("adult", catalogv1.PlexUserSpec{Account: "Adult", Home: true})
	adult.Status = catalogv1.PlexUserStatus{ObservedGeneration: 1, State: catalogv1.PlexUserActive, ID: 32, Title: "Adult", Username: "adult", Email: "adult@example.com", Home: true, Thumb: "https://plex.tv/users/ddd/avatar?c=1"}
	alice := plexUser("alice", catalogv1.PlexUserSpec{Account: "alice@example.com"})
	alice.Status = catalogv1.PlexUserStatus{ObservedGeneration: 1, State: catalogv1.PlexUserActive, ID: 33, Title: "Alice", Username: "alice", Email: "alice@example.com", Thumb: "https://plex.tv/users/lll/avatar?c=1"}
	return []client.Object{kid, adult, alice}
}

func usersDoc(t *testing.T, srv *ui.Server) *goquery.Document {
	t.Helper()
	rec := get(t, srv, "/plex/users")
	require.Equal(t, http.StatusOK, rec.Code)
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(rec.Body.String()))
	require.NoError(t, err)
	return doc
}

// The managed members of the owner's Plex Home are the owner's accounts,
// with no sign-in of their own: they are listed under the owner's row
// (owner, 2026-12-30: "Managed users should be listed under the owner
// account in the UI"), one a PlexUser declares and one none does alike.
// Anyone with a Plex account of their own is in the list below, a member
// of the Home too. Every row shows its account's image through the ui's
// proxy, and the owner's and a declared managed member's can be changed.
func TestManagedMembersAreListedUnderTheOwnerWithTheirImages(t *testing.T) {
	srv, _ := usersServer(t, append(avatarUsers(), ownedSharing())...)
	doc := usersDoc(t, srv)

	group := doc.Find(`[data-users-section="users"] [data-owner-group]`)
	require.Equal(t, 1, group.Length())
	rows := group.ChildrenFiltered(`[data-slot="item"]`)
	require.Equal(t, 3, rows.Length(), "the owner, then the two managed members")
	owner, kid, fred := rows.Eq(0), rows.Eq(1), rows.Eq(2)

	assert.Equal(t, "boss", owner.AttrOr("data-owner", ""))
	assert.Contains(t, owner.Find(`[data-slot="item-title"]`).Text(), "The Boss")
	assert.Equal(t, 1, owner.Find(`[data-owner-badge]`).Length())
	assert.Contains(t, owner.Find(`[data-slot="item-description"]`).Text(), "boss", "the username, since the name shown is another")
	_, nested := owner.Attr("data-user-member")
	assert.False(t, nested)

	assert.Equal(t, usersNS+"/kid", kid.AttrOr("data-user", ""))
	_, nested = kid.Attr("data-user-member")
	assert.True(t, nested, "drawn under the owner")
	assert.Equal(t, "Fred", fred.AttrOr("data-unmanaged", ""))
	_, nested = fred.Attr("data-user-member")
	assert.True(t, nested)
	assert.Contains(t, fred.Text(), "Give Access", "an undeclared member keeps its button")
	assert.Contains(t, doc.Find(`[data-users-section="users"]`).Text(), "A member of your Plex Home with no libraries sees none in Plex")

	// Everyone with an account of their own is below, a Home member too.
	others := doc.Find(`[data-users-section="users"] [data-slot="item-group"]`).Not(`[data-owner-group]`).ChildrenFiltered(`[data-slot="item"]`)
	var names []string
	others.Each(func(_ int, s *goquery.Selection) {
		names = append(names, s.AttrOr("data-user", ""))
		_, nested := s.Attr("data-user-member")
		assert.False(t, nested)
		assert.Zero(t, s.Find(`[data-avatar-form]`).Length(), "an account with its own sign-in sets its image at plex.tv")
	})
	assert.Equal(t, []string{usersNS + "/adult", usersNS + "/alice"}, names)
	unmanaged := doc.Find(`[data-users-section="unmanaged"] [data-slot="item"]`)
	require.Equal(t, 1, unmanaged.Length(), "Fred is under the owner, not here too")
	assert.Equal(t, "oldfriend", unmanaged.AttrOr("data-unmanaged", ""))

	// Each image is the ui's own address for it, never plex.tv's.
	for name, row := range map[string]*goquery.Selection{"the owner": owner, "kid": kid, "fred": fred, "alice": others.Eq(1)} {
		src := row.Find(`[data-avatar] img`).AttrOr("src", "")
		assert.True(t, strings.HasPrefix(src, "/art/search?"), "%s: %q", name, src)
	}
	assert.Zero(t, doc.Find(`img[src^="https://"]`).Length(), "the browser loads no provider's address")
	assert.Equal(t, "O", strings.TrimSpace(unmanaged.Find(`[data-avatar] [data-icon-tile]`).Text()), "with no image, the name's initial")
	assert.Zero(t, unmanaged.Find(`[data-avatar] img`).Length())

	// Change Image: the owner's own names nobody, a member's its PlexUser.
	forms := group.Find(`form[data-avatar-form]`)
	require.Equal(t, 2, forms.Length(), "the owner's and the declared member's")
	assert.Equal(t, 1, owner.Find(`form[data-avatar-form]`).Length())
	assert.Equal(t, 1, kid.Find(`form[data-avatar-form]`).Length())
	assert.Empty(t, owner.Find(`form[data-avatar-form] input[name="user"]`).AttrOr("value", "?"))
	assert.Equal(t, "kid", kid.Find(`form[data-avatar-form] input[name="user"]`).AttrOr("value", ""))
	form := kid.Find(`form[data-avatar-form]`)
	assert.Equal(t, "/plex/users/avatar", form.AttrOr("hx-post", ""))
	assert.Equal(t, "multipart/form-data", form.AttrOr("hx-encoding", ""))
	assert.Equal(t, "multipart/form-data", form.AttrOr("enctype", ""))
	assert.Equal(t, "image/png,image/jpeg", form.Find(`input[type="file"][name="image"]`).AttrOr("accept", ""))
	assert.Equal(t, "Change Kid’s profile image", form.Find(`input[type="file"]`).AttrOr("aria-label", ""))
}

// Until the manager has read who owns the server there is no owner's row
// to list anyone under: a managed member is in the lists as before.
func TestWithNoOwnerReadManagedMembersAreInTheLists(t *testing.T) {
	ps := ownedSharing()
	ps.Status.Owner, ps.Status.OwnerID, ps.Status.OwnerTitle, ps.Status.OwnerThumb = "", 0, "", ""
	srv, _ := usersServer(t, append(avatarUsers(), ps)...)
	doc := usersDoc(t, srv)
	assert.Zero(t, doc.Find(`[data-owner-group]`).Length())
	assert.Zero(t, doc.Find(`[data-user-member]`).Length())
	assert.Equal(t, 3, doc.Find(`[data-users-section="users"] [data-slot="item"]`).Length())
	assert.Equal(t, 2, doc.Find(`[data-users-section="unmanaged"] [data-slot="item"]`).Length())
}

// avatarServer is usersServer whose data service has a way to plex.tv, as
// the manager's has: the fake plex.tv, asked through the client the
// manager asks it with. After an image is set it does what the manager's
// pass then does: reads the image's new address at plex.tv and writes it
// to the statuses.
func avatarServer(t *testing.T, objs ...client.Object) (*ui.Server, *sharingtest.Fake) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexUser{}, &catalogv1.PlexSharing{}).Build()
	f := sharingtest.New(t)
	// plex.tv holds what the objects say the manager last read of it.
	f.Owner, f.OwnerTitle, f.OwnerThumb = "boss", "The Boss", "https://plex.tv/users/aaa/avatar?c=1"
	f.Users = []sharingtest.User{
		{ID: 31, Title: "Kid", Home: true, Thumb: "https://plex.tv/users/kkk/avatar?c=1"},
		{ID: 33, Title: "Alice", Username: "alice", Email: "alice@example.com", Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine}}},
	}
	tv := f.TV()
	pass := func(ctx context.Context) {
		owner, err := tv.Owner(ctx)
		require.NoError(t, err)
		var ps catalogv1.PlexSharing
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: usersNS, Name: actions.PlexSharingName}, &ps))
		ps.Status.OwnerThumb = owner.Thumb
		require.NoError(t, c.Status().Update(ctx, &ps)) //nolint:forbidigo // stands for the manager's pass
		home, err := tv.ListHome(ctx)
		require.NoError(t, err)
		for _, m := range home {
			var users catalogv1.PlexUserList
			require.NoError(t, c.List(ctx, &users, client.InNamespace(usersNS)))
			for i := range users.Items {
				if u := &users.Items[i]; u.Status.ID == m.ID && u.Status.Thumb != m.Thumb {
					u.Status.Thumb = m.Thumb
					require.NoError(t, c.Status().Update(ctx, u)) //nolint:forbidigo // stands for the manager's pass
				}
			}
		}
	}
	dc := datatest.Serve(t, c, datatest.Options{Namespace: usersNS, Origin: "ui", PlexAccounts: &dataserver.PlexAccounts{
		SetAvatar: func(ctx context.Context, _ string, member int64, image []byte) error {
			if err := tv.SetAvatar(ctx, member, image); err != nil {
				return err
			}
			pass(ctx)
			return nil
		},
	}})
	srv := ui.NewServer(t.Context(), ui.Options{Data: dc, Actions: actions.New(actions.DataOf(dc)), Namespace: usersNS})
	return srv, f
}

func uploadAvatar(t *testing.T, srv *ui.Server, user string, img []byte, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	require.NoError(t, form.WriteField("user", user))
	require.NoError(t, form.WriteField("return", "/plex/users"))
	part, err := form.CreateFormFile("image", "photo.jpg")
	require.NoError(t, err)
	_, _ = part.Write(img)
	require.NoError(t, form.Close())
	req := httptest.NewRequest(http.MethodPost, "/plex/users/avatar", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	if htmx {
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", "action-status")
		req.Header.Set("HX-Current-URL", "http://example.com/plex/users")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// Change Image, end to end but for plex.tv itself: the photograph chosen
// reaches plex.tv as the square PNG Plex Web would send, for the member
// the manager knows by id or for the owner, and the page drawn after it
// shows the image at its new address. An account with a sign-in of its
// own is refused before plex.tv is asked.
func TestChangeImageSendsPlexTVASquarePNGAndThePageShowsTheNewImage(t *testing.T) {
	srv, f := avatarServer(t, append(avatarUsers(), ownedSharing())...)
	var photo bytes.Buffer
	require.NoError(t, jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 300, 200)), nil))
	kidSrc := func() string {
		return usersDoc(t, srv).Find(`[data-user="`+usersNS+`/kid"] [data-avatar] img`).AttrOr("src", "")
	}
	ownerSrc := func() string {
		return usersDoc(t, srv).Find(`[data-user="owner"] [data-avatar] img`).AttrOr("src", "")
	}
	kidBefore, ownerBefore := kidSrc(), ownerSrc()

	start := time.Now()
	rec := uploadAvatar(t, srv, "kid", photo.Bytes(), true)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "Image Updated")
	assert.Contains(t, rec.Header().Get("HX-Trigger"), "page-changed", "the page redraws itself")
	assert.Less(t, time.Since(start), 5*time.Second, "the answer comes when the new address is read, not after the whole wait")

	f.Lock()
	require.Len(t, f.Avatars, 1)
	sent := f.Avatars[0]
	f.Unlock()
	assert.Equal(t, 31, sent.UserID, "the member by the id the manager read")
	assert.Equal(t, "image/png", sent.ContentType)
	cfg, format, err := image.DecodeConfig(bytes.NewReader(sent.Image))
	require.NoError(t, err)
	assert.Equal(t, "png", format)
	assert.Equal(t, [2]int{200, 200}, [2]int{cfg.Width, cfg.Height}, "the square at the photograph's centre")

	kidAfter := kidSrc()
	assert.NotEqual(t, kidBefore, kidAfter, "the row shows the image at its new address")
	assert.True(t, strings.HasPrefix(kidAfter, "/art/search?"))
	assert.Equal(t, ownerBefore, ownerSrc(), "and nobody else's changed")

	// The owner's own, posted as a plain form.
	rec = uploadAvatar(t, srv, "", photo.Bytes(), false)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/plex/users", rec.Header().Get("Location"))
	f.Lock()
	require.Len(t, f.Avatars, 2)
	assert.Zero(t, f.Avatars[1].UserID, "the owner's own names nobody")
	f.Unlock()
	assert.NotEqual(t, ownerBefore, ownerSrc())

	// A friend's is theirs to change.
	rec = uploadAvatar(t, srv, "alice", photo.Bytes(), true)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "data-action-error")
	assert.Contains(t, rec.Body.String(), "Alice has a Plex account of their own")
	// And what is no image goes nowhere.
	rec = uploadAvatar(t, srv, "kid", []byte("no image"), true)
	assert.Contains(t, rec.Body.String(), "neither a PNG nor a JPEG")
	f.Lock()
	assert.Len(t, f.Avatars, 2, "plex.tv was sent nothing more")
	f.Unlock()
}

// plex.tv may keep an image's address, or the manager may not have read
// it yet: the upload's answer waits only so long, and the image is set
// all the same.
func TestChangeImageAnswersWhenTheNewAddressIsNotReadInTime(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(append(avatarUsers(), ownedSharing())...).
		WithStatusSubresource(&catalogv1.PlexUser{}, &catalogv1.PlexSharing{}).Build()
	sets := 0
	dc := datatest.Serve(t, c, datatest.Options{Namespace: usersNS, Origin: "ui", PlexAccounts: &dataserver.PlexAccounts{
		SetAvatar: func(context.Context, string, int64, []byte) error { sets++; return nil },
	}})
	srv := ui.NewServer(t.Context(), ui.Options{Data: dc, Actions: actions.New(actions.DataOf(dc)), Namespace: usersNS})
	ui.SetAvatarWaitForTest(srv, 300*time.Millisecond)
	var photo bytes.Buffer
	require.NoError(t, jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 64, 64)), nil))

	start := time.Now()
	rec := uploadAvatar(t, srv, "", photo.Bytes(), true)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "Image Updated")
	assert.Equal(t, 1, sets)
	assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond)
	assert.Less(t, time.Since(start), 4*time.Second)
}
