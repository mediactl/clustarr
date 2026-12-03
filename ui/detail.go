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
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// An item's page (design 2026-09-24, after Radarr's movie page) is filled
// from what the cluster already holds: the projection's item and its
// neighbours on the tab, and -- of the data service -- the item's gathered
// metadata and, for a movie, its file. Nothing here fetches from a
// provider, and nothing here writes.

// itemDetail builds views.Detail for item. With no data service (no
// cluster) the page shows the projection's item alone.
func (s *Server) itemDetail(ctx context.Context, item projection.LibraryItem) views.Detail {
	d := views.Detail{Item: item, CanScan: hasFolder(item.Kind), HasFolder: hasFolder(item.Kind), ShowFiles: item.Kind == mediakind.Movie}
	d.Prev, d.Next = neighbours(s.opts.Library(ctx), item)
	if s.opts.Data == nil {
		return d
	}
	if views.Editable(d) {
		d.Profiles = s.profileOptions(ctx)
	}
	// known is the files a container's rollup counts, read off the item
	// the switch reads anyway, which bounds containerFiles below.
	var known int32
	name := item.Ref.Name
	switch item.Kind {
	case mediakind.Movie:
		if m, ok := s.getMovie(ctx, name); ok {
			d.MinimumAvailability = camel(m.GetMinimumAvailability())
			fillMovie(&d, m)
			d.ImageSet = imageSetNote(len(m.GetArtwork()) > 0, m.GetState().GetImageSet())
			d.ImageSetAuto, d.ImageSetPinned = m.GetImageSet() != imageSetNone, m.GetImageSetId()
			d.Audio = audioNote(m.GetState().GetAudio())
			if len(m.GetFiles()) > 0 {
				f := m.GetFiles()[0]
				row, extras := fileRowOf(m.GetState().GetPath(), f)
				d.Files, d.Extras = []views.FileRow{row}, extras
				d.SubtitlesPhase, d.Subtitles = subtitleRows(f)
			}
		}
	case mediakind.Series:
		if sr, ok := s.getSeries(ctx, name); ok {
			d.SeriesType = lower(sr.GetSeriesType())
			d.AspectRatio = sr.GetAspectRatio()
			d.AspectRatioFix = sr.GetAspectRatioFix()
			known = sr.GetState().GetEpisodeFileCount()
			fillSeries(&d, sr)
			d.ImageSet = imageSetNote(len(sr.GetArtwork()) > 0 || len(sr.GetSeasonArtwork()) > 0, sr.GetState().GetImageSet())
			d.ImageSetAuto, d.ImageSetPinned = sr.GetImageSet() != imageSetNone, sr.GetImageSetId()
		}
	case mediakind.Artist:
		if a, ok := s.getArtist(ctx, name); ok {
			d.Path = a.GetState().GetPath()
			known = a.GetState().GetAlbumFileCount() // albums with a file: a floor on the track files
			d.Overview, d.Genres = a.GetMetadata().GetOverview(), a.GetMetadata().GetGenres()
			d.Backdrop, _ = artAt(mediakind.Artist, a.GetUid(), a.GetState().GetArtwork(), artFanart, projection.ArtWidthFull)
		}
	case mediakind.Author:
		if a, ok := s.getAuthor(ctx, name); ok {
			d.Path = a.GetState().GetPath()
			known = a.GetState().GetBookFileCount()
			d.Overview, d.Genres = a.GetMetadata().GetOverview(), a.GetMetadata().GetGenres()
			d.Backdrop, _ = artAt(mediakind.Author, a.GetUid(), a.GetState().GetArtwork(), artFanart, projection.ArtWidthFull)
		}
	case mediakind.Comic:
		if c, ok := s.getComic(ctx, name); ok {
			d.Path = c.GetState().GetPath()
			known = c.GetState().GetIssueFileCount()
		}
	}
	// A container's files, for its Delete dialog and its Size fact (the
	// comic page fills the rest of its Detail itself), bounded by
	// maxContainerFiles.
	if projection.IsContainer(item.Kind) || item.Kind == mediakind.Series {
		d.Files = s.containerFiles(ctx, item, d.Path, known)
	}
	return d
}

