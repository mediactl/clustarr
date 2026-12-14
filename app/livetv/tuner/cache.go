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
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/m3u"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// The placeholders a cached stream URL carries for the account's
// credentials.
const (
	placeholderUsername = "{username}"
	placeholderPassword = "{password}"
)

// cachedGuide is the guide object: every channel, the programmes of the
// channels the lineup wanted, and which those were.
type cachedGuide struct {
	FetchedAt time.Time `json:"fetchedAt"`
	// Source is the guide's guideFingerprint; a cache from another source
	// is served but fetched again at once. Empty (before 2026-10-27) is the
	// panel's.
	Source string   `json:"source,omitempty"`
	Wanted []string `json:"wanted"`
	// Programmes counts Guide's programmes, so a start reads the object's
	// channels alone (cachedGuideHead). Absent before 2026-11-28.
	Programmes *int        `json:"programmes,omitempty"`
	Guide      xmltv.Guide `json:"guide"`
	// Panel is every channel of the panel's own guide beside a guideURL's,
	// without icons (guide.panel). Absent before 2026-12-14.
	Panel []xmltv.Channel `json:"panel,omitempty"`
}

// cachedGuideHead is cachedGuide without its programmes, which are most of
// it: a start decoded them all (88 MB of the manager's heap at +3 minutes
// on talos, 2026-11-28) for a first render that, with nothing changed,
// builds no guide; a render that builds reads them back (loadProgrammes).
type cachedGuideHead struct {
	FetchedAt  time.Time `json:"fetchedAt"`
	Source     string    `json:"source,omitempty"`
	Wanted     []string  `json:"wanted"`
	Programmes *int      `json:"programmes,omitempty"`
	Guide      struct {
		Channels []xmltv.Channel
	} `json:"guide"`
	Panel []xmltv.Channel `json:"panel,omitempty"`
}

// accountFingerprint names the account a cache belongs to without
// carrying its credentials.
func accountFingerprint(c Config) string {
	source := c.Server
	if c.m3u() {
		source = "m3u\x00" + strings.TrimSpace(c.PlaylistURLTemplate)
	}
	sum := sha256.Sum256([]byte(source + "\x00" + c.Username))
	return hex.EncodeToString(sum[:8])
}

// templateURL is raw with each path segment and query value equal to the
// account's username or password replaced by its placeholder; false when
// raw cannot be parsed or names a credential any other way (userinfo).
func templateURL(raw, user, pass string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return "", false
	}
	path, query, _ := strings.Cut(strings.TrimPrefix(raw, u.Scheme+"://"+u.Host), "?")
	segs := strings.Split(path, "/")
	for i, s := range segs {
		switch {
		case s == "":
		case s == user || s == url.PathEscape(user):
			segs[i] = placeholderUsername
		case s == pass || s == url.PathEscape(pass):
			segs[i] = placeholderPassword
		}
	}
	out := u.Scheme + "://" + u.Host + strings.Join(segs, "/")
	if query != "" {
		pairs := strings.Split(query, "&")
		for i, kv := range pairs {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			switch {
			case v == "":
			case v == url.QueryEscape(user):
				pairs[i] = k + "=" + placeholderUsername
			case v == url.QueryEscape(pass):
				pairs[i] = k + "=" + placeholderPassword
			}
		}
		out += "?" + strings.Join(pairs, "&")
	}
	return out, true
}

// expandURL is templateURL undone for user and pass.
func expandURL(tmpl, user, pass string) string {
	path, query, hasQuery := strings.Cut(tmpl, "?")
	path = strings.NewReplacer(placeholderUsername, url.PathEscape(user), placeholderPassword, url.PathEscape(pass)).Replace(path)
	if !hasQuery {
		return path
	}
	query = strings.NewReplacer(placeholderUsername, url.QueryEscape(user), placeholderPassword, url.QueryEscape(pass)).Replace(query)
	return path + "?" + query
}

