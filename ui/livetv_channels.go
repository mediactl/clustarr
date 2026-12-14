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
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/iptv/lineup"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/m3u"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
	"github.com/mediactl/clustarr/pkg/names"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// The Channels page (the direct-tuners and ui design §5.4): the lineup's
// channels, edited in place and in bulk, with the provider's playlist
// beside them. Every write is ui/actions'.

// playlistPageSize is the playlist pane's page.
const playlistPageSize = 50

// channelsPageSize is how many of the Channels table's rows an answer
// carries (R3-content-B2, 2026-12-13): the page's first answer and every
// /livetv/channels/table?offset=N after it. The whole table was 8.3 MB and
// 40,000 elements, past what htmx's history snapshot can store, and held
// the page four seconds as it landed.
const channelsPageSize = 100

// epgChoicesMax bounds the EPG picker's guide channels.
const epgChoicesMax = 20

// parseChannelFilter reads the Channels table's filters from q.
func parseChannelFilter(q url.Values) views.ChannelFilter {
	f := views.ChannelFilter{
		Q: strings.TrimSpace(q.Get("q")), Provider: q.Get("provider"), Group: q.Get("group"),
		NoGuide: q.Get("noguide") == "1", NoLogo: q.Get("nologo") == "1", OffPlex: q.Get("offplex") == "1",
	}
	switch s := q.Get("state"); s {
	case "active", "inactive":
		f.State = s
	}
	return f
}

// channelCounts are rows' totals before any filter: the subtitle's.
func channelCounts(rows []views.ChannelRow) views.ChannelCounts {
	c := views.ChannelCounts{Total: len(rows)}
	for _, r := range rows {
		if r.Active {
			c.Active++
		}
	}
	return c
}

// filterChannels is rows narrowed by f: q over the name and the number's
// prefix; "no guide" a channel on no guide or a dummy; "no logo" one with
// none.
func filterChannels(rows []views.ChannelRow, f views.ChannelFilter) []views.ChannelRow {
	q := strings.ToLower(f.Q)
	var out []views.ChannelRow
	for _, r := range rows {
		switch {
		case q != "" && !strings.Contains(strings.ToLower(r.DisplayName), q) && !strings.HasPrefix(r.Number, f.Q):
		case f.Provider != "" && r.Namespace+"/"+r.Provider != f.Provider:
		case f.Group != "" && r.Group != f.Group:
		case f.State == "active" && !r.Active, f.State == "inactive" && r.Active:
		case f.NoGuide && r.Guide != "" && !strings.HasPrefix(r.Guide, "dummy/"):
		case f.NoLogo && r.Logo != "":
		case f.OffPlex && (!r.PlexGuide || !r.Active || r.OnPlex()):
		default:
			out = append(out, r)
		}
	}
	return out
}

// lineupPlanOf is provider p's lineup plan as the lineup controller stored
// it, while p's spec.lineup stands; nil without one.
func (s *Server) lineupPlanOf(ctx context.Context, p *pb.IptvProvider) *livetvstore.LineupPlan {
	if p.GetLineup() == nil {
		return nil
	}
	lp, ok := s.lineupPlan(ctx, s.liveTVKey(p.GetId()))
	if !ok {
		return nil
	}
	return lp
}

// channelRows is every channel's row (views.ChannelRows) with what
// only the stored lineup plan says: why a channel is left out, and, while
// the provider's status names no category (a dry run), the plan's
// categories as the override's choices.
func (s *Server) channelRows(ctx context.Context, in views.LiveTVInputs) []views.ChannelRow {
	rows := views.ChannelRows(in)
	type planned struct {
		dropped    map[string]string
		categories []string
	}
	plans := map[string]*planned{}
	for _, p := range in.Providers {
		lp := s.lineupPlanOf(ctx, p)
		if lp == nil {
			continue
		}
		pl := &planned{dropped: make(map[string]string, len(lp.Dropped))}
		for _, d := range lp.Dropped {
			pl.dropped[d.Key] = d.Reason
		}
		for _, c := range lp.Categories {
			pl.categories = append(pl.categories, c.Name)
		}
		plans[p.GetId()] = pl
	}
	for i := range rows {
		pl := plans[rows[i].Provider]
		if pl == nil || !rows[i].InLineup() {
			continue
		}
		rows[i].Dropped = pl.dropped[rows[i].Key]
		if len(rows[i].Categories) == 0 {
			rows[i].Categories = pl.categories
		}
	}
	return rows
}

// dryRunReasons are the drop reasons in the order the dry-run banner
// counts them.
var dryRunReasons = []string{lineup.ReasonExcluded, lineup.ReasonDuplicate, lineup.ReasonUnmatched, lineup.ReasonOff, lineup.ReasonTooMany}

