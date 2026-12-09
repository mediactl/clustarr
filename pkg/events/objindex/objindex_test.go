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

package objindex

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
)

// artworkMeta is an artwork object's metadata as the writers set it: the
// shape the index holds about 25,000 of on talos.
func artworkMeta(i int) map[string]string {
	uid := fmt.Sprintf("%08x-4b1d-4c55-9e1a-%012x", i, i*7919)
	return map[string]string{
		events.ArtworkMetaKeyVersion:      "2",
		events.ArtworkMetaKeyKind:         "Movie",
		events.ArtworkMetaKeyUID:          uid,
		events.ArtworkMetaKeyNamespace:    "clustarr-system",
		events.ArtworkMetaKeyName:         "a-movie-title-" + strconv.Itoa(i) + "-" + uid[:10],
		events.ArtworkMetaKeyImageType:    "poster",
		events.ArtworkMetaKeyVariant:      "original",
		events.ArtworkMetaKeySource:       "Provider",
		events.ArtworkMetaKeySourceURL:    "https://image.tmdb.org/t/p/original/" + uid[:20] + ".jpg",
		events.ArtworkMetaKeyUpdatedAt:    "2026-11-28T12:00:00Z",
		events.ArtworkMetaKeyWidth:        "2000",
		events.ArtworkMetaKeyHeight:       "3000",
		events.ArtworkMetaKeyLanguage:     "en",
		events.ArtworkMetaKeyFit:          "2",
		events.ArtworkMetaKeyRenderedFrom: fmt.Sprintf("%064x", i*31),
	}
}

func TestTheMetadataEncodingRoundTrips(t *testing.T) {
	for _, m := range []map[string]string{
		artworkMeta(1),
		{"one": ""},
		{"": "empty key", "unicode-✓": "värde", "long": strings.Repeat("x", 300)},
	} {
		assert.Equal(t, m, decodeMeta(encodeMeta(m)))
	}
	assert.Empty(t, encodeMeta(nil))
	assert.Empty(t, encodeMeta(map[string]string{}))
	assert.Nil(t, decodeMeta(""))
}

// TestTheEncodingIsCanonical: equal maps encode equal whatever their
// insertion order, and a changed value encodes differently -- how a
// metadata-only change is noticed.
func TestTheEncodingIsCanonical(t *testing.T) {
	a := artworkMeta(7)
	b := map[string]string{}
	keys := slices.Collect(maps.Keys(a))
	for _, k := range slices.Backward(keys) {
		b[k] = a[k]
	}
	assert.Equal(t, encodeMeta(a), encodeMeta(b))
	b[events.ArtworkMetaKeyFit] = "3"
	assert.NotEqual(t, encodeMeta(a), encodeMeta(b))
}

// TestAFullKeyTableWritesKeysOut: past maxKeys a key is written in full and
// still decodes.
func TestAFullKeyTableWritesKeysOut(t *testing.T) {
	keyTable.Lock()
	ids, names := maps.Clone(keyTable.ids), slices.Clone(keyTable.names)
	keyTable.Unlock()
	t.Cleanup(func() { // the table is shared: leave room for the other tests
		keyTable.Lock()
		keyTable.ids, keyTable.names = ids, names
		keyTable.Unlock()
	})
	for i := len(keyNames()); i < maxKeys; i++ {
		keyID("filler-" + strconv.Itoa(i))
	}
	m := map[string]string{"never-seen-before": "v", events.ArtworkMetaKeyKind: "Series"}
	assert.Zero(t, keyID("never-seen-before"))
	assert.Equal(t, m, decodeMeta(encodeMeta(m)))
}

func storeOf(t *testing.T) events.ObjectStore {
	t.Helper()
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	return bus.ObjectStore(events.BucketArtwork)
}

func runIndex(t *testing.T, store events.ObjectStore, opts ...Option) *Index {
	t.Helper()
	x := New(store, opts...)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { _ = x.Run(ctx) }()
	require.Eventually(t, x.Synced, 5*time.Second, 10*time.Millisecond)
	return x
}

// countingStore counts the reads an index makes of its store. Once shift
// is set, Created answers an hour later: the index created again.
type countingStore struct {
	events.ObjectStore
	status, created, watches atomic.Int32
	shift                    atomic.Bool
}

func (s *countingStore) Status(ctx context.Context) (events.ObjectStoreStatus, error) {
	s.status.Add(1)
	return s.ObjectStore.Status(ctx) //nolint:wrapcheck // a test's pass-through
}

func (s *countingStore) Created(ctx context.Context) (time.Time, error) {
	s.created.Add(1)
	at, err := s.ObjectStore.Created(ctx)
	if s.shift.Load() {
		at = at.Add(time.Hour)
	}
	return at, err //nolint:wrapcheck // a test's pass-through
}

