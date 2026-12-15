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

package tuner

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mediactl/clustarr/pkg/iptv"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/m3u"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// maxErrorLen is the CRD's bound on status's error strings.
const maxErrorLen = 1024

// maxAccountBytes caps player_api.php's answer.
const maxAccountBytes = 1 << 20

// get opens url with the provider's user agent. A status of 300 or more is
// an error naming the redacted URL. Every error get returns names its URL
// through cfg.redact, never with a credential in it, and unwraps to its
// cause.
func (t *Tuner) get(ctx context.Context, cfg Config, url string) (io.ReadCloser, error) {
	return t.getWith(ctx, cfg, url, nil)
}

// getWith is get sending header as well (the Plex lineup's token).
func (t *Tuner) getWith(ctx context.Context, cfg Config, url string, header http.Header) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, cfg.fetchError(fmt.Errorf("request %s: %w", cfg.redact(url), err))
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if cfg.UserAgent != "" {
		req.Header.Set("User-Agent", cfg.UserAgent)
	}
	resp, err := t.o.Fetch.Do(req)
	if err != nil {
		return nil, cfg.fetchError(err)
	}
	if resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, &statusError{code: resp.StatusCode, msg: fmt.Sprintf("status %d from %s", resp.StatusCode, cfg.redact(url))}
	}
	return resp.Body, nil
}

// statusError is get's error for an answer of 300 or more.
type statusError struct {
	code int
	msg  string
}

func (e *statusError) Error() string { return e.msg }

// errRefused is the panel's own report that it does not know the account.
var errRefused = errors.New("the panel refused the account's credentials")

// credentialsRefused reports an upstream that refused the provider's
// credentials, rather than one that is down or wrong some other way.
func credentialsRefused(err error) bool {
	var se *statusError
	if errors.As(err, &se) {
		return se.code == http.StatusUnauthorized || se.code == http.StatusForbidden
	}
	return errors.Is(err, errRefused)
}

// fetchError is a fetch's error with its message redacted and scrubbed of
// the provider's credentials; errors.Is and As still reach its cause.
type fetchError struct {
	msg string
	err error
}

func (e *fetchError) Error() string { return e.msg }
func (e *fetchError) Unwrap() error { return e.err }

func (c Config) fetchError(err error) error {
	return &fetchError{msg: c.scrub(iptv.RedactError(err)), err: err}
}

// redact is iptv.Redact scrubbed of the provider's credentials: an M3U
// playlist URL is the person's own, and the last path segment Redact keeps
// may be the password (/get/{username}/{password}) or hold the username
// (/lists/{username}.m3u).
func (c Config) redact(raw string) string { return c.scrub(iptv.Redact(raw)) }

// plexToken is Config.Plex's token, "" without one.
func (c Config) plexToken() string {
	if c.Plex == nil {
		return ""
	}
	return c.Plex.Token
}

// scrub replaces the provider's username and password in s, as written or
// escaped for a path or a query, with their placeholders.
func (c Config) scrub(s string) string {
	// Each credential becomes a marker first, so a username that is part of
	// "{password}" never rewrites the other's placeholder.
	creds := []struct{ value, marker, placeholder string }{
		{c.Password, "\x00p\x00", placeholderPassword},
		{c.Username, "\x00u\x00", placeholderUsername},
		{c.plexToken(), "\x00t\x00", "{plexToken}"},
	}
	for _, cr := range creds {
		if cr.value == "" {
			continue
		}
		for _, form := range []string{cr.value, neturl.PathEscape(cr.value), neturl.QueryEscape(cr.value)} {
			s = strings.ReplaceAll(s, form, cr.marker)
		}
	}
	for _, cr := range creds {
		s = strings.ReplaceAll(s, cr.marker, cr.placeholder)
	}
	return s
}