// dryRunBanner is provider p's dry run (spec.lineup's categories, not
// enabled) from its stored plan; false for a provider in no dry run.
func (s *Server) dryRunBanner(ctx context.Context, p *pb.IptvProvider) (views.DryRunBanner, bool) {
	l := p.GetLineup()
	if l == nil || l.GetEnabled() || len(l.GetCategories()) == 0 {
		return views.DryRunBanner{}, false
	}
	b := views.DryRunBanner{Provider: s.opts.Namespace + "/" + p.GetId(), Name: p.GetId()}
	lp := s.lineupPlanOf(ctx, p)
	if lp == nil {
		return b, true
	}
	b.Planned, b.Error = true, lp.Error
	if !lp.PlannedAt.IsZero() {
		at := lp.PlannedAt.UTC()
		b.PlannedAt = &at
	}
	for _, c := range lp.Categories {
		b.Categories = append(b.Categories, views.DryRunCategory{Name: c.Name, Channels: c.Channels, TooMany: c.TooMany})
	}
	counts := map[string]int{}
	for _, d := range lp.Dropped {
		counts[d.Reason]++
	}
	for _, r := range dryRunReasons {
		if counts[r] > 0 {
			b.Dropped = append(b.Dropped, views.DryRunDropped{Reason: r, Count: counts[r]})
		}
	}
	return b, true
}

// channelsPage builds the page's view from the cluster and the store: the
// filter's first page of rows and how many it shows.
func (s *Server) channelsPage(ctx context.Context, f views.ChannelFilter) views.ChannelsPage {
	in := s.liveTVInputs(ctx)
	rows := s.channelRows(ctx, in)
	groups := map[string]bool{}
	for _, r := range rows {
		if r.Group != "" {
			groups[r.Group] = true
		}
	}
	shown := filterChannels(rows, f)
	p := views.ChannelsPage{Rows: shown[:min(len(shown), channelsPageSize)], Total: len(shown), Filter: f, Counts: channelCounts(rows)}
	for g := range groups {
		p.Groups = append(p.Groups, g)
	}
	slices.Sort(p.Groups)
	for _, pr := range in.Providers {
		p.Providers = append(p.Providers, views.ProviderOption{Value: in.Namespace + "/" + pr.GetId(), Label: pr.GetId()})
		if b, ok := s.dryRunBanner(ctx, pr); ok {
			p.DryRuns = append(p.DryRuns, b)
		}
		for _, b := range pr.GetState().GetBlocks() {
			uri := b.GetUri()
			if uri == "" {
				continue
			}
			p.Links = append(p.Links, views.BlockLinks{Provider: pr.GetId(), Start: b.GetStart(), HDHR: uri, M3U: uri + "/playlist.m3u", EPG: uri + "/xmltv.xml"})
		}
	}
	// The playlist pane is fetched when it is first shown (views
	// PlaylistPanePending): it is the + button's, hidden under 1800px, and
	// its group choices alone were 640 KB and 3,300 elements of the page.
	if f.Provider != "" {
		p.PaneProvider = f.Provider
	} else if len(in.Providers) > 0 {
		p.PaneProvider = in.Namespace + "/" + in.Providers[0].GetId()
	}
	return p
}

// handleLiveTVChannels renders the Channels page: its first
// channelsPageSize rows and a stand-in for the rest.
func (s *Server) handleLiveTVChannels(w http.ResponseWriter, r *http.Request) {
	p := s.channelsPage(r.Context(), parseChannelFilter(r.URL.Query()))
	preloadable(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.LiveTVChannels(p).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the Channels page", "err", err)
	}
}

// handleLiveTVChannelsTable renders the table alone, its first page: a
// filter's change and every channels-changed event. With offset it renders
// the next page of rows instead, from offset, and the stand-in for the rest
// (views.ChannelRowsPage), which the stand-in before it asked for.
func (s *Server) handleLiveTVChannelsTable(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := parseChannelFilter(q)
	in := s.liveTVInputs(r.Context())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	rows := s.channelRows(r.Context(), in)
	shown := filterChannels(rows, f)
	if q.Has("offset") {
		off, _ := strconv.Atoi(q.Get("offset"))
		off = min(max(off, 0), len(shown))
		page := shown[off:min(off+channelsPageSize, len(shown))]
		if err := views.ChannelRowsPage(page, off, len(shown), f).Render(r.Context(), w); err != nil {
			logging.FromContext(r.Context()).Error("render a page of the channels table", "err", err)
		}
		return
	}
	if err := views.ChannelsTable(shown[:min(len(shown), channelsPageSize)], len(shown), f, channelCounts(rows)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the channels table", "err", err)
	}
}

// channelSelection is the channels a bulk request names (R3-content-B2):
// its items, each namespace/name@generation, or, with all=1, every channel
// its filter (the table's query, one field) shows but the ones except
// names (namespace/name), each at the generation read now. Select All
// selects the filter's whole set on the server, the rows not loaded with
// it.
func (s *Server) channelSelection(ctx context.Context, form url.Values) (views.ChannelSelection, []bulkItem, error) {
	if form.Get("all") != "1" {
		sel := views.ChannelSelection{Items: form["item"]}
		var items []bulkItem
		for _, it := range sel.Items {
			ref, g, _ := strings.Cut(it, "@")
			ns, name, ok := strings.Cut(ref, "/")
			gen, err := strconv.ParseInt(g, 10, 64)
			ch, found := s.getIPTVChannel(ctx, name)
			if !ok || ns != s.opts.Namespace || err != nil || gen < 1 || !found {
				return sel, nil, fmt.Errorf("%w: no channel %q", actions.ErrInvalid, it)
			}
			items = append(items, bulkItem{ch: ch, gen: gen})
		}
		sel.N = len(items)
		return sel, items, nil
	}
	fq, err := url.ParseQuery(form.Get("filter"))
	if err != nil {
		return views.ChannelSelection{}, nil, fmt.Errorf("%w: filter %q", actions.ErrInvalid, form.Get("filter"))
	}
	f := parseChannelFilter(fq)
	sel := views.ChannelSelection{All: true, Filter: f, Except: form["except"]}
	except := make(map[string]bool, len(sel.Except))
	for _, e := range sel.Except {
		except[e] = true
	}
	in := s.liveTVInputs(ctx)
	byName := make(map[string]*pb.IptvChannel, len(in.Channels))
	for _, ch := range in.Channels {
		byName[ch.GetId()] = ch
	}
	var items []bulkItem
	for _, row := range filterChannels(s.channelRows(ctx, in), f) {
		ch := byName[row.Name]
		if except[row.Namespace+"/"+row.Name] || row.Namespace != s.opts.Namespace || ch == nil {
			continue
		}
		items = append(items, bulkItem{ch: ch, gen: row.Generation})
	}
	sel.N = len(items)
	return sel, items, nil
}

