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
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/iptv/hdhr"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/m3u"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

// defaultDummyMinutes is an unmapped channel's dummy block length.
const defaultDummyMinutes = 60

// What asks for a render, clustarr_livetv_render_requests_total's and
// clustarr_livetv_renders_total's reason label.
const (
	renderConfig     = "config"     // the provider's configuration changed (Apply)
	renderPlaylist   = "playlist"   // a playlist fetch landed
	renderGuide      = "guide"      // a guide fetch landed
	renderAccount    = "account"    // the first account fetch, before any snapshot
	renderGrid       = "grid"       // a Plex grid was stored
	renderPlexLineup = "plexLineup" // the Plex lineup changed
	renderLogos      = "logos"      // channel logos were found
	renderAgain      = "again"      // asked for while a render ran
)

// scheduleRender renders p after Debounce of quiet, but never later than
// five Debounces after the first change, so a stream of edits still renders.
// reason is what asked; the render is counted under the first reason of the
// requests it answers.
func (t *Tuner) scheduleRender(p *provider, reason string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.removed {
		return
	}
	renderRequests.WithLabelValues(label(p.key), reason).Inc()
	now := time.Now()
	if p.renderTimer != nil {
		if now.Sub(p.renderSince) >= 5*t.o.Debounce {
			return
		}
		p.renderTimer.Stop()
	} else {
		p.renderSince = now
		p.renderReason = reason
	}
	p.renderTimer = time.AfterFunc(t.o.Debounce, func() { t.render(p) })
}

// guideFrom is where every guide starts: the day's start, so a guide's ETag
// moves when the guide does, not as its programmes end. cluster-plex reloads
// a DVR's guide on every change of ETag, and each reload rebuilds PMS's
// guide database.
func guideFrom(now time.Time) time.Time { return now.UTC().Truncate(24 * time.Hour) }