// cachePlaylist is entries as the playlist object holds them; false when an
// entry's stream URL cannot be templated, which caches nothing rather than
// a credential.
func cachePlaylist(c Config, hash string, fetchedAt time.Time, entries []m3u.Entry) (livetvstore.Playlist, bool) {
	out := livetvstore.Playlist{Account: accountFingerprint(c), Hash: hash, FetchedAt: fetchedAt, Entries: make([]livetvstore.PlaylistEntry, 0, len(entries))}
	for _, e := range entries {
		tmpl, ok := templateURL(e.URL, c.Username, c.Password)
		if !ok {
			return livetvstore.Playlist{}, false
		}
		out.Entries = append(out.Entries, livetvstore.PlaylistEntry{
			Key: e.Key, Name: e.Name, Group: e.Group, TvgID: e.TvgID, GuideID: e.GuideID, TvgName: e.TvgName, Logo: e.Logo,
			URL: tmpl, UserAgent: e.UserAgent,
		})
	}
	return out, true
}

// loadCache starts a provider the tuner has not served before from its
// cached playlist and guide: each is served at once, and fetched again
// only once it is older than c.Every. A cache that is missing, unreadable
// or another account's is passed over, and the source is fetched now.
func (t *Tuner) loadCache(p *provider, c Config) {
	if t.o.Store == nil {
		return
	}
	now := t.o.Now()
	var pl livetvstore.Playlist
	if t.readJSON(livetvstore.PlaylistObject(p.key), &pl) && pl.Account == accountFingerprint(c) && len(pl.Entries) > 0 {
		entries := make([]m3u.Entry, 0, len(pl.Entries))
		for _, e := range pl.Entries {
			entries = append(entries, m3u.Entry{
				Key: e.Key, Name: e.Name, Group: e.Group, TvgID: e.TvgID, GuideID: e.GuideID, TvgName: e.TvgName, Logo: e.Logo,
				URL: expandURL(e.URL, c.Username, c.Password), UserAgent: e.UserAgent,
			})
		}
		p.mu.Lock()
		p.entries, p.playlistFetched = entries, true
		p.playlist.Hash, p.playlist.FetchedAt = pl.Hash, pl.FetchedAt
		p.storedPlaylistHash = pl.Hash
		// The rows of a playlist stored before the executor wrote rows
		// come from the stored one, at the start; the same hash writes
		// nothing.
		t.tablePlaylist(t.base, p, pl)
		p.playlistDue, p.playlistNext = false, pl.FetchedAt.Add(c.Every)
		if !p.playlistNext.After(now) {
			p.playlistDue = true
		}
		p.mu.Unlock()
	}
	var h cachedGuideHead
	if t.readJSON(livetvstore.GuideCacheObject(p.key), &h) {
		g := xmltv.Guide{Channels: h.Guide.Channels}
		state := GuideState{Channels: len(g.Channels), FetchedAt: h.FetchedAt}
		if h.Programmes != nil {
			state.Programmes = *h.Programmes
		} else {
			// An object written before it carried its count: read whole
			// once more, until the next fetch writes it again.
			var whole cachedGuide
			if t.readJSON(livetvstore.GuideCacheObject(p.key), &whole) {
				state.Programmes = guideState(whole.Guide, h.FetchedAt).Programmes
			}
		}
		wanted := make(map[string]bool, len(h.Wanted))
		for _, id := range h.Wanted {
			wanted[id] = true
		}
		next := h.FetchedAt.Add(c.Every)
		ix := guideIndex(g)
		var panelIx *xmltv.Index
		if len(h.Panel) > 0 {
			panelIx = guideIndex(xmltv.Guide{Channels: h.Panel})
		}
		p.mu.Lock()
		source := h.Source
		if source == "" {
			source = guideFingerprint(Config{Server: c.Server, Username: c.Username})
		}
		due := !next.After(now) || source != guideFingerprint(c)
		p.guide = guide{g: g, loaded: true, index: ix, wanted: wanted, panel: h.Panel, panelIndex: panelIx, next: next, due: due, state: state}
		p.mu.Unlock()
	}
	// The last guide build: the first render takes its answer when nothing
	// the guides are built from has changed (rendermemo.go), and the store
	// holds the guide it names.
	var rec renderRecord
	if t.readJSON(RenderObject(p.key), &rec) && rec.Inputs != "" && rec.GuideHash != "" {
		p.mu.Lock()
		p.rendered, p.storedGuideHash = &rec, rec.GuideHash
		p.logoPlaceholders = setOf(rec.PlaceholderLogos)
		p.mu.Unlock()
	}
}