// answerInPlace answers an in-place write's error into #action-status: 200,
// since htmx swaps no other status, retargeted from the row the request
// aimed at.
func (s *Server) answerInPlace(w http.ResponseWriter, r *http.Request, err error) {
	code, _ := actionErrorCode(err)
	logging.FromContext(r.Context()).Error("ui action failed", "err", err, "code", code)
	w.Header().Set("HX-Retarget", "#action-status")
	w.Header().Set("HX-Reswap", "innerHTML")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if renderErr := views.ActionErrorToast(code, err.Error()).Render(r.Context(), w); renderErr != nil {
		logging.FromContext(r.Context()).Error("render action error", "err", renderErr)
	}
}

// handleEditChannel is one field of a channel edited in place: gen and one
// of active, number, name, group, epg, plex or category. It answers the
// row. Under an enabled lineup the lineup numbers and activates the
// channel, so a posted number or active is not written (the row's switch
// posts the category override there instead).
func (s *Server) handleEditChannel(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.answerInPlace(w, r, fmt.Errorf("%w: %w", actions.ErrInvalid, err))
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	gen, _ := strconv.ParseInt(r.PostForm.Get("gen"), 10, 64)
	e := actions.ChannelEdit{Name: name, Generation: gen}
	str := func(k string) *string {
		if !r.PostForm.Has(k) {
			return nil
		}
		v := strings.TrimSpace(r.PostForm.Get(k))
		return &v
	}
	e.Number, e.DisplayName, e.Group, e.EPG, e.Plex, e.Category = str("number"), str("name"), str("group"), str("epg"), str("plex"), str("category")
	if r.PostForm.Has("active") {
		switch r.PostForm.Get("active") {
		case "true", "false":
			v := r.PostForm.Get("active") == "true"
			e.Active = &v
		default:
			s.answerInPlace(w, r, fmt.Errorf("%w: active %q", actions.ErrInvalid, r.PostForm.Get("active")))
			return
		}
	}
	in := s.liveTVInputs(r.Context())
	if lineupOwns(in, ns, name) {
		e.Number, e.Active = nil, nil
	}
	if e != (actions.ChannelEdit{Name: name, Generation: gen}) {
		edited, err := s.opts.Actions.EditChannels(r.Context(), []actions.ChannelEdit{e})
		if err != nil {
			s.answerInPlace(w, r, err)
			return
		}
		// The row is drawn from the channel as the edit left it: the
		// page's read may not have seen the write yet.
		for i, ch := range in.Channels {
			if ns == in.Namespace && ch.GetId() == name && len(edited) == 1 {
				in.Channels[i] = withSettings(ch, edited[0])
			}
		}
	}
	if r.PostForm.Get("sheet") == "1" {
		// Edit Channel's Save: the sheet closes; the row answers in place.
		w.Header().Set("HX-Trigger", `{"modal-close":true}`)
	}
	for _, row := range s.channelRows(r.Context(), in) {
		if row.Namespace == ns && row.Name == name {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if err := views.ChannelRowView(row).Render(r.Context(), w); err != nil {
				logging.FromContext(r.Context()).Error("render a channel row", "err", err)
			}
			return
		}
	}
}

// withSettings is ch as the page read it with the settings the data
// service answered an edit with: what the tuner and the lineup wrote of it
// since are the read's.
func withSettings(ch, edited *pb.IptvChannel) *pb.IptvChannel {
	out := proto.Clone(edited).(*pb.IptvChannel)
	if out.GetState() == nil {
		out.State = ch.GetState()
	}
	return out
}

// lineupOwns is channel ns/name's provider's lineup enabled: the lineup
// controller writes its number and active, so the page writes neither (a
// written one would be reverted at its next apply).
func lineupOwns(in views.LiveTVInputs, ns, name string) bool {
	if ns != in.Namespace {
		return false
	}
	for _, ch := range in.Channels {
		if ch.GetId() == name {
			return lineupEnabled(in, ch)
		}
	}
	return false
}

// lineupEnabled is ch's provider's lineup enabled.
func lineupEnabled(in views.LiveTVInputs, ch *pb.IptvChannel) bool {
	p, ok := providerOf(in, in.Namespace+"/"+ch.GetProvider())
	return ok && p.GetLineup().GetEnabled()
}