// getMovie reads one Movie with its file of the data service; false when
// there is no service or no such movie.
func (s *Server) getMovie(ctx context.Context, name string) (*pb.Movie, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	got, err := s.opts.Data.Movies.GetMovie(ctx, &pb.GetMovieRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read a movie for its page", "movie", name, "err", err)
		}
		return nil, false
	}
	return got, true
}

// profileOptions are the quality profiles an Edit dialog offers, by name.
func (s *Server) profileOptions(ctx context.Context) []views.AddOption {
	var out []views.AddOption
	for _, qp := range s.qualityProfiles(ctx) {
		out = append(out, views.AddOption{Value: qp.GetId(), Label: qp.GetId()})
	}
	return out
}

// hasFolder reports whether a kind has a folder of its own under a
// RootFolder (status.path), which "Refresh & Scan" can rescan: the video
// kinds, the containers and, since 2026-11-10 (design §9.1), a Comic and
// an Audiobook. An Album's folder is its Artist's; a Book's is its
// Author's unless it is standalone, which the kind alone cannot tell, so
// a Book reads bookHasFolder. For these kinds the folder is the item's
// from its first pass, so the page's scan and rename buttons
// (views.Detail.HasFolder) read it too.
func hasFolder(kind mediakind.Kind) bool {
	switch kind {
	case mediakind.Movie, mediakind.Series, mediakind.Artist, mediakind.Author,
		mediakind.Comic, mediakind.Audiobook:
		return true
	default:
		return false
	}
}

func fillMovie(d *views.Detail, m *pb.Movie) {
	d.Path = m.GetState().GetPath()
	if m.GetTmdbId() > 0 {
		d.Links = append(d.Links, views.Link{Label: "TMDB", Href: fmt.Sprintf("https://www.themoviedb.org/movie/%d", m.GetTmdbId()), Provider: views.ProviderTMDB})
	}
	md := m.GetMetadata()
	if md == nil {
		return
	}
	d.Certification, d.Runtime, d.Overview, d.Genres = md.GetCertification(), runtimeLabel(md.GetRuntimeMinutes()), md.GetOverview(), md.GetGenres()
	d.Language = languageName(md.GetOriginalLanguage())
	d.Backdrop, _ = artAt(mediakind.Movie, m.GetUid(), m.GetState().GetArtwork(), artFanart, projection.ArtWidthFull)
	d.Logo, _ = artAt(mediakind.Movie, m.GetUid(), m.GetState().GetArtwork(), artLogo, projection.ArtWidthFull)
	d.AltTitles = md.GetAlternateTitles()
	if id := md.GetExternalIds()[idIMDb]; id != "" {
		d.Links = append(d.Links, views.Link{Label: "IMDb", Href: "https://www.imdb.com/title/" + id + "/", Provider: views.ProviderIMDb})
	}
}

func fillSeries(d *views.Detail, sr *pb.Series) {
	d.Path = sr.GetState().GetPath()
	if sr.GetTvdbId() > 0 {
		d.Links = append(d.Links, views.Link{Label: "TVDB", Href: fmt.Sprintf("https://thetvdb.com/dereferrer/series/%d", sr.GetTvdbId()), Provider: views.ProviderTVDB})
	}
	md := sr.GetMetadata()
	if md == nil {
		return
	}
	d.Certification, d.Runtime, d.Overview, d.Genres = md.GetCertification(), runtimeLabel(md.GetRuntimeMinutes()), md.GetOverview(), md.GetGenres()
	d.Language, d.Network = languageName(md.GetOriginalLanguage()), md.GetNetwork()
	d.Backdrop, _ = artAt(mediakind.Series, sr.GetUid(), sr.GetState().GetArtwork(), artFanart, projection.ArtWidthFull)
	d.Logo, _ = artAt(mediakind.Series, sr.GetUid(), sr.GetState().GetArtwork(), artLogo, projection.ArtWidthFull)
	for _, t := range md.GetAlternateTitles() {
		d.AltTitles = append(d.AltTitles, t.GetTitle())
	}
	if id := md.GetExternalIds()[idIMDb]; id != "" {
		d.Links = append(d.Links, views.Link{Label: "IMDb", Href: "https://www.imdb.com/title/" + id + "/", Provider: views.ProviderIMDb})
	}
}

