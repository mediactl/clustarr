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

// Package livetvstatus is what the Live TV executor tells the manager of
// each IPTVProvider (ADR-0025 part 8; the executor design of 2026-12-02,
// §3): the tuner's snapshot of the provider, as one record in a bucket of
// its own. The executor is the bucket's only writer and writes when the
// snapshot changes, never per render; the manager's three IPTV controllers
// read the record where they once asked the tuner in their own process.
package livetvstatus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/records"
)

const (
	// Kind is the kind a record's item names.
	Kind = "IPTVProvider"
	// MaxValue is the bucket's value limit: a record is never larger.
	MaxValue = int(events.LiveTVStatusMaxValueSize)
	// headroom is what a record's header and counters may add to its
	// snapshot's JSON.
	headroom = 2 << 10
)

// Snapshot is what the tuner knows of a provider, for the controllers'
// status.
type Snapshot struct {
	PlaylistFetched bool          `json:"playlistFetched,omitempty"`
	Playlist        PlaylistState `json:"playlist"`
	Guide           GuideState    `json:"guide"`
	Account         AccountState  `json:"account"`
	Lineup          LineupState   `json:"lineup"`
	// Blocks are each block's lineup and guide, in the config's blocks'
	// order.
	Blocks []BlockState `json:"blocks,omitempty"`
	// GuideHash is the whole lineup's guide's (the range path's xmltv.xml,
	// which a single DVR over every block loads); empty until a render has
	// built it.
	GuideHash string `json:"guideHash,omitempty"`
	// Tuners is the relay's limit: the config's tuners, else the account's
	// max_connections, else 1.
	Tuners      int `json:"tuners,omitempty"`
	TunersInUse int `json:"tunersInUse,omitempty"`
	// Channels is keyed by IPTVChannel object name.
	Channels map[string]ChannelState `json:"channels,omitempty"`
	// Plex is the Plex lineup the tuner holds, for a provider with one
	// configured.
	Plex PlexState `json:"plex"`
	// GuideSources is the Plex grid fetch loop's state.
	GuideSources GuideSourcesState `json:"guideSources"`
	// Plan is the digest of the plan the last render was built from (the
	// Config's Plan): the provider controller publishes a planned block only
	// once the render of that plan serves it. Empty before a render, and for
	// a Config no plan record carried.
	Plan string `json:"plan,omitempty"`
}

// GuideSourcesState is what the grid fetch loop holds: lineups, stations and
// grids counted, when it last fetched, the rate limit's end, and the last
// failure.
type GuideSourcesState struct {
	Lineups   int       `json:"lineups,omitempty"`
	Stations  int       `json:"stations,omitempty"`
	Grids     int       `json:"grids,omitempty"`
	FetchedAt time.Time `json:"fetchedAt,omitzero"`
	HoldUntil time.Time `json:"holdUntil,omitzero"`
	Error     string    `json:"error,omitempty"`
}

// PlexState is the Plex lineup held: Loaded once one was fetched or read
// from the cache, Error the last fetch's failure (the last good one kept).
type PlexState struct {
	LineupID  string    `json:"lineupID,omitempty"`
	Title     string    `json:"title,omitempty"`
	Stations  int       `json:"stations,omitempty"`
	FetchedAt time.Time `json:"fetchedAt,omitzero"`
	Error     string    `json:"error,omitempty"`
	Loaded    bool      `json:"loaded,omitempty"`
}