// handleDeleteChannel deletes a channel; the empty answer removes its row.
func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.opts.Actions.DeleteChannel(r.Context(), r.PathValue("name")); err != nil {
		s.answerInPlace(w, r, err)
		return
	}
	if r.FormValue("sheet") == "1" {
		// From Edit Channel: the sheet closes and the table redraws.
		w.Header().Set("HX-Trigger", `{"modal-close":true,"channels-changed":true}`)
	}
	w.WriteHeader(http.StatusOK)
}

// handleChannelSheet is Edit Channel (design spec §6.19): the channel's
// header, its number, name and state, its category and guides, its stream
// URL to copy, a way to every setting, and Delete. A navigation to it goes
// to the Channels page, which opens it from the hash.
func (s *Server) handleChannelSheet(w http.ResponseWriter, r *http.Request) {
	if !isHTMX(r) {
		redirectToModal(w, r, "/livetv/channels")
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	for _, row := range s.channelRows(r.Context(), s.liveTVInputs(r.Context())) {
		if row.Namespace == ns && row.Name == name {
			s.renderModal(w, r, views.ChannelSheet(row))
			return
		}
	}
	notFound(w, r)
}

// bulkItem is one selected channel: the channel and the generation the
// page read.
type bulkItem struct {
	ch  *pb.IptvChannel
	gen int64
}

// handleChannelsBulk applies one op to every selected channel, checking
// every item against the cluster before writing any. A delete is asked
// about first: without confirm=yes it answers the question, carrying the
// items, and deletes nothing.
func (s *Server) handleChannelsBulk(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || s.opts.Data == nil {
		s.finishActionWith(w, r, fmt.Errorf("%w: unreadable form", actions.ErrInvalid), "")
		return
	}
	if r.PostForm.Get("op") == "delete" && r.PostForm.Get("confirm") == "yes" {
		s.deleteNamedChannels(w, r)
		return
	}
	sel, items, err := s.channelSelection(r.Context(), r.PostForm)
	if err != nil {
		s.finishActionWith(w, r, err, "")
		return
	}
	if len(items) == 0 {
		s.finishActionWith(w, r, fmt.Errorf("%w: no channel selected", actions.ErrInvalid), "")
		return
	}
	op := r.PostForm.Get("op")
	providers := views.LiveTVInputs{Namespace: s.opts.Namespace, Providers: s.listIPTVProviders(r.Context())}
	// The bulk sheet (op=edit, 2026-11-28) sends several changes at once:
	// a state, a group, a renumbering, applied in that order to each.
	state := r.PostForm.Get("state")
	renumber := op == "renumber" || (op == "edit" && r.PostForm.Get("renumber") == "1")
	if op == "edit" && state != "" && state != "active" && state != "inactive" {
		s.finishActionWith(w, r, fmt.Errorf("%w: state %q", actions.ErrInvalid, state), "")
		return
	}
	var start int
	if renumber {
		n, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("start")))
		if err != nil || n < 1 || n+len(items) > 99999 {
			s.finishActionWith(w, r, fmt.Errorf("%w: renumber from %q: a whole number", actions.ErrInvalid, r.PostForm.Get("start")), "")
			return
		}
		start = n
		for _, it := range items {
			if lineupEnabled(providers, it.ch) {
				s.finishActionWith(w, r, fmt.Errorf("%w: channel %s is numbered by %s's lineup", actions.ErrInvalid, it.ch.GetNumber(), it.ch.GetProvider()), "")
				return
			}
		}
		slices.SortStableFunc(items, func(a, b bulkItem) int { return xmltv.CompareNumbers(a.ch.GetNumber(), b.ch.GetNumber()) })
	}
	var edits []actions.ChannelEdit
	for i, it := range items {
		e := actions.ChannelEdit{Name: it.ch.GetId(), Generation: it.gen}
		if op == "edit" {
			if state != "" {
				s.bulkActive(&e, providers, it.ch, state == "active")
			}
			if g := strings.TrimSpace(r.PostForm.Get("group")); g != "" {
				e.Group = &g
			}
			if renumber {
				v := strconv.Itoa(start + i)
				e.Number = &v
			}
			if e.Active == nil && e.Category == nil && e.Group == nil && e.Number == nil {
				s.finishActionWith(w, r, fmt.Errorf("%w: nothing to change", actions.ErrInvalid), "")
				return
			}
			edits = append(edits, e)
			continue
		}
		switch op {
		case "enable", "disable":
			// An enabled lineup writes spec.active: the category override
			// turns its channel off every DVR (Off) or back to the rules
			// (Automatic) instead.
			if lineupEnabled(providers, it.ch) {
				c := actions.CategoryOff
				if op == "enable" {
					c = actions.CategoryAutomatic
				}
				e.Category = &c
				break
			}
			v := op == "enable"
			e.Active = &v
		case "group":
			v := strings.TrimSpace(r.PostForm.Get("value"))
			e.Group = &v
		case "renumber":
			v := strconv.Itoa(start + i)
			e.Number = &v
		case "delete":
		default:
			s.finishActionWith(w, r, fmt.Errorf("%w: no bulk op %q", actions.ErrInvalid, op), "")
			return
		}
		edits = append(edits, e)
	}
	if op == "delete" {
		if r.PostForm.Get("confirm") != "yes" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			// The question carries the set it names, one channel and its
			// generation each, whatever selected it (Select All included):
			// the confirmed post deletes those and resolves nothing again.
			sel = views.ChannelSelection{Items: s.itemRefs(items), N: len(items)}
			if err := views.ChannelsDeleteConfirm(sel).Render(r.Context(), w); err != nil {
				logging.FromContext(r.Context()).Error("render the delete question", "err", err)
			}
			return
		}
		refs := make([]actions.ChannelRef, 0, len(items))
		for _, it := range items {
			refs = append(refs, actions.ChannelRef{Name: it.ch.GetId(), Generation: it.gen})
		}
		_, err = s.opts.Actions.DeleteChannels(r.Context(), refs)
	} else {
		_, err = s.opts.Actions.EditChannels(r.Context(), edits)
	}
	done := fmt.Sprintf("%d channels updated", len(items))
	if err == nil && r.PostForm.Get("sheet") == "1" && isHTMX(r) {
		// The bulk sheet closes and the table redraws.
		modalSaved(w, "channels-changed")
		if renderErr := views.ActionStatus(done).Render(r.Context(), w); renderErr != nil {
			logging.FromContext(r.Context()).Error("render action status", "err", renderErr)
		}
		return
	}
	if err == nil {
		w.Header().Set("HX-Trigger", "channels-changed")
	}
	s.finishActionWith(w, r, err, done)
}

