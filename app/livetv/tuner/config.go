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

	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/iptv"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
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
// reads the cluster. It is tunerconfig's Config, the form a plan record
// carries, under the tuner's own name for the methods the tuner gives it.
type Config tunerconfig.Config

// The parts of a Config, and the path a block's device is served under.
type (
	PlexConfig         = tunerconfig.PlexConfig
	BlockConfig        = tunerconfig.BlockConfig
	ChannelConfig      = tunerconfig.ChannelConfig
	GuideSourcesConfig = tunerconfig.GuideSourcesConfig
)

// DeviceEndpoint is the path a block's device is served under on the
// livetv Service.
func DeviceEndpoint(deviceID string) string { return tunerconfig.DeviceEndpoint(deviceID) }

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

// extraGuideURL is one of Config.ExtraGuideURLs with the account's
// credentials put in.
func (c Config) extraGuideURL(tmpl string) string {
	return expandURL(strings.TrimSpace(tmpl), c.Username, c.Password)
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
	// Only a provider naming extra guides adds them: every other cache
	// keeps the fingerprint it was written under.
	for _, u := range c.ExtraGuideURLs {
		src += "\x00extra\x00" + strings.TrimSpace(u) //nolint:perfsprint // a handful of URLs, once per Apply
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
