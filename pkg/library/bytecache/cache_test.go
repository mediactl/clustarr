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

package bytecache_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library/bytecache"
)

func put(c *bytecache.Cache, name string, body []byte, version int64) {
	c.End(c.Begin("Episode", "media", name), body, version)
}

// TestTheCacheStaysUnderItsLimitAndEvictsTheLeastRecent (the ADR-0025
// batch, E4): the bytes held never pass the limit, and what goes first is
// what was read least recently.
func TestTheCacheStaysUnderItsLimitAndEvictsTheLeastRecent(t *testing.T) {
	body := noise(900) // compresses to itself: each entry counts about 1,280 bytes
	c := bytecache.New(4000)
	c.Arm("Episode")
	for i := range 3 {
		put(c, fmt.Sprintf("e%d", i), body, 1)
	}
	assert.LessOrEqual(t, c.Bytes(), c.Limit())
	_, _, ok := c.Get("Episode", "media", "e0") // e0 is now the most recent
	assert.True(t, ok)
	put(c, "e3", body, 1)
	assert.LessOrEqual(t, c.Bytes(), c.Limit())
	held := map[string]bool{}
	for i := range 4 {
		_, _, held[fmt.Sprintf("e%d", i)] = c.Get("Episode", "media", fmt.Sprintf("e%d", i))
	}
	assert.Equal(t, map[string]bool{"e0": true, "e1": false, "e2": true, "e3": true}, held, "e1 was the least recently read")

	put(c, "huge", noise(4000), 1)
	_, _, ok = c.Get("Episode", "media", "huge")
	assert.False(t, ok, "an object larger than the cache is not held")
	assert.LessOrEqual(t, c.Bytes(), c.Limit())
}

// TestAFillAnInvalidationOvertookPutsNothing (E4): a miss that read the
// store before a write it is told of puts nothing, so the cache never
// keeps a body older than a write the feed delivered; a kind whose feed is
// not followed takes no fill.
func TestAFillAnInvalidationOvertookPutsNothing(t *testing.T) {
	c := bytecache.New(1 << 20)
	put(c, "e1", []byte("v1"), 1)
	_, _, ok := c.Get("Episode", "media", "e1")
	assert.False(t, ok, "a kind not armed takes no fill")

	c.Arm("Episode")
	tk := c.Begin("Episode", "media", "e1")   // the miss reads v1 ...
	c.Invalidate("Episode", "media", "e1", 2) // ... while v2 is written
	c.End(tk, []byte("v1"), 1)
	_, _, ok = c.Get("Episode", "media", "e1")
	assert.False(t, ok, "the overtaken fill put nothing")

	put(c, "e1", []byte("v2"), 2)
	c.Invalidate("Episode", "media", "e1", 2)
	body, v, ok := c.Get("Episode", "media", "e1")
	assert.True(t, ok, "an invalidation of a version already held keeps it")
	assert.Equal(t, int64(2), v)
	assert.Equal(t, "v2", string(body))

	c.Invalidate("Episode", "media", "e1", bytecache.Deleted)
	_, _, ok = c.Get("Episode", "media", "e1")
	assert.False(t, ok, "a delete drops it")

	put(c, "e1", []byte("v3"), 3)
	tk = c.Begin("Episode", "media", "e2")
	c.Purge("Episode")
	c.End(tk, []byte("x"), 1)
	_, _, ok1 := c.Get("Episode", "media", "e1")
	_, _, ok2 := c.Get("Episode", "media", "e2")
	assert.False(t, ok1 || ok2, "a purge drops the kind and refuses its fills in flight")
	assert.Zero(t, c.Bytes())
}