func (t *Tuner) fetchPlaylist(ctx context.Context, p *provider, cfg Config) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	var (
		pl  m3u.Playlist
		sum string
	)
	body, err := t.get(ctx, cfg, cfg.PlaylistURL())
	if credentialsRefused(err) {
		t.o.OnAuthFailure(p.key)
	}
	if err == nil {
		h := sha256.New()
		pl, err = m3u.Parse(io.TeeReader(body, h))
		_ = body.Close()
		sum = hex.EncodeToString(h.Sum(nil))
	}
	// An Xtream panel's stream list names the guide channels its playlist
	// may not; its failure is no playlist failure.
	var guideIDs map[string]string
	if !cfg.m3u() && panelRefusedPlaylist(err) {
		// A panel that serves no M3U: its API lists the same live entries,
		// each with its guide channel already, so no stream list is read
		// for guide ids.
		refused := err
		if pl, sum, err = t.fetchPanelPlaylist(ctx, cfg); err == nil {
			guideIDs = map[string]string{}
			logging.FromContext(ctx).InfoContext(ctx, "livetv: the panel refused its playlist; read the live streams from its API", "provider", label(p.key), "refused", cfg.scrub(iptv.RedactError(refused)), "entries", len(pl.Entries))
		} else {
			err = fmt.Errorf("%w; from the panel's API: %w", refused, cfg.fetchError(err))
		}
	}
	if err == nil && !cfg.m3u() && guideIDs == nil {
		var gerr error
		if guideIDs, gerr = t.fetchGuideIDs(ctx, cfg); gerr != nil {
			guideIDs = nil
			logging.FromContext(ctx).Warn("livetv: the panel's stream list failed; keeping the guide ids of the last one", "provider", label(p.key), "err", cfg.scrub(iptv.RedactError(gerr)))
		}
	}
	fetchDuration.WithLabelValues(label(p.key), "playlist").Observe(time.Since(start).Seconds())

	p.mu.Lock()
	delete(p.fetching, "playlist")
	if err == nil && len(pl.Entries) == 0 && len(p.entries) > 0 {
		// A panel in maintenance or an expired line answers #EXTM3U alone:
		// that is a failed fetch, not a provider with no channels.
		err = errNoLiveEntries
	}
	if err != nil {
		p.playlist.Error = clamp(iptv.RedactError(fmt.Errorf("fetch playlist: %w", err)))
		logging.FromContext(ctx).Warn("livetv: playlist fetch failed", "provider", label(p.key), "err", p.playlist.Error)
		p.playlistBackoff = nextBackoff(p.playlistBackoff, cfg.Every)
		p.playlistNext = t.o.Now().Add(p.playlistBackoff)
	} else {
		if !cfg.m3u() {
			withGuideIDs(pl.Entries, guideIDs, p.entries)
		}
		p.entries = pl.Entries
		p.playlistFetched = true
		p.playlist.FetchedAt = t.o.Now()
		p.playlist.Hash = sum
		p.playlist.Error = ""
		t.markWantedGuideDue(p)
		p.playlistBackoff = 0
		p.playlistNext = t.o.Now().Add(cfg.Every)
	}
	p.mu.Unlock()
	t.scheduleRender(p, renderPlaylist)
	t.poke()
}

// errNoLiveEntries is a fetch that parsed but held no live entry, after one
// that did.
var errNoLiveEntries = errors.New("the playlist holds no live channel; serving the last one")

// nextBackoff is the wait after another failed fetch: retryStart, doubling
// to retryMax, and never past the refresh interval.
func nextBackoff(prev, refresh time.Duration) time.Duration {
	next := retryStart
	if prev > 0 {
		next = 2 * prev
	}
	next = min(next, retryMax)
	if refresh > 0 {
		next = min(next, refresh)
	}
	return next
}

// accountReport is player_api.php's answer. Panels send the numbers as
// strings or numbers, and exp_date as null for an account without end.
type accountReport struct {
	UserInfo struct {
		Auth           json.RawMessage `json:"auth"`
		Status         string          `json:"status"`
		ExpDate        json.RawMessage `json:"exp_date"`
		MaxConnections json.RawMessage `json:"max_connections"`
		ActiveCons     json.RawMessage `json:"active_cons"`
	} `json:"user_info"`
}

