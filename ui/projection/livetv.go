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

package projection

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

// The Live TV pages' rows (the direct-tuners and ui design 2026-10-27
// §5.4, §5.5): built per page read from the providers and channels the
// data service answers (ADR-0028) and the tuner's objects in the store,
// which the caller reads and hands in as lookups. Pure, so a page's every
// case is tested without a cluster or a bus.

// The words of a provider's and a channel's state the rows read, as the
// manager writes them.
const (
	ConditionReady          = "Ready"
	ConditionValid          = "Valid"
	ConditionPlexGuideReady = "PlexGuideReady"
	ReasonMissing           = "Missing"
	ReasonTooMany           = "TooMany"
	// ProviderTypeXtream is a provider's type when it names none;
	// ProviderTypeM3U a plain playlist's.
	ProviderTypeXtream = "Xtream"
	ProviderTypeM3U    = "M3U"
	// DefaultChannelNumberStart is the first number of a provider that
	// names none.
	DefaultChannelNumberStart = 1000
)

// ProviderKey names a provider and the namespace it is in: the key of its
// objects in the Live TV store.
type ProviderKey struct{ Namespace, Name string }

// LiveTVInputs is what the rows are built from: the providers and channels
// of one namespace.
type LiveTVInputs struct {
	Namespace string
	Providers []*pb.IptvProvider
	Channels  []*pb.IptvChannel
	// Playlist answers a provider's playlist entry for a key; false when
	// the playlist lacks it or is not loaded.
	Playlist func(provider ProviderKey, key string) (livetvstore.PlaylistEntry, bool)
	// GuideLogo answers the logo the guide index gives an active channel
	// (the one Plex is given), "" when none.
	GuideLogo func(provider ProviderKey, number string) string
}

// ConditionOf is the condition of conds of a type; nil for none.
func ConditionOf(conds []*pb.Condition, kind string) *pb.Condition {
	for _, c := range conds {
		if c.GetType() == kind {
			return c
		}
	}
	return nil
}

// ProviderType is a provider's type, Xtream when it names none.
func ProviderType(p *pb.IptvProvider) string {
	if t := p.GetType(); t != "" {
		return t
	}
	return ProviderTypeXtream
}

// ProviderEnabled is a provider's enabled, true when unset.
func ProviderEnabled(p *pb.IptvProvider) bool { return p.Enabled == nil || p.GetEnabled() }

// ChannelNumberStart is a provider's first channel number, 1000 when
// unset.
func ChannelNumberStart(p *pb.IptvProvider) int32 {
	if p.ChannelNumberStart == nil {
		return DefaultChannelNumberStart
	}
	return p.GetChannelNumberStart()
}

// PlexLineupID is the 24-hex id of the Plex lineup a provider pairs with,
// its lineup:// prefix and #title cut.
func PlexLineupID(p *pb.IptvProvider) string {
	id := strings.TrimPrefix(p.GetPlexGuide().GetLineup(), "lineup://tv.plex.providers.epg.cloud/")
	id, _, _ = strings.Cut(id, "#")
	return id
}

// ChannelRow is one IPTVChannel on the Channels page.
type ChannelRow struct {
	Namespace, Name, Provider, Key, TvgID string
	// Generation is the metadata.generation an edit from the page names
	// (actions.ChannelEdit).
	Generation int64
	// Number and the name, group and logo the channel goes by: its
	// overrides, else the playlist's. Logo is the source URL; LogoPath the
	// ui's route to the tuner's stored copy of it, "" without a logo.
	Number, DisplayName, Group, Logo, LogoPath string
	// EPG is the spec's guide choice: "" automatic, "dummy", or a guide
	// channel id; Guide is the mapping in use (status.guide).
	EPG, Guide string
	// Active is spec.active; Ready its Ready condition; Missing a channel
	// whose key the provider's playlist no longer has.
	Active, Ready, Missing, NameOverridden bool
	Reason, Message                        string
	// BlockStart and Owner are the Plex block a ready channel is in, and
	// the cluster-plex installation holding it; StreamURL the tuner's
	// <block uri>/stream/<number>.
	BlockStart, Owner, StreamURL string
	// PlexGuide is the provider pairing its channels with a Plex lineup
	// (spec.plexGuide); PlexOn its blocks being on it (enabled), so only a
	// paired channel is in a block.
	PlexGuide, PlexOn bool
	// PlexChoice is spec.epg.plex: "" automatic, "off", or a station.
	PlexChoice string
	// Plex is the channel's pairing (status.plex); nil before the tuner
	// paired it.
	Plex *pb.ChannelPlexState

	// The automatic lineup (the custom-guides design §5.7). LineupOn is
	// the provider's spec.lineup enabled, which numbers its channels;
	// DryRun its categories planned and not applied.
	LineupOn, DryRun bool
	// Category, Rule, LineupName and LineupNumber are what the lineup
	// controller decided for the channel (status.lineup), LineupName its
	// DisplayName under an applied lineup when no name overrides it, as the
	// tuner serves it; DuplicateOf the
	// channel a duplicate was left out for, as its number and name when it
	// is a channel, else its playlist key; Dropped why the plan left the
	// channel out, which the ui fills from the stored plan.
	Category, Rule, LineupName, LineupNumber, DuplicateOf, Dropped string
	// CategoryOverride is spec.category: nil automatic, "" off, else a
	// category's name. Categories are the override's choices, the
	// provider's status.categories, which the ui fills from the stored
	// plan in a dry run.
	CategoryOverride *string
	Categories       []string
	// Source is the guide source in use: status.guide's first segment
	// (plex, xmltv, panel or dummy), "" on none.
	Source string
	// LineupColumns is the table's Category and Source columns, shown when
	// some provider has spec.lineup or spec.guideSources: the same on every
	// row, so a row rendered alone has the table's cells.
	LineupColumns bool
}