// imageSetNote is the Images fact: the owner's pasted set when the item
// names any override (it wins wherever both are read), else the mediux
// provider's anchor set and how many more sets filled what it lacks, else
// none.
func imageSetNote(pasted bool, set *pb.ImageSetStatus) *views.ImageSetNote {
	if pasted {
		return &views.ImageSetNote{Label: "pasted set", Pasted: true}
	}
	if set == nil || set.GetNotFound() || set.GetSetId() == "" {
		return nil
	}
	label := "MediUX set"
	if set.GetTitle() != "" {
		label += " " + set.GetTitle()
	}
	if set.GetCreator() != "" {
		label += " by " + set.GetCreator()
	}
	switch more := len(set.GetSets()) - 1; {
	case more == 1:
		label += " and 1 more set"
	case more > 1:
		label += fmt.Sprintf(" and %d more sets", more)
	}
	return &views.ImageSetNote{Label: label, Href: imageSetHref(set)}
}

// imageSetHref is the set's page. A mediux set's is built from its id
// (metadata.MediUXSetURL; the ui links no provider client, test/guards' R6),
// never read from the item's own record of it: until 2026-11-04
// the agent recorded AURA's https://mediux.io/<kind>-set/<id>, which
// mediux.io no longer serves (a Cloudflare tunnel error; owner), and an
// item keeps that link until the stage next reconsiders it. Any other
// provider's link is the stored one.
func imageSetHref(set *pb.ImageSetStatus) string {
	if set.GetProvider() == "mediux" || set.GetProvider() == "" {
		return metadata.MediUXSetURL(set.GetSetId())
	}
	return set.GetUrl()
}

// runtimeLabel is Radarr's "1h 36m"; "" for no runtime.
func runtimeLabel(minutes int32) string {
	if minutes <= 0 {
		return ""
	}
	h, m := minutes/60, minutes%60
	switch {
	case h == 0:
		return fmt.Sprintf("%dm", m)
	case m == 0:
		return fmt.Sprintf("%dh", h)
	default:
		return fmt.Sprintf("%dh %dm", h, m)
	}
}

// languageName is the language's English name ("en" reads English); a
// code x/text does not know is shown as it is.
func languageName(code string) string {
	if code == "" {
		return ""
	}
	tag, err := language.Parse(code)
	if err != nil {
		return code
	}
	if name := display.English.Languages().Name(tag); name != "" {
		return name
	}
	return code
}

// neighbours are the items either side of item on its tab, in the tab's
// order, as page paths; "" at either end.
func neighbours(all []projection.LibraryItem, item projection.LibraryItem) (prev, next string) {
	tab := projection.ForTab(all, item.Tab)
	for i, it := range tab {
		if it.Ref != item.Ref || it.Kind != item.Kind {
			continue
		}
		if i > 0 {
			prev = views.DetailPath(tab[i-1])
		}
		if i+1 < len(tab) {
			next = views.DetailPath(tab[i+1])
		}
		return prev, next
	}
	return "", ""
}

// subtitleRows is the file's subtitles: their phase, and one row per
// language (loop spec §6.9). A file with no block yet has neither.
func subtitleRows(f *pb.MediaFile) (string, []views.SubtitleRow) {
	st := f.GetSubtitles()
	if st == nil {
		return "", nil
	}
	rows := make([]views.SubtitleRow, 0, len(st.GetItems()))
	for _, it := range st.GetItems() {
		r := views.SubtitleRow{LangKey: it.GetLangKey(), State: it.GetState(), Provider: it.GetProvider(), LastError: it.GetLastError()}
		if it.GetScoreOutOf() > 0 {
			r.Score = fmt.Sprintf("%d/%d", it.GetScore(), it.GetScoreOutOf())
		}
		if next, ok := at(it.GetNextSearchAt()); ok {
			r.NextSearch = next.Format("2006-01-02 15:04")
		}
		rows = append(rows, r)
	}
	return st.GetPhase(), rows
}