// flexInt reads a JSON number, a numeric string, or null (0).
func flexInt(raw json.RawMessage) int64 {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// fetchAccount asks the panel for the account's status, expiry and
// connection limit; the limit is the relay's when spec.tuners is unset.
func (t *Tuner) fetchAccount(ctx context.Context, p *provider, cfg Config) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var rep accountReport
	body, err := t.get(ctx, cfg, cfg.AccountURL())
	if err == nil {
		err = json.NewDecoder(io.LimitReader(body, maxAccountBytes)).Decode(&rep)
		_ = body.Close()
		if err == nil && flexInt(rep.UserInfo.Auth) != 1 {
			err = errRefused
		}
	}
	if credentialsRefused(err) {
		t.o.OnAuthFailure(p.key)
	}

	p.mu.Lock()
	delete(p.fetching, "account")
	if p.removed {
		p.mu.Unlock()
		return
	}
	now := t.o.Now()
	if err != nil {
		p.account.Error = clamp(iptv.RedactError(fmt.Errorf("fetch account: %w", err)))
		logging.FromContext(ctx).Warn("livetv: account fetch failed", "provider", label(p.key), "err", p.account.Error)
		p.accountBackoff = nextBackoff(p.accountBackoff, accountEvery)
		p.accountNext = now.Add(p.accountBackoff)
	} else {
		a := AccountState{
			Status:         rep.UserInfo.Status,
			MaxConnections: int(flexInt(rep.UserInfo.MaxConnections)),
			Active:         int(flexInt(rep.UserInfo.ActiveCons)),
			FetchedAt:      now,
		}
		if exp := flexInt(rep.UserInfo.ExpDate); exp > 0 {
			a.ExpiresAt = time.Unix(exp, 0).UTC()
		}
		p.account = a
		p.accountBackoff = 0
		p.accountNext = now.Add(min(cfg.Every, accountEvery))
		p.relay.SetTuners(effectiveTuners(p.cfg, p.account))
	}
	// The account changes no lineup and no guide, so the snapshot takes it
	// in place and the provider's controller is told when it moved; a render
	// (the whole guide built again) followed every hourly fetch until
	// 2026-11-03. It is the tuners' notice, not the snapshot's: the report's
	// fetch time moves with every fetch, no channel and no lineup reads the
	// account, and the snapshot's notice had every channel of the provider
	// reconciled each hour (749 on talos, 2026-11-28). Before the first
	// render there is no snapshot to amend, so one is asked for as before.
	if p.notified == nil {
		p.mu.Unlock()
		t.scheduleRender(p, renderAccount)
		return
	}
	p.snap.Account, p.snap.Tuners = p.account, effectiveTuners(p.cfg, p.account)
	changed := !reflect.DeepEqual(*p.notified, p.snap)
	if changed {
		n := cloneSnapshot(p.snap)
		p.notified = &n
	}
	p.mu.Unlock()
	if changed {
		t.o.NotifyTuners(p.key)
	}
}

// wantSource is what choosing the guide's wanted channels needs of one
// active channel, copied out from under the provider's lock.
type wantSource struct {
	m           *xmltv.Mapping
	tvgID, name string
	auto        bool
	// ids are the guide ids an unmapped channel takes when its entry's
	// tvg-id and name find no guide channel: the panel's for its stream,
	// then its twins' (twins.of).
	ids []string
	// lineupName is the channel's name in the lineup, the last thing
	// autoMap tries (xmltv.Index.LooseMap).
	lineupName string
}

// wantSources lists the active channels' mappings; p.mu is held.
func wantSources(p *provider) []wantSource {
	byKey := make(map[string]m3u.Entry, len(p.entries))
	for _, e := range p.entries {
		byKey[e.Key] = e
	}
	tw := newTwins(p.entries, p.cfg.Filters, p.cfg.Trim)
	var out []wantSource
	for _, ch := range p.cfg.Channels {
		if !ch.Active {
			continue
		}
		switch {
		case ch.Map != nil:
			out = append(out, wantSource{m: ch.Map})
		case ch.DummyMinutes == 0:
			if e, ok := byKey[ch.Key]; ok {
				out = append(out, wantSource{tvgID: e.TvgID, name: e.Name, auto: true, ids: tw.of(e), lineupName: ch.Name})
			}
		}
	}
	return out
}

// wanted is the guide channel ids src map to, given the guide's channels.
func wanted(chans []xmltv.Channel, src []wantSource) map[string]bool {
	return wantedIn(guideIndex(xmltv.Guide{Channels: chans}), src)
}

// wantedIn is wanted over an index of the guide's channels.
func wantedIn(ix *xmltv.Index, src []wantSource) map[string]bool {
	out := map[string]bool{}
	for _, s := range src {
		if s.m != nil {
			if s.m.Guide == GuideName {
				out[s.m.ChannelID] = true
			}
			continue
		}
		if m, ok := autoMap(ix, s.tvgID, s.name, s.ids, s.lineupName); ok {
			out[m.ChannelID] = true
		}
	}
	return out
}

