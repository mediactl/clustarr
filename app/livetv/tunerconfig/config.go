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

// Package tunerconfig is the tuner's configuration as data: the Config the
// manager's IPTVProvider controller builds, and the plan record it travels
// in to the Live TV executor (ADR-0025 part 8). It links neither the tuner
// nor a controller, so both binaries hold it.
package tunerconfig

import (
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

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
	// ExtraGuideURLs is spec.extraGuideURLs, templates as GuideURL: further
	// guides fetched beside it, for the channels whose ChannelConfig.Map
	// names one of their ids (withExtraGuides).
	ExtraGuideURLs []string `json:",omitempty"`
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
	// Plan is the digest of the plan record the Config came from (Plan.
	// Digest), which the tuner's snapshot names once a render was built from
	// it; empty for a Config no record carried.
	Plan string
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