// render rebuilds p's lineup, guide and snapshot from its configuration,
// playlist and guide, stores what changed, and notifies a changed snapshot.
// The whole guide is built outside p.mu, which lineups and tunes take: a few
// thousand channels' guide takes seconds. A render that finds a newer one
// started meanwhile drops its result.
func (t *Tuner) render(p *provider) {
	p.mu.Lock()
	p.renderTimer = nil
	if p.removed {
		p.mu.Unlock()
		return
	}
	if p.rendering {
		p.renderAgain = true // the render running picks this up when it ends
		p.mu.Unlock()
		return
	}
	p.rendering = true
	defer t.renderDone(p)
	defer func(start time.Time, provider, reason string) {
		renders.WithLabelValues(provider, reason).Inc()
		renderSeconds.WithLabelValues(provider).Add(time.Since(start).Seconds())
	}(time.Now(), label(p.key), cmp.Or(p.renderReason, renderAgain))
	p.renderReason = ""
	p.renderGen++
	gen := p.renderGen
	cfg, cfgGen := p.cfg, p.cfgGen
	fetched := p.playlistFetched
	last := p.rendered
	placeholders := p.logoPlaceholders // replaced whole, never written in place

	cands := filter.Candidates(p.entries, cfg.Filters)
	candidate := make(map[string]m3u.Entry, len(cands))
	for _, e := range cands {
		candidate[e.Key] = e
	}
	groups := map[string]bool{}
	for _, e := range p.entries {
		if e.Group != "" {
			groups[e.Group] = true
		}
	}

	// The channels alone decide the lineup; the programmes, dropped after
	// each render, are read back below only for the builds.
	loaded := map[string]xmltv.Guide{}
	guideLoaded := p.guide.loaded
	if guideLoaded {
		loaded[GuideName] = p.guide.g
	}
	ix := p.guide.index // built when the guide landed
	if ix == nil {
		ix = xmltv.NewIndex(loaded)
	}
	guideIcons := channelIcons(loaded)
	tw := newTwins(p.entries, cfg.Filters, cfg.Trim)

	chans := slices.Clone(cfg.Channels)
	slices.SortStableFunc(chans, func(a, b ChannelConfig) int {
		if c := xmltv.CompareNumbers(a.Number, b.Number); c != 0 {
			return c
		}
		return strings.Compare(a.Object, b.Object)
	})
	var (
		entries                   []hdhr.LineupEntry
		lineupChans               []xmltv.LineupChannel
		active, unmapped, missing int
	)
	streams := map[string]string{}
	languages := map[string]string{}
	logoSources := map[string]string{}
	playlistLogos := map[string]string{} // the playlist logos channels would show, by entry group
	states := make(map[string]ChannelState, len(chans))
	taken := map[string]bool{}
	var plexChans []plexguide.Channel
	objOf := map[string]string{} // a placed channel's IPTVChannel, by number
	numberOf := make(map[string]string, len(chans))
	for _, ch := range chans {
		numberOf[ch.Object] = ch.Number
	}
	// Before the first playlist no channel is placed: every one would read
	// Missing, and its status flip there and back after each restart.
	for _, ch := range chans {
		if !fetched {
			break
		}
		var st ChannelState
		e, ok := candidate[ch.Key]
		st.Missing = !ok
		if !ch.Active {
			states[ch.Object] = st
			continue
		}
		if st.Missing {
			missing++
			states[ch.Object] = st
			continue
		}
		if taken[ch.Number] {
			st.Duplicate = true
			states[ch.Object] = st
			continue
		}
		taken[ch.Number] = true
		objOf[ch.Number] = ch.Object
		name := firstNonEmpty(ch.Name, e.Name)
		// The enricher classifies by the group, else the lineup category.
		lc := xmltv.LineupChannel{Number: ch.Number, Name: name, TimeshiftMinutes: ch.TimeshiftMinutes, Group: firstNonEmpty(ch.Group, ch.Category)}
		switch {
		case ch.Map != nil:
			m := *ch.Map
			lc.Map = &m
		case ch.DummyMinutes == 0:
			if m, ok := autoMap(ix, e.TvgID, e.Name, tw.of(e), ch.Name); ok {
				lc.Map = &m
			}
		}
		if lc.Map == nil {
			lc.DummyMinutes = ch.DummyMinutes
			if lc.DummyMinutes <= 0 {
				lc.DummyMinutes = defaultDummyMinutes
			}
			unmapped++
			st.Guide = fmt.Sprintf("dummy/%d", lc.DummyMinutes)
		} else {
			st.Guide = lc.Map.Guide + "/" + lc.Map.ChannelID
		}
		// The logo, always a URL PMS fetches itself: the channel's own
		// spec.logo, else its guide channel's icon -- iptv-epg.org's colour
		// logos, or the panel's picon for a channel only the panel's guide
		// holds -- else the playlist's (owner, 2026-10-27: the provider's own
		// images where iptv-epg.org has none). Never the tuner's processed
		// copy (logo.go): PMS 1.43.5 refuses its private and link-local
		// addresses as an image's destination, so no guide logo had ever
		// shown; its route still serves the playlist's logo by number. A
		// playlist logo that is the provider's stand-in for none (the flag
		// argon-tv serves since 2026-12-13, placeholderLogos) is none.
		guideIcon := ""
		if lc.Map != nil {
			guideIcon = guideIcons[lc.Map.Guide][lc.Map.ChannelID]
		}
		playlistLogo := e.Logo
		if placeholders[playlistLogo] {
			playlistLogo = ""
		}
		lc.Logo = firstNonEmpty(ch.Logo, guideIcon, playlistLogo)
		if source := firstNonEmpty(ch.Logo, e.Logo); source != "" {
			logoSources[ch.Number] = source
		}
		if ch.Logo == "" && guideIcon == "" && e.Logo != "" {
			playlistLogos[e.Logo] = e.Group // judged only where nothing else stands
		}
		active++
		entries = append(entries, hdhr.LineupEntry{GuideNumber: ch.Number, GuideName: name, URL: "stream/" + ch.Number})
		streams[ch.Number] = e.URL
		languages[ch.Number] = languageCode(ch.Language)
		lineupChans = append(lineupChans, lc)
		states[ch.Object] = st
		if cfg.Plex != nil || cfg.GuideSources != nil {
			pc := plexguide.Channel{
				Object: ch.Object, Number: ch.Number, Name: name, ChannelID: e.TvgID,
				Station: ch.PlexStation, Off: ch.PlexOff, Timeshifted: ch.TimeshiftMinutes != 0, Prev: ch.PlexPrev,
			}
			if lc.Map != nil {
				pc.ChannelID = lc.Map.ChannelID
			}
			plexChans = append(plexChans, pc)
		}
	}
	// The channels' stations (the Plex native guide design §5.3, over the
	// custom guides' lineups, §5.3 of 2026-11-10): a lineup not yet held
	// keeps the pairings the statuses record, so a restart before the cache
	// or the first fetch moves nobody. A Plex block's map is the cloud
	// lineup's pairing alone; a station's grid feeds its channel only with
	// guide sources configured.
	recorded, cloud := p.pairStations(cfg, plexChans, t.o.Now())
	plexByNumber := map[string]plexguide.Station{}
	for obj, pair := range cloud {
		if pair.Match.OnPlex() {
			plexByNumber[numberOf[obj]] = pair.Station
		}
	}
	gridOf := map[string]string{} // channel number -> its station's grid key
	for obj, pair := range recorded {
		st := states[obj]
		st.Plex = &pair
		states[obj] = st
		if cfg.GuideSources != nil && pair.Match.OnPlex() && pair.Station.GridKey != "" {
			gridOf[numberOf[obj]] = pair.Station.GridKey
		}
	}
	wantGrids := slices.Sorted(maps.Values(gridOf))
	wantGrids = slices.Compact(wantGrids)
	newGrid := false
	for _, k := range wantGrids {
		newGrid = newGrid || !slices.Contains(p.grids.want, k)
	}
	p.grids.want = wantGrids
	plexSnap := p.plexSnapshot()
	from := guideFrom(t.o.Now())
	enricher := t.enricher(p)
	// What the guides are built from, named before any of it is read
	// (rendermemo.go): the lineup as it stands here, before a channel is
	// moved onto a grid.
	in := guideInputs{
		Version: guideBuildVersion, From: from.Unix(), Days: guideDays,
		Channels: slices.Clone(lineupChans), Blocks: cfg.Blocks,
		GuideLoaded: guideLoaded, GuideAt: p.guide.state.FetchedAt.UnixNano(), GridOf: gridOf,
	}
	if p.art != nil && t.o.Search != nil {
		in.Art = p.art.digest()
	}
	p.mu.Unlock()

	if newGrid {
		t.poke() // a station's grid to fetch
	}

	// The same inputs as the last build's are the same guides: nothing is
	// read back and nothing built, and the render takes the record's answer.
	named := false // whether in names all the build reads
	keep := false
	if fetched {
		in.Grids, named = t.gridIdentities(p, wantGrids)
		keep = named && last.serves(in.digest(), cfg.Blocks) && t.stands(p, last, cfg.Blocks)
	}

	if g := loaded[GuideName]; !keep && guideLoaded && fetched && g.Programmes == nil {
		programmes, ok := t.loadProgrammes(p)
		if ok {
			g.Programmes = programmes
			loaded[GuideName] = g
		}
		named = named && ok
	}
	// A channel's programmes come from its first source with any: its
	// station's grid, else its XMLTV mapping, else its dummy guide (the
	// custom-guides design §5.3). Sources are never mixed in a channel.
	var gridByNumber map[string]string
	switch {
	case keep:
		gridByNumber = last.ByNumber
		unmapped -= keepGrids(lineupChans, objOf, gridByNumber, states)
	case fetched && len(wantGrids) > 0:
		var (
			plexG     xmltv.Guide
			gridAdded int
		)
		grids, seen, ok := t.loadGridsSeen(p, wantGrids, from)
		// The record names the grids as the build read them: one stored
		// again between the naming and the read is in the guide.
		in.Grids, named = seen, named && ok
		plexG, gridByNumber, gridAdded = mergeGrids(lineupChans, objOf, gridOf, grids, states)
		unmapped -= gridAdded
		if len(plexG.Programmes) > 0 {
			loaded[plexGuideName] = plexG
		}
	}

	// Split the lineup by block: a channel belongs to the block listing its
	// number, else to the last block starting at or below it (spec §3.1).
	blockEntries, blockChans := splitBlocks(cfg.Blocks, entries, lineupChans)
	var wholeHash string
	blocks := make(map[string]*surface, len(cfg.Blocks))
	blockStates := make([]BlockState, len(cfg.Blocks))
	var built *renderRecord
	switch {
	case keep:
		wholeHash = last.GuideHash
		for _, b := range cfg.Blocks {
			sf := &surface{block: b}
			if b.Lineup == "" {
				sf.guideObject, sf.guideHash = last.Blocks[b.DeviceID].Object, last.Blocks[b.DeviceID].Hash
			}
			blocks[b.DeviceID] = sf
		}
		guideBuilds.WithLabelValues(label(p.key), "kept").Inc()
	case fetched:
		if last != nil && last.Inputs != "" {
			// The record stops naming the store's guides before they are
			// replaced: a process that dies between the two, or a render
			// dropped after its build, must not find the old answer beside
			// the new bytes. (Should this put fail and the process die, the
			// digests the record holds are not the new bytes', and the next
			// render's check of them builds.)
			t.putJSON(t.base, RenderObject(p.key), renderRecord{})
			p.mu.Lock()
			p.rendered = nil
			p.mu.Unlock()
		}
		var stored bool
		built, stored = t.storeGuides(p, cfg, lineupChans, blockChans, loaded, from, enricher, last, blocks)
		wholeHash, built.ByNumber = built.GuideHash, gridByNumber
		built.PlaceholderLogos = slices.Sorted(maps.Keys(placeholders))
		if named && stored {
			built.Inputs = in.digest()
		}
		guideBuilds.WithLabelValues(label(p.key), "built").Inc()
	}
	for i, b := range cfg.Blocks {
		sf := blocks[b.DeviceID]
		if sf == nil {
			sf = &surface{block: b}
			blocks[b.DeviceID] = sf
		}
		sf.entries = blockEntries[i]
		if b.Lineup != "" {
			// A Plex block lists only its paired channels: a channel off Plex
			// is on no device (owner, 2026-11-03: "Drop out of Plex").
			sf.entries = slices.DeleteFunc(slices.Clone(sf.entries), func(e hdhr.LineupEntry) bool {
				_, ok := plexByNumber[e.GuideNumber]
				return !ok
			})
			sf.plexMap, sf.plexMapJSON = plexMap(sf.entries, plexByNumber)
			sf.guideObject, sf.guideHash = "", ""
		}
		if fetched {
			sf.lineupHash = sha(append(hdhr.Lineup(sf.entries), sf.plexMapJSON...))
		}
		blockStates[i] = BlockState{Start: b.Start, DeviceID: b.DeviceID, Active: len(sf.entries), LineupHash: sf.lineupHash, GuideHash: sf.guideHash}
	}
	t.startArtLookups(p) // the titles the builds found no artwork for
	logos := map[string]bool{}
	for _, lc := range lineupChans {
		if lc.Logo != "" {
			logos[lc.Logo] = true
		}
	}
	go t.prefetchLogos(p, logos, playlistLogos)

	p.mu.Lock()
	if p.removed || p.renderGen != gen {
		p.mu.Unlock()
		return
	}
	if wholeHash != "" {
		p.storedGuideHash = wholeHash
	}
	if built != nil {
		p.rendered = built
	}
	p.lineup, p.lineupChans, p.guideFrom = entries, lineupChans, from
	p.guide.g.Programmes = nil // the store's copy serves the next render
	p.ranges = nil
	p.streams, p.languages, p.logoSources = streams, languages, logoSources
	p.blocks = blocks

	pl := p.playlist
	pl.Entries, pl.Groups, pl.Candidates = len(p.entries), len(groups), len(cands)
	pl.NotStored = p.playlistNotStored
	lineup := LineupState{Active: active, Unmapped: unmapped, Missing: missing}
	if len(entries) > 0 {
		lineup.First, lineup.Last = entries[0].GuideNumber, entries[len(entries)-1].GuideNumber
	}
	p.snap = Snapshot{
		PlaylistFetched: fetched,
		Playlist:        pl,
		Guide:           p.guide.state,
		Account:         p.account,
		Lineup:          lineup,
		Blocks:          blockStates,
		GuideHash:       p.storedGuideHash,
		Tuners:          effectiveTuners(cfg, p.account),
		Channels:        states,
		Plex:            plexSnap,
		GuideSources:    p.guideSourcesSnapshot(cfg),
		// The plan this render was built from: what it serves is that
		// plan's, which the provider controller waits for.
		Plan: cfg.Plan,
	}
	if p.cfgGen == cfgGen {
		// A Config that only named another plan arrived while this render
		// ran: what was built is that plan's too.
		p.snap.Plan = p.cfg.Plan
	}
	p.snapGen = cfgGen
	p.grids.byNumber = gridByNumber

	putPlaylist := fetched && p.playlist.Hash != "" && p.playlist.Hash != p.storedPlaylistHash
	var playlistEntries []m3u.Entry
	if putPlaylist {
		p.storedPlaylistHash = p.playlist.Hash
		playlistEntries = p.entries // replaced, never mutated
	}
	plHash, plFetched := p.playlist.Hash, p.playlist.FetchedAt
	notify := p.notified == nil || !reflect.DeepEqual(*p.notified, p.snap)
	if notify {
		n := cloneSnapshot(p.snap)
		p.notified = &n
	}
	p.mu.Unlock()

	if built != nil {
		t.putJSON(t.base, RenderObject(p.key), built)
	}
	if putPlaylist {
		// A playlist that could not be stored is said in the snapshot: the
		// lineup controller plans from the stored one, and must not plan
		// nothing in silence.
		notStored := !t.putPlaylistCache(t.base, p, cfg, plHash, plFetched, playlistEntries)
		p.mu.Lock()
		if !p.removed && p.playlistNotStored != notStored {
			p.playlistNotStored = notStored
			p.snap.Playlist.NotStored = notStored
			n := cloneSnapshot(p.snap)
			p.notified, notify = &n, true
		}
		p.mu.Unlock()
	}
	if notify {
		t.o.Notify(p.key)
	}
}