// itemRefs are items as a bulk post's item fields, namespace/name@generation.
func (s *Server) itemRefs(items []bulkItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, s.opts.Namespace+"/"+it.ch.GetId()+"@"+strconv.FormatInt(it.gen, 10))
	}
	return out
}

// deleteNamedChannels is a bulk delete's confirmed post (726-7): it deletes
// the channels its item fields name, each guarded by the generation the
// question showed, and never resolves a filter again. A channel changed since
// (its generation differs) or gone is skipped, and the answer says so.
func (s *Server) deleteNamedChannels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	items := r.PostForm["item"]
	if r.PostForm.Get("all") == "1" || len(items) == 0 {
		s.finishActionWith(w, r, fmt.Errorf("%w: no channel selected", actions.ErrInvalid), "")
		return
	}
	refs := make([]actions.ChannelRef, 0, len(items))
	skipped := 0
	for _, it := range items {
		ref, g, _ := strings.Cut(it, "@")
		ns, name, ok := strings.Cut(ref, "/")
		gen, err := strconv.ParseInt(g, 10, 64)
		if !ok || ns != s.opts.Namespace || err != nil || gen < 1 {
			s.finishActionWith(w, r, fmt.Errorf("%w: no channel %q", actions.ErrInvalid, it), "")
			return
		}
		if ch, found := s.getIPTVChannel(ctx, name); !found || ch.GetGeneration() != gen {
			skipped++
			continue
		}
		refs = append(refs, actions.ChannelRef{Name: name, Generation: gen})
	}
	var err error
	if len(refs) > 0 {
		_, err = s.opts.Actions.DeleteChannels(ctx, refs)
	}
	done := fmt.Sprintf("%d channels updated", len(refs))
	if skipped > 0 {
		done = fmt.Sprintf("%d channels updated; 1 channel changed and was not deleted", len(refs))
		if skipped > 1 {
			done = fmt.Sprintf("%d channels updated; %d channels changed and were not deleted", len(refs), skipped)
		}
	}
	if err == nil {
		w.Header().Set("HX-Trigger", "channels-changed")
	}
	s.finishActionWith(w, r, err, done)
}

// bulkActive sets a channel active or not: spec.active, or, under an
// enabled lineup, which writes spec.active, the category override that
// turns it off every DVR (Off) or back to the rules (Automatic).
func (s *Server) bulkActive(e *actions.ChannelEdit, providers views.LiveTVInputs, ch *pb.IptvChannel, on bool) {
	if lineupEnabled(providers, ch) {
		c := actions.CategoryOff
		if on {
			c = actions.CategoryAutomatic
		}
		e.Category = &c
		return
	}
	e.Active = &on
}

