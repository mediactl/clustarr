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
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// The Edit dialog's kind block (2026-11-10 design §9.2-§9.5): the
// non-video kinds' own fields are fetched as the dialog opens
// (views.editFieldsPlaceholder, GET .../edit/fields) and saved with the
// dialog's form (handleEditItem), so every page's dialog has them whatever
// its Detail carries. Reads are of the data service; nothing here writes.

// handleEditFields serves GET /library/{namespace}/{kind}/{name}/edit/fields:
// the Edit dialog's kind block for the item, its current values and the
// choices its selects offer (views.EditKindFields). A kind without a block,
// or an item the data service does not hold, is not found.
func (s *Server) handleEditFields(w http.ResponseWriter, r *http.Request) {
	f, ok := s.editFields(r.Context(), mediakind.Kind(r.PathValue("kind")), r.PathValue("name"))
	if !ok {
		notFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.EditKindFields(f).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render edit fields", "err", err)
	}
}

// The CRD defaults the dialog shows for a value the object does not carry
// (an object created from Go sends an empty struct, which the apiserver
// defaults leaf by leaf; a fake in a test does not).
var (
	defaultPrimaryTypes    = []string{"album", "ep"}
	defaultSecondaryTypes  = []string{"studio"}
	defaultReleaseStatuses = []string{"official"}
)

// editFields gathers the kind block for ns/kind/name: an artist's
// monitor-new mode and metadata profile, an author's, a comic's kind,
// special version and new-issues flag, an audiobook's region and links
// with the Authors of its namespace and the linked author's Books to
// choose from, a book's profile and root folder when it is standalone, an
// album's profile override over the music profiles (its artist's named as
// the choice that clears it) and its release choice over the release
// group's releases (design §9.2). false for a kind without a block or an
// item the data service does not hold.
func (s *Server) editFields(ctx context.Context, kind mediakind.Kind, name string) (views.EditFields, bool) {
	f := views.EditFields{Kind: kind, Item: name}
	switch kind {
	case mediakind.Artist:
		a, ok := s.getArtist(ctx, name)
		if !ok {
			return f, false
		}
		f.MonitorNewItems = lower(a.GetMonitorNewItems())
		mp := a.GetMetadataProfile()
		f.PrimaryTypes = orDefault(mp.GetPrimaryTypes(), defaultPrimaryTypes)
		f.SecondaryTypes = orDefault(mp.GetSecondaryTypes(), defaultSecondaryTypes)
		f.ReleaseStatuses = orDefault(mp.GetReleaseStatuses(), defaultReleaseStatuses)
	case mediakind.Author:
		a, ok := s.getAuthor(ctx, name)
		if !ok {
			return f, false
		}
		f.MonitorNewItems = lower(a.GetMonitorNewItems())
		mp := a.GetMetadataProfile()
		f.AllowedLanguages = mp.GetAllowedLanguages()
		f.SkipMissingDate, f.SkipMissingISBN = mp.GetSkipMissingDate(), mp.GetSkipMissingIsbn()
		f.SkipPartsAndSets, f.SkipSeriesSecondary = mp.GetSkipPartsAndSets(), mp.GetSkipSeriesSecondary()
		f.MinPages = mp.GetMinPages()
	case mediakind.Comic:
		c, ok := s.getComic(ctx, name)
		if !ok {
			return f, false
		}
		f.ComicKind, f.SpecialVersion = lower(c.GetKind()), camel(c.GetSpecialVersion())
		f.MonitorNewIssues = c.MonitorNewIssues == nil || c.GetMonitorNewIssues()
	case mediakind.Audiobook:
		a, ok := s.getAudiobook(ctx, name)
		if !ok {
			return f, false
		}
		f.Region, f.AuthorRef, f.BookRef = a.GetRegion(), a.GetAuthor(), a.GetBook()
		f.Authors = s.authorOptions(ctx)
		f.Books = s.bookOptions(ctx, f.AuthorRef, f.BookRef)
	case mediakind.Album:
		a, ok := s.getAlbum(ctx, name)
		if !ok {
			return f, false
		}
		f.QualityProfileRef = a.GetQualityProfile()
		f.AnyReleaseOk = a.AnyReleaseOk == nil || a.GetAnyReleaseOk()
		f.ReleaseID = a.GetReleaseId()
		if artist, ok := s.getArtist(ctx, a.GetArtist()); ok {
			f.ParentProfile = artist.GetQualityProfile()
		}
		f.Profiles = s.profileOptionsOf(ctx, pb.ProfileMediaKind_PROFILE_MEDIA_KIND_MUSIC)
		md := a.GetMetadata()
		for _, r := range md.GetReleases() {
			f.Releases = append(f.Releases, views.AddOption{Value: r.GetId(), Label: releaseLabel(r, r.GetId() == md.GetSelectedReleaseId())})
		}
	case mediakind.Book:
		b, ok := s.getBook(ctx, name)
		if !ok {
			return f, false
		}
		f.Standalone = b.GetAuthor() == ""
		if !f.Standalone {
			return f, true
		}
		f.QualityProfileRef, f.RootFolderRef = b.GetQualityProfile(), b.GetRootFolder()
		f.Profiles = s.profileOptionsOf(ctx, pb.ProfileMediaKind_PROFILE_MEDIA_KIND_BOOK)
		for _, rf := range s.rootFoldersOf(ctx, pb.RootFolderKind_ROOT_FOLDER_KIND_BOOK) {
			f.RootFolders = append(f.RootFolders, views.AddOption{Value: rf.GetId(), Label: rf.GetId() + " (" + rf.GetPath() + ")"})
		}
	default:
		return f, false
	}
	return f, true
}