// markWantedGuideDue marks the guide due when its wanted channels now
// include one it was not parsed for, in the guide as served or in the
// panel's own guide beside a guideURL's, of which the served guide keeps
// only the channels wanted at the fetch (guide.panel; owner, 2026-12-13:
// TSN, Sportsnet and Sky Sports, added hours after a fetch, kept
// placeholder guides until the next day's); p.mu is held.
func (t *Tuner) markWantedGuideDue(p *provider) {
	if !p.playlistFetched || !p.guide.loaded {
		return
	}
	src := wantSources(p)
	ix := p.guide.index
	if ix == nil {
		ix = guideIndex(p.guide.g)
	}
	for _, ix := range []*xmltv.Index{ix, p.guide.panelIndex} {
		if ix == nil {
			continue
		}
		for id := range wantedIn(ix, src) {
			if !p.guide.wanted[id] {
				p.guide.due = true
				return
			}
		}
	}
}

func (t *Tuner) fetchGuide(ctx context.Context, p *provider, cfg Config) {
	start := time.Now()
	p.mu.Lock()
	src := wantSources(p)
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	// From the day's start, as the guides are built (guideFrom), and a day
	// past their end, so the last day stays covered until the next fetch.
	from := guideFrom(t.o.Now())
	var (
		parsed xmltv.Guide
		want   map[string]bool
		panel  []xmltv.Channel // the panel's every channel beside a guideURL's guide
	)
	body, err := t.get(ctx, cfg, cfg.GuideSource())
	if err == nil {
		parsed, err = xmltv.ParseFunc(body, func(chans []xmltv.Channel) map[string]bool {
			want = wanted(chans, src)
			return want
		}, from, from.AddDate(0, 0, guideDays+1))
		_ = body.Close()
		if want == nil {
			want = wanted(parsed.Channels, src) // a guide with no programmes
		}
	}
	var extraChans []xmltv.Channel // every channel of the extra guides, for the ui's mapping dropdown
	if err == nil {
		parsed, want, extraChans = t.withExtraGuides(ctx, p, cfg, parsed, want, src, from)
	}
	if err == nil && cfg.GuideURL != "" && !cfg.m3u() { // an M3U provider has no panel
		parsed, want, panel = t.withPanelFallback(ctx, p, cfg, parsed, want, src, from)
	}
	fetchDuration.WithLabelValues(label(p.key), "guide").Observe(time.Since(start).Seconds())
	var ix, panelIx *xmltv.Index
	if err == nil {
		ix = guideIndex(parsed) // outside the lock: 13,000 display names normalised
		if len(panel) > 0 {
			panelIx = guideIndex(xmltv.Guide{Channels: panel})
		}
	}

	// One time names the fetch, in the state and in the cache object: the
	// guides' inputs carry it (guideInputs.GuideAt), and a start reads it
	// back from the object.
	at := t.o.Now()
	p.mu.Lock()
	delete(p.fetching, "guide")
	if p.removed {
		p.mu.Unlock()
		return
	}
	g := &p.guide
	if err != nil {
		g.state.Error = clamp(iptv.RedactError(fmt.Errorf("fetch guide: %w", err)))
		logging.FromContext(ctx).Warn("livetv: guide fetch failed", "provider", label(p.key), "err", g.state.Error)
		g.backoff = nextBackoff(g.backoff, cfg.Every)
		g.next = t.o.Now().Add(g.backoff)
	} else {
		g.g, g.loaded, g.wanted, g.index = parsed, true, want, ix
		g.panel, g.panelIndex = panel, panelIx
		g.state = guideState(parsed, at)
		g.backoff = 0
		g.next = t.o.Now().Add(cfg.Every)
	}
	p.mu.Unlock()
	if err == nil {
		t.putGuideCache(ctx, p, cfg, parsed, want, panel, at)
		t.putGuideChannels(ctx, p, withUnlisted(parsed.Channels, extraChans))
	}
	t.scheduleRender(p, renderGuide)
}