// PlaylistState describes the playlist served. NotStored is the tuner
// having a playlist it could not store (a stream URL names the account in a
// way it cannot template out): the lineup controller plans from the stored
// playlist, so it plans nothing for the provider.
type PlaylistState struct {
	NotStored  bool      `json:"notStored,omitempty"`
	Entries    int       `json:"entries,omitempty"`
	Groups     int       `json:"groups,omitempty"`
	Candidates int       `json:"candidates,omitempty"`
	FetchedAt  time.Time `json:"fetchedAt,omitzero"`
	Hash       string    `json:"hash,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// GuideState describes the guide served.
type GuideState struct {
	Channels   int       `json:"channels,omitempty"`
	Programmes int       `json:"programmes,omitempty"`
	FetchedAt  time.Time `json:"fetchedAt,omitzero"`
	Error      string    `json:"error,omitempty"`
}

// AccountState is the panel's report of the account (player_api.php).
type AccountState struct {
	Status         string    `json:"status,omitempty"`
	ExpiresAt      time.Time `json:"expiresAt,omitzero"`
	MaxConnections int       `json:"maxConnections,omitempty"`
	Active         int       `json:"active,omitempty"`
	FetchedAt      time.Time `json:"fetchedAt,omitzero"`
	Error          string    `json:"error,omitempty"`
}

// LineupState counts the rendered lineup; First and Last are the numbers
// its active channels span.
type LineupState struct {
	Active   int    `json:"active,omitempty"`
	Unmapped int    `json:"unmapped,omitempty"`
	Missing  int    `json:"missing,omitempty"`
	First    string `json:"first,omitempty"`
	Last     string `json:"last,omitempty"`
}

// BlockState is one block's rendered lineup and guide. A change in a hash
// tells cluster-plex to save that DVR's map or reload its guide.
type BlockState struct {
	Start string `json:"start,omitempty"`
	// DeviceID is the device the render serves the block at: the status
	// names a block's device only once it is served (a Plex block takes a
	// device of its own at the same start as the XMLTV block it replaces).
	DeviceID   string `json:"deviceID,omitempty"`
	Active     int    `json:"active,omitempty"`
	LineupHash string `json:"lineupHash,omitempty"`
	GuideHash  string `json:"guideHash,omitempty"`
}

// ChannelState is one channel's place in the lineup. Guide is the mapping
// used: "<guide>/<channelID>", "dummy/<minutes>", or "" when the channel is
// not in the lineup.
type ChannelState struct {
	Missing   bool   `json:"missing,omitempty"`
	Duplicate bool   `json:"duplicate,omitempty"`
	Guide     string `json:"guide,omitempty"`
	// Plex is the channel's pairing with the provider's Plex lineup; nil
	// without one, or before the lineup is held.
	Plex *plexguide.Pairing `json:"plex,omitempty"`
}

// ChannelView is one channel as the tuner last rendered it.
type ChannelView struct {
	State ChannelState
	// Listed is the channel being in the render; PlaylistFetched is the
	// render having had a playlist. Before the first one nothing is listed.
	Listed, PlaylistFetched bool
}

// Record is one provider's snapshot as the executor last published it.
type Record struct {
	schema.RecordHeader
	// ObservedAt is when the executor wrote the record.
	ObservedAt time.Time `json:"observedAt"`
	// Digest is the published report's: an equal one is not written again.
	Digest   string   `json:"digest"`
	Snapshot Snapshot `json:"snapshot"`
	// PlanError is why the executor has not applied the provider's plan on
	// record (a Secret it cannot read, a plan version it does not know);
	// empty when it has. The snapshot is then of what it still serves.
	PlanError string `json:"planError,omitempty"`
	// ChannelsDropped counts the channels cut from Snapshot.Channels, the
	// last by name, to keep the record under MaxValue. The snapshot's
	// counts are the whole lineup's.
	ChannelsDropped int `json:"channelsDropped,omitempty"`
}

// Spec is clustarr-livetv-status's protocol: one record per IPTVProvider,
// keyed Key(provider uid), written by the Live TV executor and read by the
// manager's IPTV controllers.
func Spec() records.Spec[*Record] {
	return records.Spec[*Record]{
		Remediation: "livetv-status",
		Bucket:      events.BucketLiveTVStatus,
		Schema:      "livetv.Status.v1",
		MaxValue:    MaxValue,
		New:         func() *Record { return &Record{} },
		KeyOf: func(r *Record) (string, string) {
			if r.Item == nil {
				return "", ""
			}
			return r.Item.UID, ""
		},
	}
}

// Key is a provider's record key.
func Key(providerUID string) string { return events.RecordKey(providerUID) }

// Read is the record published for a provider; ok is false when there is
// none.
func Read(ctx context.Context, r *records.Reader[*Record], providerUID string) (Record, bool, error) {
	rec, _, ok, err := r.Get(ctx, Key(providerUID))
	if err != nil || !ok {
		return Record{}, false, err
	}
	return *rec, true, nil
}

// Publisher writes each provider's snapshot when it changes. It is the
// executor's, and safe for concurrent use.
type Publisher struct {
	W *records.Writer[*Record]
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// OnWritten, when set, is told of each record written: its provider and
	// how many channels it had to leave out (0 for none).
	OnWritten func(ctx context.Context, provider schema.Ref, channelsDropped int)

	mu sync.Mutex
	// last is the digest of the whole report last offered for each provider.
	last map[string]string
}

// Report is what the executor says of a provider: the tuner's snapshot of
// it, and why its plan on record is not applied, if it is not.
type Report struct {
	Snapshot  Snapshot
	PlanError string
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

// Publish writes rep as provider's record unless the record already holds
// it: written is whether it wrote. A snapshot whose channels would take the
// record over MaxValue is published with the last of them, by name, left
// out and counted; rep itself is not changed. Nothing is written on a
// timer: the bucket keeps a record until the next one.
func (p *Publisher) Publish(ctx context.Context, provider schema.Ref, rep Report) (written bool, err error) {
	if provider.UID == "" {
		return false, fmt.Errorf("livetvstatus: publish %s/%s: the provider has no uid", provider.Namespace, provider.Name)
	}
	now := p.now()
	raw, err := json.Marshal(rep.Snapshot)
	if err != nil {
		return false, fmt.Errorf("livetvstatus: encode %s/%s: %w", provider.Namespace, provider.Name, err)
	}
	whole := digest(raw, rep.PlanError)
	p.mu.Lock()
	last, seen := p.last[provider.UID]
	p.mu.Unlock()
	if seen && last == whole {
		return false, nil
	}
	kept, dropped, raw, err := fit(rep.Snapshot, raw)
	if err != nil {
		return false, fmt.Errorf("livetvstatus: encode %s/%s: %w", provider.Namespace, provider.Name, err)
	}
	sum := digest(raw, rep.PlanError)
	verdict, err := p.W.Update(ctx, Key(provider.UID), func(cur *Record, ok bool) (*Record, bool) {
		if ok && cur.Digest == sum && cur.ChannelsDropped == dropped {
			return cur, false
		}
		seq := now.UnixMilli()
		if ok && cur.Seq >= seq {
			seq = cur.Seq + 1
		}
		return &Record{
			RecordHeader: schema.RecordHeader{
				Item: &schema.ItemRef{Kind: Kind, Ref: provider}, Seq: seq,
				State: records.StateAnswered, AnsweredAt: &now,
			},
			ObservedAt: now, Digest: sum, Snapshot: kept, PlanError: rep.PlanError, ChannelsDropped: dropped,
		}, true
	})
	if err != nil {
		return false, err
	}
	p.mu.Lock()
	if p.last == nil {
		p.last = map[string]string{}
	}
	p.last[provider.UID] = whole
	p.mu.Unlock()
	if verdict == records.Wrote && p.OnWritten != nil {
		p.OnWritten(ctx, provider, dropped)
	}
	return verdict == records.Wrote, nil
}

// Forget drops what the Publisher remembers of a provider that is gone.
func (p *Publisher) Forget(providerUID string) {
	p.mu.Lock()
	delete(p.last, providerUID)
	p.mu.Unlock()
}

// digest names a report: its snapshot's JSON and its plan error.
func digest(snapshot []byte, planError string) string {
	h := sha256.New()
	h.Write(snapshot)
	h.Write([]byte{0})
	h.Write([]byte(planError))
	return hex.EncodeToString(h.Sum(nil))
}

// fit is s with as many of its channels, first by name, as keep its JSON
// (raw) within the record's budget, and how many were left out.
func fit(s Snapshot, raw []byte) (kept Snapshot, dropped int, keptRaw []byte, err error) {
	budget := MaxValue - headroom
	if len(raw) <= budget {
		return s, 0, raw, nil
	}
	names := make([]string, 0, len(s.Channels))
	for name := range s.Channels {
		names = append(names, name)
	}
	slices.Sort(names)
	cut := func(n int) (Snapshot, []byte, error) {
		c := s
		c.Channels = make(map[string]ChannelState, n)
		for _, name := range names[:n] {
			c.Channels[name] = s.Channels[name]
		}
		b, err := json.Marshal(c)
		return c, b, err
	}
	// The most names whose snapshot fits: none always does, unless the
	// snapshot without a channel is itself over the budget, which is then
	// the writer's refusal to report.
	lo, hi := 0, len(names)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		_, b, err := cut(mid)
		if err != nil {
			return Snapshot{}, 0, nil, err
		}
		if len(b) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	kept, keptRaw, err = cut(lo)
	return kept, len(names) - lo, keptRaw, err
}
