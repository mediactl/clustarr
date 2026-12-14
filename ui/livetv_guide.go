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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// The TV Guide (the direct-tuners and ui design §5.6): Dispatcharr's grid
// from the provider's guide rows, server-rendered six hours at a time. The
// canvas spans the guide's seven days from its first; window k is
// [From + k·6h, From + (k+1)·6h), and a programme belongs to the window it
// starts in, drawn whole across the window's edge. Every read is a page of
// the data service's guide (GetGuideWindow), per request.

// guide is one request's guide: the provider, whether it has a guide, and
// the rows the filters leave.
type guide struct {
	query    url.Values
	provider string
	key      views.ProviderKey
	built    bool
	filtered bool
	from     time.Time
	rows     []views.GuideChannel
	offs     []int             // rows' offsets in the guide's own order
	streams  map[string]string // number -> the tuner's stream URL
	page     views.GuidePage
}

// loadGuide reads the provider the query names (else the first) and its
// guide's start. withRows also lists the guide's channels the group and q
// filters leave (the page); withStreams reads the lineup's channels for the
// tuner's stream URLs (the programme dialog). A filter needs the lineup's
// groups and the channel rows both.
func (s *Server) loadGuide(ctx context.Context, q url.Values, withRows, withStreams bool) guide {
	in := s.liveTVInputs(ctx)
	g := guide{query: url.Values{}, provider: q.Get("provider"), streams: map[string]string{}}
	g.page.Q, g.page.Group = strings.TrimSpace(q.Get("q")), q.Get("group")
	g.filtered = g.page.Q != "" || g.page.Group != ""
	for _, p := range in.Providers {
		v := in.Namespace + "/" + p.GetId()
		g.page.Providers = append(g.page.Providers, views.ProviderOption{Value: v, Label: p.GetId()})
		if g.provider == "" {
			g.provider = v
		}
	}
	g.page.Provider = g.provider
	ns, name, _ := strings.Cut(g.provider, "/")
	g.key = views.ProviderKey{Namespace: ns, Name: name}
	for k, v := range map[string]string{"provider": g.provider, "group": g.page.Group, "q": g.page.Q} {
		if v != "" {
			g.query.Set(k, v)
		}
	}
	groups := map[string]string{}
	if withRows || withStreams || g.filtered {
		seen := map[string]bool{}
		for _, r := range views.ChannelRows(in) {
			if r.Namespace != ns || r.Provider != name || !r.Active {
				continue
			}
			groups[r.Number], g.streams[r.Number] = r.Group, r.StreamURL
			if r.Group != "" && !seen[r.Group] {
				seen[r.Group] = true
				g.page.Groups = append(g.page.Groups, r.Group)
			}
		}
	}
	src, ok := s.guideSources(ctx, name)[guideKind]
	if !ok {
		return g
	}
	g.built = true
	if g.from = src.GetFetchedAt().AsTime(); src.GetFetchedAt() == nil || g.from.IsZero() {
		g.from = s.now().UTC().Truncate(24 * time.Hour)
	}
	if !withRows && !g.filtered {
		return g
	}
	needle := strings.ToLower(g.page.Q)
	for i, c := range s.guideNumbers(ctx, name) {
		if g.page.Group != "" && groups[c.GetNumber()] != g.page.Group {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(c.GetName()), needle) && !strings.HasPrefix(c.GetNumber(), g.page.Q) {
			continue
		}
		g.rows, g.offs = append(g.rows, g.channel(c)), append(g.offs, i)
	}
	return g
}

// channel is a guide channel's head: its number, name and logo.
func (g guide) channel(c *pb.GuideNumber) views.GuideChannel {
	row := views.GuideChannel{Number: c.GetNumber(), Name: c.GetName()}
	if c.GetLogo() != "" {
		row.LogoPath = views.LogoPath(g.key, c.GetLogo())
	}
	return row
}

