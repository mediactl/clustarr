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
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/iptv"
	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

// languageCode is a Config or ChannelConfig language as the relay declares
// it: ISO 639-2's three letters, or "" for none or an unknown code.
func languageCode(s string) string {
	if iso, ok := iptv.ISO6392(s); ok {
		return iso
	}
	return ""
}

// GuideName is the name the provider's one guide, Config.GuideURL's,
// goes by in channel mappings (xmltv.Mapping.Guide).
const GuideName = livetvstore.GuideName

// Config is one provider as the IPTVProvider controller resolves it: its
// credentials already read, its channels already listed. The tuner never
// reads the cluster.
type Config struct {
	Key types.NamespacedName
	// Blocks are the provider's devices, as the controller packed them (Live
	// TV spec §3.1): each serves the active channels whose numbers it holds,
	// at its DeviceEndpoint.
	Blocks []BlockConfig
	// Type is "Xtream" (or "") for an Xtream Codes account, "M3U" for a
	// plain playlist URL with no panel (the direct-tuners and ui design
	// §5.7).
	Type string
	// Server is the Xtream Codes panel's root, scheme and host[:port],
	// without a trailing slash; empty for an M3U provider.
	Server string
	// PlaylistURLTemplate is an M3U provider's playlist URL, a template
	// that may name {username} and {password}.
	PlaylistURLTemplate string
	Username, Password  string
	// GuideURL is spec.guideURL, a template that may name {username} and
	// {password}; empty is the panel's xmltv.php (Config.GuideSource). With
	// it set, the panel's guide is still fetched, for the channels this one
	// lacks (fallbackGuide).
	GuideURL string
	// Tuners overrides the account's max_connections; 0 uses it.
	Tuners    int
	UserAgent string
	// Every is how often the playlist, the guide and the account are fetched
	// again, and how old a cached one may be at a restart.
	Every   time.Duration
	Filters []filter.Rule
	// Trim are the strings the lineup planner trims from channel names
	// (spec.lineup); unused until the lineup is planned in the tuner.
	Trim []string
	// GuideSources is spec.guideSources, its token read; nil fetches no Plex
	// grids.
	GuideSources *GuideSourcesConfig
	Channels     []ChannelConfig
	Buffer       int
	Linger       time.Duration
	// Language is the language, as a BCP-47 or ISO 639-2 code, the relay
	// declares for an audio or subtitle track whose program map names none
	// or an undetermined one; empty declares nothing.
	Language string
	// Refresh is the clustarr.io/livetv-refresh annotation's value. A new
	// value makes every source of the provider due now (spec §5.1).
	Refresh string
	// Plex is spec.plexGuide, its token read: the tuner fetches the lineup
	// and pairs the channels with it (the Plex native guide design §5.2);
	// nil for a provider on the XMLTV guide alone.
	Plex *PlexConfig
	// UserAgents is spec.stream.userAgents: one User-Agent per concurrent
	// stream, which caps the tuners at its length; empty sends every stream
	// UserAgent.
	UserAgents []string
}

// PlexConfig is spec.plexGuide as the controller resolves it. Enabled is
// the controller's to act on (its blocks); the tuner fetches and pairs
// either way, so a dry run shows the pairing.
type PlexConfig struct {
	LineupID, Token string
	// TokenError is why there is no Token (its Secret or key missing): no
	// lineup is fetched, and the snapshot says why.
	TokenError string
	Enabled    bool
}

// BlockConfig is one block: one emulated HDHomeRun, served at its
// DeviceEndpoint on the livetv Service, which Plex is given directly.
type BlockConfig struct {
	Start, DeviceID, FriendlyName string
	// Numbers are the block's active channel numbers.
	Numbers []string
	// Lineup is a Plex block's cloud lineup (status.blocks[].lineup): the
	// block lists only its paired channels, serves plexmap.json and no
	// guide. Empty for a block on the XMLTV guide.
	Lineup string
	// Category is the lineup category the block holds (status.blocks[].category).
	Category string
}

// DeviceEndpoint is the path a block's device is served under on the
// livetv Service, /hdhr/<deviceID>: DeviceIDs are unique across the
// cluster, so the id alone names one block of one provider.
func DeviceEndpoint(deviceID string) string { return "/hdhr/" + deviceID }

