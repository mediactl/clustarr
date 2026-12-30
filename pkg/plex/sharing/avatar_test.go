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

package sharing_test

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
)

func pngOf(t *testing.T, side int) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, side, side))))
	return b.Bytes()
}

// The owner's row on the Users page shows the name and the image the
// account has on plex.tv (owner, 2026-12-30).
func TestTheOwnerIsReadWithItsNameAndImage(t *testing.T) {
	f := sharingtest.New(t)
	f.OwnerTitle, f.OwnerThumb = "The Owner", "https://plex.tv/users/abc/avatar?c=7"
	got, err := f.TV().Owner(t.Context())
	require.NoError(t, err)
	assert.Equal(t, sharing.OwnerAccount{ID: sharingtest.OwnerID, Username: "owner", Title: "The Owner", Thumb: "https://plex.tv/users/abc/avatar?c=7"}, got)
}

// A profile image goes to plex.tv as Plex Web sends it (its 4.163.0
// bundle): PUT /api/v2/user, multipart, the image in "avatar", and for a
// managed member of the Home its id in "userId". The fake reads the form
// as a server does, so a body that is no such form fails here.
func TestSetAvatarSendsTheImageAsPlexWebDoes(t *testing.T) {
	f := sharingtest.New(t)
	f.Users = []sharingtest.User{{ID: 31, Title: "Kid", Home: true}}
	tv := f.TV()
	img := pngOf(t, 8)

	require.NoError(t, tv.SetAvatar(t.Context(), 0, img))
	require.NoError(t, tv.SetAvatar(t.Context(), 31, img))

	require.Len(t, f.Avatars, 2)
	assert.Equal(t, sharingtest.Avatar{UserID: 0, ContentType: "image/png", Image: img}, f.Avatars[0], "the owner's own names nobody")
	assert.Equal(t, sharingtest.Avatar{UserID: 31, ContentType: "image/png", Image: img}, f.Avatars[1])
	assert.Equal(t, 2, f.Count(http.MethodPut, "/api/v2/user"))

	// The image's new address is the account's next read's.
	owner, err := tv.Owner(t.Context())
	require.NoError(t, err)
	assert.Equal(t, f.OwnerThumb, owner.Thumb)
	assert.NotEmpty(t, owner.Thumb)
	home, err := tv.ListHome(t.Context())
	require.NoError(t, err)
	require.Len(t, home, 2)
	assert.Equal(t, f.Users[0].Thumb, home[1].Thumb)
	assert.NotEqual(t, sharingtest.DefaultThumb, home[1].Thumb)
}

func TestSetAvatarSendsAJPEGAsOne(t *testing.T) {
	f := sharingtest.New(t)
	var b bytes.Buffer
	require.NoError(t, jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil))
	require.NoError(t, f.TV().SetAvatar(t.Context(), 0, b.Bytes()))
	require.Len(t, f.Avatars, 1)
	assert.Equal(t, "image/jpeg", f.Avatars[0].ContentType)
}

// What is no image is never sent, and plex.tv's refusal is the caller's.
func TestSetAvatarRefusesWhatIsNoImageAndReportsARefusal(t *testing.T) {
	f := sharingtest.New(t)
	f.Users = []sharingtest.User{{ID: 32, Username: "friend", Email: "friend@example.com", Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine}}}}
	tv := f.TV()
	for name, img := range map[string][]byte{
		"nothing":   nil,
		"text":      []byte("<html>not an image</html>"),
		"a GIF":     []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"),
		"too large": append(pngOf(t, 1), make([]byte, sharing.MaxAvatarBytes)...),
	} {
		err := tv.SetAvatar(t.Context(), 0, img)
		require.ErrorIs(t, err, sharing.ErrAvatar, name)
	}
	assert.Zero(t, f.Count(http.MethodPut, "/api/v2/user"), "nothing was sent")

	// An account with a sign-in of its own is not the owner's to change.
	err := tv.SetAvatar(t.Context(), 32, pngOf(t, 8))
	require.Error(t, err)
	require.NotErrorIs(t, err, sharing.ErrAvatar)
	assert.True(t, sharing.Refused(err), "plex.tv's 4xx: %v", err)
	assert.Empty(t, f.Avatars)
}