// handleChannelsBulkEdit is the bulk sheet, "Edit N Channels" (2026-11-28,
// select-then-one-Edit): the selected items, a state, a group, a
// renumbering, their stream URLs to copy, and Delete. A navigation to it
// goes to the Channels page.
func (s *Server) handleChannelsBulkEdit(w http.ResponseWriter, r *http.Request) {
	if !isHTMX(r) {
		http.Redirect(w, r, "/livetv/channels", http.StatusSeeOther)
		return
	}
	in := s.liveTVInputs(r.Context())
	q := r.URL.Query()
	// With all=1 the sheet edits the filter's whole set less the rows
	// unticked after Select All, and its forms post that, not the items.
	sel := views.ChannelSelection{Items: q["item"]}
	want := map[string]bool{}
	for _, it := range sel.Items {
		ref, _, _ := strings.Cut(it, "@")
		want[ref] = true
	}
	all := s.channelRows(r.Context(), in)
	if q.Get("all") == "1" {
		fq, _ := url.ParseQuery(q.Get("filter"))
		sel = views.ChannelSelection{All: true, Filter: parseChannelFilter(fq), Except: q["except"]}
		except := map[string]bool{}
		for _, e := range sel.Except {
			except[e] = true
		}
		want = map[string]bool{}
		for _, row := range filterChannels(all, sel.Filter) {
			if ref := row.Namespace + "/" + row.Name; !except[ref] {
				want[ref] = true
			}
		}
	}
	var rows []views.ChannelRow
	for _, row := range all {
		if want[row.Namespace+"/"+row.Name] {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		notFound(w, r)
		return
	}
	sel.N = len(rows)
	s.renderModal(w, r, views.ChannelsBulkSheet(rows, sel))
}

// providerOf is the provider a "namespace/name" value names; false for none.
func providerOf(in views.LiveTVInputs, value string) (*pb.IptvProvider, bool) {
	for _, p := range in.Providers {
		if in.Namespace+"/"+p.GetId() == value {
			return p, true
		}
	}
	return nil, false
}

// filterRules is a provider's filters as the tuner applies them
// (pkg/iptv/filter), so the pane marks the entries a channel can come from.
func filterRules(p *pb.IptvProvider) []filter.Rule {
	var rules []filter.Rule
	for _, f := range p.GetFilters() {
		rules = append(rules, filter.Rule{
			Name: f.GetName(), Type: camel(f.GetType()), Match: f.GetMatch(), Include: f.GetInclude(),
			Exclude: f.GetExclude(), CaseSensitive: f.GetCaseSensitive(), Enabled: f.Enabled == nil || f.GetEnabled(),
		})
	}
	return rules
}

// paneEntryID is a playlist entry's row id.
func paneEntryID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "pl-" + hex.EncodeToString(sum[:])[:12]
}

// playlistPane is the provider's playlist, filtered and paged: q over the
// entry's name, the group the pane names; candidates of the provider's
// filters only unless all. The service does all three in SQL, a page a
// request, and the ui holds nothing after it.
func (s *Server) playlistPane(ctx context.Context, in views.LiveTVInputs, q url.Values) views.PlaylistPane {
	pane := views.PlaylistPane{Provider: q.Get("provider"), Q: strings.TrimSpace(q.Get("q")), Group: q.Get("group"), All: q.Get("all") == "1"}
	p, ok := providerOf(in, pane.Provider)
	if !ok {
		return pane
	}
	key := s.liveTVKey(p.GetId())
	for _, f := range p.GetFilters() {
		pane.Filters = append(pane.Filters, cmp.Or(f.GetName(), f.GetMatch()))
	}
	svc := s.guideService()
	if svc == nil {
		return pane
	}
	if _, stored := s.guideSources(ctx, p.GetId())[playlistKind]; !stored {
		return pane
	}
	pane.Loaded = true
	numbers := map[string]string{}
	for _, ch := range in.Channels {
		if ch.GetProvider() == p.GetId() {
			numbers[ch.GetKey()] = ch.GetNumber()
		}
	}
	rules := filterRules(p)
	marks := s.planMarks(ctx, p)
	entryOf := func(e *pb.PlaylistEntry, candidate bool) views.PlaylistPaneEntry {
		pe := views.PlaylistPaneEntry{
			ID: paneEntryID(e.GetKey()), Key: e.GetKey(), Name: e.GetName(), Group: e.GetGroup(), TvgID: e.GetTvgId(),
			Provider: pane.Provider, Number: numbers[e.GetKey()], Candidate: candidate,
		}
		marks.mark(&pe)
		if e.GetLogo() != "" {
			pe.LogoPath = views.LogoPath(key, e.GetLogo())
		}
		return pe
	}
	list := func(offset, size int, groups bool) *pb.ListPlaylistEntriesResponse {
		resp, err := svc.ListPlaylistEntries(ctx, &pb.ListPlaylistEntriesRequest{
			Provider: p.GetId(), Group: pane.Group, Query: pane.Q, PageSize: int32(size), Offset: int32(offset), IncludeGroups: groups, //nolint:gosec // a page of at most 1000
			Candidates: !pane.All, Rules: playlistRules(rules),
		})
		if err != nil {
			logging.FromContext(ctx).Error("list a playlist", "provider", p.GetId(), "err", err)
			return &pb.ListPlaylistEntriesResponse{}
		}
		return resp
	}
	setGroups := func(resp *pb.ListPlaylistEntriesResponse) {
		for _, g := range resp.GetGroups() {
			pane.Groups = append(pane.Groups, g.GetName())
		}
	}
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(page, 1)
	pane.Page, pane.Pages = 1, 1

	// The service's pages are the pane's; without all it keeps the entries
	// the provider's rules select, in SQL.
	resp := list((page-1)*playlistPageSize, playlistPageSize, true)
	setGroups(resp)
	pane.Total = int(resp.GetTotal())
	pane.Pages = max(1, (pane.Total+playlistPageSize-1)/playlistPageSize)
	pane.Page = min(page, pane.Pages)
	if pane.Page != page {
		resp = list((pane.Page-1)*playlistPageSize, playlistPageSize, false)
	}
	for _, e := range resp.GetEntries() {
		pane.Entries = append(pane.Entries, entryOf(e, !pane.All || slices.ContainsFunc(rules, func(r filter.Rule) bool { return matchesEntry(r, e) })))
	}
	return pane
}