func (s *countingStore) Watch(ctx context.Context, opts ...events.WatchOption) (<-chan events.ObjectEvent, error) {
	s.watches.Add(1)
	return s.ObjectStore.Watch(ctx, opts...) //nolint:wrapcheck // a test's pass-through
}

// TestTheRecreationCheckReadsNoRecord: the index notices its bucket created
// again by the bucket's creation time (Created, the bucket's state), read at
// each session's start and on every check, and reopens; it never calls
// Status, which sums every record, a whole read of the index. On talos the
// check read the artwork index's 52 MiB through Status once a minute and
// once more at every start, beside the replay, and the start's two whole
// reads in flight cut the manager as a slow consumer (2026-12-08).
func TestTheRecreationCheckReadsNoRecord(t *testing.T) {
	store := &countingStore{ObjectStore: storeOf(t)}
	_, err := store.Put(t.Context(), "a", bytes.NewReader([]byte("a")), events.ObjectMeta{})
	require.NoError(t, err)
	x := runIndex(t, store, WithCheckEvery(5*time.Millisecond))
	require.Eventually(t, func() bool { return store.created.Load() >= 5 }, 5*time.Second, time.Millisecond)
	assert.Equal(t, int32(1), store.watches.Load(), "an unchanged creation time keeps the watch")

	store.shift.Store(true)
	require.Eventually(t, func() bool { return store.watches.Load() == 2 && x.Synced() }, 5*time.Second, time.Millisecond,
		"a new creation time reopens the watch")
	_, ok := x.Lookup("a")
	assert.True(t, ok, "the new replay answers")
	assert.Zero(t, store.status.Load(), "Status reads every record of the index")
}

// TestALookupAnswersWhatWasPut: the replay and a live Put both answer with
// the object's digest, content type and metadata, and the map a Lookup
// returns is the caller's own.
func TestALookupAnswersWhatWasPut(t *testing.T) {
	store := storeOf(t)
	ctx := t.Context()
	before, err := store.Put(ctx, "a", bytes.NewReader([]byte("aaa")), events.ObjectMeta{
		Headers: map[string]string{events.HeaderContentType: "image/jpeg"}, Metadata: artworkMeta(1),
	})
	require.NoError(t, err)
	x := runIndex(t, store)

	e, ok := x.Lookup("a")
	require.True(t, ok)
	assert.Equal(t, before.Digest, e.Digest)
	assert.Equal(t, "image/jpeg", e.ContentType)
	assert.Equal(t, int64(3), e.Size)
	assert.Equal(t, artworkMeta(1), e.Metadata)

	e.Metadata[events.ArtworkMetaKeyKind] = "changed by a caller"
	again, _ := x.Lookup("a")
	assert.Equal(t, "Movie", again.Metadata[events.ArtworkMetaKeyKind])

	live, err := store.Put(ctx, "b", bytes.NewReader([]byte("bbbb")), events.ObjectMeta{Metadata: artworkMeta(2)})
	require.NoError(t, err)
	require.Eventually(t, func() bool { e, ok := x.Lookup("b"); return ok && e.Digest == live.Digest }, 5*time.Second, 10*time.Millisecond)
	e, _ = x.Lookup("b")
	assert.Equal(t, artworkMeta(2), e.Metadata)
	_, ok = x.Lookup("missing")
	assert.False(t, ok)
}

// TestAMetadataOnlyChangeIsAChangeWhenAskedFor: under WithMetadataChanges
// a SetMeta emits a Change carrying the new metadata with the same digest;
// without it, nothing.
func TestAMetadataOnlyChangeIsAChangeWhenAskedFor(t *testing.T) {
	for _, withMeta := range []bool{true, false} {
		t.Run(fmt.Sprint("WithMetadataChanges=", withMeta), func(t *testing.T) {
			store := storeOf(t)
			ctx := t.Context()
			info, err := store.Put(ctx, "a", bytes.NewReader([]byte("aaa")), events.ObjectMeta{Metadata: artworkMeta(1)})
			require.NoError(t, err)
			var opts []Option
			if withMeta {
				opts = append(opts, WithMetadataChanges())
			}
			x := runIndex(t, store, opts...)
			ch, stop := x.Subscribe()
			defer stop()

			changed := maps.Clone(artworkMeta(1))
			changed[events.ArtworkMetaKeyFit] = "3"
			require.NoError(t, store.SetMeta(ctx, "a", events.ObjectMeta{Metadata: changed}))
			require.Eventually(t, func() bool { e, _ := x.Lookup("a"); return e.Metadata[events.ArtworkMetaKeyFit] == "3" }, 5*time.Second, 10*time.Millisecond)
			select {
			case c := <-ch:
				require.True(t, withMeta, "a change was emitted without WithMetadataChanges: %+v", c)
				assert.Equal(t, info.Digest, c.OldDigest)
				assert.Equal(t, info.Digest, c.NewDigest)
				assert.Equal(t, changed, c.Metadata)
			case <-time.After(200 * time.Millisecond):
				assert.False(t, withMeta, "no change for a metadata-only SetMeta")
			}

			require.NoError(t, store.Delete(ctx, "a"))
			select {
			case c := <-ch:
				assert.Equal(t, "a", c.Name)
				assert.Empty(t, c.NewDigest)
				assert.Equal(t, changed, c.Metadata, "a delete's change carries the metadata it had")
			case <-time.After(5 * time.Second):
				t.Fatal("no change for a delete")
			}
		})
	}
}

