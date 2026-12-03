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
	"path/filepath"
	"time"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// An issue's page (2026-11-10 design §9.4; plan W4b.3) is filled as the
// episode page is, from what the cluster already holds: the Issue, its
// Comic's library card and metadata, and its MediaFile. Nothing here
// fetches from a provider -- the cover is the provider's URL through
// /art/search, signed as episode stills are -- and nothing here writes.

// handleIssuePage serves GET /library/{namespace}/issue/{name}, the page an
// issue's title opens (and preloads).
func (s *Server) handleIssuePage(w http.ResponseWriter, r *http.Request) {
	s.renderIssuePage(w, r, true)
}

// renderIssuePage answers the issue's page, preloadable when the route is
// one a link preloads; not found when the issue, its comic's card or the
// reader is missing.
func (s *Server) renderIssuePage(w http.ResponseWriter, r *http.Request, preload bool) {
	v, ok := s.issuePage(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if !ok {
		notFound(w, r)
		return
	}
	if preload {
		preloadable(w)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.IssuePage(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render issue page", "err", err)
	}
}

// issuePage builds an issue's page: its own title, number, dates, overview,
// cover, credits, status and file, its comic's poster, background, quality
// profile, publisher, language, genres and provider links, and the issues
// either side of it.
func (s *Server) issuePage(ctx context.Context, ns, name string) (views.IssueView, bool) {
	iss, ok := s.getIssue(ctx, name)
	if !ok {
		return views.IssueView{}, false
	}
	item, ok := findLibraryItem(s.opts.Library(ctx), ns, string(mediakind.Comic), iss.GetComic())
	if !ok {
		return views.IssueView{}, false
	}
	v := views.IssueView{
		Detail:       views.Detail{Item: item, ShowFiles: true},
		Row:          issueRow(ns, iss, time.Now()),
		CutoffReason: iss.GetState().GetCutoffReason(),
		Credits:      issueCredits(iss.GetCredits()),
		Cover:        s.searchArt.URL(iss.GetCoverUrl()),
	}
	folder := ""
	co, _ := s.getComic(ctx, item.Ref.Name)
	if co != nil {
		folder = co.GetState().GetPath()
		v.Path = folder
		v.Backdrop, _ = artAt(mediakind.Comic, co.GetUid(), co.GetState().GetArtwork(), artFanart, projection.ArtWidthFull)
		v.ComicLinks = captionedLinks(comicLinks(co), "comic")
		if md := co.GetMetadata(); md != nil {
			v.Publisher, v.Genres, v.Language = md.GetPublisher(), md.GetGenres(), languageName(md.GetOriginalLanguage())
		}
	}
	v.Overview, v.Links = iss.GetOverview(), issueLinks(iss, co)
	if f := issueFile(iss); f != nil {
		row, extras := fileRowOf(folder, f)
		v.Files, v.Extras = []views.FileRow{row}, extras
		v.Path = filepath.Dir(f.GetPath())
	}
	v.Prev, v.Next = s.issueNeighbours(ctx, ns, iss)
	return v, true
}

// issueLinks are the issue's own provider pages: its ComicVine issue page
// (status.sourceIDs' comicvine id, else the source id of a ComicVine comic)
// and its MangaDex chapter.
func issueLinks(iss *pb.Issue, co *pb.Comic) []views.Link {
	var links []views.Link
	cv := iss.GetSourceIds()["comicvine"]
	if cv == "" && co.GetSource() == "comicvine" {
		cv = iss.GetSourceId()
	}
	if cv != "" {
		links = append(links, views.Link{Label: "ComicVine", Href: "https://comicvine.gamespot.com/issue/" + comicVineGUID("4000", cv) + "/", Provider: views.ProviderComicVine})
	}
	md := iss.GetSourceIds()["mangadex"]
	if md == "" && co.GetSource() == "mangadex" {
		md = iss.GetSourceId()
	}
	if md != "" {
		links = append(links, views.Link{Label: "MangaDex", Href: "https://mangadex.org/chapter/" + md, Provider: views.ProviderMangaDex})
	}
	return links
}

// captionedLinks are a parent's provider pages as a child's page names
// them, "ComicVine (comic)", so a link's title says whose page it opens,
// as the episode page's "TVDB (series)" does.
func captionedLinks(parent []views.Link, caption string) []views.Link {
	links := make([]views.Link, 0, len(parent))
	for _, l := range parent {
		links = append(links, views.Link{Label: l.Label + " (" + caption + ")", Href: l.Href, Provider: l.Provider})
	}
	return links
}

// issueNeighbours are the pages of the issues either side of iss in its
// comic, in the number order the comic's page lists them.
func (s *Server) issueNeighbours(ctx context.Context, ns string, iss *pb.Issue) (prev, next string) {
	issues, err := s.listIssues(ctx, iss.GetComic())
	if err != nil {
		logging.FromContext(ctx).Error("list issues for an issue's neighbours", "err", err)
		return "", ""
	}
	sortIssues(issues)
	url := func(i *pb.Issue) string { return views.IssueRow{Namespace: ns, Name: i.GetId()}.URL() }
	for i := range issues {
		if issues[i].GetId() != iss.GetId() {
			continue
		}
		if i > 0 {
			prev = url(issues[i-1])
		}
		if i+1 < len(issues) {
			next = url(issues[i+1])
		}
		break
	}
	return prev, next
}