// InLineup is a channel whose provider plans its category: an enabled
// lineup or a dry run.
func (r ChannelRow) InLineup() bool { return r.LineupOn || r.DryRun }

// OnPlex is a channel paired with a station of its provider's Plex lineup.
func (r ChannelRow) OnPlex() bool {
	m := r.Plex.GetMatch()
	return r.Plex != nil && (m == pb.ChannelPlexMatch_CHANNEL_PLEX_MATCH_MANUAL || m == pb.ChannelPlexMatch_CHANNEL_PLEX_MATCH_AUTOMATIC)
}

// LiveTVChannels is every channel's row, by number, then provider.
func LiveTVChannels(in LiveTVInputs) []ChannelRow {
	providers := map[string]*pb.IptvProvider{}
	for _, p := range in.Providers {
		providers[p.GetId()] = p
	}
	columns := false
	categories := map[string][]string{}
	for name, p := range providers {
		columns = columns || p.GetLineup() != nil || p.GetGuideSources() != nil
		for _, c := range p.GetState().GetCategories() {
			categories[name] = append(categories[name], c.GetName())
		}
	}
	rows := make([]ChannelRow, 0, len(in.Channels))
	for _, ch := range in.Channels {
		provider := ch.GetProvider()
		pkey := ProviderKey{Namespace: in.Namespace, Name: provider}
		var pe livetvstore.PlaylistEntry
		if in.Playlist != nil {
			pe, _ = in.Playlist(pkey, ch.GetKey())
		}
		st := ch.GetState()
		r := ChannelRow{
			Namespace: in.Namespace, Name: ch.GetId(), Generation: ch.GetGeneration(), Provider: provider,
			Key: ch.GetKey(), TvgID: pe.TvgID, Number: ch.GetNumber(),
			DisplayName:    firstOf(ch.GetName(), pe.Name, ch.GetKey()),
			NameOverridden: ch.GetName() != "",
			Group:          firstOf(ch.GetGroup(), pe.Group),
			Active:         ch.GetActive(), Guide: st.GetGuide(),
		}
		if e := ch.GetEpg(); e != nil {
			r.EPG = e.GetChannelId()
			if e.GetDummy() {
				r.EPG = "dummy"
			}
			if x := e.GetPlex(); x != nil {
				r.PlexChoice = x.GetStation()
				if x.GetOff() {
					r.PlexChoice = "off"
				}
			}
		}
		r.Plex = st.GetPlex()
		if c := ConditionOf(st.GetConditions(), ConditionReady); c != nil {
			r.Ready, r.Reason, r.Message = c.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_TRUE, c.GetReason(), c.GetMessage()
			r.Missing = c.GetReason() == ReasonMissing
		}
		guideLogo := ""
		if r.Active && in.GuideLogo != nil {
			guideLogo = in.GuideLogo(pkey, r.Number)
		}
		r.Logo = firstOf(guideLogo, ch.GetLogo(), pe.Logo)
		if r.Logo != "" {
			r.LogoPath = LogoPath(pkey, r.Logo)
		}
		p := providers[provider]
		if g := p.GetPlexGuide(); g != nil {
			r.PlexGuide, r.PlexOn = true, g.GetEnabled()
		}
		r.LineupColumns = columns
		r.Source, _, _ = strings.Cut(r.Guide, "/")
		if l := p.GetLineup(); l != nil {
			r.LineupOn = l.GetEnabled()
			r.DryRun = !r.LineupOn && len(l.GetCategories()) > 0
			r.CategoryOverride, r.Categories = ch.Category, categories[provider]
			if l := st.GetLineup(); l != nil {
				r.Category, r.Rule, r.LineupName, r.LineupNumber, r.DuplicateOf = l.GetCategory(), l.GetRule(), l.GetName(), l.GetNumber(), l.GetDuplicateOf()
				// An applied lineup's channel goes by its trimmed name
				// unless the person named it (the tuner's rule).
				if r.LineupOn && !r.NameOverridden && l.GetName() != "" {
					r.DisplayName = l.GetName()
				}
			}
		}
		if p != nil && r.Active && r.Ready && (!r.PlexOn || r.OnPlex()) {
			if b, ok := BlockOf(p.GetState().GetBlocks(), r.Number); ok {
				r.BlockStart, r.Owner = b.GetStart(), b.GetOwner()
				if b.GetUri() != "" {
					r.StreamURL = b.GetUri() + "/stream/" + r.Number
				}
			}
		}
		rows = append(rows, r)
	}
	nameDuplicates(rows)
	slices.SortStableFunc(rows, func(a, b ChannelRow) int {
		if c := xmltv.CompareNumbers(a.Number, b.Number); c != 0 {
			return c
		}
		return strings.Compare(a.Namespace+"/"+a.Provider+"/"+a.Name, b.Namespace+"/"+b.Provider+"/"+b.Name)
	})
	return rows
}

