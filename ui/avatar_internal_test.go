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

package ui

import (
	"bytes"
	"encoding/binary"
	"html"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/auth"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/actions"
)

// halves is a w by h picture whose top half is white and bottom half
// black, or with sides its left half white and right half black.
func halves(w, h int, sides bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			white := y < h/2
			if sides {
				white = x < w/2
			}
			c := color.RGBA{A: 0xFF}
			if white {
				c = color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func pngBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, img))
	return b.Bytes()
}

// jpegWithOrientation is img as a JPEG whose EXIF block, written as the
// EXIF standard lays one out (APP1, "Exif\0\0", a TIFF header in order's
// byte order, one directory with tag 0x0112 as a SHORT), says orientation.
func jpegWithOrientation(t *testing.T, img image.Image, order binary.AppendByteOrder, orientation uint16) []byte {
	t.Helper()
	var plain bytes.Buffer
	require.NoError(t, jpeg.Encode(&plain, img, &jpeg.Options{Quality: 95}))
	tiff := []byte("II*\x00")
	if order == binary.BigEndian {
		tiff = []byte("MM\x00*")
	}
	tiff = order.AppendUint32(tiff, 8) // the first directory follows the header
	tiff = order.AppendUint16(tiff, 1) // one entry
	tiff = order.AppendUint16(tiff, 0x0112)
	tiff = order.AppendUint16(tiff, 3) // SHORT
	tiff = order.AppendUint32(tiff, 1) // one value
	tiff = order.AppendUint16(tiff, orientation)
	tiff = append(tiff, 0, 0)          // the value's field is four bytes
	tiff = order.AppendUint32(tiff, 0) // no next directory
	payload := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xFF, 0xD8, 0xFF, 0xE1}
	out = binary.BigEndian.AppendUint16(out, uint16(len(payload)+2))
	out = append(out, payload...)
	return append(out, plain.Bytes()[2:]...)
}

func decodePNG(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(b))
	require.NoError(t, err)
	require.Equal(t, "png", format, "plex.tv is sent what Plex Web sends: a PNG")
	return img
}

func isWhite(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r > 0xC000 && g > 0xC000 && b > 0xC000
}

// What is sent to plex.tv is the square at the picture's centre, no larger
// than Plex Web's own 1024 a side, and never enlarged.
func TestSquareAvatarIsTheCentreSquareAtMost1024ASide(t *testing.T) {
	// 300 wide, 200 tall, left half white: the centre square is columns
	// 50 to 250, so its left half is white still.
	out, err := squareAvatar(pngBytes(t, halves(300, 200, true)))
	require.NoError(t, err)
	img := decodePNG(t, out)
	assert.Equal(t, image.Rect(0, 0, 200, 200), img.Bounds(), "not enlarged")
	assert.True(t, isWhite(img.At(20, 100)))
	assert.False(t, isWhite(img.At(180, 100)))

	out, err = squareAvatar(pngBytes(t, halves(3000, 1500, true)))
	require.NoError(t, err)
	img = decodePNG(t, out)
	assert.Equal(t, image.Rect(0, 0, avatarSide, avatarSide), img.Bounds())
	assert.True(t, isWhite(img.At(100, 500)))
	assert.False(t, isWhite(img.At(900, 500)))
}

// A camera's JPEG is stored as the sensor read it and says which way up
// it is in EXIF, which Go's decoder leaves alone: a portrait photograph
// would be set lying on its side. Each orientation is turned upright, in
// either byte order.
func TestSquareAvatarTurnsACamerasJPEGUpright(t *testing.T) {
	stored := halves(64, 64, false) // top half white as stored
	for _, tc := range []struct {
		orientation uint16
		// white is where the white half is once upright.
		white, black image.Point
	}{
		{1, image.Pt(32, 8), image.Pt(32, 56)}, // as stored: top
		{3, image.Pt(32, 56), image.Pt(32, 8)}, // upside down: bottom
		{6, image.Pt(56, 32), image.Pt(8, 32)}, // a quarter turn clockwise: right
		{8, image.Pt(8, 32), image.Pt(56, 32)}, // a quarter turn the other way: left
		{2, image.Pt(32, 8), image.Pt(32, 56)}, // mirrored left to right: top still
		{4, image.Pt(32, 56), image.Pt(32, 8)}, // mirrored top to bottom: bottom
		{5, image.Pt(8, 32), image.Pt(56, 32)}, // across the falling diagonal: left
		{7, image.Pt(56, 32), image.Pt(8, 32)}, // across the rising diagonal: right
	} {
		for _, order := range []binary.AppendByteOrder{binary.LittleEndian, binary.BigEndian} {
			src := jpegWithOrientation(t, stored, order, tc.orientation)
			require.Equal(t, int(tc.orientation), jpegOrientation(src), "orientation %d, %v", tc.orientation, order)
			out, err := squareAvatar(src)
			require.NoError(t, err)
			img := decodePNG(t, out)
			assert.True(t, isWhite(img.At(tc.white.X, tc.white.Y)), "orientation %d (%v): white at %v", tc.orientation, order, tc.white)
			assert.False(t, isWhite(img.At(tc.black.X, tc.black.Y)), "orientation %d (%v): black at %v", tc.orientation, order, tc.black)
		}
	}
	// A JPEG that says nothing is as it is stored.
	var plain bytes.Buffer
	require.NoError(t, jpeg.Encode(&plain, stored, nil))
	assert.Equal(t, 1, jpegOrientation(plain.Bytes()))
	// And a block cut short is read as saying nothing, not past its end.
	cut := jpegWithOrientation(t, stored, binary.LittleEndian, 6)
	for n := range 40 {
		assert.NotPanics(t, func() { jpegOrientation(cut[:n]) })
	}
}

