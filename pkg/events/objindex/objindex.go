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

// Package objindex is a read-only, in-memory index of one object-store
// bucket, kept current by a single ObjectStore.Watch (artwork design §B.8 as
// amended 2026-10-07, "The index"). The ui serves /art from it: a lookup, a
// synced flag that says when a miss may be trusted, and a stream of digest
// changes for the SSE art event.
//
// It reopens its watch when the channel closes (after a backoff of 1 s
// doubling to 30 s, reset by a successful replay) and when the bucket's
// creation time changes, which is how it notices a bucket deleted and
// created again under a running watch: nats.go's ordered consumer skips
// such a bucket silently (research E9). A reopen builds the new map aside
// and swaps it in at the replay's end, so lookups keep answering from the
// old map meanwhile.
//
// An entry keeps the object's metadata as one encoded string (meta.go):
// its keys are numbers from a table every index shares, its values the
// bytes themselves, and Lookup builds the map a caller reads. On talos an
// artwork object's metadata is about fifteen pairs whose keys are the same
// twenty-character strings everywhere; as a map per object, with the keys
// and values decoded from the watch held by it, an object cost about 1.4
// KiB (24,799 objects held 34.5 MiB, 2026-12-02). Encoded it costs about
// 750 bytes, the name and the digest included (TestAnEntryCostsUnderAKiB).
//
// It writes nothing and imports only pkg/events (and logging), so ui/ may
// import it.
package objindex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unique"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// Entry is what the index knows of one live object.
type Entry struct {
	Digest      string
	Size        int64
	ContentType string // the Content-Type header
	ModTime     time.Time
	// Metadata is the object's metadata map, built for this caller by the
	// Lookup or change that returned it: nil when the object has none.
	Metadata map[string]string
	// Blob is the key of the object's bytes in the blob store (ADR-0029).
	Blob string
}

// Change is one name whose digest changed; NewDigest is "" on a delete and
// OldDigest "" for a name the index did not hold. Metadata is the object's
// metadata after the change, or before a delete -- what names the item it
// belongs to (ADR-0019 S26), built for the change. Under WithMetadataChanges a metadata-only change (a SetMeta)
// is a Change with OldDigest equal to NewDigest.
type Change struct {
	Name, OldDigest, NewDigest string
	Metadata                   map[string]string
}

// Option configures an Index.
type Option func(*Index)

// WithMetadataChanges makes a metadata-only change (a SetMeta: the same
// digest, other metadata) a Change too. The manager's index needs it: the
// item key renders status from the metadata, and a backfill changes only
// that (ADR-0019 D13). The ui's, which serves bytes by digest, does not.
func WithMetadataChanges() Option {
	return func(x *Index) { x.metaChanges = true }
}

// WithCheckEvery sets how often the index compares the bucket's creation
// time (ObjectStore.Created, one read of the index bucket's state); 60 s by
// default.
func WithCheckEvery(d time.Duration) Option {
	return func(x *Index) {
		if d > 0 {
			x.checkEvery = d
		}
	}
}

const (
	defaultCheckEvery = 60 * time.Second
	minBackoff        = time.Second
	maxBackoff        = 30 * time.Second
	// unreplayedBackoff is the least wait after a watch that ended before
	// its replay did. The server may still be at work on that watch: on
	// talos a watch of the artwork bucket that timed out at its creation
	// was asked for again after 1, 2 and 4 s, each a whole read of the
	// bucket on some server (2026-11-17).
	unreplayedBackoff = 10 * time.Second
	// subscriberBuffer is each subscriber's channel size. A full subscriber
	// loses changes rather than block the index.
	subscriberBuffer = 256
)

// Index is a read-only index of one bucket. Build it with New and run it
// with Run.
type Index struct {
	store       events.ObjectStore
	checkEvery  time.Duration
	metaChanges bool

	mu      sync.RWMutex
	entries map[string]stored
	synced  bool

	subMu sync.Mutex
	subs  map[chan Change]struct{}
}

