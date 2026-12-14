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
	"sort"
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

// An album's page (2026-11-10 design §9.2; plan W4b.1) is the episode
// page's analogue, filled from what the cluster already holds: the Album,
// its artist's library card and fanart, and the MediaFiles its tracks name.
// Its details modal is the book modal's shape for a row on the artist's
// page. Nothing here fetches from a provider, and nothing here writes.

// handleAlbumPage serves GET /library/{namespace}/album/{name}, the page an
// album's title opens (and preloads).
func (s *Server) handleAlbumPage(w http.ResponseWriter, r *http.Request) {
	s.renderAlbumPage(w, r, true)
}

// renderAlbumPage answers the album's page, preloadable when the route is
// one a link preloads; not found when the album, its artist's card or the
// reader is missing.
func (s *Server) renderAlbumPage(w http.ResponseWriter, r *http.Request, preload bool) {
	v, ok := s.albumPage(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if !ok {
		notFound(w, r)
		return
	}
	if preload {
		preloadable(w)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.AlbumPage(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render album page", "err", err)
	}
}

// handleAlbumDetails serves GET /library/{namespace}/album/{name}/details:
// the modal on its Details tab, or the Search tab with ?tab=search, to
// htmx, and the album's page to anyone else.
func (s *Server) handleAlbumDetails(w http.ResponseWriter, r *http.Request) {
	if !isHTMX(r) {
		s.renderAlbumPage(w, r, false)
		return
	}
	d, ok := s.albumDetail(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if !ok {
		notFound(w, r)
		return
	}
	if r.URL.Query().Get("tab") == "search" {
		d.Tab = "search"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.AlbumModal(d).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render album details", "err", err)
	}
}

// albumWithArtist reads an album and its artist's library card. False when
// the album, that card or the reader is missing.
func (s *Server) albumWithArtist(ctx context.Context, ns, name string) (*pb.Album, cards.LibraryItem, bool) {
	a, ok := s.getAlbum(ctx, name)
	if !ok {
		return nil, cards.LibraryItem{}, false
	}
	item, ok := s.libraryItem(ctx, ns, string(mediakind.Artist), a.GetArtist())
	if !ok {
		return nil, cards.LibraryItem{}, false
	}
	return a, item, true
}

// getAlbum reads an album, its tracks with their files, from the data
// service; false when it is not there, the service is away or none is
// configured.
func (s *Server) getAlbum(ctx context.Context, name string) (*pb.Album, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	a, err := s.opts.Data.Albums.GetAlbum(ctx, &pb.GetAlbumRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read an album for its page", "album", name, "err", err)
		}
		return nil, false
	}
	return a, true
}

// getArtist reads an artist from the data service, as getAlbum does an
// album.
func (s *Server) getArtist(ctx context.Context, name string) (*pb.Artist, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	a, err := s.opts.Data.Artists.GetArtist(ctx, &pb.GetArtistRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read an artist for its page", "artist", name, "err", err)
		}
		return nil, false
	}
	return a, true
}

// albumDetail builds the album's details modal on its Details tab: the
// row, the artist's name, the overview, the genres and the files.
func (s *Server) albumDetail(ctx context.Context, ns, name string) (views.AlbumDetail, bool) {
	a, item, ok := s.albumWithArtist(ctx, ns, name)
	if !ok {
		return views.AlbumDetail{}, false
	}
	d := views.AlbumDetail{Row: albumTableRow(ns, a, time.Now()), ArtistTitle: item.Title, Tab: "details"}
	d.Overview, d.Genres = a.GetMetadata().GetOverview(), a.GetMetadata().GetGenres()
	d.Files = albumFileRows(a)
	return d, true
}

// albumPage builds an album's page: its row (title, type, release date,
// status), its artist's card and fanart, its cover, label, duration and
// track summary, the tracks with their files, the Files section, the
// provider links and the neighbouring albums.
func (s *Server) albumPage(ctx context.Context, ns, name string) (views.AlbumView, bool) {
	a, item, ok := s.albumWithArtist(ctx, ns, name)
	if !ok {
		return views.AlbumView{}, false
	}
	row := albumTableRow(ns, a, time.Now())
	v := views.AlbumView{
		Detail: views.Detail{Item: albumItem(ns, a, item, row), CanScan: hasFolder(item.Kind), HasFolder: hasFolder(item.Kind)},
		Artist: item,
		Row:    row,
	}
	if artist, ok := s.getArtist(ctx, item.Ref.Name); ok {
		v.Backdrop, _ = artAt(mediakind.Artist, artist.GetUid(), artist.GetState().GetArtwork(), artFanart, cards.ArtWidthFull)
		// The album's files live in the artist's folder, which import leaves
		// standing: the Delete dialog names the album's own folder only
		// (views.DeleteFolder; librarydelete's Target.Keep).
		v.SharedFolder = artist.GetState().GetPath()
	}
	v.Path = a.GetState().GetPath()
	v.Links = albumLinks(a)
	md := a.GetMetadata()
	v.Overview, v.Genres, v.Label = md.GetOverview(), md.GetGenres(), md.GetLabel()
	if credit := md.GetArtistCredit(); credit != "" && credit != item.Title {
		v.ArtistCredit = credit
	}
	v.Cover, v.CoverKey = albumCover(a)
	v.Tracks, v.Discs = trackRows(a)
	v.TrackCount, v.TrackFileCount = int32(len(a.GetTracks())), albumTrackFileCount(a) //nolint:gosec // at most 200 tracks
	v.Duration = durationLabel(a.GetTracks())
	v.Files = albumFileRows(a)
	v.Prev, v.Next = s.albumNeighbours(ctx, ns, a)
	return v, true
}

// albumItem is the album's own library card as its page reads it
// (views.Detail.Item; design §9.2): the album's ref, kind and title over
// its artist's tab and root folder, the quality profile its spec overrides
// else the artist's, its cover (through /art, ADR-0011), its release year,
// the live Album's monitoring, phase and file, and its pending delete --
// the three delete annotations, as a library card carries them -- so the
// Delete button hides while import carries one out and the status fact
// offers Retry and Cancel. The Edit and Delete dialogs' triggers, forms
// and returns are built from it (views.editDialog, views.deleteDialog), and
// the hero's profile fact reads it; the artist's own card is
// AlbumView.Artist, for the poster, the fanart, the artist link and the
// rename pair.
func albumItem(ns string, a *pb.Album, artist cards.LibraryItem, row views.AlbumRow) cards.LibraryItem {
	st := a.GetState()
	item := cards.LibraryItem{
		Ref: cards.Ref{Namespace: ns, Name: a.GetId()}, Kind: mediakind.Album,
		Title: row.DisplayTitle(), Tab: artist.Tab, RootFolder: artist.RootFolder, QualityProfileRef: artist.QualityProfileRef,
		Monitored: row.Monitored, Phase: row.Phase, HasFile: row.HasFile,
		DeleteMode:    deleteMode(st.GetDeleteRequested(), st.GetDeleteFiles()),
		DeleteExclude: st.GetDeleteAddExclusion(),
		DeleteError:   st.GetDeleteError(),
	}
	if ref := a.GetQualityProfile(); ref != "" {
		item.QualityProfileRef = ref
	}
	item.Poster, item.ArtKey = albumCover(a)
	if released, ok := at(a.GetMetadata().GetReleaseDate()); ok {
		item.Year = int32(released.Year()) //nolint:gosec // a year
	}
	return item
}

// albumTableRow is one album's row on its artist's albums table, and the
// album pages' own facts: the title, type and release date from the
// metadata, the file's quality and track summary from the status, and the
// status cell (albumStatus).
func albumTableRow(ns string, a *pb.Album, now time.Time) views.AlbumRow {
	st, md := a.GetState(), a.GetMetadata()
	row := views.AlbumRow{
		Namespace: ns, Name: a.GetId(), Artist: a.GetArtist(),
		Monitored: monitoredOrDefault(a.Monitored), HasFile: albumHasFile(a),
		TrackSummary: st.GetTrackSummary(), Phase: word(st.GetPhase()), CutoffReason: st.GetCutoffReason(),
	}
	row.Title, row.Disambiguation = md.GetTitle(), md.GetDisambiguation()
	row.Type, row.SecondaryTypes = strings.ToLower(md.GetAlbumType()), md.GetSecondaryTypes()
	if released, ok := at(md.GetReleaseDate()); ok {
		row.ReleaseDate = released.Format(time.DateOnly)
		row.ReleaseDateLabel = releaseDateLabel(released, now)
	}
	row.Quality = st.GetFileQuality().GetName()
	row.Status = albumStatus(a, row.Monitored, now)
	row.Cover, _ = albumCover(a)
	return row
}

// albumHasFile is whether any track has an imported file: status.hasFile,
// or a track-file count the rollup wrote before the flag.
func albumHasFile(a *pb.Album) bool {
	return a.GetState().GetHasFile() || a.GetState().GetTrackFileCount() > 0
}

// albumStatus is the episode's status cell for an album (design §9.2), the
// first case that applies: a grab in flight, a grab waiting out its delay,
// the file's quality with "files/tracks" -- amber below the cutoff, with
// tracks missing or with a profile that could not be resolved -- not yet
// released, unmonitored, else missing. An album without a release date is
// one MusicBrainz has not dated, not one still to come, so it reads
// missing.
func albumStatus(a *pb.Album, monitored bool, now time.Time) views.RowStatus {
	st := a.GetState()
	released, dated := at(a.GetMetadata().GetReleaseDate())
	switch {
	case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_DOWNLOADING || st.GetActiveDownload() != "":
		return views.RowStatus{Kind: "downloading", Label: "Downloading", Title: "Album is downloading"}
	case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_DELAYED || st.GetGrabPending():
		return views.RowStatus{Kind: "pending", Label: "Pending", Title: "A release waits out its delay profile"}
	case albumHasFile(a):
		s := views.RowStatus{Kind: "file", Label: "Unknown", Title: "Album on disk"}
		if name := st.GetFileQuality().GetName(); name != "" {
			s.Label = name
		}
		if st.GetTrackSummary() != "" {
			s.Label += " · " + st.GetTrackSummary()
		}
		switch {
		case st.GetCutoffReason() == "TracksMissing":
			s.Warn, s.Title = true, "Tracks are missing from disk"
			if st.GetTrackSummary() != "" {
				s.Title = "Tracks are missing: " + st.GetTrackSummary() + " on disk"
			}
		case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_CUTOFF_UNMET:
			s.Warn, s.Title = true, "Quality cutoff has not been met"
		case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_CUTOFF_UNEVALUATED:
			s.Warn, s.Title = true, "Quality profile could not be resolved"
		}
		return s
	case dated && released.After(now):
		return views.RowStatus{Kind: "unreleased", Label: "Unreleased", Title: "Album has not been released"}
	case monitored && st.GetPhase() == pb.LeafPhase_LEAF_PHASE_UNMONITORED:
		return containerUnmonitored("Artist", "album")
	case !monitored || st.GetPhase() == pb.LeafPhase_LEAF_PHASE_UNMONITORED:
		// Its own flag, or its container's (itemread.Monitored), which
		// the phase carries: never searched, so never missing.
		return views.RowStatus{Kind: "unmonitored", Label: "Unmonitored", Title: "Album is not monitored"}
	default:
		return views.RowStatus{Kind: "missing", Label: "Missing", Title: "Album missing from disk"}
	}
}

// containerUnmonitored is the status of a leaf whose own flag is on but
// whose container's is off, which its phase carries (R4-item-other-3, the
// designer's ruling R4-content-B3): "Artist Unmonitored", so the row and
// the page say why it is not searched while its bookmark, its own flag,
// stays filled. One word a status, the container's name in it.
func containerUnmonitored(container, leaf string) views.RowStatus {
	return views.RowStatus{
		Kind:  "unmonitored",
		Label: container + " Unmonitored",
		Title: "The " + strings.ToLower(container) + " is not monitored, so this " + leaf + " is not searched",
	}
}

// albumLinks are the album's provider pages: its MusicBrainz release
// group, the selected release, and its Discogs master when the metadata
// knows one.
func albumLinks(a *pb.Album) []views.Link {
	var links []views.Link
	if id := a.GetReleaseGroupId(); id != "" {
		links = append(links, views.Link{Label: "MusicBrainz (release group)", Href: "https://musicbrainz.org/release-group/" + id, Provider: views.ProviderMusicBrainz})
	}
	md := a.GetMetadata()
	if id := md.GetSelectedReleaseId(); id != "" {
		links = append(links, views.Link{Label: "MusicBrainz (release)", Href: "https://musicbrainz.org/release/" + id, Provider: views.ProviderMusicBrainz})
	}
	if id := md.GetExternalIds()["discogs"]; id != "" {
		links = append(links, views.Link{Label: "Discogs", Href: "https://www.discogs.com/master/" + id, Provider: views.ProviderDiscogs})
	}
	return links
}

// albumCover is the album's own cover (the poster of its artwork, which
// the Cover Art Archive's front image is filed under) at a card's width,
// and its image key; "" when none has been fetched yet. Never a provider's
// own URL (ADR-0011).
func albumCover(a *pb.Album) (url, key string) {
	return artAt(mediakind.Album, a.GetUid(), a.GetState().GetArtwork(), artPoster, cards.ArtWidthCard)
}

// albumFileRows are the album's files, each once, in its tracks' order: a
// file that holds several tracks is one row.
func albumFileRows(a *pb.Album) []views.FileRow {
	var rows []views.FileRow
	seen := map[string]bool{}
	for _, t := range sortedTracks(a) {
		f := t.GetMediaFile()
		if f == nil || seen[f.GetId()] {
			continue
		}
		seen[f.GetId()] = true
		r, _ := fileRowOf(a.GetState().GetPath(), f)
		rows = append(rows, r)
	}
	return rows
}

// albumTrackFileCount is how many of the album's tracks have a file: the
// tracks read with one, else the count the album keeps.
func albumTrackFileCount(a *pb.Album) int32 {
	var n int32
	for _, t := range a.GetTracks() {
		if t.GetMediaFile() != nil {
			n++
		}
	}
	if n == 0 {
		return a.GetState().GetTrackFileCount()
	}
	return n
}

// sortedTracks are the album's tracks in playing order: by disc, by
// number, then by their place in the whole release.
func sortedTracks(a *pb.Album) []*pb.Track {
	tracks := append([]*pb.Track(nil), a.GetTracks()...)
	sort.SliceStable(tracks, func(i, j int) bool {
		x, y := tracks[i], tracks[j]
		if x.GetMedium() != y.GetMedium() {
			return x.GetMedium() < y.GetMedium()
		}
		if x.GetNumber() != y.GetNumber() {
			return x.GetNumber() < y.GetNumber()
		}
		return x.GetAbsoluteNumber() < y.GetAbsoluteNumber()
	})
	return tracks
}

// trackRows are the album's tracks as its page lists them, each with its
// file when it has one, and whether the album has more than one disc.
func trackRows(a *pb.Album) ([]views.TrackRow, bool) {
	tracks := sortedTracks(a)
	media := map[int32]bool{}
	rows := make([]views.TrackRow, 0, len(tracks))
	for _, t := range tracks {
		media[t.GetMedium()] = true
		row := views.TrackRow{Medium: t.GetMedium(), Number: t.GetNumber(), Title: t.GetTitle(), Explicit: t.GetExplicit()}
		if row.Number == 0 {
			row.Number = t.GetAbsoluteNumber()
		}
		if t.GetDurationMs() > 0 {
			row.Duration = clock(int64(t.GetDurationMs()))
		}
		if f := t.GetMediaFile(); f != nil {
			r, _ := fileRowOf(a.GetState().GetPath(), f)
			row.File = &r
		}
		rows = append(rows, row)
	}
	return rows, len(media) > 1
}

// durationLabel is the tracks' lengths summed as the hero says it: "47m",
// "1h 12m"; "" when no track has a length.
func durationLabel(tracks []*pb.Track) string {
	var ms int64
	for _, t := range tracks {
		ms += int64(t.GetDurationMs())
	}
	if ms <= 0 {
		return ""
	}
	minutes := (ms + 30_000) / 60_000
	if minutes < 1 {
		minutes = 1
	}
	return runtimeLabel(int32(minutes)) //nolint:gosec // 200 tracks fit
}

// replyAlbumRow answers an htmx album toggle with the artist page's row
// re-rendered: the album as the data service holds it after the toggle,
// which is the service's own write. A failed toggle is a toast into
// #action-status, and the row stays as it was (2026-11-17).
func (s *Server) replyAlbumRow(w http.ResponseWriter, r *http.Request, ns, name string, monitored bool, err error) {
	if err != nil {
		s.answerInPlace(w, r, err)
		return
	}
	a, ok := s.getAlbum(r.Context(), name)
	if !ok {
		a = &pb.Album{Id: name}
	}
	// The toggle is what was just asked, whatever a read racing it says.
	a.Monitored = &monitored
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if rerr := views.AlbumRowView(albumTableRow(ns, a, time.Now())).Render(r.Context(), w); rerr != nil {
		logging.FromContext(r.Context()).Error("render album row", "err", rerr)
	}
}

// albumNeighbours are the pages of the albums either side of a in its
// artist's catalogue, oldest first, an undated album last, then by title.
func (s *Server) albumNeighbours(ctx context.Context, ns string, a *pb.Album) (prev, next string) {
	albums, err := s.listAlbums(ctx, a.GetArtist())
	if err != nil {
		logging.FromContext(ctx).Error("list albums for an album's neighbours", "err", err)
		return "", ""
	}
	type ordered struct{ name, date, title string }
	order := make([]ordered, 0, len(albums))
	for _, other := range albums {
		o := ordered{name: other.GetId(), title: other.GetId()}
		if title := other.GetMetadata().GetTitle(); title != "" {
			o.title = title
		}
		if released, ok := at(other.GetMetadata().GetReleaseDate()); ok {
			o.date = released.Format(time.DateOnly)
		}
		order = append(order, o)
	}
	sort.SliceStable(order, func(i, j int) bool {
		x, y := order[i], order[j]
		switch {
		case x.date == "" && y.date != "":
			return false
		case x.date != "" && y.date == "":
			return true
		case x.date != y.date:
			return x.date < y.date
		}
		return x.title < y.title
	})
	url := func(name string) string { return views.AlbumRow{Namespace: ns, Name: name}.URL() }
	for i := range order {
		if order[i].name != a.GetId() {
			continue
		}
		if i > 0 {
			prev = url(order[i-1].name)
		}
		if i+1 < len(order) {
			next = url(order[i+1].name)
		}
		break
	}
	return prev, next
}
