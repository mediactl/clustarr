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
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// An audiobook's page (2026-11-10 design §9.5) is filled as the movie page
// is, from what the cluster already holds: the Audiobook, its library
// card, the Book its bookRef names (for the Open Library logo) and the
// MediaFiles its status.fileRefs name, read one by one through the cache
// (a Get per part, never a List). Nothing here fetches from a provider,
// and nothing here writes.

// handleAudiobookPage serves GET /library/{namespace}/audiobook/{name}, the
// page an audiobook's card opens (and preloads). An audiobook Add New just
// created is in the cluster before the library view lists it, and is told
// to wait rather than 404.
func (s *Server) handleAudiobookPage(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	v, ok := s.audiobookView(r.Context(), ns, name)
	if !ok {
		s.notFoundUnlessJustAdded(w, r, ns, string(mediakind.Audiobook), name)
		return
	}
	preloadable(w)
	s.renderAudiobook(w, r, v, false)
}

// handleAudiobookDetails serves GET /library/{namespace}/audiobook/{name}/details:
// the audiobook's modal to htmx, on the Details tab or the Search tab with
// ?tab=search; the audiobook's page to anyone else.
func (s *Server) handleAudiobookDetails(w http.ResponseWriter, r *http.Request) {
	v, ok := s.audiobookView(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if !ok {
		notFound(w, r)
		return
	}
	if r.URL.Query().Get("tab") == "search" {
		v.Tab = "search"
	}
	s.renderAudiobook(w, r, v, isHTMX(r))
}

// renderAudiobook answers the audiobook's modal when modal is set, else
// its page.
func (s *Server) renderAudiobook(w http.ResponseWriter, r *http.Request, v views.AudiobookView, modal bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	view := views.AudiobookPage(v)
	if modal {
		view = views.AudiobookModal(v)
	}
	if err := view.Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render audiobook", "err", err)
	}
}

// audiobookView builds an audiobook's page and modal: its card, metadata,
// provider links, status, parts, chapters and files, and the audiobooks
// either side of it on the tab. False when the audiobook, its card or the
// reader is missing.
func (s *Server) audiobookView(ctx context.Context, ns, name string) (views.AudiobookView, bool) {
	a, ok := s.getAudiobook(ctx, name)
	if !ok {
		return views.AudiobookView{}, false
	}
	st := a.GetState()
	item, nb, ok := s.libraryItemAround(ctx, ns, string(mediakind.Audiobook), name)
	if !ok {
		return views.AudiobookView{}, false
	}
	now := time.Now()
	v := views.AudiobookView{
		Detail:       views.Detail{Item: item, CanScan: hasFolder(item.Kind), HasFolder: hasFolder(item.Kind), ShowFiles: true, Path: st.GetPath()},
		CutoffReason: st.GetCutoffReason(),
		Phase:        word(st.GetPhase()),
		PartCount:    st.GetPartCount(),
		PartRefs:     int(st.GetFileCount()),
		Tab:          "details",
	}
	v.Prev, v.Next = nb.prev, nb.next
	v.Status = audiobookStatus(a, item.Monitored, now)
	if st.GetHasFile() {
		v.Quality = st.GetFileQuality().GetName()
	}
	if views.Editable(v.Detail) {
		for _, qp := range s.qualityProfiles(ctx) {
			v.Profiles = append(v.Profiles, views.AddOption{Value: qp.GetId(), Label: qp.GetId()})
		}
	}
	v.Backdrop, _ = artAt(mediakind.Audiobook, a.GetUid(), st.GetArtwork(), artFanart, cards.ArtWidthFull)
	if ref := a.GetAuthor(); ref != "" {
		v.AuthorHref = "/library/" + ns + "/author/" + url.PathEscape(ref)
	}
	workID := ""
	if ref := a.GetBook(); ref != "" {
		if b, ok := s.getBook(ctx, ref); ok {
			workID = b.GetWorkId()
		}
	}
	v.Links = audiobookLinks(a, workID)
	files := audiobookFiles(a)
	for _, f := range files {
		row, _ := fileRowOf(st.GetPath(), f)
		v.Files = append(v.Files, row)
	}
	var chapters []*pb.Chapter
	if md := a.GetMetadata(); md != nil {
		v.HasMetadata = true
		v.Subtitle, v.Publisher, v.Abridged = md.GetSubtitle(), md.GetPublisher(), md.GetAbridged()
		v.Overview, v.Genres = md.GetOverview(), md.GetGenres()
		v.Language = languageName(md.GetLanguage())
		for _, author := range md.GetAuthors() {
			if author.GetName() != "" {
				v.Authors = append(v.Authors, author.GetName())
			}
		}
		v.Narrators = md.GetNarrators()
		if series := md.GetSeries(); series != nil {
			v.Series = seriesPlace(series.GetSeries(), series.GetPosition())
		}
		if released, ok := at(md.GetReleaseDate()); ok {
			v.ReleaseDate = released.Format(time.DateOnly)
			v.ReleaseDateLabel = releaseDateLabel(released, now)
		}
		v.RuntimeMinutes = md.GetRuntimeMinutes()
		chapters = md.GetChapters()
	}
	if v.RuntimeMinutes <= 0 {
		v.RuntimeMinutes = audiobookPartsMinutes(files)
	}
	v.Runtime = runtimeLabel(v.RuntimeMinutes)
	for _, c := range chapters {
		v.Chapters = append(v.Chapters, views.AudiobookChapter{Title: c.GetTitle(), Start: clock(c.GetStartMs())})
	}
	v.Parts = audiobookParts(files, chapters)
	return v, true
}