// withExtraGuides adds spec.extraGuideURLs' guides to primary, in order,
// for the channels mapped to their ids by hand (owner, 2026-12-14:
// iptv-epg.org's GB and CA guides beside its US one). Only an explicit
// spec.epg.channelID reaches one: their channels join the served guide only
// when wanted, so the AutoMap index built over it (guide.index) gains no
// name the extra guides share with primary, and a channel mapped by name
// keeps its mapping. primary wins every id it holds programmes for.
//
// Each guide is best effort, as the panel's fallback is: a failed fetch
// keeps its last good copy (provider.extras), or adds nothing, and never
// fails the guide. It returns the merged guide, want with the extra guides'
// wanted ids added, and every channel of the extra guides.
func (t *Tuner) withExtraGuides(ctx context.Context, p *provider, cfg Config, primary xmltv.Guide, want map[string]bool, src []wantSource, from time.Time) (xmltv.Guide, map[string]bool, []xmltv.Channel) {
	if len(cfg.ExtraGuideURLs) == 0 {
		return primary, want, nil
	}
	merged := primary
	all := make(map[string]bool, len(want))
	for id := range want {
		all[id] = true
	}
	var every []xmltv.Channel
	for i, tmpl := range cfg.ExtraGuideURLs {
		var g xmltv.Guide
		body, err := t.get(ctx, cfg, cfg.extraGuideURL(tmpl))
		if err == nil {
			g, err = xmltv.ParseFunc(body, func(chans []xmltv.Channel) map[string]bool {
				return explicitIn(chans, src)
			}, from, from.AddDate(0, 0, guideDays+1))
			_ = body.Close()
		}
		p.mu.Lock()
		if err != nil {
			last := p.extras[tmpl]
			p.mu.Unlock()
			logging.FromContext(ctx).Warn("livetv: an extra guide failed; keeping its last good copy", "provider", label(p.key), "guide", i, "kept", last != nil, "err", iptv.RedactError(err))
			if last == nil {
				continue
			}
			g = *last
		} else {
			if p.extras == nil {
				p.extras = map[string]*xmltv.Guide{}
			}
			p.extras[tmpl] = &g
			p.mu.Unlock()
		}
		ids := explicitIn(g.Channels, src)
		merged = fallbackGuide(merged, cutGuide(g, ids))
		for id := range ids {
			all[id] = true
		}
		every = append(every, g.Channels...)
	}
	return merged, all, every
}

// explicitIn is the ids of chans that src names by hand (spec.epg.channelID
// on the provider's guide), never by tvg-id or name.
func explicitIn(chans []xmltv.Channel, src []wantSource) map[string]bool {
	byHand := map[string]bool{}
	for _, s := range src {
		if s.m != nil && s.m.Guide == GuideName {
			byHand[s.m.ChannelID] = true
		}
	}
	out := map[string]bool{}
	for _, c := range chans {
		if byHand[c.ID] {
			out[c.ID] = true
		}
	}
	return out
}

// withUnlisted is chans with every channel of more whose id chans does not
// list, in more's order.
func withUnlisted(chans, more []xmltv.Channel) []xmltv.Channel {
	if len(more) == 0 {
		return chans
	}
	listed := make(map[string]bool, len(chans))
	for _, c := range chans {
		listed[c.ID] = true
	}
	out := slices.Clone(chans)
	for _, c := range more {
		if !listed[c.ID] {
			listed[c.ID] = true
			out = append(out, c)
		}
	}
	return out
}