// guideIndex is g's AutoMap index, kept with the guide (guide.index).
func guideIndex(g xmltv.Guide) *xmltv.Index {
	return xmltv.NewIndex(map[string]xmltv.Guide{GuideName: g})
}

// loadProgrammes reads a provider's parsed programmes back from the guide
// cache object: a render drops them once it has built the guides, so the
// manager keeps only the guide's channels between renders.
func (t *Tuner) loadProgrammes(p *provider) (map[string][]xmltv.Programme, bool) {
	var g cachedGuide
	if !t.readJSON(livetvstore.GuideCacheObject(p.key), &g) {
		t.logger().Warn("livetv: the guide cache object cannot be read; the guide is built without programmes until the next fetch", "provider", label(p.key))
		return nil, false
	}
	return g.Guide.Programmes, true
}

// readGzip reads the gzip object name back whole, at most
// livetvstore.MaxObjectBytes.
func (t *Tuner) readGzip(ctx context.Context, name string) ([]byte, bool) {
	if t.o.Store == nil {
		return nil, false
	}
	_, rc, err := t.o.Store.Get(ctx, name)
	if err != nil {
		logging.FromContext(ctx).Warn("livetv: read object", "object", name, "err", err)
		return nil, false
	}
	defer func() { _ = rc.Close() }()
	zr, err := gzip.NewReader(io.LimitReader(rc, livetvstore.MaxObjectBytes))
	if err != nil {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(zr, livetvstore.MaxObjectBytes))
	if err != nil {
		logging.FromContext(ctx).Warn("livetv: read object", "object", name, "err", err)
		return nil, false
	}
	return b, true
}

// readJSON decodes the gzip JSON object name into v.
func (t *Tuner) readJSON(name string, v any) bool {
	_, rc, err := t.o.Store.Get(t.base, name)
	if err != nil {
		return false
	}
	defer func() { _ = rc.Close() }()
	return livetvstore.Decode(rc, v) == nil
}

// putPlaylistCache stores the playlist object for a fetched playlist, and
// reports whether there was one to store: false when an entry's stream URL
// cannot be templated, which stores nothing rather than a credential.
func (t *Tuner) putPlaylistCache(ctx context.Context, p *provider, c Config, hash string, fetchedAt time.Time, entries []m3u.Entry) bool {
	pl, ok := cachePlaylist(c, hash, fetchedAt, entries)
	if !ok {
		logging.FromContext(ctx).Warn("livetv: a stream URL names the account another way; the playlist is not cached, and the lineup controller, which plans from the stored playlist, plans nothing for the provider", "provider", label(p.key))
		return false
	}
	t.putJSON(ctx, livetvstore.PlaylistObject(p.key), pl)
	t.tablePlaylist(ctx, p, pl)
	return true
}

// tablePlaylist writes pl as p's playlist rows, by its hash: nothing when
// they are its already, or when the tuner writes no rows.
func (t *Tuner) tablePlaylist(ctx context.Context, p *provider, pl livetvstore.Playlist) {
	if t.o.Tables == nil {
		return
	}
	if _, err := t.o.Tables.ReplacePlaylist(ctx, tableProvider(p), pl.Hash, pl); err != nil {
		logging.FromContext(ctx).Warn("livetv: write the playlist's rows; the last rows stay", "provider", label(p.key), "err", err)
	}
}

// tableProvider is p as the rows name it.
func tableProvider(p *provider) tables.Provider {
	return tables.Provider{Namespace: p.key.Namespace, Name: p.key.Name}
}

// putGuideCache stores the guide object for a fetched guide.
func (t *Tuner) putGuideCache(ctx context.Context, p *provider, cfg Config, g xmltv.Guide, want map[string]bool, panel []xmltv.Channel, fetchedAt time.Time) {
	ids := make([]string, 0, len(want))
	for id := range want {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	n := guideState(g, fetchedAt).Programmes
	t.putJSON(ctx, livetvstore.GuideCacheObject(p.key), cachedGuide{FetchedAt: fetchedAt, Source: guideFingerprint(cfg), Wanted: ids, Programmes: &n, Guide: g, Panel: panel})
}