// storeGuides builds the provider's guide and each block's, stores the
// ones the store does not already hold (the whole guide with its index for
// the ui, a block's under its own object unless it holds the whole lineup,
// which is the same bytes built once), and names each block's object and
// hash in blocks. Nothing built outlives the call: the devices serve the
// guides from the store, and the manager keeps no rendered guide
// (2026-11-03: the whole guide was 32 MB of its heap).
//
// It returns the build's record but for its inputs, and whether every
// object the record names is in the store as built: an object is left
// unwritten only when last, the build before, wrote those bytes and the
// store still holds them under the digest that put returned, never because
// a hash alone is unchanged (a put that failed moved the hash and not the
// store). Everything read here
// to build is in guideInputs (rendermemo.go): a new read is a new field
// there, or a guide the render keeps when it should build.
func (t *Tuner) storeGuides(p *provider, cfg Config, lineupChans []xmltv.LineupChannel, blockChans [][]xmltv.LineupChannel,
	loaded map[string]xmltv.Guide, from time.Time, enricher *xmltv.Enricher, last *renderRecord, blocks map[string]*surface,
) (*renderRecord, bool) {
	build := func(lc []xmltv.LineupChannel, index bool) builtGuide {
		return streamGuide(index, from, func(w io.Writer) error {
			return buildGuide(w, lc, loaded, from, guideDays, enricher)
		})
	}
	if last == nil {
		last = &renderRecord{}
	}
	ok := true
	whole := build(lineupChans, true)
	rec := &renderRecord{GuideHash: whole.hash, Blocks: map[string]blockRecord{}}
	switch {
	case whole.err != nil:
		// Cut short: nothing is stored, the devices keep the guide the
		// store holds, and no record names this build, so the next render
		// builds again.
		t.logger().Warn("livetv: build the guide; the last guide stays", "provider", label(p.key), "err", whole.err)
		rec.GuideHash, rec.GuideDigest, rec.IndexDigest = last.GuideHash, last.GuideDigest, last.IndexDigest
		ok = false
	case last.GuideHash == rec.GuideHash && t.holds(p, livetvstore.GuideObject(p.key), last.GuideDigest) &&
		t.holds(p, livetvstore.GuideIndexObject(p.key), last.IndexDigest):
		rec.GuideDigest, rec.IndexDigest = last.GuideDigest, last.IndexDigest
	default:
		var stored bool
		rec.GuideDigest, stored = t.storeGzipped(t.base, livetvstore.GuideObject(p.key), whole.gz, "application/xml")
		ok = ok && stored
		if whole.indexErr != nil {
			t.logger().Warn("livetv: index the guide; the ui's TV Guide keeps the last index", "provider", label(p.key), "err", whole.indexErr)
			ok = false
		} else {
			rec.IndexDigest, stored = t.storeJSON(t.base, livetvstore.GuideIndexObject(p.key), whole.index)
			ok = ok && stored
		}
	}
	// The guide's rows follow the index the store holds: written when its
	// digest moved, from the build in hand, and once for an index stored
	// before the executor wrote rows (the same digest writes nothing).
	if t.o.Tables != nil && whole.err == nil && whole.indexErr == nil && rec.IndexDigest != "" {
		if _, err := t.o.Tables.ReplaceGuide(t.base, tableProvider(p), rec.IndexDigest, whole.index); err != nil {
			t.logger().Warn("livetv: write the guide's rows; the last rows stay", "provider", label(p.key), "err", err)
		}
	}
	for i, b := range cfg.Blocks {
		sf := &surface{block: b}
		if b.Lineup != "" {
			blocks[b.DeviceID] = sf // a Plex block's guide is Plex's lineup
			continue
		}
		br := blockRecord{}
		if len(blockChans[i]) == len(lineupChans) {
			// A block's channels are the lineup's in its order (a channel
			// no category takes is on no block), so a block as long as it
			// holds all of it, in the same order: the same bytes, built once
			// (the owner's one block had the guide built twice).
			br = blockRecord{Object: livetvstore.GuideObject(p.key), Hash: rec.GuideHash, Digest: rec.GuideDigest}
		} else {
			g := build(blockChans[i], false)
			br = blockRecord{Object: livetvstore.GuideBlockObject(p.key, b.DeviceID), Hash: g.hash}
			if was := last.Blocks[b.DeviceID]; g.err != nil {
				t.logger().Warn("livetv: build a block's guide; its last guide stays", "provider", label(p.key), "device", b.DeviceID, "err", g.err)
				br, ok = was, false
			} else if was.Object == br.Object && was.Hash == br.Hash && t.holds(p, br.Object, was.Digest) {
				br.Digest = was.Digest
			} else {
				var stored bool
				br.Digest, stored = t.storeGzipped(t.base, br.Object, g.gz, "application/xml")
				ok = ok && stored
			}
		}
		sf.guideObject, sf.guideHash = br.Object, br.Hash
		rec.Blocks[b.DeviceID] = br
		blocks[b.DeviceID] = sf
	}
	return rec, ok
}