// heapAfter is the live heap after a forced collection.
func heapAfter() uint64 {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapAlloc
}

// event is what the watch hands the index for object i: every string its
// own allocation, as a JSON decode makes them.
func event(i int) events.ObjectInfo {
	fresh := func(s string) string { return string([]byte(s)) }
	m := map[string]string{}
	for k, v := range artworkMeta(i) {
		m[fresh(k)] = fresh(v)
	}
	return events.ObjectInfo{
		Name:     fresh("Movie/" + m[events.ArtworkMetaKeyUID] + "/poster/original"),
		Digest:   fresh(fmt.Sprintf("SHA-256=%064x", i)),
		Size:     123456,
		ModTime:  time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC),
		Headers:  map[string]string{fresh(events.HeaderContentType): fresh("image/jpeg")},
		Metadata: m,
		Blob:     fresh("Movie/" + m[events.ArtworkMetaKeyUID] + "/poster/original/2000x3000-0123456789abcdef.jpg"),
	}
}

// TestAnEntryCostsUnderAKiB: an artwork object held by the index costs
// under 1 KiB, name and digest included, and under 60% of what the map it
// replaced cost with the watch's decoded strings it kept alive (measured
// here as the reference, about 1.5 KiB).
func TestAnEntryCostsUnderAKiB(t *testing.T) {
	const n = 5000
	encodeMeta(event(0).Metadata) // the key table is shared and filled once

	// measure is what keep retains of n events: the heap before the events
	// are made against the heap once they are dropped.
	measure := func(keep func(events.ObjectInfo)) float64 {
		base := heapAfter()
		for i := range n {
			keep(event(i))
		}
		return float64(heapAfter()-base) / n
	}

	encoded := map[string]stored{}
	perEncoded := measure(func(e events.ObjectInfo) { encoded[strings.Clone(e.Name)] = storedOf(e) })
	type oldEntry struct {
		Digest, ContentType string
		Size                int64
		ModTime             time.Time
		Metadata            map[string]string
		Blob                string
	}
	old := map[string]oldEntry{}
	perOld := measure(func(e events.ObjectInfo) {
		old[e.Name] = oldEntry{
			Digest: e.Digest, Size: e.Size, ContentType: e.Headers[events.HeaderContentType],
			ModTime: e.ModTime, Metadata: maps.Clone(e.Metadata), Blob: e.Blob,
		}
	})
	t.Logf("per object: encoded %.0f B, map %.0f B", perEncoded, perOld)
	assert.Less(t, perEncoded, 1024.0)
	assert.Less(t, perEncoded, 0.6*perOld)
	runtime.KeepAlive(encoded)
	runtime.KeepAlive(old)
}

// realisticEvent is object i as the artwork writers leave it: sizes.Write's
// blob key under the object's own name, a 64-hex digest as objects.Put
// computes it, and a width rendition naming its original by digest.
func realisticEvent(i int) events.ObjectInfo {
	e := event(i)
	d := fmt.Sprintf("%064x", uint64(i)*0x9e3779b97f4a7c15+uint64(i))
	e.Digest = string([]byte(d))
	e.Blob = string([]byte(e.Name + "/2000x3000-" + d[:16] + ".jpg"))
	if i%2 == 1 {
		e.Name += "-w300"
		e.Blob = string([]byte(e.Name + "/300x450-" + d[:16] + ".webp"))
		e.Metadata[events.ArtworkMetaKeyRenditionOf] = string([]byte(fmt.Sprintf("%064x", i-1)))
	}
	return e
}