func TestSquareAvatarRefusesWhatItCannotSend(t *testing.T) {
	for name, src := range map[string][]byte{
		"nothing": nil,
		"text":    []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"),
		"a GIF":   []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"),
		// 36 megapixels: more than is decoded in the ui's pod.
		"a picture too large to hold": pngBytes(t, image.NewGray(image.Rect(0, 0, 6000, 6000))),
	} {
		_, err := squareAvatar(src)
		require.Error(t, err, name)
		assert.ErrorIs(t, err, actions.ErrInvalid, name)
	}
}

// The account page shows the signed-in account's image and name. Only the
// server's owner is offered a new image there: the manager holds the
// owner's token and nobody else's is kept past the sign-in, so anyone
// else is pointed at plex.tv, and a post of theirs is refused.
func TestTheAccountPageShowsTheImageAndOnlyTheOwnerChangesIt(t *testing.T) {
	access := newAccess()
	access.byID[1].Title, access.byID[1].Thumb = "The Boss", "https://plex.tv/users/aaa/avatar?c=1"
	access.byID[2].Title, access.byID[2].Thumb = "Bea", "https://plex.tv/users/bbb/avatar?c=2"
	admin2 := &pb.Principal{Role: pb.Role_ROLE_ADMIN, PlexAccountId: 4, Username: "ada", PlexUser: "ns/ada", Thumb: "https://plex.tv/users/ddd/avatar?c=4"}
	access.byID[4] = admin2
	s := plexServer(t, "http://unused.invalid", access)
	s.avatarWait = time.Millisecond
	now := time.Now()
	s.now = func() time.Time { return now }
	h := s.Handler()
	cookie := func(id int64, name string, role auth.Role) *http.Cookie {
		return &http.Cookie{Name: auth.SessionCookie, Value: s.signIn.codec.EncodeSession(
			auth.Session{AccountID: id, Username: name, Role: role, Issued: now, Checked: now}, auth.SessionTTL)}
	}
	owner, reader, admin := cookie(1, "boss", auth.RoleAdmin), cookie(2, "bea", auth.RoleReader), cookie(4, "ada", auth.RoleAdmin)
	page := func(c *http.Cookie) string {
		r := httptest.NewRequest(http.MethodGet, "/settings/account", nil)
		r.AddCookie(c)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w.Body.String()
	}
	upload := func(c *http.Cookie, img []byte) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("image", "me.png")
		require.NoError(t, err)
		_, _ = part.Write(img)
		require.NoError(t, form.Close())
		r := httptest.NewRequest(http.MethodPost, "/settings/account/avatar", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.AddCookie(c)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	body := page(owner)
	assert.Contains(t, body, "The Boss")
	assert.Contains(t, body, `<img src="`+html.EscapeString(s.searchArt.URL("https://plex.tv/users/aaa/avatar?c=1"))+`"`, "through the ui's own proxy, never plex.tv's address")
	assert.NotContains(t, body, `src="https://plex.tv`)
	assert.Contains(t, body, `data-account-image="owner"`)
	assert.Contains(t, body, `action="/settings/account/avatar"`)
	assert.Contains(t, body, `enctype="multipart/form-data"`)
	assert.Contains(t, body, `accept="image/png,image/jpeg"`)

	for name, c := range map[string]*http.Cookie{"a reader": reader, "an admin who is not the owner": admin} {
		body = page(c)
		assert.Contains(t, body, `data-account-image="plex"`, name)
		assert.Contains(t, body, "plex.tv", name)
		assert.NotContains(t, body, `action="/settings/account/avatar"`, name)
		w := upload(c, pngBytes(t, halves(8, 8, true)))
		assert.Equal(t, http.StatusForbidden, w.Code, name)
		assert.Contains(t, w.Body.String(), "data-account-error", name)
	}
	assert.Contains(t, page(reader), `<img src="`+html.EscapeString(s.searchArt.URL("https://plex.tv/users/bbb/avatar?c=2"))+`"`)

	// The owner's upload goes to the action. This server has no data
	// service to write through, so it fails, and the page says so in words
	// that do not name a package.
	w := upload(owner, pngBytes(t, halves(8, 8, true)))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "data-account-error")
	assert.Contains(t, w.Body.String(), "The image was not changed")
	assert.NotContains(t, w.Body.String(), "actions:")
	// What is no image never reaches it.
	w = upload(owner, []byte("not an image"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "neither a PNG nor a JPEG")
}