// releaseLabel names one release of an album's group for the Release
// select: its own title and disambiguation when it has them, the country,
// the date, the track count, the label and catalogue number, a status other
// than Official, each left out when unknown, and "(selected)" on the one
// the tracks were taken from.
func releaseLabel(r *pb.ReleaseSummary, selected bool) string {
	var parts []string
	add := func(p string) {
		if p != "" {
			parts = append(parts, p)
		}
	}
	add(r.GetTitle())
	add(r.GetDisambiguation())
	add(r.GetCountry())
	if released, ok := at(r.GetReleaseDate()); ok {
		add(released.Format(time.DateOnly))
	}
	if r.GetTrackCount() > 0 {
		add(fmt.Sprintf("%d tracks", r.GetTrackCount()))
	}
	add(r.GetLabel())
	add(r.GetCatalogNumber())
	if r.GetStatus() != "" && !strings.EqualFold(r.GetStatus(), "official") {
		add(r.GetStatus())
	}
	if len(parts) == 0 {
		add(r.GetId())
	}
	label := strings.Join(parts, " · ")
	if selected {
		label += " (selected)"
	}
	return label
}

// orDefault is values, or def when there are none.
func orDefault(values, def []string) []string {
	if len(values) == 0 {
		return def
	}
	return values
}

// authorOptions lists the Authors for an audiobook's author link, by
// their names: the metadata's when gathered, else the id.
func (s *Server) authorOptions(ctx context.Context) []views.AddOption {
	if s.opts.Data == nil {
		return nil
	}
	var opts []views.AddOption
	req := &pb.ListAuthorsRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.Authors.ListAuthors(ctx, req)
		if err != nil {
			logging.FromContext(ctx).Error("list authors for the edit dialog", "err", err)
			return nil
		}
		for _, a := range page.GetAuthors() {
			label := a.GetId()
			if n := a.GetMetadata().GetName(); n != "" {
				label = n
			}
			opts = append(opts, views.AddOption{Value: a.GetId(), Label: label})
		}
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			break
		}
	}
	sortOptions(opts)
	return opts
}

// bookOptions lists the Books an audiobook's book link may name: the
// linked author's, and the one it names now when that is another (a
// standalone book).
func (s *Server) bookOptions(ctx context.Context, author, current string) []views.AddOption {
	var opts []views.AddOption
	if author != "" {
		books, err := s.bookXList(ctx, author)
		if err != nil {
			logging.FromContext(ctx).Error("list an author's books for the edit dialog", "author", author, "err", err)
		}
		for _, b := range books {
			opts = append(opts, bookOption(b))
		}
	}
	if current != "" && !slices.ContainsFunc(opts, func(o views.AddOption) bool { return o.Value == current }) {
		if b, ok := s.getBook(ctx, current); ok {
			opts = append(opts, bookOption(b))
		} else {
			opts = append(opts, views.AddOption{Value: current, Label: current})
		}
	}
	sortOptions(opts)
	return opts
}

func bookOption(b *pb.Book) views.AddOption {
	label := b.GetId()
	if t := b.GetMetadata().GetTitle(); t != "" {
		label = t
	}
	return views.AddOption{Value: b.GetId(), Label: label}
}

func sortOptions(opts []views.AddOption) {
	sort.SliceStable(opts, func(i, j int) bool {
		if opts[i].Label != opts[j].Label {
			return strings.ToLower(opts[i].Label) < strings.ToLower(opts[j].Label)
		}
		return opts[i].Value < opts[j].Value
	})
}

// profileOptionsOf are the quality profiles of one kind of media, by name.
func (s *Server) profileOptionsOf(ctx context.Context, kind pb.ProfileMediaKind) []views.AddOption {
	var out []views.AddOption
	for _, qp := range s.qualityProfiles(ctx) {
		if qp.GetMediaKind() == kind {
			out = append(out, views.AddOption{Value: qp.GetId(), Label: qp.GetId()})
		}
	}
	return out
}

// qualityProfiles are every QualityProfile, by name.
func (s *Server) qualityProfiles(ctx context.Context) []*pb.QualityProfile {
	if s.opts.Data == nil {
		return nil
	}
	var out []*pb.QualityProfile
	req := &pb.ListQualityProfilesRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.QualityProfiles.ListQualityProfiles(ctx, req)
		if err != nil {
			logging.FromContext(ctx).Error("list quality profiles", "err", err)
			return nil
		}
		out = append(out, page.GetQualityProfiles()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			sort.Slice(out, func(i, j int) bool { return out[i].GetId() < out[j].GetId() })
			return out
		}
	}
}