// programmeOf is a service programme as the guide's index drew it.
func programmeOf(p *pb.Programme) livetvstore.IndexProgramme {
	return livetvstore.IndexProgramme{
		Channel: p.GetChannel(), Start: p.GetStart().AsTime(), Stop: p.GetStop().AsTime(), Title: p.GetTitle(), SubTitle: p.GetSubTitle(),
		Desc: p.GetDesc(), Episode: p.GetEpisode(), Image: p.GetImage(), Poster: p.GetPoster(), Backdrop: p.GetBackdrop(), Still: p.GetStill(),
		PlexGUID: p.GetPlexGuid(), Categories: p.GetCategories(), Live: p.GetLive(), New: p.GetNew(),
	}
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

// bandRow is one channel of a band: its row on the canvas and its offset in
// the guide's own order.
type bandRow struct {
	row, off int
	number   string
}

// tile is tile (k, b): the programmes starting in window k on the
// channels of band b. A programme belongs to the window it starts in, so
// one that began earlier and airs on into window k is the tile before's;
// guide.js loads that tile with this one. Without a filter the band is one
// page of the service's guide; with one, the band's channels are scattered
// in the guide, so the pages spanning them are read and the band's
// programmes taken from those. The tile carries the band's heads either
// way. False for a band the guide has not.
func (g guide) tile(ctx context.Context, s *Server, k, b int) (views.GuideTile, bool) {
	start := g.from.Add(time.Duration(k) * views.GuideWindow)
	end := start.Add(views.GuideWindow)
	t := views.GuideTile{K: k, B: b}
	var band []bandRow
	var progs []*pb.Programme
	if !g.filtered {
		resp := s.guideWindow(ctx, g.key.Name, start, end, b*views.GuideBandRows, views.GuideBandRows)
		if resp == nil || b >= views.GuideBands(int(resp.GetTotal())) {
			return t, false
		}
		for j, c := range resp.GetChannels() {
			band = append(band, bandRow{row: b*views.GuideBandRows + j, off: b*views.GuideBandRows + j, number: c.GetNumber()})
			t.Heads = append(t.Heads, g.channel(c))
		}
		progs = resp.GetProgrammes()
	} else {
		lo, hi := b*views.GuideBandRows, min((b+1)*views.GuideBandRows, len(g.rows))
		if lo >= hi {
			return t, false
		}
		for i := lo; i < hi; i++ {
			band = append(band, bandRow{row: i, off: g.offs[i], number: g.rows[i].Number})
		}
		t.Heads = g.rows[lo:hi]
		first, last := g.offs[lo], g.offs[hi-1]
		for off := first; off <= last; off += maxGuideCall {
			resp := s.guideWindow(ctx, g.key.Name, start, end, off, min(maxGuideCall, last-off+1))
			if resp == nil {
				break
			}
			progs = append(progs, resp.GetProgrammes()...)
		}
	}
	byChannel := map[string][]*pb.Programme{}
	for _, p := range progs {
		byChannel[p.GetChannel()] = append(byChannel[p.GetChannel()], p)
	}
	for _, c := range band {
		for _, pp := range byChannel[c.number] {
			p := programmeOf(pp)
			at := p.Start
			if at.Before(g.from) {
				at = g.from
			}
			if g.windowOf(at) != k || !p.Stop.After(at) {
				continue
			}
			t.Blocks = append(t.Blocks, views.GuideBlock{
				IndexProgramme: p, Row: c.row, Start: at,
				Left:  views.GuideMinutePx * at.Sub(start).Minutes(),
				Width: max(views.GuideMinutePx*p.Stop.Sub(at).Minutes()-2, 1),
				// The provider is the canvas's (hx-vals); an RFC 3339 time
				// needs no escaping in a query.
				URL: "/livetv/guide/programme?channel=" + url.QueryEscape(c.number) + "&off=" + strconv.Itoa(c.off) +
					"&start=" + p.Start.UTC().Format(time.RFC3339),
			})
		}
	}
	return t, true
}

// handleLiveTVGuide renders the TV Guide: every window's time header, the
// first bands' heads and tile placeholders (a slot and a strip for every
// band below), and drawn with the page the first band's tile of the window
// holding now - 30 min. What began before that window and airs into it --
// a game from 17:00 at 19:10 -- is the window before's, which is off
// screen to the left: the tile carries those programmes alone, not the
// whole tile before (R3-content-B2, 2026-12-13: the two tiles were 196 KB
// of a 1.1 MB page). guide.js fetches every other tile as it nears the
// screen, and a band's heads with its first.
func (s *Server) handleLiveTVGuide(w http.ResponseWriter, r *http.Request) {
	g := s.loadGuide(r.Context(), r.URL.Query(), true, true)
	p := g.page
	if g.built {
		p.Built, p.From, p.Rows = true, g.from, g.rows
		p.TileQuery = g.query.Encode()
		for k := range views.GuideWindows {
			p.Headers = append(p.Headers, g.header(k))
		}
		if len(g.rows) > 0 {
			k := min(max(g.windowOf(s.now().Add(-30*time.Minute)), 0), views.GuideWindows-1)
			if t, ok := g.tile(r.Context(), s, k, 0); ok {
				t.Carry = g.carry(r.Context(), s, k)
				p.Tiles = append(p.Tiles, t)
			}
		}
	}
	preloadable(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.LiveTVGuide(p).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the TV Guide", "err", err)
	}
}

// carry is what the first band's window k-1 holds that still airs at
// window k's start, placed from window k's (a negative left).
func (g guide) carry(ctx context.Context, s *Server, k int) []views.GuideBlock {
	if k == 0 {
		return nil
	}
	prev, ok := g.tile(ctx, s, k-1, 0)
	if !ok {
		return nil
	}
	edge := g.from.Add(time.Duration(k) * views.GuideWindow)
	var out []views.GuideBlock
	for _, b := range prev.Blocks {
		if b.Stop.After(edge) {
			b.Left -= views.GuideMinutePx * views.GuideWindow.Minutes()
			out = append(out, b)
		}
	}
	return out
}

// handleLiveTVGuideTile renders tile (k, b)'s programmes, the body of its
// placeholder: nothing for a tile outside the guide. With heads=1 the
// band's heads lead it, for guide.js to move into the band's slot.
func (s *Server) handleLiveTVGuideTile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	k, errK := strconv.Atoi(q.Get("k"))
	b, errB := strconv.Atoi(q.Get("b"))
	if errK != nil || errB != nil {
		http.Error(w, "k and b are a window and a band", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	g := s.loadGuide(r.Context(), q, false, false)
	if !g.built || k < 0 || k >= views.GuideWindows || b < 0 {
		return
	}
	t, ok := g.tile(r.Context(), s, k, b)
	if !ok {
		return
	}
	if q.Get("heads") == "1" {
		if err := views.GuideBandHeads(b, t.Heads).Render(r.Context(), w); err != nil {
			logging.FromContext(r.Context()).Error("render a TV Guide band's heads", "err", err)
			return
		}
	}
	if err := views.GuideTileView(t).Render(r.Context(), w); err != nil {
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
// Plex page when the guide names its Plex identity. The programme's URL
// carries its channel's offset in the guide, which is read with a window
// of the instant it starts; a URL whose offset is not that channel's finds
// the channel's offset first.
func (s *Server) handleLiveTVProgramme(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	g := s.loadGuide(r.Context(), q, false, true)
	start, err := time.Parse(time.RFC3339, q.Get("start"))
	if !g.built || err != nil {
		notFound(w, r)
		return
	}
	channel := q.Get("channel")
	off, _ := strconv.Atoi(q.Get("off"))
	at := func(off int) *pb.GetGuideWindowResponse {
		resp := s.guideWindow(r.Context(), g.key.Name, start, start.Add(time.Second), max(off, 0), 1)
		if resp == nil || len(resp.GetChannels()) != 1 || resp.GetChannels()[0].GetNumber() != channel {
			return nil
		}
		return resp
	}
	resp := at(off)
	if resp == nil {
		i := slices.IndexFunc(s.guideNumbers(r.Context(), g.key.Name), func(c *pb.GuideNumber) bool { return c.GetNumber() == channel })
		if i >= 0 {
			resp = at(i)
		}
	}
	if resp == nil {
		notFound(w, r)
		return
	}
	for _, pp := range resp.GetProgrammes() {
		p := programmeOf(pp)
		if p.Channel != channel || !p.Start.Equal(start) {
			continue
		}
		d := views.ProgrammeDialog{
			IndexProgramme: p, Channel: channel, ChannelName: resp.GetChannels()[0].GetName(), StreamURL: g.streams[channel],
			Image: s.firstSearchArt(p.Still, p.Poster, p.Image), Backdrop: s.searchArt.URL(p.Backdrop), PlexURL: plexItemURL(p.PlexGUID),
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := views.ProgrammeDialogView(d).Render(r.Context(), w); err != nil {
			logging.FromContext(r.Context()).Error("render a programme", "err", err)
		}
		return
	}
	notFound(w, r)
}
