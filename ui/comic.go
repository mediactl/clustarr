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
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// comicVolumeNumber is the one season a Comic has, its volume: the
// spec.season the volume Searches name and the season of status.volumeSearch
// the badge reads (actions.VolumeNumber, which restates
// catalogv1alpha1.VolumeSearchSeason; the issue page reads it too).
const comicVolumeNumber = actions.VolumeNumber

// A comic's page (2026-11-10 design §9.4; plan W4b.3) is the series page
// for a volume: the hero on the cover with the publisher, years, volume
// number, issue count, publication status, kind, age rating, genres and
// logos, the action bar with "Search Volume", and Mylar's issues table,
// read at request time through Options.Reader as the series page's seasons
// are. Nothing here writes but the volume search, which goes through
// ui/actions as every action does.

// handleComicPage serves GET /library/{namespace}/comic/{name}: the comic's
// page, which beats the shared item route by its literal segment. A comic
// the library does not list is not found, unless Add New just created
// it, when the page says so and reloads.
func (s *Server) handleComicPage(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	item, nb, ok := s.libraryItemAround(r.Context(), ns, string(mediakind.Comic), name)
	if !ok {
		s.notFoundUnlessJustAdded(w, r, ns, string(mediakind.Comic), name)
		return
	}
	v, err := s.comicPage(r.Context(), item, nb)
	if err != nil {
		logging.FromContext(r.Context()).Error("list issues for comic page", "comic", item.Ref.String(), "err", err)
		http.Error(w, "could not list issues", http.StatusInternalServerError)
		return
	}
	preloadable(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.ComicPage(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render comic page", "err", err)
	}
}

// comicPage builds a comic's page: the shared detail (the folder, the
// neighbours on the Comics tab, the Edit dialog's profiles), the Comic's
// metadata and rollup, its issues in number order and its volume search's
// badge. With no reader (no cluster) it renders the item it was given
// alone.
func (s *Server) comicPage(ctx context.Context, item cards.LibraryItem, nb around) (views.ComicView, error) {
	v := views.ComicView{Detail: s.itemDetail(ctx, item, nb)}
	co, ok := s.getComic(ctx, item.Ref.Name)
	if !ok {
		return v, nil
	}
	fillComic(&v, co)
	issues, err := s.issueRows(ctx, item.Ref.Namespace, item.Ref.Name)
	if err != nil {
		return v, err
	}
	v.Issues = issues
	v.Volume = comicVolumeBadge(co.GetState().GetVolumeSearch(), time.Now())
	return v, nil
}

// fillComic reads the Comic into the view: the detail's path, overview,
// genres, language, background, alternative titles and provider links, and
// the comic's own facts.
func fillComic(v *views.ComicView, co *pb.Comic) {
	st := co.GetState()
	v.Path = st.GetPath()
	v.Kind = lower(co.GetKind())
	v.IssueFiles = st.GetIssueFileCount()
	if pull, ok := at(st.GetNextPullDate()); ok {
		v.NextPull = pull.Format(time.DateOnly)
	}
	v.Backdrop, _ = artAt(mediakind.Comic, co.GetUid(), st.GetArtwork(), artFanart, cards.ArtWidthFull)
	v.Links = comicLinks(co)
	md := co.GetMetadata()
	if md == nil {
		return
	}
	v.Overview, v.Genres, v.Language, v.AltTitles = providerText(md.GetOverview()), md.GetGenres(), languageName(md.GetOriginalLanguage()), md.GetAlternateTitles()
	v.Publisher, v.StartYear, v.EndYear = md.GetPublisher(), md.GetYear(), md.GetEndYear()
	v.VolumeNumber, v.IssueCount = md.GetVolumeNumber(), md.GetIssueCount()
	v.Manga, v.RunStatus, v.AgeRating = camel(md.GetManga()), md.GetStatus(), md.GetAgeRating()
}

// getComic reads a comic from the data service; false when it is not
// there, the service is away or none is configured.
func (s *Server) getComic(ctx context.Context, name string) (*pb.Comic, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	got, err := s.opts.Data.Comics.GetComic(ctx, &pb.GetComicRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read a comic for its page", "comic", name, "err", err)
		}
		return nil, false
	}
	return got, true
}

