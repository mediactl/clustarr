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

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// The TV Guide (the direct-tuners and ui design §5.6): Dispatcharr's grid
// from the tuner's guide index, server-rendered six hours at a time. The
// canvas spans the index's seven days from its first; window k is
// [From + k·6h, From + (k+1)·6h), and a programme belongs to the window it
// starts in, drawn whole across the window's edge.

// guide is one request's guide: the provider, its index and the rows the
// filters leave.
type guide struct {
	query    url.Values
	provider string
	key      types.NamespacedName
	view     *guideView
	from     time.Time
	rows     []views.GuideChannel
	streams  map[string]string // number -> the tuner's stream URL
	page     views.GuidePage
}

// loadGuide reads the provider the query names (else the first), its
// guide index, and the channel rows the group and q filters leave.
func (s *Server) loadGuide(ctx context.Context, q url.Values) guide {
	in := s.liveTVInputs(ctx)
	g := guide{query: url.Values{}, provider: q.Get("provider"), streams: map[string]string{}}
	g.page.Q, g.page.Group = strings.TrimSpace(q.Get("q")), q.Get("group")
	for _, p := range in.Providers {
		v := p.Namespace + "/" + p.Name
		g.page.Providers = append(g.page.Providers, views.ProviderOption{Value: v, Label: p.Name})
		if g.provider == "" {
			g.provider = v
		}
	}
	g.page.Provider = g.provider
	ns, name, _ := strings.Cut(g.provider, "/")
	g.key = types.NamespacedName{Namespace: ns, Name: name}
	for k, v := range map[string]string{"provider": g.provider, "group": g.page.Group, "q": g.page.Q} {
		if v != "" {
			g.query.Set(k, v)
		}
	}
	groups, seen := map[string]string{}, map[string]bool{}
	for _, r := range projection.LiveTVChannels(in) {
		if r.Namespace != ns || r.Provider != name || !r.Active {
			continue
		}
		groups[r.Number], g.streams[r.Number] = r.Group, r.StreamURL
		if r.Group != "" && !seen[r.Group] {
			seen[r.Group] = true
			g.page.Groups = append(g.page.Groups, r.Group)
		}
	}
	v, ok := s.liveTV.GuideIndex(ctx, g.key)
	if !ok {
		return g
	}
	g.view, g.from = v, v.Index.From
	if g.from.IsZero() {
		g.from = s.now().UTC().Truncate(24 * time.Hour)
	}
	needle := strings.ToLower(g.page.Q)
	for _, c := range v.Index.Channels {
		if g.page.Group != "" && groups[c.Number] != g.page.Group {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(c.Name), needle) && !strings.HasPrefix(c.Number, g.page.Q) {
			continue
		}
		row := views.GuideChannel{Number: c.Number, Name: c.Name}
		if c.Logo != "" {
			row.LogoPath = projection.LogoPath(g.key, c.Logo)
		}
		g.rows = append(g.rows, row)
	}
	return g
}

// windowOf is the window a time falls in, -1 before the guide.
func (g guide) windowOf(t time.Time) int {
	if t.Before(g.from) {
		return -1
	}
	return int(t.Sub(g.from) / views.GuideWindow)
}

// header is window k's time header: its hours.
func (g guide) header(k int) views.GuideHeader {
	start := g.from.Add(time.Duration(k) * views.GuideWindow)
	h := views.GuideHeader{K: k}
	for i := range int(views.GuideWindow / time.Hour) {
		h.Hours = append(h.Hours, start.Add(time.Duration(i)*time.Hour))
	}
	return h
}

// tile is tile (k, b): the programmes starting in window k on the
// channels of band b. A programme belongs to the window it starts in, so
// one that began earlier and airs on into window k is the tile before's;
// guide.js loads that tile with this one.
func (g guide) tile(k, b int) views.GuideTile {
	start := g.from.Add(time.Duration(k) * views.GuideWindow)
	t := views.GuideTile{K: k, B: b}
	last := min((b+1)*views.GuideBandRows, len(g.rows))
	for i := b * views.GuideBandRows; i < last; i++ {
		c := g.rows[i]
		for _, p := range g.view.ByChannel[c.Number] {
			at := p.Start
			if at.Before(g.from) {
				at = g.from
			}
			if g.windowOf(at) != k || !p.Stop.After(at) {
				continue
			}
			t.Blocks = append(t.Blocks, views.GuideBlock{
				IndexProgramme: p, Row: i, Start: at,
				Left:  views.GuideMinutePx * at.Sub(start).Minutes(),
				Width: max(views.GuideMinutePx*p.Stop.Sub(at).Minutes()-2, 1),
				URL: "/livetv/guide/programme?" + url.Values{
					"provider": {g.provider}, "channel": {c.Number},
					"start": {p.Start.UTC().Format(time.RFC3339)},
				}.Encode(),
			})
		}
	}
	return t
}

