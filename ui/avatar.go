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
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // a profile image may be a JPEG
	"image/png"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/image/draw"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// A Plex profile image as the ui shows and sets it (owner, 2026-12-30:
// "Managed users and the logged in user should display the profile image
// and allow updates to the profile images"). It is shown through
// /art/search, from the address the manager read at plex.tv. Setting one
// is an upload the ui makes the square PNG Plex Web would send of, which
// the data service has the manager put to plex.tv on the owner's token:
// the owner's own image and a managed Home member's are the only ones
// plex.tv lets that token set.

const (
	// avatarFormBytes caps the upload's form: a phone's photograph, whole.
	avatarFormBytes = 24 << 20
	// avatarPixels caps what is decoded: the picture is held in memory
	// whole, in a pod of 256Mi.
	avatarPixels = 32 << 20
	// avatarSide is the image sent, at most: Plex Web's own is 1024 a side.
	avatarSide = 1024
	// avatarWait is how long an upload's answer waits for the manager to
	// have read the image's new address, so the page it draws next shows
	// the new image; avatarPoll how often it looks.
	avatarWait = 8 * time.Second
	avatarPoll = 250 * time.Millisecond
)

// errAvatar is an upload that is no image the ui can send on.
var errAvatar = fmt.Errorf("%w: the image", actions.ErrInvalid)

// squareAvatar is the PNG sent for an uploaded PNG or JPEG: the square at
// its centre, upright (a camera's JPEG says which way up it is in its EXIF
// orientation, which Go's decoder does not apply), no larger than
// avatarSide a side. plex.tv is sent what its own client sends: a square
// PNG.
func squareAvatar(src []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(src))
	switch {
	case err != nil || format != "png" && format != "jpeg":
		return nil, fmt.Errorf("%w is neither a PNG nor a JPEG", errAvatar)
	case cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > avatarPixels:
		return nil, fmt.Errorf("%w is %d by %d, more than the %d megapixels a profile image may be", errAvatar, cfg.Width, cfg.Height, avatarPixels>>20)
	}
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, fmt.Errorf("%w could not be read: %w", errAvatar, err)
	}
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	centre := image.Rect(0, 0, side, side).Add(b.Min).Add(image.Pt((b.Dx()-side)/2, (b.Dy()-side)/2))
	out := image.NewRGBA(image.Rect(0, 0, min(side, avatarSide), min(side, avatarSide)))
	draw.CatmullRom.Scale(out, out.Bounds(), img, centre, draw.Src, nil)
	if format == "jpeg" {
		out = upright(out, jpegOrientation(src))
	}
	var enc bytes.Buffer
	if err := png.Encode(&enc, out); err != nil {
		return nil, fmt.Errorf("%w could not be written: %w", errAvatar, err)
	}
	return enc.Bytes(), nil
}

// upright turns a square picture stored in EXIF orientation o the way it
// is meant to be seen. 1, and anything that is no orientation, is as it is.
func upright(in *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return in
	}
	n := in.Bounds().Dx()
	out := image.NewRGBA(in.Bounds())
	for y := range n {
		for x := range n {
			sx, sy := x, y
			switch o {
			case 2: // mirrored left to right
				sx = n - 1 - x
			case 3: // upside down
				sx, sy = n-1-x, n-1-y
			case 4: // mirrored top to bottom
				sy = n - 1 - y
			case 5: // mirrored across the falling diagonal
				sx, sy = y, x
			case 6: // lying on its left side: a quarter turn clockwise rights it
				sx, sy = y, n-1-x
			case 7: // mirrored across the rising diagonal
				sx, sy = n-1-y, n-1-x
			case 8: // lying on its right side
				sx, sy = n-1-y, x
			}
			out.SetRGBA(x, y, in.RGBAAt(sx, sy))
		}
	}
	return out
}

// jpegOrientation is a JPEG's EXIF orientation, 1 to 8: 1 when it says
// none, or says it in a way this does not read.
func jpegOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	for i := 2; i+4 <= len(b); {
		if b[i] != 0xFF {
			return 1
		}
		marker := b[i+1]
		if marker == 0xFF { // a fill byte before a marker
			i++
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // the scan, or the end: no EXIF came first
			return 1
		}
		size := int(binary.BigEndian.Uint16(b[i+2:]))
		if size < 2 || i+2+size > len(b) {
			return 1
		}
		if seg := b[i+4 : i+2+size]; marker == 0xE1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + size
	}
	return 1
}

// tiffOrientation reads tag 0x0112 of an EXIF block's first directory.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	dir := int(order.Uint32(t[4:]))
	if dir < 8 || dir+2 > len(t) {
		return 1
	}
	for e := range int(order.Uint16(t[dir:])) {
		at := dir + 2 + 12*e
		if at+12 > len(t) {
			return 1
		}
		if order.Uint16(t[at:]) != 0x0112 {
			continue
		}
		if v := int(order.Uint16(t[at+8:])); v >= 1 && v <= 8 {
			return v
		}
		return 1
	}
	return 1
}

