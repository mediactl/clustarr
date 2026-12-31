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
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // an uploaded image may be a JPEG
	_ "image/png"  // or a PNG
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	_ "golang.org/x/image/webp" // or a WebP, which is converted

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// The Images sheet (docs/superpowers/specs/2026-12-31-custom-images-design.md):
// every image Plex shows of a movie, a series, its seasons and its episodes,
// each an address, an upload or the default, and an image set to import.

const (
	// imagesFormBytes caps one post of the sheet, its files and all. The
	// files are read one at a time, so it is no measure of memory.
	imagesFormBytes = 200 << 20
	// imageFileBytes caps one file, as the data service does.
	imageFileBytes = 12 << 20
	// imageFieldBytes caps one of its other fields: a pasted set of two
	// hundred episodes is a few tens of kilobytes.
	imageFieldBytes = 1 << 20
	// imageFields caps how many fields it has: four a slot, for a series of
	// two thousand episodes with every season opened.
	imageFields = 10000
	// imagePixels caps an uploaded image. webpPixels caps a WebP, which is
	// decoded here, in a pod of 256Mi.
	imagePixels = 50 << 20
	webpPixels  = 16 << 20
)

var errImage = fmt.Errorf("%w: the image", actions.ErrInvalid)

// slotRE is a slot's name in the form: an item's "poster", a season's
// "s1.poster", an episode's "s1e3.screenshot".
var slotRE = regexp.MustCompile(`^(?:s([0-9]{1,6})(?:e([0-9]{1,6}))?\.)?([a-z]+)$`)

// parseSlot reads a slot's name.
func parseSlot(slot string) (actions.ArtworkChange, bool) {
	m := slotRE.FindStringSubmatch(slot)
	if m == nil {
		return actions.ArtworkChange{}, false
	}
	c := actions.ArtworkChange{Type: m[3]}
	number := func(s string) *int32 {
		if s == "" {
			return nil
		}
		n, _ := strconv.ParseInt(s, 10, 32) // six digits
		return new(int32(n))
	}
	c.Season, c.Episode = number(m[1]), number(m[2])
	return c, true
}

// uploadable is the image an upload stores: src as it came when it is a
// JPEG or a PNG, or converted when it is a WebP, which PMS stores and
// cannot decode.
func uploadable(src []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(src))
	most := imagePixels
	if format == "webp" {
		most = webpPixels
	}
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w is not a JPEG, a PNG or a WebP", errImage)
	case cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > most/cfg.Height:
		return nil, fmt.Errorf("%w is %d by %d, more than the %d megapixels it may be", errImage, cfg.Width, cfg.Height, most>>20)
	case format != "webp":
		return src, nil
	}
	out, _, err := decodableArt("uploaded", src)
	if err != nil {
		return nil, fmt.Errorf("%w could not be read: %w", errImage, err)
	}
	if len(out) > imageFileBytes {
		return nil, fmt.Errorf("%w is larger than the %d MB an upload may be, once converted from WebP", errImage, imageFileBytes>>20)
	}
	return out, nil
}

// readImagesForm reads the sheet's post, leaving its fields as r's form: its
// files one at a time, each handed to store as it arrives and forgotten, so
// the pod holds one image however many are chosen. uploads is where store
// put each slot's.
func readImagesForm(w http.ResponseWriter, r *http.Request, store func([]byte) (string, error)) (uploads map[string]string, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, imagesFormBytes)
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "multipart/form-data" {
		if err := r.ParseForm(); err != nil {
			return nil, fmt.Errorf("%w: the form could not be read", actions.ErrInvalid)
		}
		return nil, nil
	}
	r.Form, r.PostForm = url.Values{}, url.Values{}
	arrived := func(err error) error {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			return fmt.Errorf("%w: the images are larger than the %d MB one save may be", actions.ErrInvalid, imagesFormBytes>>20)
		}
		return fmt.Errorf("%w: the images did not arrive", actions.ErrInvalid)
	}
	parts, err := r.MultipartReader()
	if err != nil {
		return nil, arrived(err)
	}
	uploads = map[string]string{}
	for range imageFields {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			return uploads, nil
		}
		if err != nil {
			return nil, arrived(err)
		}
		name := part.FormName()
		slot, isFile := strings.CutPrefix(name, "file.")
		most := imageFieldBytes
		if isFile {
			most = imageFileBytes
		}
		b, err := io.ReadAll(io.LimitReader(part, int64(most)+1))
		if err != nil {
			return nil, arrived(err)
		}
		switch {
		case len(b) > most && isFile:
			return nil, fmt.Errorf("%w %q is larger than the %d MB an upload may be", errImage, part.FileName(), most>>20)
		case len(b) > most:
			return nil, fmt.Errorf("%w: %s is too long", actions.ErrInvalid, name)
		case !isFile:
			r.Form.Add(name, string(b))
			r.PostForm.Add(name, string(b))
			continue
		case len(b) == 0: // a file input nothing was chosen in
			continue
		}
		if b, err = uploadable(b); err != nil {
			return nil, err
		}
		if uploads[slot], err = store(b); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%w: the form has too many fields", actions.ErrInvalid)
}