// handleLiveTVGuide renders the TV Guide: every window's time header, a
// placeholder for every tile, and drawn with the page the first band's
// tiles of the window holding now - 30 min and the one before it (what
// began before the window's start and airs now -- a game from 17:00 at
// 19:10 -- is the window before's). guide.js fetches every other tile as
// it nears the screen.
func (s *Server) handleLiveTVGuide(w http.ResponseWriter, r *http.Request) {
	g := s.loadGuide(r.Context(), r.URL.Query())
	p := g.page
	if g.view != nil {
		p.Built, p.From, p.Rows = true, g.from, g.rows
		p.TileQuery = g.query.Encode()
		for k := range views.GuideWindows {
			p.Headers = append(p.Headers, g.header(k))
		}
		if len(g.rows) > 0 {
			k := min(max(g.windowOf(s.now().Add(-30*time.Minute)), 0), views.GuideWindows-1)
			for i := max(k-1, 0); i <= k; i++ {
				p.Tiles = append(p.Tiles, g.tile(i, 0))
			}
		}
	}
	preloadable(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.LiveTVGuide(p).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the TV Guide", "err", err)
	}
}

// handleLiveTVGuideTile renders tile (k, b)'s programmes, the body of its
// placeholder: nothing for a tile outside the guide.
func (s *Server) handleLiveTVGuideTile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	k, errK := strconv.Atoi(q.Get("k"))
	b, errB := strconv.Atoi(q.Get("b"))
	if errK != nil || errB != nil {
		http.Error(w, "k and b are a window and a band", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	g := s.loadGuide(r.Context(), q)
	if g.view == nil || k < 0 || k >= views.GuideWindows || b < 0 || b >= views.GuideBands(len(g.rows)) {
		return
	}
	if err := views.GuideTileView(g.tile(k, b)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render a TV Guide tile", "err", err)
	}
}

// firstSearchArt is the first of srcs /art/search fetches, as its signed
// path; "" when it fetches none.
func (s *Server) firstSearchArt(srcs ...string) string {
	for _, src := range srcs {
		if u := s.searchArt.URL(src); u != "" {
			return u
		}
	}
	return ""
}

// plexItemURL is the Plex Web page of the item a programme's Plex GUID
// names (plex://episode/<id>, the custom-guides design §5.7): its id, the
// GUID's last path segment, under Plex's EPG provider; "" without one.
func plexItemURL(guid string) string {
	id := guid[strings.LastIndex(guid, "/")+1:]
	if guid == "" || id == "" {
		return ""
	}
	return "https://app.plex.tv/desktop/#!/provider/tv.plex.provider.epg/details?key=/library/metadata/" + url.PathEscape(id)
}

// handleLiveTVProgramme renders a programme's details dialog: its still,
// else its poster, else its icon, its backdrop behind it, and a link to its
// Plex page when the guide names its Plex identity.
func (s *Server) handleLiveTVProgramme(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	g := s.loadGuide(r.Context(), q)
	start, err := time.Parse(time.RFC3339, q.Get("start"))
	if g.view == nil || err != nil {
		notFound(w, r)
		return
	}
	channel := q.Get("channel")
	for _, p := range g.view.ByChannel[channel] {
		if !p.Start.Equal(start) {
			continue
		}
		d := views.ProgrammeDialog{
			IndexProgramme: p, Channel: channel, StreamURL: g.streams[channel],
			Image: s.firstSearchArt(p.Still, p.Poster, p.Image), Backdrop: s.searchArt.URL(p.Backdrop), PlexURL: plexItemURL(p.PlexGUID),
		}
		for _, c := range g.view.Index.Channels {
			if c.Number == channel {
				d.ChannelName = c.Name
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := views.ProgrammeDialogView(d).Render(r.Context(), w); err != nil {
			logging.FromContext(r.Context()).Error("render a programme", "err", err)
		}
		return
	}
	notFound(w, r)
}
