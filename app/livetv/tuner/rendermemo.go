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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

// A render's cost is its guides: of a start's first render on talos
// (2026-11-28) the build was all of the CPU (32 of 40 s sampled, the
// enricher 27 of them) and reading the grids and the guide's programmes
// back was 170 MB of the manager's heap, to store the bytes the store
// already held. So a render names what its guides are built from before it
// reads any of it, and builds only when that differs from what the last
// build was made of; the last build's answer is an object in the Live TV
// store, so the first render after a start serves it (ADR-0025, part 8).

// guideBuildVersion is the guide build's code, in guideInputs: raise it
// with any change to what xmltv.BuildGuideWith, its Enricher or
// livetvstore.IndexGuide write for the same inputs, or a provider serves
// its last guide until the day turns. TestGuideBuildVersionMovesWithItsOutput
// fails when the bytes move and this has not.
const guideBuildVersion = 1

// RenderObject is the clustarr-livetv object recording a provider's last
// guide build.
func RenderObject(key types.NamespacedName) string {
	return events.LiveTVMetaKindRender + "/" + key.Namespace + "/" + key.Name
}

// renderRecord is the last guide build: what it was built from, and what a
// render that finds the same takes in its place.
type renderRecord struct {
	// Inputs is the build's guideInputs digest; empty for a build that
	// could not name all it read, which nothing matches.
	Inputs string `json:"inputs"`
	// GuideHash is the whole guide's hash; GuideDigest and IndexDigest the
	// store's digests of the guide object and of its index, as their puts
	// returned them; Blocks each XMLTV block's guide, by device id.
	GuideHash   string                 `json:"guideHash,omitempty"`
	GuideDigest string                 `json:"guideDigest,omitempty"`
	IndexDigest string                 `json:"indexDigest,omitempty"`
	Blocks      map[string]blockRecord `json:"blocks,omitempty"`
	// ByNumber is the grid key whose programmes each channel took, by
	// channel number (mergeGrids' answer).
	ByNumber map[string]string `json:"byNumber,omitempty"`
	// PlaceholderLogos are the playlist logos the build took for none
	// (placeholderLogos), so a start's first render leaves out what the last
	// build did before a logo pass has judged them again, and builds
	// nothing new.
	PlaceholderLogos []string `json:"placeholderLogos,omitempty"`
}

// blockRecord is one block's guide: its object, the hash of its bytes, and
// the store's digest of the object as its put returned it.
type blockRecord struct {
	Object string `json:"object"`
	Hash   string `json:"hash"`
	Digest string `json:"digest,omitempty"`
}

// guideInputs is everything the guides of one render are built from. Two
// renders with equal inputs build the same bytes, so the second builds
// none. A new read in storeGuides, mergeGrids, loadGrids or the Enricher is
// a new field here.
type guideInputs struct {
	Version int `json:"version"`
	// From and Days are the guide's window, From in Unix seconds.
	From int64 `json:"from"`
	Days int   `json:"days"`
	// Channels is the lineup before any channel is moved onto a grid, in
	// its order; Blocks how it is split.
	Channels []xmltv.LineupChannel `json:"channels"`
	Blocks   []BlockConfig         `json:"blocks"`
	// GuideAt names the XMLTV guide's fetch, in Unix nanoseconds (a time
	// read back from the cache object is the same instant in another
	// zone): its programmes are the guide cache object that fetch wrote.
	GuideLoaded bool  `json:"guideLoaded"`
	GuideAt     int64 `json:"guideAt"`
	// GridOf is each channel's station's grid key, by number; Grids each
	// wanted grid's stored identity, "" for one with no object.
	GridOf map[string]string `json:"gridOf"`
	Grids  map[string]string `json:"grids"`
	// Art is the programme artwork the Enricher answers from; "" when the
	// tuner cannot search.
	Art string `json:"art"`
}

