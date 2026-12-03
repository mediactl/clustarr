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

// Package bytecache is the manager's cache of library objects as their
// stored JSON (the ADR-0025 batch, E4): a least-recently-used cache bounded
// by bytes, in place of informers holding every object decoded. A read
// decodes what it gets into the caller's object, so no two reads share one.
// It keeps each body as a zstd frame compressed with its kind's dictionary
// (codec.go), about a fifth of the stored JSON, and inflates it for each
// read.
//
// It is kept by each kind's change feed: an entry is invalidated when its
// object is written, and a kind's entries are taken only while its feed is
// followed (Arm). A read that missed fills the cache under a ticket taken
// before it read the store; an invalidation of the key in between refuses
// the fill, so the cache never keeps a body older than a write it was told
// of.
package bytecache

import (
	"container/list"
	"math"
	"sync"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// entryOverhead is what an entry costs beside its frames and its key's
// strings: the entry, its list element and its map slot, measured
// (TestTheLimitCountsWhatAnEntryCosts: about 320 bytes at 20,000 entries,
// the map slot the most variable part). It was 96 until 2026-12-02, which
// counted under a third of what an entry cost.
const entryOverhead = 352

type key struct{ kind, namespace, name string }

type entry struct {
	key     key
	body    []byte // a frame (codec.go)
	managed []byte // the object's ownership records, when the reader keeps them: a frame too
	version int64
	size    int64 // what the entry counts against the limit
	raw     int64 // the body's and the ownership records' length inflated
}

// Ticket is a fill's leave to put what it read: valid while no
// invalidation of its key, and no purge of its kind, came after it.
type Ticket struct {
	key   key
	gen   uint64
	epoch uint64
	ok    bool
}

// fill is the fills of one key in flight, and the key's generation: each
// invalidation bumps it.
type fill struct {
	n   int
	gen uint64
}

// Cache is an LRU of library objects' bodies, bounded by bytes.
type Cache struct {
	limit int64

	codecs *codecs

	mu    sync.Mutex
	bytes int64
	raw   int64
	ll    *list.List
	items map[key]*list.Element
	fills map[key]*fill
	// epochs is each armed kind's epoch: a purge or a disarm bumps it,
	// refusing every fill begun before.
	epochs map[string]uint64
	armed  map[string]bool
	next   uint64
}

// New is a cache of at most limit bytes; a limit of 0 or less holds
// nothing.
func New(limit int64) *Cache {
	metrics.LibraryCacheLimitBytes.WithLabelValues().Set(float64(max(limit, 0)))
	c := &Cache{
		limit: limit, ll: list.New(), items: map[key]*list.Element{}, fills: map[key]*fill{},
		epochs: map[string]uint64{}, armed: map[string]bool{},
	}
	if limit > 0 {
		c.codecs = newCodecs()
	}
	return c
}

// Limit is the cache's bound in bytes.
func (c *Cache) Limit() int64 { return c.limit }

// Bytes is what the cache holds.
func (c *Cache) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// Arm opens kind to fills: its feed is followed from now, so every later
// write of it is invalidated.
func (c *Cache) Arm(kind string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.armed[kind] = true
	c.next++
	c.epochs[kind] = c.next
}

// Disarm closes kind to fills and drops its entries: its feed is no longer
// followed.
func (c *Cache) Disarm(kind string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.armed, kind)
	c.purgeLocked(kind)
}

// Purge drops every entry of kind and refuses its fills in flight: its
// feed lost writes (a cursor behind the trim).
func (c *Cache) Purge(kind string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.purgeLocked(kind)
}

func (c *Cache) purgeLocked(kind string) {
	c.next++
	c.epochs[kind] = c.next
	for e := c.ll.Front(); e != nil; {
		next := e.Next()
		if en := e.Value.(*entry); en.key.kind == kind {
			c.removeLocked(e)
		}
		e = next
	}
	c.gauge()
}

// Get is the body and version the cache holds of an object. The body is
// inflated for this read: the caller's own.
func (c *Cache) Get(kind, namespace, name string) (body []byte, version int64, ok bool) {
	body, _, version, ok = c.GetWith(kind, namespace, name)
	return body, version, ok
}