// builtGuide is one guide as it is stored: the hash of its bytes, the bytes
// gzipped, and (the whole guide's) its index for the ui.
type builtGuide struct {
	hash     string
	gz       []byte
	index    livetvstore.GuideIndex
	indexErr error
	// err is the first failure of the build itself: the builder's, or the
	// stream's. A guide with one is cut short: it is not stored and no
	// record names it.
	err error
}

// streamGuide runs write, which writes one guide, straight into the hash,
// the gzip writer and (index) the indexer, so the guide itself is never
// held: a build held its guide in one growing buffer, 84 to 99 MB of the
// manager's heap at a start (talos, 2026-11-28), to hash, gzip and index it
// afterwards. The hash and the gzipped bytes are those of the buffered
// build.
func streamGuide(index bool, from time.Time, write func(io.Writer) error) builtGuide {
	var (
		out  builtGuide
		zb   bytes.Buffer
		done chan struct{}
		pw   *io.PipeWriter
	)
	h := sha256.New()
	zw := gzip.NewWriter(&zb)
	w := io.MultiWriter(h, zw)
	if index {
		var pr *io.PipeReader
		pr, pw = io.Pipe()
		done = make(chan struct{})
		go func() {
			defer close(done)
			// An indexer that stopped early, or panicked, must not stall
			// the build, whose writes it is the reader of; and it is on
			// its own goroutine, outside the render's recover.
			defer func() { _, _ = io.Copy(io.Discard, pr) }()
			defer func() {
				if r := recover(); r != nil {
					out.indexErr = fmt.Errorf("index the guide: panic: %v", r)
				}
			}()
			out.index, out.indexErr = indexGuide(pr, from)
		}()
		w = io.MultiWriter(h, zw, pw)
	}
	// One buffer in front of the three: the builder writes in small pieces,
	// and each write through a pipe is a hand-off to the indexer.
	bw := bufio.NewWriterSize(w, 256<<10)
	out.err = write(bw)
	if err := bw.Flush(); out.err == nil {
		out.err = err
	}
	if err := zw.Close(); out.err == nil {
		out.err = err
	}
	if index {
		_ = pw.Close()
		<-done
	}
	out.hash, out.gz = hex.EncodeToString(h.Sum(nil)), zb.Bytes()
	return out
}