// ChannelConfig is one IPTVChannel. Map nil with DummyMinutes > 0 is an
// explicit dummy guide; Map nil with DummyMinutes 0 is mapped by tvg-id or
// display name, else a 60-minute dummy.
type ChannelConfig struct {
	Object, Key, Number, Name, Group, Logo string
	Active                                 bool
	Map                                    *xmltv.Mapping
	DummyMinutes, TimeshiftMinutes         int
	// Language replaces the audio language the channel's stream declares;
	// empty takes Config.Language, which only fills a missing one.
	Language string
	// PlexStation and PlexOff are spec.epg.plex; PlexPrev the pairing its
	// status records, which the next pairing keeps (plexguide.Prev).
	PlexStation string
	PlexOff     bool
	// Category is the channel's lineup category (spec.category, else the
	// plan's); empty is none.
	Category string
	PlexPrev plexguide.Prev
}

// m3u is an M3U provider: a playlist URL, no panel and no account.
func (c Config) m3u() bool { return c.Type == "M3U" }

// PlaylistURL is the live playlist: an M3U provider's URL with the
// credentials put in, else the panel's get.php in m3u_plus, streams as
// MPEG-TS.
func (c Config) PlaylistURL() string {
	if c.m3u() {
		return expandURL(strings.TrimSpace(c.PlaylistURLTemplate), c.Username, c.Password)
	}
	return c.endpoint("get.php") + "&output=ts&type=m3u_plus"
}

// GuideSource is the guide the tuner fetches: Config.GuideURL with the
// account's credentials put in, else the panel's xmltv.php; "" for an M3U
// provider naming no guide, whose channels take dummy guides.
func (c Config) GuideSource() string {
	if c.GuideURL == "" {
		if c.m3u() {
			return ""
		}
		return c.PanelGuideURL()
	}
	return expandURL(strings.TrimSpace(c.GuideURL), c.Username, c.Password)
}

// PanelGuideURL is the panel's own XMLTV guide, xmltv.php: the guide when
// no GuideURL is set, else the fallback for channels that one lacks.
func (c Config) PanelGuideURL() string { return c.endpoint("xmltv.php") }

// guideFingerprint names the guide a cache was fetched from without
// carrying a credential: the panel's account, or the configured URL as
// written (its placeholders unexpanded) with the panel's guide as its
// fallback.
func guideFingerprint(c Config) string {
	src := "panel\x00" + accountFingerprint(c)
	if c.GuideURL != "" {
		src = "url+panel\x00" + strings.TrimSpace(c.GuideURL) + "\x00" + accountFingerprint(c)
	}
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:8])
}

// AccountURL is the panel's account report.
func (c Config) AccountURL() string { return c.endpoint("player_api.php") }

// StreamsURL is the panel's list of live streams, which names each
// stream's guide channel.
func (c Config) StreamsURL() string { return c.AccountURL() + "&action=get_live_streams" }

func (c Config) endpoint(file string) string {
	return c.Server + "/" + file + "?username=" + url.QueryEscape(c.Username) + "&password=" + url.QueryEscape(c.Password)
}

// What the tuner knows of a provider is livetvstatus's, the form the Live TV
// executor publishes it in (ADR-0025 part 8): these names stay for the
// tuner's own code and its callers.
type (
	Snapshot          = livetvstatus.Snapshot
	GuideSourcesState = livetvstatus.GuideSourcesState
	PlexState         = livetvstatus.PlexState
	PlaylistState     = livetvstatus.PlaylistState
	GuideState        = livetvstatus.GuideState
	AccountState      = livetvstatus.AccountState
	LineupState       = livetvstatus.LineupState
	BlockState        = livetvstatus.BlockState
	ChannelState      = livetvstatus.ChannelState
)

// GuideSourcesConfig is spec.guideSources with its token read: the Plex
// lineups whose grids the tuner fetches, the token (TokenError why there is
// none), how often, and the calls per second (spec.guideSources.plex.rate).
type GuideSourcesConfig struct {
	Lineups    []string
	Token      string
	TokenError string
	Refresh    time.Duration
	Rate       int
}