// audioLabelOf is Radarr's "DTS - 5.1": the codec and the channel layout,
// ffprobe's "stereo" and "mono" written as 2.0 and 1.0 and a layout's
// variant ("5.1(side)") dropped.
func audioLabelOf(codecName, layout string, channels int32) string {
	codec := strings.ToUpper(codecName)
	if i := strings.Index(layout, "("); i >= 0 {
		layout = layout[:i]
	}
	switch layout {
	case "stereo":
		layout = "2.0"
	case "mono":
		layout = "1.0"
	}
	if layout == "" {
		switch channels {
		case 0:
			return codec
		case 1:
			layout = "1.0"
		case 2:
			layout = "2.0"
		case 6:
			layout = "5.1"
		case 8:
			layout = "7.1"
		default:
			layout = fmt.Sprintf("%d ch", channels)
		}
	}
	if codec == "" {
		return layout
	}
	return codec + " - " + layout
}

// itemFolder is the RootFolder an item lives under and its folder
// relative to it, for "Refresh & Scan", as the data service works it out
// of the item and its root: false for a kind with no folder, an item with
// nothing on disk yet, or a path outside its RootFolder.
func (s *Server) itemFolder(ctx context.Context, kind mediakind.Kind, name string) (rootFolder, subpath string, ok bool) {
	if s.opts.Data == nil {
		return "", "", false
	}
	got, err := s.opts.Data.Items.GetItemFolder(ctx, &pb.GetItemFolderRequest{Kind: actions.MediaKind(string(kind)), Id: name})
	if err != nil {
		logging.FromContext(ctx).Error("read an item's folder", "kind", string(kind), "item", name, "err", err)
		return "", "", false
	}
	return got.GetRootFolder(), got.GetSubpath(), got.GetRootFolder() != "" && got.GetSubpath() != ""
}

// clock formats milliseconds as m:ss, or h:mm:ss from an hour.
func clock(ms int64) string {
	s := ms / 1000
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s%3600/60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// maxContainerFiles bounds what containerFiles reads for one page: up to
// this many files a container's rows are read in full; above it nothing
// is read -- the rollup's count says so before any call when it can, and
// the service answers none for an item over it -- and the page shows no
// Size fact, while its Delete dialog counts from the rollup where one is
// at hand (a series' episode file count and its seasons' sizes;
// deleteDialog). The owner's largest series (Pokemon, 1,457 episodes; One
// Piece) are over it, nearly every other container under.
const maxContainerFiles = 500

// containerFiles lists a container's files -- a series' episodes', an
// artist's albums', an author's books', a comic's issues' -- for its
// page's Delete dialog (the count and size the delete removes with the
// folder; 2026-11-10 design §9.6) and its Size fact, as rows relative to
// folder: one call of the data service, which reads the children through
// their parent's index and each file once. known is the files the
// container's rollup counts (an artist's a floor, its albums with a file),
// which skips the call outright when it is over maxContainerFiles. A kind
// that is no container, or no service, has none.
func (s *Server) containerFiles(ctx context.Context, item projection.LibraryItem, folder string, known int32) []views.FileRow {
	if s.opts.Data == nil || known > maxContainerFiles {
		return nil
	}
	got, err := s.opts.Data.Items.ListItemFiles(ctx, &pb.ListItemFilesRequest{
		Kind: actions.MediaKind(string(item.Kind)), Id: item.Ref.Name, Limit: maxContainerFiles,
	})
	if err != nil {
		logging.FromContext(ctx).Warn("list a container's files for its page", "kind", string(item.Kind), "item", item.Ref.Name, "err", err)
		return nil
	}
	rows := make([]views.FileRow, 0, len(got.GetFiles()))
	for _, f := range got.GetFiles() {
		row, _ := fileRowOf(folder, f)
		rows = append(rows, row)
	}
	return rows
}