// indexGuide is livetvstore.IndexGuide; a test holds it.
var indexGuide = livetvstore.IndexGuide

// renderDone ends p's render and schedules the one asked for while it ran.
func (t *Tuner) renderDone(p *provider) {
	p.mu.Lock()
	p.rendering = false
	again := p.renderAgain && !p.removed
	p.renderAgain = false
	p.mu.Unlock()
	if again {
		t.scheduleRender(p, renderAgain)
	}
}

// splitBlocks is the lineup's entries and channels by block: a channel
// belongs to the block listing its number, else to the last block packed
// by number starting at or below it (the first such block when none
// does). A lineup category's block holds its category's numbers alone
// (the custom guides design §5.5): a channel no category's block lists --
// one the ui added a moment ago, before the lineup controller placed it --
// is on no category's device, so with only category blocks it is on none.
func splitBlocks(bs []BlockConfig, entries []hdhr.LineupEntry, chans []xmltv.LineupChannel) ([][]hdhr.LineupEntry, [][]xmltv.LineupChannel) {
	member := map[string]int{}
	for i, b := range bs {
		for _, n := range b.Numbers {
			member[n] = i
		}
	}
	blockOf := func(number string) int {
		if i, ok := member[number]; ok {
			return i
		}
		i := -1
		for j, b := range bs {
			if b.Category == "" && (i < 0 || xmltv.CompareNumbers(b.Start, number) <= 0) {
				i = j
			}
		}
		return i
	}
	outE := make([][]hdhr.LineupEntry, len(bs))
	outC := make([][]xmltv.LineupChannel, len(bs))
	if len(bs) == 0 {
		return outE, outC
	}
	for i, e := range entries {
		bi := blockOf(e.GuideNumber)
		if bi < 0 {
			continue
		}
		outE[bi] = append(outE[bi], e)
		outC[bi] = append(outC[bi], chans[i])
	}
	return outE, outC
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// buildGuide is xmltv.BuildGuide; a test holds it to see the render's lock.
var buildGuide = xmltv.BuildGuideWith