// noise is n bytes no compressor shrinks.
func noise(n int) []byte {
	r := rand.New(rand.NewPCG(uint64(n), 7))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// row is a MediaFile-shaped body as the store answers it (jsonb text: a
// space after every colon and comma), its values varying with i.
func row(i int) []byte {
	uid := fmt.Sprintf("%08x-%04x-4c55-9e1a-%012x", uint32(i*2654435761), i%65536, i*7919)
	return []byte(fmt.Sprintf(`{"kind": "MediaFile", "spec": {"path": "/data/media/tv/Show %d/Season %02d/Show %d - S%02dE%02d - Episode Title %d [WEBDL-1080p][EAC3 5.1][h265].mkv", "quality": {"source": "webdl", "resolution": %d}, "mediaRef": {"kind": "Episode", "name": "show-%d-s%02de%02d-%s"}, "revision": %d, "profileHash": "%016x"}, "status": {"phase": "Transcoded", "naming": {"name": "Show %d - S%02dE%02d - Episode Title %d", "settled": true}, "mediaInfo": {"duration": "%dm%ds", "size": %d, "video": {"codec": "hevc", "width": 1920, "height": 1080, "bitDepth": 10, "frameRate": "24000/1001"}, "audio": [{"codec": "eac3", "channels": 6, "language": "eng", "bitrate": 640000}, {"codec": "aac", "channels": 2, "language": "jpn", "bitrate": %d}], "subtitles": [{"codec": "subrip", "language": "eng", "forced": false}]}, "transcode": {"phase": "Done", "pool": "intel", "profile": "hevc-small", "doneAt": "2026-11-%02dT%02d:%02d:00Z", "sizeRatio": "0.%02d"}, "conditions": [{"type": "Ready", "status": "True", "reason": "Transcoded", "lastTransitionTime": "2026-11-%02dT10:00:00Z"}], "probeHash": "%064x"}, "metadata": {"uid": "%s", "name": "mf-%s", "labels": {"clustarr.io/media-kind": "Episode", "clustarr.io/root-folder": "tv"}, "namespace": "clustarr-system", "creationTimestamp": "2026-10-%02dT08:00:00Z"}, "apiVersion": "catalog.clustarr.io/v1alpha1"}`,
		i%97, i%12+1, i%97, i%12+1, i%24+1, i, 1080, i%97, i%12+1, i%24+1, uid[:8], i%9+1, i*31,
		i%97, i%12+1, i%24+1, i, 20+i%40, i%60, 900000000+i*1013, 128000+i%7*1000,
		i%28+1, i%24, i%60, 30+i%60, i%28+1, i*977, uid, uid, i%28+1))
}

// TestABodyIsKeptCompressedAndReadWhole: a read answers exactly the bytes
// filled, and once its kind's dictionary is built the cache counts far less
// than the JSON it holds.
func TestABodyIsKeptCompressedAndReadWhole(t *testing.T) {
	c := bytecache.New(64 << 20)
	c.Arm("Episode")
	const n = 2000
	var raw int
	for i := range n {
		put(c, fmt.Sprintf("e%d", i), row(i), 1)
		raw += len(row(i))
	}
	for i := range n {
		got, version, ok := c.Get("Episode", "media", fmt.Sprintf("e%d", i))
		require.True(t, ok)
		require.Equal(t, int64(1), version)
		require.True(t, bytes.Equal(row(i), got), "row %d read back other bytes", i)
	}
	held := c.Bytes() - int64(n*352) // the entries' own cost aside
	t.Logf("%d rows: %d bytes of JSON held in %d (%.1fx)", n, raw, held, float64(raw)/float64(held))
	assert.Less(t, held, int64(raw/3), "the frames are under a third of the JSON")
}

// TestAFrameFromBeforeTheDictionaryReadsAfterIt: rows filled while the
// kind's dictionary is being sampled are plain frames, and the kind's
// decoder reads them once the dictionary is built.
func TestAFrameFromBeforeTheDictionaryReadsAfterIt(t *testing.T) {
	c := bytecache.New(64 << 20)
	c.Arm("Episode")
	put(c, "first", row(-1), 1)
	plain := c.Bytes()
	for i := range 600 { // past dictionaryFills: the dictionary is built
		put(c, fmt.Sprintf("e%d", i), row(i), 1)
	}
	got, _, ok := c.Get("Episode", "media", "first")
	require.True(t, ok)
	assert.Equal(t, string(row(-1)), string(got))

	before := c.Bytes()
	put(c, "after", row(-1), 1) // the same row, a key of the same length
	withDict := c.Bytes() - before
	got, _, ok = c.Get("Episode", "media", "after")
	require.True(t, ok)
	assert.Equal(t, string(row(-1)), string(got))
	t.Logf("the row counted %d bytes as a plain frame, %d with the dictionary", plain, withDict)
	assert.Less(t, withDict, plain-int64(len(row(-1)))/8, "the dictionary's frame is well under the plain one")
}

// TestAnEmptyBodyReadsEmpty: an empty body is held and read back empty.
func TestAnEmptyBodyReadsEmpty(t *testing.T) {
	c := bytecache.New(1 << 20)
	c.Arm("Episode")
	put(c, "empty", []byte{}, 1)
	got, _, ok := c.Get("Episode", "media", "empty")
	require.True(t, ok)
	assert.Empty(t, got)
}

// TestTheLimitCountsWhatAnEntryCosts: what an entry counts against the
// limit beside its frame and key is at least what it costs the heap: the
// entry, its list element and its map slot.
func TestTheLimitCountsWhatAnEntryCosts(t *testing.T) {
	const n = 20000
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("an-episode-name-of-ordinary-length-%06d", i)
	}
	body := []byte(`{"k": 1}`)
	c := bytecache.New(1 << 30)
	c.Arm("Episode")
	put(c, "warm", body, 1) // the codecs are built before the measure
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for _, name := range names {
		c.End(c.Begin("Episode", "media", name), body, 1)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	counted := float64(c.Bytes()) / float64(n+1)
	cost := float64(after.HeapAlloc-before.HeapAlloc)/n + float64(len(names[0])) // the names are the caller's, kept by the cache
	t.Logf("per entry: counted %.0f bytes, cost %.0f", counted, cost)
	assert.GreaterOrEqual(t, counted, cost)
	runtime.KeepAlive(names)
	assert.True(t, strings.HasPrefix(names[0], "an-episode"))
}

// TestConcurrentFillsAndReadsAgree: fills and reads of the same keys from
// many goroutines, across the dictionary's build, read back what was put
// (run with -race).
func TestConcurrentFillsAndReadsAgree(t *testing.T) {
	c := bytecache.New(64 << 20)
	for _, k := range []string{"Episode", "MediaFile"} {
		c.Arm(k)
	}
	done := make(chan struct{})
	for g := range 8 {
		go func() {
			defer func() { done <- struct{}{} }()
			for i := range 400 {
				kind := []string{"Episode", "MediaFile"}[(g+i)%2]
				name := fmt.Sprintf("k%d", i%150)
				c.End(c.Begin(kind, "media", name), row(i%150), 1)
				if got, _, ok := c.Get(kind, "media", name); ok && !bytes.Equal(got, row(i%150)) {
					t.Errorf("%s/%s read back other bytes", kind, name)
				}
			}
		}()
	}
	for range 8 {
		<-done
	}
}

// TestTheCodecsCostLittle: the encoder and decoder states of four kinds,
// dictionaries built, are a few MiB at most.
func TestTheCodecsCostLittle(t *testing.T) {
	kinds := []string{"Episode", "MediaFile", "Album", "Book"}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	c := bytecache.New(64 << 20)
	for _, k := range kinds {
		c.Arm(k)
		for i := range 600 {
			c.End(c.Begin(k, "media", "same"), row(i), int64(i+1))
		}
	}
	for _, k := range kinds {
		_, _, ok := c.Get(k, "media", "same")
		require.True(t, ok)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	held := int64(after.HeapAlloc) - int64(before.HeapAlloc) - c.Bytes()
	t.Logf("four kinds' codecs: %.2f MiB", float64(held)/(1<<20))
	assert.Less(t, held, int64(8<<20))
	runtime.KeepAlive(c)
}