// digest is in's identity; "" when it cannot be encoded, which nothing
// matches.
func (in guideInputs) digest() string {
	b, err := json.Marshal(in)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// serves reports whether r answers a render of inputs over blocks: the same
// inputs, and a guide for every XMLTV block.
func (r *renderRecord) serves(inputs string, blocks []BlockConfig) bool {
	if r == nil || inputs == "" || r.Inputs != inputs || r.GuideHash == "" {
		return false
	}
	for _, b := range blocks {
		if b.Lineup != "" {
			continue // a Plex block's guide is Plex's lineup
		}
		if rec, ok := r.Blocks[b.DeviceID]; !ok || rec.Object == "" || rec.Hash == "" {
			return false
		}
	}
	return true
}

// stands reports whether the store holds what r names, as r's build left
// it: the whole guide, its index and each XMLTV block's guide, each there
// under the digest its put returned. A put that failed, an object another
// path removed, or a record that outlived the bytes it names (its emptying
// before a build failed, and the build died) each build again. One
// metadata read an object, no content.
func (t *Tuner) stands(p *provider, r *renderRecord, blocks []BlockConfig) bool {
	if t.o.Store == nil {
		return true // nothing is served from a store
	}
	want := map[string]string{
		livetvstore.GuideObject(p.key):      r.GuideDigest,
		livetvstore.GuideIndexObject(p.key): r.IndexDigest,
	}
	for _, b := range blocks {
		if b.Lineup == "" {
			want[r.Blocks[b.DeviceID].Object] = r.Blocks[b.DeviceID].Digest
		}
	}
	for name, digest := range want {
		if !t.holds(p, name, digest) {
			t.logger().Info("livetv: the store does not hold a guide as the last build left it; the guides are built",
				"provider", label(p.key), "object", name)
			return false
		}
	}
	return true
}

// holds reports whether the store's object name is the one a put returned
// digest for; false for no digest, no object, or a store that cannot say.
func (t *Tuner) holds(p *provider, name, digest string) bool {
	if digest == "" || t.o.Store == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(t.base, gridReadTimeout)
	defer cancel()
	info, err := t.o.Store.Info(ctx, name)
	if err != nil && !errors.Is(err, events.ErrObjectNotFound) {
		t.logger().Warn("livetv: ask for a guide object's state", "provider", label(p.key), "object", name, "err", err)
	}
	return err == nil && info.Digest == digest
}

// identity names a stored grid: its digest, else (a store that reports
// none) when it was written.
func (o gridObject) identity() string {
	if o.digest != "" {
		return o.digest
	}
	return "at:" + o.at.UTC().Format(time.RFC3339Nano)
}

// gridIdentities is each of keys' stored identity, "" for a grid with no
// object, without reading one. It is the store's word for each, asked at
// every render (a metadata read a grid, no content): what the fetch pass
// believes it stored is not the store -- a pass whose configuration was
// replaced keeps nothing of what it had already put. A grid the pass found
// nothing for is "" unasked, as loadGrids does not read it. ok is false
// when a grid's state cannot be told, and the render builds.
func (t *Tuner) gridIdentities(p *provider, keys []string) (map[string]string, bool) {
	out := make(map[string]string, len(keys))
	var ask []string
	p.mu.Lock()
	for _, k := range keys {
		_, stored := p.grids.fetched[k]
		_, settled := p.grids.retry[k]
		if t.o.Store == nil || (!stored && settled) {
			out[k] = ""
			continue
		}
		ask = append(ask, k)
	}
	p.mu.Unlock()
	if len(ask) == 0 {
		return out, true
	}
	found := map[string]gridObject{}
	for _, k := range ask {
		ctx, cancel := context.WithTimeout(t.base, gridReadTimeout)
		info, err := t.o.Store.Info(ctx, livetvstore.GridObject(p.key, k))
		cancel()
		switch {
		case err == nil:
			found[k] = gridObject{at: info.ModTime, digest: info.Digest}
			out[k] = found[k].identity()
		case errors.Is(err, events.ErrObjectNotFound):
			out[k] = ""
		default:
			t.logger().Warn("livetv: ask for a Plex grid's state; the guide is built", "provider", label(p.key), "grid", k, "err", err)
			return nil, false
		}
	}
	p.mu.Lock()
	if p.grids.fetched == nil {
		p.grids.fetched = map[string]gridObject{}
	}
	for k, o := range found {
		// As a read's find is kept (loadGrids): its age decides the fetch
		// pass's next ask of a grid not seen since the start.
		if f, known := p.grids.fetched[k]; !known || f.digest == "" {
			p.grids.fetched[k] = o
		}
	}
	p.mu.Unlock()
	return out, true
}

// digest names the artwork the Enricher answers from: every title with a
// poster (a title looked up and not found builds the same guide as one not
// looked up yet), not when it was looked up. An answer's age is left out,
// so a poster that expires (after 30 days) leaves the guide at its next
// build, which the day's turn is at the latest.
func (a *programmeArt) digest() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.digestOf == a.gen && a.digestSum != "" {
		return a.digestSum
	}
	keys := make([]string, 0, len(a.entries))
	for k, e := range a.entries {
		if e.URL != "" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	h := sha256.New()
	for _, k := range keys {
		e := a.entries[k]
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(e.URL))
		h.Write([]byte{0})
		h.Write([]byte(e.Kind))
		h.Write([]byte{0})
	}
	a.digestOf, a.digestSum = a.gen, hex.EncodeToString(h.Sum(nil))
	return a.digestSum
}