// GetWith is Get with the object's ownership records, when its fill kept
// them (EndWith).
func (c *Cache) GetWith(kind, namespace, name string) (body, managed []byte, version int64, ok bool) {
	k := key{kind, namespace, name}
	c.mu.Lock()
	e, found := c.items[k]
	var en *entry
	if found {
		c.ll.MoveToFront(e)
		en = e.Value.(*entry)
	}
	c.mu.Unlock()
	if found {
		var err error
		cd := c.codecs.forRead(kind)
		if body, err = cd.decompress(en.body); err == nil {
			managed, err = cd.decompress(en.managed)
		}
		if err != nil { // never written by this process's codec: drop it, read the store
			c.mu.Lock()
			if cur, ok := c.items[k]; ok && cur.Value.(*entry) == en {
				c.removeLocked(cur)
				c.gauge()
			}
			c.mu.Unlock()
			body, managed, found = nil, nil, false
		}
		version = en.version
	}
	if found {
		metrics.LibraryCacheHits.WithLabelValues(kind).Inc()
	} else {
		metrics.LibraryCacheMisses.WithLabelValues(kind).Inc()
	}
	return body, managed, version, found
}

// Begin takes a ticket for a fill of a miss, before the store is read.
// The ticket of a kind not armed, or of a cache that holds nothing, puts
// nothing; End must follow every Begin.
func (c *Cache) Begin(kind, namespace, name string) Ticket {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.limit <= 0 || !c.armed[kind] {
		return Ticket{}
	}
	k := key{kind, namespace, name}
	f := c.fills[k]
	if f == nil {
		f = &fill{}
		c.fills[k] = f
	}
	f.n++
	return Ticket{key: k, gen: f.gen, epoch: c.epochs[kind], ok: true}
}

// End closes a fill: what it read is put when body is not nil and the
// ticket is still good -- no invalidation of the key and no purge of its
// kind came after Begin -- and the cache holds no later version.
func (c *Cache) End(t Ticket, body []byte, version int64) { c.EndWith(t, body, nil, version) }

// EndWith is End keeping the object's ownership records beside its body.
func (c *Cache) EndWith(t Ticket, body, managed []byte, version int64) {
	if !t.ok {
		return
	}
	raw := int64(len(body) + len(managed))
	if body != nil { // compressed before the lock: a fill takes tens of microseconds here
		cd := c.codecs.forFill(t.key.kind, body)
		body, managed = cd.compress(body), cd.compress(managed)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	f := c.fills[t.key]
	good := f != nil && f.gen == t.gen && c.armed[t.key.kind] && c.epochs[t.key.kind] == t.epoch
	if f != nil {
		if f.n--; f.n <= 0 {
			delete(c.fills, t.key)
		}
	}
	if !good || body == nil {
		return
	}
	size := int64(len(body)+len(managed)+len(t.key.kind)+len(t.key.namespace)+len(t.key.name)) + entryOverhead
	if size > c.limit {
		return
	}
	if e, found := c.items[t.key]; found {
		if e.Value.(*entry).version >= version {
			c.ll.MoveToFront(e)
			return
		}
		c.removeLocked(e)
	}
	c.items[t.key] = c.ll.PushFront(&entry{key: t.key, body: body, managed: managed, version: version, size: size, raw: raw})
	c.bytes += size
	c.raw += raw
	for c.bytes > c.limit {
		c.removeLocked(c.ll.Back())
	}
	c.gauge()
}

// Invalidate drops the entry of an object written at version (a delete:
// math.MaxInt64) unless the cache already holds that version or a later
// one, and refuses every fill of it in flight.
func (c *Cache) Invalidate(kind, namespace, name string, version int64) {
	k := key{kind, namespace, name}
	c.mu.Lock()
	defer c.mu.Unlock()
	if f := c.fills[k]; f != nil {
		f.gen++
	}
	if e, found := c.items[k]; found && e.Value.(*entry).version < version {
		c.removeLocked(e)
		c.gauge()
	}
}

// Deleted is the version an invalidation of a delete names.
const Deleted = math.MaxInt64

func (c *Cache) removeLocked(e *list.Element) {
	en := e.Value.(*entry)
	c.ll.Remove(e)
	delete(c.items, en.key)
	c.bytes -= en.size
	c.raw -= en.raw
}

func (c *Cache) gauge() {
	metrics.LibraryCacheBytes.WithLabelValues().Set(float64(c.bytes))
	metrics.LibraryCacheRawBytes.WithLabelValues().Set(float64(c.raw))
	metrics.LibraryCacheEntries.WithLabelValues().Set(float64(len(c.items)))
}