// TestEveryShapeOfDigestAndBlobRoundTrips: an entry hands back the exact
// digest and blob it was given, whether they are in the compact form or
// held as the strings they are.
func TestEveryShapeOfDigestAndBlobRoundTrips(t *testing.T) {
	d := strings.Repeat("ab", 32)
	name := "Movie/u-1/poster/original"
	for _, tc := range []struct {
		desc, name, digest, blob string
		compact                  bool
	}{
		{"sizes.BlobName", name, d, name + "/2000x3000-" + d[:16] + ".jpg", true},
		{"webp", name, d, name + "/300x450-" + d[:16] + ".webp", true},
		{"img", name, d, name + "/1x1-" + d[:16] + ".img", true},
		{"random blob key (no BlobName)", name, d, "Movie.u-1.poster.original@abcdefghijklmnopqrstuvwxyz", false},
		{"another extension", name, d, name + "/2000x3000-" + d[:16] + ".avif", false},
		{"leading zero in a size", name, d, name + "/02000x3000-" + d[:16] + ".jpg", false},
		{"size beyond uint32", name, d, name + "/99999999999x3000-" + d[:16] + ".jpg", false},
		{"signed size", name, d, name + "/+2000x3000-" + d[:16] + ".jpg", false},
		{"another digest's prefix", name, d, name + "/2000x3000-" + strings.Repeat("0", 16) + ".jpg", false},
		{"capital hex digest", name, strings.ToUpper(d), name + "/2000x3000-" + strings.ToUpper(d[:16]) + ".jpg", false},
		{"prefixed digest", name, "SHA-256=" + d, name + "/2000x3000-" + d[:16] + ".jpg", false},
		{"short digest", name, d[:40], name + "/2000x3000-" + d[:16] + ".jpg", false},
		{"empty digest and blob", name, "", "", false},
		{"blob of an escaped name", "A.B/c", d, "A=2EB/c/2000x3000-" + d[:16] + ".jpg", false},
		{"extra tail", name, d, name + "/2000x3000-" + d[:16] + ".jpg.bak", false},
		{"digest tail kept", name, d, name + "/2000x3000-" + d[:20] + ".jpg", false},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			info := events.ObjectInfo{
				Name: tc.name, Digest: tc.digest, Blob: tc.blob, Size: 5,
				Headers: map[string]string{events.HeaderContentType: "image/jpeg"},
			}
			s := storedOf(info)
			assert.Equal(t, tc.compact, s.flags&fBlobParts != 0, "compact blob")
			assert.Equal(t, tc.digest, s.digestString())
			assert.Equal(t, tc.blob, s.blobString(tc.name))
			e := s.entry(tc.name)
			assert.Equal(t, tc.digest, e.Digest)
			assert.Equal(t, tc.blob, e.Blob)
			assert.Equal(t, "image/jpeg", e.ContentType)
			assert.True(t, s.sameDigest(&s))
			other := storedOf(events.ObjectInfo{Name: tc.name, Digest: tc.digest + "x", Blob: tc.blob})
			assert.False(t, s.sameDigest(&other))
		})
	}
	var zero stored
	assert.Empty(t, zero.digestString())
	assert.Empty(t, zero.blobString("n"))
}

func TestMetadataDigestsAreKeptAsBytesAndRoundTrip(t *testing.T) {
	h := fmt.Sprintf("%064x", 12345)
	for _, m := range []map[string]string{
		{"a": h},
		{"a": strings.ToUpper(h), "b": h[:63], "c": h + "0", "d": ""},
		{"a": strings.Repeat("g", 64)},
	} {
		assert.Equal(t, m, decodeMeta(encodeMeta(m)))
	}
	assert.Less(t, len(encodeMeta(map[string]string{"a": h})), len(encodeMeta(map[string]string{"a": h[:63] + "Z"})), "a digest costs 32 bytes, not 64")
}

// TestRealisticEntryCost reports what an entry retains, built through the
// package's decode path (storedOf over events with their own allocations).
func TestRealisticEntryCost(t *testing.T) {
	const n = 50000
	encodeMeta(realisticEvent(0).Metadata)
	base := heapAfter()
	m := make(map[string]stored, n)
	for i := range n {
		e := realisticEvent(i)
		s := storedOf(e)
		require.Equal(t, e.Digest, s.digestString())
		m[strings.Clone(e.Name)] = s
	}
	per := float64(heapAfter()-base) / n
	t.Logf("retained per entry: %.0f B", per)
	for _, i := range []int{0, 1, 2, 3, 49999} {
		e := realisticEvent(i)
		st := m[e.Name]
		got := st.entry(e.Name)
		assert.Equal(t, e.Blob, got.Blob)
		assert.Equal(t, e.Digest, got.Digest)
		assert.Equal(t, e.Metadata, got.Metadata)
	}
	runtime.KeepAlive(m)
}