// nameDuplicates names each duplicate's winner by its channel's number and
// name, when the winner is a channel of the same provider; its key stands
// otherwise.
func nameDuplicates(rows []ChannelRow) {
	type ref struct{ ns, provider, key string }
	byKey := map[ref]int{}
	for i, r := range rows {
		byKey[ref{r.Namespace, r.Provider, r.Key}] = i
	}
	for i := range rows {
		if d := rows[i].DuplicateOf; d != "" {
			if w, ok := byKey[ref{rows[i].Namespace, rows[i].Provider, d}]; ok {
				rows[i].DuplicateOf = strings.TrimSpace(rows[w].Number + " " + rows[w].DisplayName)
			}
		}
	}
}

// BlockOf is the block number belongs to: the last whose start is at or
// below it (Live TV spec §3.1).
func BlockOf(blocks []*pb.TunerBlock, number string) (*pb.TunerBlock, bool) {
	var out *pb.TunerBlock
	for _, b := range blocks {
		if xmltv.CompareNumbers(b.GetStart(), number) <= 0 && (out == nil || xmltv.CompareNumbers(out.GetStart(), b.GetStart()) < 0) {
			out = b
		}
	}
	return out, out != nil
}

// LogoPath is the ui's route to provider's stored copy of the logo at
// source (livetvstore.LogoObject), which the browser fetches instead of
// the logo's own host (ADR-0011).
func LogoPath(provider ProviderKey, source string) string {
	name := livetvstore.LogoObjectOf(provider.Namespace, provider.Name, source)
	return "/livetv/logo/" + provider.Namespace + "/" + provider.Name + "/" + name[strings.LastIndex(name, "/")+1:]
}

// SourceRow is one IPTVProvider on the M3U/EPG Manager: its playlist, its
// guide and its blocks.
type SourceRow struct {
	Namespace, Name, Type, Server string
	Enabled, Ready                bool
	// Reason and Message are the Ready condition's, or Valid's when the
	// spec is refused.
	Reason, Message          string
	TunersTotal, TunersInUse int32
	AccountStatus            string
	Expires                  *time.Time
	// ExpiresSoon is an account expiring within a week.
	ExpiresSoon                         bool
	Entries, Groups, Candidates, Active int32
	Updated                             *time.Time
	PlaylistError, AccountError         string
	// GuideSource is spec.guideURL as written, its placeholders
	// unexpanded, else the panel's <server>/xmltv.php with no query:
	// never a credential. GuideFallback is the panel's guide filling the
	// channels a guideURL's lacks.
	GuideSource                    string
	GuideFallback                  bool
	GuideChannels, GuideProgrammes int32
	GuideUpdated                   *time.Time
	GuideError                     string
	Blocks                         []BlockRow
	// Plex is the provider's Plex lineup (status.plexGuide) when spec names
	// one; PlexOn its channels being on it, PlexLineup the lineup as spec
	// names it.
	Plex                    *pb.PlexGuideState
	PlexOn                  bool
	PlexLineup              string
	PlexReason, PlexMessage string
	// GuideSources is the Plex grid source (status.guideSources.plex) when
	// spec.guideSources.plex names one: its lineups, stations, grids, last
	// fetch, rate-limit hold and error; GuideSourcesHeld its hold lasting
	// past now.
	GuideSources     *pb.PlexSourceState
	GuideSourcesHeld bool
	// Categories are the lineup's category blocks (status.categories).
	Categories []*pb.CategoryState
}