// withPanelFallback adds the panel's own guide (xmltv.php) to a guideURL's
// for the wanted channels that guide lacks or holds no programme for
// (owner, 2026-10-27: Adult Swim and eight more are not in iptv-epg.org's
// US guide). The panel's half is best effort: a failed fetch keeps the
// last good one, or none, and never fails the guide.
//
// It also returns every channel of the panel's guide, without icons
// (guide.panel), the last good fetch's when this one failed. The wanted ids
// it returns hold every one the panel's channels map src to, with
// programmes or none, so markWantedGuideDue asks for the guide again only
// for a channel src did not name at this fetch, not at each change while the
// panel lacks one or is down.
func (t *Tuner) withPanelFallback(ctx context.Context, p *provider, cfg Config, primary xmltv.Guide, want map[string]bool, src []wantSource, from time.Time) (xmltv.Guide, map[string]bool, []xmltv.Channel) {
	var (
		fb        xmltv.Guide
		fbWant    map[string]bool
		panelWant map[string]bool // every panel id src maps to
		every     []xmltv.Channel
	)
	body, err := t.get(ctx, cfg, cfg.PanelGuideURL())
	if err == nil {
		fb, err = xmltv.ParseFunc(body, func(chans []xmltv.Channel) map[string]bool {
			panelWant = wanted(chans, src)
			fbWant = fallbackWanted(panelWant, primary)
			return fbWant
		}, from, from.AddDate(0, 0, guideDays+1))
		_ = body.Close()
	}
	if err == nil {
		if fbWant == nil {
			panelWant = wanted(fb.Channels, src)
			fbWant = fallbackWanted(panelWant, primary)
		}
		every = withoutIcons(fb.Channels)
		fb = cutGuide(fb, fbWant)
		fb.Channels = t.liveIcons(ctx, fb.Channels, cfg.UserAgent)
	}
	p.mu.Lock()
	if err != nil {
		logging.FromContext(ctx).Warn("livetv: the panel's fallback guide failed; keeping its last good copy", "provider", label(p.key), "err", iptv.RedactError(err))
		if p.panel != nil {
			fb = *p.panel
		}
		every = p.guide.panel
	} else {
		p.panel = &fb
	}
	p.mu.Unlock()
	if err != nil {
		panelWant = wanted(every, src)
	}
	merged := fallbackGuide(primary, fb)
	all := make(map[string]bool, len(want)+len(panelWant))
	for _, ids := range []map[string]bool{want, panelWant} {
		for id := range ids {
			all[id] = true
		}
	}
	for id := range fb.Programmes {
		all[id] = true
	}
	return merged, all, every
}

// withoutIcons is chans with their ids and display names alone: the panel's
// every channel is kept between fetches only to be matched (guide.panel).
func withoutIcons(chans []xmltv.Channel) []xmltv.Channel {
	out := make([]xmltv.Channel, len(chans))
	for i, c := range chans {
		out[i] = xmltv.Channel{ID: c.ID, DisplayNames: c.DisplayNames}
	}
	return out
}

// iconProbeTime bounds one icon's check; iconProbeParallel is how many run
// at once.
const (
	iconProbeTime     = 5 * time.Second
	iconProbeParallel = 8
)

// liveIcons is chans with every icon that does not load blanked: the
// panel's guide links its icons on three hosts, two of them dead
// (2026-10-27: 103.176.90.95 and .118 time out or refuse; .154 serves), and
// PMS shows a dead logo as none, where the playlist's logo would do. Only
// the fallback's channels are checked, a dozen or so per fetch.
func (t *Tuner) liveIcons(ctx context.Context, chans []xmltv.Channel, ua string) []xmltv.Channel {
	out := slices.Clone(chans)
	sem := make(chan struct{}, iconProbeParallel)
	var wg sync.WaitGroup
	for i := range out {
		if out[i].Icon == "" {
			continue
		}
		wg.Add(1)
		go func(c *xmltv.Channel) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if !t.iconLoads(ctx, c.Icon, ua) {
				c.Icon = ""
			}
		}(&out[i])
	}
	wg.Wait()
	return out
}