// comicLinks are the comic's provider pages, each with its logo (design
// §9.4: ComicVine, Metron, MangaDex, AniList, MAL "as the externalIDs/links
// allow"): its source's page -- the ComicVine volume or the MangaDex title
// -- then Metron's series page, which its site addresses by a slug the ids
// do not carry, so it is the metadata's links entry of type "metron" (the
// metron client records it for a Metron-sourced comic, and the gateway's
// page ask for a ComicVine-sourced one by the id its crosswalk added; a
// Metron id alone makes no link here), then the ids the metadata's
// externalIDs carry for the other providers.
func comicLinks(co *pb.Comic) []views.Link {
	ids := map[string]string{}
	var metron string
	for k, v := range co.GetMetadata().GetExternalIds() {
		ids[k] = v
	}
	for _, l := range co.GetMetadata().GetLinks() {
		if l.GetType() == views.ProviderMetron && l.GetUrl() != "" {
			metron = l.GetUrl()
		}
	}
	if co.GetSourceId() != "" {
		if _, ok := ids[co.GetSource()]; !ok {
			ids[co.GetSource()] = co.GetSourceId()
		}
	}
	var links []views.Link
	if id := ids["comicvine"]; id != "" {
		links = append(links, views.Link{Label: "ComicVine", Href: "https://comicvine.gamespot.com/volume/" + comicVineGUID("4050", id) + "/", Provider: views.ProviderComicVine})
	}
	if metron != "" {
		links = append(links, views.Link{Label: "Metron", Href: metron, Provider: views.ProviderMetron})
	}
	if id := ids["mangadex"]; id != "" {
		links = append(links, views.Link{Label: "MangaDex", Href: "https://mangadex.org/title/" + id, Provider: views.ProviderMangaDex})
	}
	if id := ids["anilist"]; id != "" {
		links = append(links, views.Link{Label: "AniList", Href: "https://anilist.co/manga/" + id, Provider: views.ProviderAniList})
	}
	if id := ids["mal"]; id != "" {
		links = append(links, views.Link{Label: "MyAnimeList", Href: "https://myanimelist.net/manga/" + id, Provider: views.ProviderMAL})
	}
	return links
}

// comicVineGUID is a ComicVine resource id in the site's guid form,
// "<resource type>-<number>" (4050 a volume, 4000 an issue): a bare number
// takes the prefix, a guid is kept as it is.
func comicVineGUID(resourceType, id string) string {
	if strings.Contains(id, "-") {
		return id
	}
	return resourceType + "-" + id
}

// handleComicVolumeSearch serves POST
// /library/{namespace}/comic/{name}/volume/search, the comic page's two
// volume searches (2026-11-10 design §9.4, D10): "Search Volume" --
// actions.SearchVolume, a Search naming the Comic with spec.season its
// volume and grabBest, which the Comic key's volume planner serves as one
// pack search of every missing issue (mirrored in status.volumeSearch, the
// badge) -- answering in place for htmx and redirecting a form post; and,
// with the form's "interactive" field, the interactive volume search --
// actions.InteractiveVolumeSearch, the same Search without grabBest --
// whose ranked results open in the volume's modal (#issue-modal, the comic
// page's) and are polled through the shared /searches routes, every result
// listed (a volume release is no season pack). The one route carries both,
// since the comic's routes are the plan's (routes_comics.go).
func (s *Server) handleComicVolumeSearch(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	item, nb, ok := s.libraryItemAround(r.Context(), ns, string(mediakind.Comic), name)
	if !ok {
		notFound(w, r)
		return
	}
	if r.FormValue("interactive") != "true" {
		err := s.opts.Actions.SearchVolume(r.Context(), name)
		s.finishActionWith(w, r, err, "Searching the volume")
		return
	}
	search, aerr := s.opts.Actions.InteractiveVolumeSearch(r.Context(), name)
	if !isHTMX(r) {
		if aerr != nil {
			s.finishAction(w, r, aerr)
			return
		}
		http.Redirect(w, r, searchPanelURL(ns, search)+"?filter=all", http.StatusSeeOther)
		return
	}
	var p views.SearchPanel
	if aerr != nil {
		p = views.SearchPanel{Phase: searchFailed, Failed: "the search was not started", Error: failureOf(r, aerr), Season: true}
	} else {
		p = searchPanel(ns, search, time.Now())
	}
	p = withFilter(p, "all")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if rerr := views.VolumeSearchModal(s.itemDetail(r.Context(), item, nb), p).Render(r.Context(), w); rerr != nil {
		logging.FromContext(r.Context()).Error("render volume search modal", "err", rerr)
	}
}

// comicVolumeBadge is the issues card's volume search badge, read from
// status.volumeSearch as the series page reads a season's from
// status.seasonSearch: Queued, Searching, or "Searched: N approved". A state
// serving a person's planned volume Search (the state names it) says so in
// the tooltip; the automatic volume search names none.
func comicVolumeBadge(st *pb.SeasonSearchState, now time.Time) views.SeasonSearchBadge {
	if st == nil {
		return views.SeasonSearchBadge{}
	}
	in := ""
	if st.GetRequest().GetUid() != "" {
		in = fmt.Sprintf(" (the search %s)", st.GetRequest().GetName())
	}
	for _, se := range st.GetSeasons() {
		if se.GetNumber() != comicVolumeNumber {
			continue
		}
		switch se.GetPhase() {
		case seasonSearchQueued:
			return views.SeasonSearchBadge{Phase: se.GetPhase(), Label: "Queued", Title: "The volume waits its turn to be searched" + in}
		case seasonSearchSearching:
			return views.SeasonSearchBadge{Phase: se.GetPhase(), Label: "Searching", Title: "The volume is being searched for a pack" + in}
		case seasonSearchAnswered:
			b := views.SeasonSearchBadge{Phase: se.GetPhase(), Label: views.SearchedLabel(se.GetApproved()), Approved: se.GetApproved()}
			if answered, ok := at(se.GetAnsweredAt()); ok {
				b.Title = fmt.Sprintf("%d releases, %d approved, %s ago%s", se.GetCandidates(), se.GetApproved(), ageLabel(now.Sub(answered)), in)
			}
			return b
		}
	}
	return views.SeasonSearchBadge{}
}