// playlistRules are rules as the service applies them.
func playlistRules(rules []filter.Rule) []*pb.PlaylistRule {
	out := make([]*pb.PlaylistRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, &pb.PlaylistRule{Type: r.Type, Match: r.Match, Include: r.Include, Exclude: r.Exclude, CaseSensitive: r.CaseSensitive, Enabled: r.Enabled})
	}
	return out
}

// matchesEntry is whether rule r keeps playlist entry e.
func matchesEntry(r filter.Rule, e *pb.PlaylistEntry) bool {
	return filter.Matches(r, m3u.Entry{Key: e.GetKey(), Name: e.GetName(), Group: e.GetGroup(), TvgID: e.GetTvgId(), TvgName: e.GetTvgName()})
}

// planMarks are a provider's lineup plan by playlist key: the category each
// entry is in, or why it is left out.
type planMarks struct {
	category, name map[string]string
	dropped        map[string]lineup.Dropped
}

// planMarks is p's stored lineup plan by key; empty without one.
func (s *Server) planMarks(ctx context.Context, p *pb.IptvProvider) planMarks {
	lp := s.lineupPlanOf(ctx, p)
	if lp == nil {
		return planMarks{}
	}
	m := planMarks{
		category: make(map[string]string, len(lp.Channels)), name: make(map[string]string, len(lp.Channels)),
		dropped: make(map[string]lineup.Dropped, len(lp.Dropped)),
	}
	for _, a := range lp.Channels {
		m.category[a.Key], m.name[a.Key] = a.Category, a.Name
	}
	for _, d := range lp.Dropped {
		m.dropped[d.Key] = d
	}
	return m
}

// mark sets e's plan category or drop reason, a duplicate's winner by its
// planned name when the plan carries it.
func (m planMarks) mark(e *views.PlaylistPaneEntry) {
	if c, ok := m.category[e.Key]; ok {
		e.PlanCategory = c
	} else if d, ok := m.dropped[e.Key]; ok {
		e.PlanDropped, e.PlanDuplicateOf = d.Reason, d.DuplicateOf
		if n := m.name[d.DuplicateOf]; n != "" {
			e.PlanDuplicateOf = n
		}
	}
}

// handlePlaylistPane renders the playlist pane alone.
func (s *Server) handlePlaylistPane(w http.ResponseWriter, r *http.Request) {
	pane := s.playlistPane(r.Context(), s.liveTVInputs(r.Context()), r.URL.Query())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.PlaylistPaneView(pane).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the playlist pane", "err", err)
	}
}

// nextChannelNumber is one past the provider's greatest whole channel
// number, else its spec.channelNumberStart.
func nextChannelNumber(in views.LiveTVInputs, p *pb.IptvProvider) string {
	top := -1
	for _, ch := range in.Channels {
		if ch.GetProvider() != p.GetId() {
			continue
		}
		major, _, _ := strings.Cut(ch.GetNumber(), ".")
		if n, err := strconv.Atoi(major); err == nil && n > top {
			top = n
		}
	}
	if top < 0 {
		return strconv.Itoa(int(views.ChannelNumberStart(p)))
	}
	return strconv.Itoa(top + 1)
}

// handleAddChannel adds a playlist entry as a channel at the next free
// number, answering the pane's row naming it.
func (s *Server) handleAddChannel(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.answerInPlace(w, r, fmt.Errorf("%w: %w", actions.ErrInvalid, err))
		return
	}
	in := s.liveTVInputs(r.Context())
	p, ok := providerOf(in, r.PostForm.Get("provider"))
	if !ok {
		s.answerInPlace(w, r, fmt.Errorf("%w: no provider %q", actions.ErrInvalid, r.PostForm.Get("provider")))
		return
	}
	key, name := r.PostForm.Get("key"), strings.TrimSpace(r.PostForm.Get("name"))
	entry := views.PlaylistPaneEntry{ID: paneEntryID(key), Key: key, Name: name, Provider: in.Namespace + "/" + p.GetId(), Candidate: true}
	s.planMarks(r.Context(), p).mark(&entry)
	ch, err := s.opts.Actions.AddChannel(r.Context(), p.GetId(), key, nextChannelNumber(in, p), name)
	switch {
	case err == nil:
		entry.Number = ch.GetNumber()
		w.Header().Set("HX-Trigger", "channels-changed")
	case !errors.Is(err, actions.ErrConflict):
		s.answerInPlace(w, r, err)
		return
	default: // added before: the row names the channel it is
		if existing, ok := s.getIPTVChannel(r.Context(), names.ChannelObjectName(p.GetId(), key)); ok {
			entry.Number = existing.GetNumber()
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.PlaylistEntryRow(entry).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render a playlist entry", "err", err)
	}
}

// handleChannelEPG renders the EPG picker's dialog: automatic, dummy, then
// up to epgChoicesMax of the provider's guide channels matching q (exact,
// prefix, then substring, over id and name); q starts at the channel's
// name.
func (s *Server) handleChannelEPG(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	ch, ok := s.getIPTVChannel(r.Context(), name)
	if !ok || ns != s.opts.Namespace {
		notFound(w, r)
		return
	}
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if !q.Has("q") {
		query = ch.GetName()
		if query == "" {
			if e, ok := s.playlistEntries(r.Context(), ch.GetProvider(), []string{ch.GetKey()})[ch.GetKey()]; ok {
				query = e.GetName()
			}
		}
	}
	picker := views.EPGPicker{Namespace: ns, Name: name, Generation: ch.GetGeneration(), Q: query, Choices: []views.EPGChoice{
		{Value: "", Label: "Automatic", Hint: "by the playlist's tvg-id or name"},
		{Value: "dummy", Label: "Dummy guide", Hint: "hourly blocks titled by the channel"},
	}}
	picker.Choices = append(picker.Choices, s.guideChoices(r.Context(), ch.GetProvider(), query)...)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.EPGPickerDialog(picker).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the EPG picker", "err", err)
	}
}