// audiobookFiles are the audiobook's parts, in the order they play: its
// files as the data service reads them with it, which orders them as the
// Audiobook controller and the naming do. None while the audiobook has no
// file.
func audiobookFiles(a *pb.Audiobook) []*pb.MediaFile {
	if !a.GetState().GetHasFile() {
		return nil
	}
	return a.GetFiles()
}

// getAudiobook reads an audiobook, with its files, from the data service;
// false when it is not there, the service is away or none is configured.
func (s *Server) getAudiobook(ctx context.Context, name string) (*pb.Audiobook, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	a, err := s.opts.Data.Audiobooks.GetAudiobook(ctx, &pb.GetAudiobookRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read an audiobook for its page", "audiobook", name, "err", err)
		}
		return nil, false
	}
	return a, true
}

// audiobookParts turns the audiobook's files into its Parts rows: the
// part's place in play order (1..n, as {PartNumber} names the file;
// spec.partIndex is the ordering key and is never shown), the chapter's
// title when the chapters and the parts align one to one, else "Part N",
// and the probe's duration, codec and bitrate.
func audiobookParts(files []*pb.MediaFile, chapters []*pb.Chapter) []views.AudiobookPart {
	if len(files) == 0 {
		return nil
	}
	aligned := len(chapters) == len(files)
	parts := make([]views.AudiobookPart, 0, len(files))
	for i, f := range files {
		p := views.AudiobookPart{Name: f.GetId(), Index: int32(i + 1), SizeBytes: f.GetSizeBytes()}
		p.Title = "Part " + strconv.Itoa(int(p.Index))
		if aligned && chapters[i].GetTitle() != "" {
			p.Title = chapters[i].GetTitle()
		}
		if mi := f.GetMediaInfo(); mi != nil {
			if mi.GetRuntimeMillis() > 0 {
				p.Duration = clock(mi.GetRuntimeMillis())
			}
			if audio := mi.GetAudio(); len(audio) > 0 {
				p.Codec = strings.ToUpper(audio[0].GetCodec())
				if audio[0].GetBitrateKbps() > 0 {
					p.Bitrate = strconv.Itoa(int(audio[0].GetBitrateKbps())) + " kbps"
				}
			}
		}
		parts = append(parts, p)
	}
	return parts
}

// audiobookPartsMinutes is the parts' probed durations together, in
// minutes: the runtime of an audiobook whose metadata names none.
func audiobookPartsMinutes(files []*pb.MediaFile) int32 {
	var ms int64
	for _, f := range files {
		ms += f.GetMediaInfo().GetRuntimeMillis()
	}
	return int32(ms / 60000)
}