// rootFoldersOf are the RootFolders of one kind, by name; of every kind
// for the unspecified one.
func (s *Server) rootFoldersOf(ctx context.Context, kind pb.RootFolderKind) []*pb.RootFolder {
	if s.opts.Data == nil {
		return nil
	}
	var out []*pb.RootFolder
	req := &pb.ListRootFoldersRequest{PageSize: listPage}
	if kind != pb.RootFolderKind_ROOT_FOLDER_KIND_UNSPECIFIED {
		req.Kinds = []pb.RootFolderKind{kind}
	}
	for {
		page, err := s.opts.Data.RootFolders.ListRootFolders(ctx, req)
		if err != nil {
			logging.FromContext(ctx).Error("list root folders", "err", err)
			return nil
		}
		out = append(out, page.GetRootFolders()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			sort.Slice(out, func(i, j int) bool { return out[i].GetId() < out[j].GetId() })
			return out
		}
	}
}

// editRequest reads the Edit dialog's form for kind: the profile (an
// album's "Artist's" choice, views.EditFieldsNone, clears its override), the
// monitored switch (its "true" after the form's "false"), a series' type
// and a movie's availability as before, and the kind block's fields only
// when the block posted its "fields" marker (views.EditKindFields) -- an
// unloaded block, an unticked checkbox and an emptied list all post
// nothing, and only the marker tells them apart, so without it every kind
// field is left as it is. A number the form cannot mean is ErrInvalid.
func editRequest(r *http.Request, kind mediakind.Kind) (actions.EditRequest, error) {
	monitored := slices.Contains(r.Form["monitored"], "true")
	req := actions.EditRequest{
		QualityProfileRef:   r.FormValue("qualityProfile"),
		Monitored:           &monitored,
		SeriesType:          r.FormValue("seriesType"),
		AspectRatio:         r.FormValue("aspectRatio"),
		AspectRatioFix:      r.FormValue("aspectRatioFix"),
		MinimumAvailability: r.FormValue("minimumAvailability"),
	}
	if kind == mediakind.Album && req.QualityProfileRef == views.EditFieldsNone {
		req.QualityProfileRef, req.InheritProfile = "", true
	}
	if r.FormValue("fields") != string(kind) {
		return req, nil
	}
	switch kind {
	case mediakind.Artist:
		req.MonitorNewItems = r.FormValue("monitorNewItems")
		req.MusicProfile = &actions.MusicProfile{
			PrimaryTypes: r.Form["primaryTypes"], SecondaryTypes: r.Form["secondaryTypes"], ReleaseStatuses: r.Form["releaseStatuses"],
		}
	case mediakind.Author:
		req.MonitorNewItems = r.FormValue("monitorNewItems")
		pages := int64(0)
		if raw := strings.TrimSpace(r.FormValue("minPages")); raw != "" {
			var err error
			if pages, err = strconv.ParseInt(raw, 10, 32); err != nil {
				return req, errInvalidf("minimum pages %q is not a number", raw)
			}
		}
		req.BookProfile = &actions.BookProfile{
			AllowedLanguages:    strings.Split(r.FormValue("allowedLanguages"), ","),
			SkipMissingDate:     formTrue(r, "skipMissingDate"),
			SkipMissingISBN:     formTrue(r, "skipMissingISBN"),
			SkipPartsAndSets:    formTrue(r, "skipPartsAndSets"),
			SkipSeriesSecondary: formTrue(r, "skipSeriesSecondary"),
			MinPages:            int32(pages), //nolint:gosec // parsed with a 32-bit bound
		}
	case mediakind.Comic:
		req.ComicKind, req.SpecialVersion = r.FormValue("comicKind"), r.FormValue("specialVersion")
		monitorNew := formTrue(r, "monitorNewIssues")
		req.MonitorNewIssues = &monitorNew
	case mediakind.Audiobook:
		req.Region = r.FormValue("region")
		req.AuthorRef, req.BookRef = linkValue(r.FormValue("authorRef")), linkValue(r.FormValue("bookRef"))
	case mediakind.Book:
		req.RootFolderRef = r.FormValue("rootFolder")
	case mediakind.Album:
		anyRelease := formTrue(r, "anyReleaseOk")
		req.AnyReleaseOk = &anyRelease
		req.ReleaseID = linkValue(r.FormValue("releaseID"))
	}
	return req, nil
}

// errInvalidf is an actions.ErrInvalid with the form's own words.
func errInvalidf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{actions.ErrInvalid}, args...)...)
}

// formTrue is a switch's state: the form posts "false" and, when on, a
// "true" after it.
func formTrue(r *http.Request, name string) bool { return slices.Contains(r.Form[name], "true") }

// linkValue is a link select's value: "None" clears the link (an empty
// string, which the action sends as null), a name sets it.
func linkValue(v string) *string {
	if v == views.EditFieldsNone {
		v = ""
	}
	return &v
}

// allRootFolders are every RootFolder of the data service, by name.
func (s *Server) allRootFolders(ctx context.Context) []*pb.RootFolder {
	return s.rootFoldersOf(ctx, pb.RootFolderKind_ROOT_FOLDER_KIND_UNSPECIFIED)
}