// iconLoads reports whether u answers an image within iconProbeTime.
func (t *Tuner) iconLoads(ctx context.Context, u, ua string) bool {
	ctx, cancel := context.WithTimeout(ctx, iconProbeTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	resp, err := t.o.Fetch.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	head := make([]byte, 512)
	n, _ := io.ReadFull(io.LimitReader(resp.Body, int64(len(head))), head)
	return resp.StatusCode < 300 && strings.HasPrefix(http.DetectContentType(head[:n]), "image/")
}

// fallbackWanted is want without the channels primary already has
// programmes for.
func fallbackWanted(want map[string]bool, primary xmltv.Guide) map[string]bool {
	out := make(map[string]bool, len(want))
	for id := range want {
		if len(primary.Programmes[id]) == 0 {
			out[id] = true
		}
	}
	return out
}

// cutGuide is g with only the channels and programmes ids names.
func cutGuide(g xmltv.Guide, ids map[string]bool) xmltv.Guide {
	out := xmltv.Guide{Programmes: map[string][]xmltv.Programme{}}
	for _, c := range g.Channels {
		if ids[c.ID] {
			out.Channels = append(out.Channels, c)
		}
	}
	for id, ps := range g.Programmes {
		if ids[id] {
			out.Programmes[id] = ps
		}
	}
	return out
}

// fallbackGuide is primary with fb's channels it does not list and fb's
// programmes for the channels it has none for. primary wins every id it
// holds programmes for.
func fallbackGuide(primary, fb xmltv.Guide) xmltv.Guide {
	out := xmltv.Guide{
		Channels:   slices.Clone(primary.Channels),
		Programmes: make(map[string][]xmltv.Programme, len(primary.Programmes)+len(fb.Programmes)),
	}
	listed := make(map[string]bool, len(primary.Channels))
	for _, c := range primary.Channels {
		listed[c.ID] = true
	}
	for id, ps := range primary.Programmes {
		out.Programmes[id] = ps
	}
	for _, c := range fb.Channels {
		if !listed[c.ID] {
			out.Channels = append(out.Channels, c)
		}
	}
	for id, ps := range fb.Programmes {
		if len(out.Programmes[id]) == 0 {
			out.Programmes[id] = ps
		}
	}
	return out
}

// guideState counts g's channels and programmes.
func guideState(g xmltv.Guide, fetchedAt time.Time) GuideState {
	n := 0
	for _, ps := range g.Programmes {
		n += len(ps)
	}
	return GuideState{Channels: len(g.Channels), Programmes: n, FetchedAt: fetchedAt}
}

// putGuideChannels stores the guide's channel list for the ui's mapping
// dropdown.
func (t *Tuner) putGuideChannels(ctx context.Context, p *provider, chans []xmltv.Channel) {
	rows := make([]livetvstore.GuideChannel, 0, len(chans))
	for _, c := range chans {
		r := livetvstore.GuideChannel{ID: c.ID, Icon: c.Icon}
		if len(c.DisplayNames) > 0 {
			r.DisplayName = c.DisplayNames[0]
		}
		rows = append(rows, r)
	}
	digest, stored := t.storeJSON(ctx, livetvstore.GuideChannelsObject(p.key), rows)
	if t.o.Tables != nil && stored && digest != "" {
		if _, err := t.o.Tables.ReplaceGuideChannels(ctx, tableProvider(p), digest, rows); err != nil {
			logging.FromContext(ctx).Warn("livetv: write the guide channels' rows; the last rows stay", "provider", label(p.key), "err", err)
		}
	}
}

// putJSON stores v as gzip JSON.
func (t *Tuner) putJSON(ctx context.Context, name string, v any) {
	_, _ = t.storeJSON(ctx, name, v)
}

// storeJSON is putJSON with the stored object's digest; false when it was
// not stored.
func (t *Tuner) storeJSON(ctx context.Context, name string, v any) (string, bool) {
	var raw bytes.Buffer
	if err := json.NewEncoder(&raw).Encode(v); err != nil {
		logging.FromContext(ctx).Error("livetv: encode object", "object", name, "err", err)
		return "", false
	}
	return t.storeGzip(ctx, name, raw.Bytes(), "application/json")
}

// putGzip stores b gzipped.
func (t *Tuner) putGzip(ctx context.Context, name string, b []byte, contentType string) {
	_, _ = t.storeGzip(ctx, name, b, contentType)
}

// storeGzip is putGzip with the stored object's digest, as the store
// returned it; false when it was not stored. A tuner with no store stores
// nothing and fails nothing.
func (t *Tuner) storeGzip(ctx context.Context, name string, b []byte, contentType string) (string, bool) {
	if t.o.Store == nil {
		return "", true
	}
	var zb bytes.Buffer
	zw := gzip.NewWriter(&zb)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return t.storeGzipped(ctx, name, zb.Bytes(), contentType)
}

// storeGzipped stores gz, bytes already gzipped, and returns the stored
// object's digest; false when it was not stored.
func (t *Tuner) storeGzipped(ctx context.Context, name string, gz []byte, contentType string) (string, bool) {
	if t.o.Store == nil {
		return "", true
	}
	info, err := t.o.Store.Put(ctx, name, bytes.NewReader(gz), objectMeta(name, contentType))
	if err != nil {
		logging.FromContext(ctx).Warn("livetv: store object", "object", name, "err", err)
		return "", false
	}
	return info.Digest, true
}

// clamp cuts s to the CRD's error bound on a rune boundary.
func clamp(s string) string {
	if len(s) <= maxErrorLen {
		return s
	}
	cut := maxErrorLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