// audiobookStatus is the episode's status cell for an audiobook, the first
// case that applies: a grab in flight, a grab waiting out its delay, the
// file's quality (warned below the cutoff), not yet released, unmonitored,
// else missing. An undated audiobook reads missing, as a book does.
func audiobookStatus(a *pb.Audiobook, monitored bool, now time.Time) views.RowStatus {
	st := a.GetState()
	released, dated := at(a.GetMetadata().GetReleaseDate())
	switch {
	case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_DOWNLOADING || st.GetActiveDownload() != "":
		return views.RowStatus{Kind: "downloading", Label: "Downloading", Title: "Audiobook is downloading"}
	case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_DELAYED || st.GetGrabPending():
		return views.RowStatus{Kind: "pending", Label: "Pending", Title: "A release waits out its delay profile"}
	case st.GetHasFile():
		s := views.RowStatus{Kind: "file", Label: "Unknown", Title: "Audiobook on disk"}
		if name := st.GetFileQuality().GetName(); name != "" {
			s.Label = name
		}
		if st.GetPhase() == pb.LeafPhase_LEAF_PHASE_CUTOFF_UNMET {
			s.Warn, s.Title = true, "Quality cutoff has not been met"
		}
		return s
	case dated && released.After(now):
		return views.RowStatus{Kind: "unreleased", Label: "Unreleased", Title: "Audiobook has not been released"}
	case monitored && st.GetPhase() == pb.LeafPhase_LEAF_PHASE_UNMONITORED:
		return containerUnmonitored("Author", "audiobook")
	case !monitored || st.GetPhase() == pb.LeafPhase_LEAF_PHASE_UNMONITORED:
		// Its own flag, or its container's (itemread.Monitored), which
		// the phase carries: never searched, so never missing.
		return views.RowStatus{Kind: "unmonitored", Label: "Unmonitored", Title: "Audiobook is not monitored"}
	default:
		return views.RowStatus{Kind: "missing", Label: "Missing", Title: "Audiobook missing from disk"}
	}
}

// audiobookLinks are the audiobook's provider pages (design §9.5): its
// Audible page by ASIN in its region's marketplace, its Audnexus record,
// and the Open Library work of the Book its bookRef names.
func audiobookLinks(a *pb.Audiobook, workID string) []views.Link {
	var links []views.Link
	if asin := a.GetAsin(); asin != "" {
		region := a.GetRegion()
		links = append(links,
			views.Link{Label: "Audible", Href: audibleURL(asin, region), Provider: views.ProviderAudible},
			views.Link{Label: "Audnexus", Href: audnexusURL(asin, region), Provider: views.ProviderAudnexus},
		)
	}
	if workID != "" {
		links = append(links, views.Link{Label: "Open Library", Href: "https://openlibrary.org/works/" + url.PathEscape(workID), Provider: views.ProviderOpenLibrary})
	}
	return links
}

// audibleDomains are Audible's marketplaces by the Audiobook's region.
var audibleDomains = map[string]string{
	regionUS: "www.audible.com",
	"uk":     "www.audible.co.uk",
	"ca":     "www.audible.ca",
	"au":     "www.audible.com.au",
	"de":     "www.audible.de",
	"fr":     "www.audible.fr",
	"es":     "www.audible.es",
	"in":     "www.audible.in",
	"it":     "www.audible.it",
	"jp":     "www.audible.co.jp",
}

// regionUS is Audible's United States store: the one an audiobook of no
// region is of.
const regionUS = "us"

// audibleURL is the audiobook's page on its region's Audible marketplace,
// the US one for a region not listed.
func audibleURL(asin, region string) string {
	host, ok := audibleDomains[region]
	if !ok {
		host = audibleDomains[regionUS]
	}
	return "https://" + host + "/pd/" + url.PathEscape(asin)
}

// audibleAuthorURL is an author's page on a region's Audible marketplace,
// which answers the ASIN alone with the page under the author's name.
func audibleAuthorURL(asin, region string) string {
	host, ok := audibleDomains[region]
	if !ok {
		host = audibleDomains[regionUS]
	}
	return "https://" + host + "/author/" + url.PathEscape(asin)
}

// audnexusURL is the audiobook's Audnexus record, in its region when that
// is not Audnexus's default (us).
func audnexusURL(asin, region string) string {
	u := "https://api.audnex.us/books/" + url.PathEscape(asin)
	if region != "" && region != regionUS {
		u += "?region=" + region
	}
	return u
}