// BlockRow is one of a provider's blocks: one Plex DVR.
type BlockRow struct {
	Start, First, Last, DeviceID, URI, FriendlyName, Owner, LineupHash, GuideHash string
	Channels, MapBytes                                                            int32
}

// expiresSoonWithin is how close an account's expiry is shown in bold.
const expiresSoonWithin = 7 * 24 * time.Hour

// LiveTVSources is every provider of namespace's row, by name.
func LiveTVSources(namespace string, providers []*pb.IptvProvider, now time.Time) []SourceRow {
	rows := make([]SourceRow, 0, len(providers))
	for _, p := range providers {
		st := p.GetState()
		r := SourceRow{
			Namespace: namespace, Name: p.GetId(), Type: ProviderType(p), Server: p.GetServer(),
			Enabled: ProviderEnabled(p),
		}
		if c := ConditionOf(st.GetConditions(), ConditionReady); c != nil {
			r.Ready, r.Reason, r.Message = c.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_TRUE, c.GetReason(), c.GetMessage()
		}
		if c := ConditionOf(st.GetConditions(), ConditionValid); c != nil && c.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_FALSE {
			r.Reason, r.Message = c.GetReason(), c.GetMessage()
		}
		if t := st.GetTuners(); t != nil {
			r.TunersTotal, r.TunersInUse = t.GetTotal(), t.GetInUse()
		}
		if a := st.GetAccount(); a != nil {
			r.AccountStatus, r.AccountError = a.GetStatus(), a.GetError()
			if e := TimeOf(a.GetExpiresAt()); e != nil {
				r.Expires, r.ExpiresSoon = e, e.Sub(now) < expiresSoonWithin
			}
		}
		if pl := st.GetPlaylist(); pl != nil {
			r.Entries, r.Groups, r.Candidates, r.PlaylistError = pl.GetEntries(), pl.GetGroups(), pl.GetCandidates(), pl.GetError()
			r.Updated = TimeOf(pl.GetFetchedAt())
		}
		if l := st.GetLineup(); l != nil {
			r.Active = l.GetActive()
		}
		m3u := ProviderType(p) == ProviderTypeM3U
		if m3u {
			// The playlist URL's host alone: its path and query may name
			// the account.
			if u, err := url.Parse(p.GetPlaylistUrl()); err == nil {
				r.Server = u.Host
			}
		} else {
			r.GuideSource = strings.TrimRight(p.GetServer(), "/") + "/xmltv.php"
		}
		if g := strings.TrimSpace(p.GetGuideUrl()); g != "" {
			r.GuideSource, r.GuideFallback = g, !m3u
		}
		if g := st.GetGuide(); g != nil {
			r.GuideChannels, r.GuideProgrammes, r.GuideError = g.GetChannels(), g.GetProgrammes(), g.GetError()
			r.GuideUpdated = TimeOf(g.GetFetchedAt())
		}
		if g := p.GetPlexGuide(); g != nil {
			r.PlexOn, r.PlexLineup = g.GetEnabled(), PlexLineupID(p)
			r.Plex = st.GetPlexGuide()
			if r.Plex == nil {
				r.Plex = &pb.PlexGuideState{}
			}
			if c := ConditionOf(st.GetConditions(), ConditionPlexGuideReady); c != nil {
				r.PlexReason, r.PlexMessage = c.GetReason(), c.GetMessage()
			}
		}
		if p.GetGuideSources().GetPlex() != nil {
			r.GuideSources = &pb.PlexSourceState{}
			if src := st.GetGuideSources().GetPlex(); src != nil {
				r.GuideSources = src
			}
			hold := TimeOf(r.GuideSources.GetHoldUntil())
			r.GuideSourcesHeld = hold != nil && hold.After(now)
		}
		r.Categories = st.GetCategories()
		for _, b := range st.GetBlocks() {
			r.Blocks = append(r.Blocks, BlockRow{
				Start: b.GetStart(), First: b.GetFirst(), Last: b.GetLast(), DeviceID: b.GetDeviceId(), URI: b.GetUri(), FriendlyName: b.GetFriendlyName(),
				Owner: b.GetOwner(), LineupHash: short(b.GetLineupHash()), GuideHash: short(b.GetGuideHash()), Channels: b.GetChannels(), MapBytes: b.GetMapBytes(),
			})
		}
		rows = append(rows, r)
	}
	slices.SortFunc(rows, func(a, b SourceRow) int { return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name) })
	return rows
}

func firstOf(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func short(hash string) string {
	if len(hash) > 8 {
		return hash[:8]
	}
	return hash
}

// TimeOf is a message's time as a *time.Time in UTC, nil when unset.
func TimeOf(t *timestamppb.Timestamp) *time.Time {
	if t == nil {
		return nil
	}
	u := t.AsTime().UTC()
	return &u
}