// guideChoices are the provider's guide channels matching q, at most
// epgChoicesMax, in the service's order: an equal name first, then a prefix,
// then the rest by name.
func (s *Server) guideChoices(ctx context.Context, provider, q string) []views.EPGChoice {
	svc := s.guideService()
	if svc == nil {
		return nil
	}
	resp, err := svc.FindGuideChannels(ctx, &pb.FindGuideChannelsRequest{Provider: provider, Query: q, Limit: epgChoicesMax})
	if err != nil {
		logging.FromContext(ctx).Error("find guide channels", "provider", provider, "err", err)
		return nil
	}
	choices := make([]views.EPGChoice, 0, len(resp.GetChannels()))
	for _, c := range resp.GetChannels() {
		choices = append(choices, views.EPGChoice{Value: c.GetId(), Label: cmp.Or(c.GetDisplayName(), c.GetId()), Hint: c.GetId()})
	}
	return choices
}

// handleChannelCategory answers a channel's category picker (the
// custom-guides design §5.7): Automatic, Off and its provider's categories
// (status.categories, else the stored plan's in a dry run), loaded on
// demand so the table's rows carry no select. 404 for a channel whose
// provider plans no lineup.
func (s *Server) handleChannelCategory(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	ch, ok := s.getIPTVChannel(r.Context(), name)
	if !ok || ns != s.opts.Namespace {
		notFound(w, r)
		return
	}
	// Only this channel's row, over its own provider: the picker reads the
	// lineup's fields alone, which the playlist, the guide's logos and the
	// other channels add nothing to (R6-livetv-2).
	in := views.LiveTVInputs{Namespace: ns, Channels: []*pb.IptvChannel{ch}}
	for _, p := range s.listIPTVProviders(r.Context()) {
		if p.GetId() == ch.GetProvider() {
			in.Providers = append(in.Providers, p)
		}
	}
	rows := s.channelRows(r.Context(), in)
	if len(rows) != 1 || !rows[0].InLineup() {
		notFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.CategoryPickerDialog(views.NewCategoryPicker(rows[0])).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the category picker", "err", err)
	}
}

// handleChannelPlex answers a channel's Plex station picker: automatic,
// kept off Plex, or a station of its provider's Plex lineup matching the
// search (the Plex native guide design §5.7).
func (s *Server) handleChannelPlex(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	ch, ok := s.getIPTVChannel(r.Context(), name)
	if !ok || ns != s.opts.Namespace {
		notFound(w, r)
		return
	}
	pkey := s.liveTVKey(ch.GetProvider())
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if !q.Has("q") {
		query = ch.GetName()
	}
	picker := views.EPGPicker{Namespace: ns, Name: name, Generation: ch.GetGeneration(), Q: query, Plex: true, Choices: []views.EPGChoice{
		{Value: "", Label: "Automatic", Hint: "by the guide id's call sign and the name"},
		{Value: "off", Label: "Keep off Plex", Hint: "on no Plex DVR"},
	}}
	if lu, ok := s.plexLineup(r.Context(), pkey); ok {
		picker.Choices = append(picker.Choices, rankStations(lu.Stations, query)...)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.EPGPickerDialog(picker).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the Plex station picker", "err", err)
	}
}

// rankStations is the stations matching q by call sign, title or number,
// exact before prefix before substring, at most epgChoicesMax. The stations
// are one small object the request read whole (the Plex lineup), so ranking
// that one list per request is the one place the ui ranks a list.
func rankStations(stations []plexguide.Station, q string) []views.EPGChoice {
	needle := strings.ToLower(q)
	type scored struct {
		score int
		c     views.EPGChoice
	}
	var out []scored
	for _, st := range stations {
		cs, title := strings.ToLower(st.CallSign), strings.ToLower(st.Title)
		score := -1
		switch {
		case needle == "":
			score = 2
		case cs == needle || title == needle || st.VCN == q:
			score = 0
		case strings.HasPrefix(cs, needle) || strings.HasPrefix(title, needle):
			score = 1
		case strings.Contains(cs, needle) || strings.Contains(title, needle):
			score = 2
		}
		if score >= 0 {
			out = append(out, scored{score, views.EPGChoice{Value: st.GridKey, Label: st.Title, Hint: st.CallSign + " " + st.VCN}})
		}
	}
	slices.SortStableFunc(out, func(a, b scored) int {
		if a.score != b.score {
			return a.score - b.score
		}
		return strings.Compare(a.c.Label, b.c.Label)
	})
	choices := make([]views.EPGChoice, 0, min(len(out), epgChoicesMax))
	for _, s := range out[:min(len(out), epgChoicesMax)] {
		choices = append(choices, s.c)
	}
	return choices
}