// New returns an index of store. It holds nothing until Run's first replay
// ends.
func New(store events.ObjectStore, opts ...Option) *Index {
	x := &Index{
		store:      store,
		checkEvery: defaultCheckEvery,
		entries:    map[string]stored{},
		subs:       map[chan Change]struct{}{},
	}
	for _, o := range opts {
		o(x)
	}
	return x
}

// Lookup returns name's entry, if the index holds it. A miss is
// authoritative only while Synced is true.
func (x *Index) Lookup(name string) (Entry, bool) {
	x.mu.RLock()
	s, ok := x.entries[name]
	x.mu.RUnlock()
	if !ok {
		return Entry{}, false
	}
	return s.entry(name), true
}

// Synced reports whether the index has finished a replay and its watch is
// open: true from the replay's end marker until a reopen.
func (x *Index) Synced() bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.synced
}

// Subscribe returns a buffered channel of changes and a func that cancels
// the subscription and closes the channel. A full subscriber loses changes
// rather than block the index.
func (x *Index) Subscribe() (<-chan Change, func()) {
	ch := make(chan Change, subscriberBuffer)
	x.subMu.Lock()
	x.subs[ch] = struct{}{}
	x.subMu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			x.subMu.Lock()
			delete(x.subs, ch)
			x.subMu.Unlock()
			close(ch)
		})
	}
}