// imageChanges is what the form changes: a slot is posted with the address
// it had (was), and says nothing unless a file was chosen, its default
// asked for, or its address edited.
func imageChanges(form url.Values, uploads map[string]string) ([]actions.ArtworkChange, error) {
	var slots []string
	for name := range form {
		if slot, ok := strings.CutPrefix(name, "was."); ok {
			slots = append(slots, slot)
		}
	}
	slices.Sort(slots)
	var out []actions.ArtworkChange
	for _, slot := range slots {
		c, ok := parseSlot(slot)
		if !ok {
			return nil, fmt.Errorf("%w: %q is no image", actions.ErrInvalid, slot)
		}
		was, given := form.Get("was."+slot), strings.TrimSpace(form.Get("url."+slot))
		redrawn := false
		if slot == cards.ImagePoster {
			c.DrawLogo = form.Get("drawLogo") != ""
			redrawn = c.DrawLogo != (form.Get("drew") != "")
		}
		wasUpload := strings.HasPrefix(was, events.ArtworkUploadScheme)
		switch {
		case uploads[slot] != "":
			c.URL = uploads[slot]
		case form.Get("clear."+slot) != "":
			if was == "" {
				continue
			}
			c.DrawLogo = false
		case given != "" && given != was:
			if u, err := url.Parse(given); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, fmt.Errorf("%w: %q is not an image's address: it starts with http:// or https://", actions.ErrInvalid, given)
			}
			c.URL = given
		case given == "" && was != "" && !wasUpload: // its address was emptied
			c.DrawLogo = false
		case was != "" && redrawn:
			c.URL = was
		default:
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// handleImages is the Images sheet's Save: POST
// /library/{namespace}/{kind}/{name}/images. It applies the MediUX choice
// ("policy" says the form carries one), then an image set when one is given
// ("yaml"), then the images themselves, which so win over the set's. The
// images are read and checked before anything is written.
func (s *Server) handleImages(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	kind := mediakind.Kind(r.PathValue("kind"))
	if _, ok := s.libraryItem(r.Context(), ns, string(kind), name); !ok {
		notFound(w, r)
		return
	}
	s.finishSheet(w, r, s.saveImages(w, r, kind, name))
}

func (s *Server) saveImages(w http.ResponseWriter, r *http.Request, kind mediakind.Kind, name string) error {
	ctx := r.Context()
	uploads, err := readImagesForm(w, r, func(b []byte) (string, error) {
		return s.opts.Actions.UploadArtwork(ctx, kind, name, b)
	})
	if err != nil {
		return err
	}
	changes, err := imageChanges(r.Form, uploads)
	if err != nil {
		return err
	}
	set := r.FormValue("yaml")
	policy := r.FormValue("policy") != ""
	if policy {
		if err := s.applyImageSetPolicy(r, kind, name); err != nil {
			return err
		}
	}
	if strings.TrimSpace(set) != "" {
		if err := s.opts.Actions.ApplyImageSet(ctx, kind, name, set); err != nil {
			return err
		}
	} else if len(changes) == 0 && !policy {
		return fmt.Errorf("%w: nothing was changed", actions.ErrInvalid)
	}
	if len(changes) == 0 {
		return nil
	}
	return s.opts.Actions.SetArtwork(ctx, kind, name, changes)
}

// chosenImage fills a slot with the image a person chose.
func (s *Server) chosenImage(slot *views.ImageSlot, chosen string) {
	if chosen == "" {
		return
	}
	slot.Was = chosen
	if key, ok := events.ParseArtworkUpload(chosen); ok {
		slot.Uploaded, slot.Src = true, cards.ArtUploadPath(key)
		return
	}
	slot.URL = chosen
	if src := s.searchArt.URL(chosen); src != "" {
		slot.Src = src
	}
}

// itemImages is the sheet's slots of the item itself.
func (s *Server) itemImages(item cards.LibraryItem, uid string, chosen []*pb.ArtworkOverride, stored []*pb.Artwork) []views.ImageSlot {
	slots := []views.ImageSlot{
		{Slot: cards.ImagePoster, Label: "Poster"},
		{Slot: cards.ImageLogo, Label: "Logo"},
		{Slot: cards.ImageFanart, Label: "Background"},
		{Slot: cards.ImageSquareArt, Label: "Square Art"},
	}
	for i := range slots {
		slot := &slots[i]
		slot.Type = slot.Slot
		for _, o := range chosen {
			if o.GetType() == slot.Type {
				s.chosenImage(slot, o.GetUrl())
				slot.DrawLogo = o.GetDrawLogo()
			}
		}
		// The image as it is now, badges and logo drawn, where there is one.
		src, _ := artAt(item.Kind, uid, stored, slot.Type, cards.ArtWidthCard)
		if slot.Type == cards.ImagePoster {
			src = item.Poster
		}
		if src != "" {
			slot.Src = src
		}
	}
	return slots
}

// handleSeasonImages is a season's part of the Images sheet, asked for when
// it is opened: GET /library/{namespace}/series/{name}/seasons/{n}/images.
func (s *Server) handleSeasonImages(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 32)
	if err != nil || n < 0 {
		notFound(w, r)
		return
	}
	item, ok := s.libraryItem(ctx, r.PathValue("namespace"), string(mediakind.Series), r.PathValue("name"))
	if !ok {
		notFound(w, r)
		return
	}
	series, ok := s.getSeries(ctx, item.Ref.Name)
	if !ok {
		notFound(w, r)
		return
	}
	season := int32(n)
	episodes, err := s.listEpisodes(ctx, item.Ref.Name, &season, false)
	if err != nil {
		logging.FromContext(ctx).Error("list episodes for a season's images", "err", err)
		http.Error(w, "could not list episodes", http.StatusInternalServerError)
		return
	}
	chosen := func(episode *int32, t string) string {
		for _, o := range series.GetSeasonArtwork() {
			if o.GetSeason() == season && o.GetType() == t && (o.Episode == nil) == (episode == nil) && o.GetEpisode() == ptrOr(episode) {
				return o.GetUrl()
			}
		}
		return ""
	}
	prefix := "s" + strconv.Itoa(int(season))
	slots := []views.ImageSlot{
		{Slot: prefix + "." + cards.ImagePoster, Type: cards.ImagePoster, Label: "Poster"},
		{Slot: prefix + "." + cards.ImageFanart, Type: cards.ImageFanart, Label: "Background"},
		{Slot: prefix + "." + cards.ImageSquareArt, Type: cards.ImageSquareArt, Label: "Square Art"},
	}
	for i := range slots {
		s.chosenImage(&slots[i], chosen(nil, slots[i].Type))
	}
	slices.SortFunc(episodes, func(a, b *pb.Episode) int { return int(a.GetEpisodeNumber() - b.GetEpisodeNumber()) })
	var stills []views.ImageSlot
	for _, e := range episodes {
		number := e.GetEpisodeNumber()
		if number < 1 {
			continue
		}
		slot := views.ImageSlot{
			Slot: prefix + "e" + strconv.Itoa(int(number)) + "." + cards.ImageScreenshot, Type: cards.ImageScreenshot,
			Label: strings.TrimSuffix(fmt.Sprintf("%d. %s", number, e.GetTitle()), " "),
		}
		for _, img := range e.GetImages() {
			if img.GetType() == cards.ImageScreenshot {
				slot.Src = s.searchArt.URL(img.GetUrl())
				break
			}
		}
		s.chosenImage(&slot, chosen(&number, slot.Type))
		stills = append(stills, slot)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.SeasonImages(slots, stills).Render(ctx, w); err != nil {
		logging.FromContext(ctx).Error("render a season's images", "err", err)
	}
}

func ptrOr(n *int32) int32 {
	if n == nil {
		return 0
	}
	return *n
}

// handleArtUpload serves an uploaded image by its digest: GET
// /art/upload/{kind}/{uid}/{digest}, open as /art is, since PMS downloads a
// season's or an episode's from it (ui/plex). Its bytes never change.
func (s *Server) handleArtUpload(w http.ResponseWriter, r *http.Request) {
	key, ok := events.ParseArtworkUpload(events.ArtworkUploadURL(r.PathValue("kind"), r.PathValue("uid"), r.PathValue("digest")))
	if s.opts.Artwork == nil || !ok || !validArtKinds[mediakind.Kind(r.PathValue("kind"))] {
		notFound(w, r)
		return
	}
	etag := `"` + r.PathValue("digest") + `"`
	cached := func() {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if r.Header.Get("If-None-Match") == etag {
		cached()
		w.WriteHeader(http.StatusNotModified)
		return
	}
	info, err := s.opts.Artwork.Info(r.Context(), key)
	if err != nil {
		s.artError(w, r, mediakind.Kind(r.PathValue("kind")), events.ArtworkVariantUpload, err)
		return
	}
	if u := events.ArtworkURL(s.opts.ArtworkPublicURL, info.Blob); u != "" {
		cached()
		w.Header().Set("Location", u)
		w.WriteHeader(http.StatusFound)
		return
	}
	body, info, err := s.readArt(r.Context(), key, info.Digest)
	if err != nil {
		s.artError(w, r, mediakind.Kind(r.PathValue("kind")), events.ArtworkVariantUpload, err)
		return
	}
	cached()
	w.Header().Set("Content-Type", artContentTypeOf(info))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if _, err := w.Write(body); err != nil {
		logging.FromContext(r.Context()).Error("write artwork response", "err", err)
	}
}