// avatarUpload is the square PNG of the image a form carries in its
// "image" part.
func avatarUpload(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, avatarFormBytes)
	if err := r.ParseMultipartForm(avatarFormBytes); err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			return nil, fmt.Errorf("%w is larger than the %d MB an upload may be", errAvatar, avatarFormBytes>>20)
		}
		return nil, fmt.Errorf("%w did not arrive: %w", errAvatar, err)
	}
	f, _, err := r.FormFile("image")
	if err != nil {
		return nil, fmt.Errorf("%w: choose an image", actions.ErrInvalid)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("%w did not arrive: %w", errAvatar, err)
	}
	return squareAvatar(raw)
}

// avatarThumb is the address the manager last read for a profile image:
// the owner's when plexUser is empty, else the PlexUser's.
func (s *Server) avatarThumb(ctx context.Context, plexUser string) string {
	if s.opts.Data == nil || s.opts.Data.PlexSharings == nil || s.opts.Data.PlexUsers == nil {
		return ""
	}
	if plexUser == "" {
		ps, _ := s.plexSharing(ctx)
		return ps.GetState().GetOwnerThumb()
	}
	if _, name, ok := strings.Cut(plexUser, "/"); ok {
		plexUser = name
	}
	u, _ := s.opts.Data.PlexUsers.GetPlexUser(ctx, &pb.GetPlexUserRequest{Id: plexUser})
	return u.GetState().GetThumb()
}

// setAvatar sets a profile image and waits, at most avatarWait, for the
// manager to have read its new address: plex.tv gives the image a new one,
// and the page drawn next shows what the statuses hold. Not having seen it
// in time is no failure: the image is set, and the page shows it at its
// next draw after the manager's pass.
func (s *Server) setAvatar(ctx context.Context, plexUser string, image []byte) error {
	before := s.avatarThumb(ctx, plexUser)
	if err := s.opts.Actions.SetPlexAvatar(ctx, plexUser, image); err != nil {
		return err
	}
	wait := s.avatarWait
	if wait == 0 {
		wait = avatarWait
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(avatarPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-deadline.C:
			logging.FromContext(ctx).InfoContext(ctx, "a profile image's new address was not read in time", "plexUser", plexUser, "waited", wait)
			return nil
		case <-tick.C:
			if s.avatarThumb(ctx, plexUser) != before {
				return nil
			}
		}
	}
}

// handleUserAvatar sets a profile image from the Users page: the owner's
// own, or with "user" a managed Home member's.
func (s *Server) handleUserAvatar(w http.ResponseWriter, r *http.Request) {
	image, err := avatarUpload(w, r)
	if err == nil {
		err = s.setAvatar(r.Context(), r.FormValue("user"), image)
	}
	s.finish(w, r, err, "Image Updated", true)
}

// handleAccountAvatar sets the signed-in account's profile image, which
// only the server's owner can do here: the owner's token is the one the
// manager holds, and nobody else's is kept past the sign-in.
func (s *Server) handleAccountAvatar(w http.ResponseWriter, r *http.Request) {
	who, ok := principalOf(r.Context())
	if !ok || s.signIn == nil || who.basic {
		http.Error(w, "sign in with Plex to change the image", http.StatusForbidden)
		return
	}
	p, err := s.opts.Data.Access.Authorize(r.Context(), &pb.AuthorizeRequest{PlexAccountId: who.AccountID})
	if err != nil {
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "read an account", "err", err)
		s.renderAccount(w, r, http.StatusServiceUnavailable, accountNote{Error: "The account could not be read; try again."})
		return
	}
	if !isOwner(p) {
		s.renderAccount(w, r, http.StatusForbidden, accountNote{Error: "Only the server owner's image can be changed here. Change yours at plex.tv."})
		return
	}
	image, err := avatarUpload(w, r)
	if err == nil {
		err = s.setAvatar(r.Context(), "", image)
	}
	if err != nil {
		code, status := actionErrorCode(err)
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "set a profile image", "err", err, "code", code)
		s.renderAccount(w, r, status, accountNote{Error: "The image was not changed: " + plainActionError(err)})
		return
	}
	http.Redirect(w, r, views.AccountPath+"?image=1", http.StatusSeeOther)
}

// plainActionError is an action's error without the sentinel it wraps,
// which names the package to a person who asked about an image.
func plainActionError(err error) string {
	msg := err.Error()
	for _, sentinel := range []error{actions.ErrInvalid, actions.ErrNoWriter, actions.ErrNotFound, actions.ErrConflict, actions.ErrForbidden} {
		if rest, ok := strings.CutPrefix(msg, sentinel.Error()+": "); ok {
			return rest
		}
	}
	return strings.TrimPrefix(msg, "actions: ")
}

// isOwner is whether a principal is the Plex server's owner: the admin no
// PlexUser grants the role to.
func isOwner(p *pb.Principal) bool {
	return p.GetRole() == pb.Role_ROLE_ADMIN && p.GetPlexUser() == ""
}