// Run keeps the index until ctx ends, then returns nil.
func (x *Index) Run(ctx context.Context) error {
	log := logging.FromContext(ctx).With("component", "objindex")
	backoff := minBackoff
	for {
		replayed, recreated, err := x.session(ctx)
		if ctx.Err() != nil {
			return nil //nolint:nilerr // Run's contract: nil once ctx ends, whatever the last watch said
		}
		x.setUnsynced()
		if replayed {
			backoff = minBackoff
		} else {
			backoff = max(backoff, unreplayedBackoff)
		}
		if recreated {
			log.InfoContext(ctx, "object store re-created under the watch; reopening")
			continue // the new bucket's replay replaces the map at once
		}
		log.WarnContext(ctx, "object watch closed; reopening", "after", backoff, "err", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// session runs one watch: the replay into a fresh map, the swap, then live
// changes until the channel closes, the bucket's creation time changes, or
// ctx ends. replayed reports that the replay reached its end marker.
func (x *Index) session(ctx context.Context) (replayed, recreated bool, err error) {
	// Created, never Status: Status sums every record, a whole read of the
	// index, and on talos this check read the artwork index's 52 MiB once a
	// minute and once more at every start, beside the replay (2026-12-08).
	created, err := x.store.Created(ctx)
	if err != nil {
		return false, false, err
	}
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := x.store.Watch(wctx)
	if err != nil {
		return false, false, err
	}
	check := time.NewTicker(x.checkEvery)
	defer check.Stop()

	fresh := map[string]stored{}
	for {
		select {
		case <-ctx.Done():
			return replayed, false, ctx.Err()
		case <-check.C:
			now, err := x.store.Created(ctx)
			if err != nil {
				continue // a blip: the open watch still serves
			}
			if !now.Equal(created) {
				return replayed, true, nil
			}
		case e, ok := <-ch:
			if !ok {
				return replayed, false, errWatchClosed
			}
			if !replayed {
				if e.Synced {
					x.swap(fresh)
					fresh = nil
					replayed = true
					continue
				}
				if e.Deleted {
					delete(fresh, e.Info.Name)
				} else {
					n := storedOf(e.Info)
					x.reuseMeta(e.Info.Name, &n)
					fresh[strings.Clone(e.Info.Name)] = n
				}
				continue
			}
			x.apply(e)
		}
	}
}

// errWatchClosed is a watch channel that closed while ctx was live.
var errWatchClosed = errors.New("objindex: the watch channel closed")

// stored is an entry as the index holds it: the metadata encoded, the
// content type shared with every entry of the same type, the digest as its
// 32 bytes and the blob key as its parts. Nothing in it points into the
// watch event it came from, so the event's decoded strings are not kept
// alive by the index.
//
// The zero stored reads as an entry with an empty digest and blob. A digest
// that is not 64 lower-case hex characters, and a blob key that is not
// exactly "<name>/<W>x<H>-<first 16 of the digest>.<ext>" (what
// app/catalog/artwork/sizes.BlobName writes under the object's own path),
// are kept as the strings they are in lit, so every accessor returns the
// bytes it was given.
type stored struct {
	digest      [sha256.Size]byte // set when fHexDigest
	size        int64
	contentType unique.Handle[string]
	modTime     time.Time
	meta        string
	w, h        uint32 // the blob's size, when fBlobParts
	ext         uint8  // index into blobExts, when fBlobParts
	flags       uint8
	lit         *literal // the digest and blob as given, when they are not in parts
}

const (
	fHexDigest uint8 = 1 << iota // digest holds the digest's 64 hex characters
	fBlobParts                   // the blob is w, h, ext, the digest and the name
)

// literal is the strings of an entry whose digest or blob has no compact form.
type literal struct{ digest, blob string }

// blobExts are the extensions sizes.BlobName writes.
var blobExts = [...]string{"jpg", "png", "gif", "webp", "img"}

func storedOf(info events.ObjectInfo) stored {
	s := stored{
		size:        info.Size,
		contentType: unique.Make(info.Headers[events.HeaderContentType]),
		modTime:     info.ModTime,
		meta:        encodeMeta(info.Metadata),
	}
	if n, err := hex.Decode(s.digest[:], []byte(info.Digest)); err == nil && n == sha256.Size && lowerHex(info.Digest) {
		s.flags |= fHexDigest
	}
	if s.flags&fHexDigest != 0 && s.setBlobParts(info.Name, info.Blob) {
		s.flags |= fBlobParts
	}
	if s.flags != fHexDigest|fBlobParts {
		l := literal{}
		if s.flags&fHexDigest == 0 {
			l.digest = strings.Clone(info.Digest)
		}
		if s.flags&fBlobParts == 0 {
			l.blob = strings.Clone(info.Blob)
		}
		if l != (literal{}) {
			s.lit = &l
		}
	}
	return s
}

// lowerHex reports that d is only 0-9a-f (hex.Decode also takes capitals,
// which would not round-trip).
func lowerHex(d string) bool {
	for i := range len(d) {
		if c := d[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// setBlobParts fills w, h and ext from blob when blob is exactly what
// blobKey rebuilds from them, name and the digest; it reports whether it is.
func (s *stored) setBlobParts(name, blob string) bool {
	rest, ok := strings.CutPrefix(blob, name+"/")
	if !ok {
		return false
	}
	stem, extName, ok := strings.CutLast(rest, ".")
	if !ok {
		return false
	}
	ext := slices.Index(blobExts[:], extName)
	wh, _, ok := strings.Cut(stem, "-")
	ws, hs, ok2 := strings.Cut(wh, "x")
	if ext < 0 || !ok || !ok2 {
		return false
	}
	w, err := strconv.ParseUint(ws, 10, 32)
	if err != nil {
		return false
	}
	h, err := strconv.ParseUint(hs, 10, 32)
	if err != nil {
		return false
	}
	s.w, s.h, s.ext = uint32(w), uint32(h), uint8(ext)
	return s.blobKey(name) == blob // anything the parse let through that is not canonical
}

// blobKey is the blob key held in parts.
func (s *stored) blobKey(name string) string {
	var d [sha256.Size * 2]byte
	hex.Encode(d[:], s.digest[:])
	return name + "/" + strconv.FormatUint(uint64(s.w), 10) + "x" + strconv.FormatUint(uint64(s.h), 10) +
		"-" + string(d[:16]) + "." + blobExts[s.ext]
}

// digestString is the digest as it was given.
func (s *stored) digestString() string {
	if s.flags&fHexDigest != 0 {
		return hex.EncodeToString(s.digest[:])
	}
	if s.lit != nil {
		return s.lit.digest
	}
	return ""
}

// sameDigest reports that s and o hold the same digest string.
func (s *stored) sameDigest(o *stored) bool {
	if s.flags&fHexDigest != 0 || o.flags&fHexDigest != 0 {
		return s.flags&fHexDigest == o.flags&fHexDigest && s.digest == o.digest
	}
	return s.digestString() == o.digestString()
}

// blobString is the blob key as it was given.
func (s *stored) blobString(name string) string {
	if s.flags&fBlobParts != 0 {
		return s.blobKey(name)
	}
	if s.lit != nil {
		return s.lit.blob
	}
	return ""
}

// entry is s as the Entry of name, its metadata map built for the caller.
func (s *stored) entry(name string) Entry {
	return Entry{
		Digest: s.digestString(), Size: s.size, ContentType: s.contentType.Value(), ModTime: s.modTime,
		Metadata: decodeMeta(s.meta), Blob: s.blobString(name),
	}
}

// reuseMeta points n's metadata at the one the live map already holds for
// name when they are equal, so a replay of an unchanged bucket does not keep
// a second copy of every entry's metadata until the swap.
func (x *Index) reuseMeta(name string, n *stored) {
	x.mu.RLock()
	o, ok := x.entries[name]
	x.mu.RUnlock()
	if ok && o.meta == n.meta {
		n.meta = o.meta
	}
}

// swap installs a replay's map, marks the index synced and emits a change
// for every name whose digest differs between the old map and the new.
func (x *Index) swap(fresh map[string]stored) {
	x.mu.Lock()
	old := x.entries
	x.entries = fresh
	x.synced = true
	x.mu.Unlock()
	var changes []Change
	for name, e := range fresh {
		if o, ok := old[name]; !ok || !o.sameDigest(&e) || (x.metaChanges && o.meta != e.meta) {
			changes = append(changes, Change{Name: name, OldDigest: o.digestString(), NewDigest: e.digestString(), Metadata: decodeMeta(e.meta)})
		}
	}
	for name, o := range old {
		if _, ok := fresh[name]; !ok {
			changes = append(changes, Change{Name: name, OldDigest: o.digestString(), Metadata: decodeMeta(o.meta)})
		}
	}
	for _, c := range changes {
		x.emit(c)
	}
}

// apply folds one live event into the map, emitting a change when a digest
// moved. A SetMeta (same digest) updates the entry and emits nothing,
// unless WithMetadataChanges asked for those too.
func (x *Index) apply(e events.ObjectEvent) {
	if e.Synced {
		return
	}
	name := e.Info.Name
	x.mu.Lock()
	old, had := x.entries[name]
	if e.Deleted {
		delete(x.entries, name)
		x.mu.Unlock()
		if had {
			x.emit(Change{Name: name, OldDigest: old.digestString(), Metadata: decodeMeta(old.meta)})
		}
		return
	}
	n := storedOf(e.Info)
	x.entries[strings.Clone(name)] = n
	x.mu.Unlock()
	if !had || !old.sameDigest(&n) || (x.metaChanges && old.meta != n.meta) {
		x.emit(Change{Name: name, OldDigest: old.digestString(), NewDigest: n.digestString(), Metadata: decodeMeta(n.meta)})
	}
}

func (x *Index) setUnsynced() {
	x.mu.Lock()
	x.synced = false
	x.mu.Unlock()
}

// emit hands c to every subscriber without blocking.
func (x *Index) emit(c Change) {
	x.subMu.Lock()
	defer x.subMu.Unlock()
	for ch := range x.subs {
		select {
		case ch <- c:
		default:
		}
	}
}
