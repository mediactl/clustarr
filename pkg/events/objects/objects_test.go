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

package objects_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/objects"
)

const bucket = events.BucketArtwork

// rig is one object store over membus's KV and a MemoryBlobs, on a fake
// clock.
type rig struct {
	clock *clockwork.FakeClock
	bus   *membus.Bus
	spec  events.ObjectStoreSpec
	index events.KV
	blobs *objects.MemoryBlobs
}

// topology is the default single-node topology with extra object stores.
func topology(extra ...events.ObjectStoreSpec) events.Topology {
	top := events.Default().ForSingleNode()
	top.ObjectStores = append(top.ObjectStores, extra...)
	return top
}

func newRig(t *testing.T) *rig {
	t.Helper()
	clock := clockwork.NewFakeClockAt(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC))
	bus := membus.New(clock)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), topology()))
	spec := events.ObjectStoreSpec{Name: bucket, MaxBytes: 1 << 20}
	blobs := objects.NewMemoryBlobs(clock.Now)
	require.NoError(t, blobs.EnsureBucket(t.Context(), bucket))
	return &rig{clock: clock, bus: bus, spec: spec, index: bus.KV(events.ObjectIndexBucket(bucket)), blobs: blobs}
}

func (r *rig) store(blobs events.BlobStore, opts ...objects.Option) *objects.Store {
	return objects.New(r.spec, r.index, blobs, append([]objects.Option{objects.WithClock(r.clock.Now)}, opts...)...)
}

func put(t *testing.T, s events.ObjectStore, name, body string) events.ObjectInfo {
	t.Helper()
	info, err := s.Put(t.Context(), name, strings.NewReader(body), events.ObjectMeta{Headers: map[string]string{"Content-Type": "image/png"}})
	require.NoError(t, err)
	return info
}

func read(t *testing.T, s events.ObjectStore, name string) string {
	t.Helper()
	_, rc, err := s.Get(t.Context(), name)
	require.NoError(t, err)
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	require.NoError(t, err)
	return string(b)
}

// TestAPutDeletesTheBlobItReplaced: a blob is written once and never
// replaced, so an overwrite is a new blob, and the one the old record named
// goes.
func TestAPutDeletesTheBlobItReplaced(t *testing.T) {
	r := newRig(t)
	s := r.store(r.blobs)
	put(t, s, "movie/u1/poster/original", "v1")
	first := r.blobs.Keys(bucket)
	require.Len(t, first, 1)
	assert.True(t, strings.HasPrefix(first[0], objects.BlobPrefix("movie/u1/poster/original")), "the blob key starts with its name: %s", first[0])

	put(t, s, "movie/u1/poster/original", "v2")
	second := r.blobs.Keys(bucket)
	require.Len(t, second, 1, "the replaced blob is deleted")
	assert.NotEqual(t, first[0], second[0])
	assert.Equal(t, "v2", read(t, s, "movie/u1/poster/original"))

	require.NoError(t, s.Delete(t.Context(), "movie/u1/poster/original"))
	assert.Empty(t, r.blobs.Keys(bucket), "a delete removes the blob")
}

// failingKV fails every Create and Update.
type failingKV struct{ events.KV }

func (failingKV) Create(context.Context, string, []byte, ...events.KVOption) (uint64, error) {
	return 0, errors.New("index down")
}

func (failingKV) Update(context.Context, string, []byte, uint64) (uint64, error) {
	return 0, errors.New("index down")
}

// TestAPutWhoseRecordFailsLeavesNoBlob: the blob precedes its record; a
// record that cannot be written takes its blob with it.
func TestAPutWhoseRecordFailsLeavesNoBlob(t *testing.T) {
	r := newRig(t)
	s := objects.New(r.spec, failingKV{r.index}, r.blobs)
	_, err := s.Put(t.Context(), "movie/u1/poster/original", strings.NewReader("v1"), events.ObjectMeta{})
	require.ErrorContains(t, err, "index down")
	assert.Empty(t, r.blobs.Keys(bucket))
}

// lagging answers ErrObjectNotFound for the first misses reads: a filer
// that has not yet learned of a blob another filer wrote.
type lagging struct {
	events.BlobStore
	misses atomic.Int32
	reads  atomic.Int32
}

func (l *lagging) GetBlob(ctx context.Context, b, key string) (io.ReadCloser, error) {
	if l.reads.Add(1) <= l.misses.Load() {
		return nil, events.ErrObjectNotFound
	}
	return l.BlobStore.GetBlob(ctx, b, key)
}

// TestAGetWaitsForABlobAFilerHasNotSeen: SeaweedFS filers learn of each
// other's writes asynchronously; a read waits out the lag, and a blob still
// missing after the wait is ErrObjectNotFound.
func TestAGetWaitsForABlobAFilerHasNotSeen(t *testing.T) {
	r := newRig(t)
	l := &lagging{BlobStore: r.blobs}
	s := r.store(l, objects.WithBlobWait(5*time.Second))
	put(t, s, "movie/u1/poster/original", "v1")
	l.misses.Store(3)
	assert.Equal(t, "v1", read(t, s, "movie/u1/poster/original"))
	assert.EqualValues(t, 4, l.reads.Load())

	l.reads.Store(0)
	l.misses.Store(1000)
	s = r.store(l, objects.WithBlobWait(200*time.Millisecond))
	_, _, err := s.Get(t.Context(), "movie/u1/poster/original")
	require.ErrorIs(t, err, events.ErrObjectNotFound)
	assert.Contains(t, err.Error(), "which the blob store does not hold")
}

// replacing deletes nothing but, on its first read, has a Put replace the
// object and then answers that the blob it was asked for is gone -- what a
// reader holding a record sees when an overwrite lands between its two
// reads.
type replacing struct {
	events.BlobStore
	once func()
	done atomic.Bool
}

func (rp *replacing) GetBlob(ctx context.Context, b, key string) (io.ReadCloser, error) {
	if rp.done.CompareAndSwap(false, true) {
		rp.once()
		return nil, events.ErrObjectNotFound
	}
	return rp.BlobStore.GetBlob(ctx, b, key)
}

// TestAGetReadsTheNewBlobOfARecordReplacedMeanwhile: no wait for a blob
// whose record has moved on: the new record's blob is read at once.
func TestAGetReadsTheNewBlobOfARecordReplacedMeanwhile(t *testing.T) {
	r := newRig(t)
	plain := r.store(r.blobs)
	put(t, plain, "movie/u1/poster/original", "v1")
	rp := &replacing{BlobStore: r.blobs}
	rp.once = func() { put(t, plain, "movie/u1/poster/original", "v2") }
	s := r.store(rp, objects.WithBlobWait(time.Hour))
	start := time.Now()
	assert.Equal(t, "v2", read(t, s, "movie/u1/poster/original"))
	assert.Less(t, time.Since(start), time.Second, "the moved record is read again at once")
}

// TestAReadFailsWhenTheBytesAreNotTheRecords: the digest is checked at the
// read's end.
func TestAReadFailsWhenTheBytesAreNotTheRecords(t *testing.T) {
	r := newRig(t)
	s := r.store(r.blobs)
	put(t, s, "movie/u1/poster/original", "the right bytes")
	key := r.blobs.Keys(bucket)[0]
	require.NoError(t, r.blobs.PutBlob(t.Context(), bucket, key, strings.NewReader("the wrong bytes"), -1, ""))
	_, rc, err := s.Get(t.Context(), "movie/u1/poster/original")
	require.NoError(t, err)
	defer func() { _ = rc.Close() }()
	_, err = io.ReadAll(rc)
	require.ErrorContains(t, err, "where its record says")
}

// interleaving runs a Put of the same object before the first Update it
// sees: a SetMeta's read and its write straddle an overwrite.
type interleaving struct {
	events.KV
	before func()
	done   atomic.Bool
}

func (i *interleaving) Update(ctx context.Context, key string, v []byte, rev uint64) (uint64, error) {
	if i.done.CompareAndSwap(false, true) {
		i.before()
	}
	return i.KV.Update(ctx, key, v, rev) //nolint:wrapcheck // a test double
}

// TestSetMetaNeverRestoresAReplacedBlob: SetMeta is a compare-and-swap, so
// a Put that lands between its read and its write is never undone -- its
// record would name the blob that Put deleted.
func TestSetMetaNeverRestoresAReplacedBlob(t *testing.T) {
	r := newRig(t)
	plain := r.store(r.blobs)
	put(t, plain, "movie/u1/poster/original", "v1")
	kv := &interleaving{KV: r.index}
	kv.before = func() { put(t, plain, "movie/u1/poster/original", "v2") }
	s := objects.New(r.spec, kv, r.blobs)
	require.NoError(t, s.SetMeta(t.Context(), "movie/u1/poster/original", events.ObjectMeta{Metadata: map[string]string{"k": "v"}}))
	assert.Equal(t, "v2", read(t, plain, "movie/u1/poster/original"), "the overwrite's bytes stand")
	info, err := plain.Info(t.Context(), "movie/u1/poster/original")
	require.NoError(t, err)
	assert.Equal(t, "v", info.Metadata["k"], "and the metadata was set on them")
}

// TestThePurgeTakesOrphansAndHollowRecords: an unnamed blob past grace goes,
// one inside it stays (a Put in progress), one older than the index stays
// (an index made again names none of the bytes); a record past grace whose
// blob is gone goes.
func TestThePurgeTakesOrphansAndHollowRecords(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	other := events.ObjectStoreSpec{Name: "clustarr-other"}
	require.NoError(t, r.blobs.EnsureBucket(ctx, other.Name))
	require.NoError(t, r.blobs.PutBlob(ctx, other.Name, "before-the-index@x", strings.NewReader("old"), -1, ""))
	r.clock.Advance(time.Minute)
	// The store's index is created after that blob.
	require.NoError(t, r.bus.Ensure(ctx, topology(other)))
	r.clock.Advance(time.Minute)
	s := objects.New(events.ObjectStoreSpec{Name: other.Name}, r.bus.KV(events.ObjectIndexBucket(other.Name)), r.blobs, objects.WithClock(r.clock.Now))

	put(t, s, "kept", "named")
	put(t, s, "hollow", "its blob goes")
	require.NoError(t, r.blobs.PutBlob(ctx, other.Name, "orphan@x", strings.NewReader("nobody's"), -1, ""))
	for _, k := range r.blobs.Keys(other.Name) {
		if strings.HasPrefix(k, "hollow@") {
			require.NoError(t, r.blobs.DeleteBlob(ctx, other.Name, k))
		}
	}
	r.clock.Advance(2 * time.Hour)
	require.NoError(t, r.blobs.PutBlob(ctx, other.Name, "in-progress@x", strings.NewReader("a Put's"), -1, ""))

	p, err := s.PurgeOrphanBlobs(ctx, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, 1, p.Blobs, "the orphan past grace")
	assert.EqualValues(t, len("nobody's"), p.Bytes)
	assert.Equal(t, 1, p.Records, "the hollow record")
	assert.Equal(t, 1, p.Kept, "the blob older than the index")
	keys := r.blobs.Keys(other.Name)
	assert.Contains(t, keys, "in-progress@x")
	assert.Contains(t, keys, "before-the-index@x")
	assert.NotContains(t, keys, "orphan@x")
	_, err = s.Info(ctx, "hollow")
	require.ErrorIs(t, err, events.ErrObjectNotFound)
	assert.Equal(t, "named", read(t, s, "kept"))
}

// TestThePurgeKeepsBlobsOlderThanItsIndex: an index lost and created again
// names none of the bytes; they are kept and counted, never deleted.
func TestThePurgeKeepsBlobsOlderThanItsIndex(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	s := r.store(r.blobs)
	put(t, s, "a", "1")
	put(t, s, "b", "2")
	r.clock.Advance(time.Hour)
	// The index is lost and made again: a fresh index, created now, over
	// the same blob bucket names none of the bytes.
	require.NoError(t, r.bus.Ensure(ctx, topology(events.ObjectStoreSpec{Name: "clustarr-fresh"})))
	s = objects.New(r.spec, r.bus.KV(events.ObjectIndexBucket("clustarr-fresh")), r.blobs, objects.WithClock(r.clock.Now))
	r.clock.Advance(2 * time.Hour)
	p, err := s.PurgeOrphanBlobs(ctx, time.Hour)
	require.NoError(t, err)
	assert.Zero(t, p.Blobs)
	assert.Equal(t, 2, p.Kept)
	assert.Len(t, r.blobs.Keys(bucket), 2)
}

// TestTheHollowGuardRemovesNoRecordsOnAShortListing: a blob store that
// lists far fewer blobs than the index names -- a filer still learning its
// peers' -- removes no record.
func TestTheHollowGuardRemovesNoRecordsOnAShortListing(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	s := r.store(r.blobs)
	for i := range 120 {
		put(t, s, "o/"+string(rune('a'+i%26))+strings.Repeat("x", i), "b")
	}
	for _, k := range r.blobs.Keys(bucket) {
		require.NoError(t, r.blobs.DeleteBlob(ctx, bucket, k))
	}
	r.clock.Advance(2 * time.Hour)
	p, err := s.PurgeOrphanBlobs(ctx, time.Hour)
	require.NoError(t, err)
	assert.Zero(t, p.Records)
	list, err := s.List(ctx, "")
	require.NoError(t, err)
	assert.Len(t, list, 120)
}

var kvKey = regexp.MustCompile(`^[-/_=.a-zA-Z0-9]+$`)

// TestKeysRoundTripAndAreValidEverywhere: every name is an index key that
// is a valid NATS KV key with no "@" and no wildcard, and a blob prefix that
// is a clean path, and reads back as itself.
func TestKeysRoundTripAndAreValidEverywhere(t *testing.T) {
	for _, name := range []string{
		"movie/0b5e-1f/poster/original", "abc123.start", "nzb/uid/0123abcd",
		"playlist/clustarr-system/argon", "logo/ns/name/0123456789abcdef",
		".hidden", "trailing.", "a..b", "/lead", "trail/", "a//b", "a/./b", "a/../b",
		"with space", "eq=sign", "at@sign", "ünïcode", "*>wild", "a.b/c.d",
	} {
		key := objects.Key(name)
		assert.Regexp(t, kvKey, key, name)
		assert.NotContains(t, key, "@", name)
		assert.False(t, strings.HasPrefix(key, ".") || strings.HasSuffix(key, ".") || strings.Contains(key, ".."), "%s: %s", name, key)
		path := strings.TrimSuffix(objects.BlobPrefix(name), "@")
		assert.False(t, strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") || strings.Contains(path, "//"), "%s: %s", name, path)
		for _, seg := range strings.Split(path, "/") {
			assert.NotContains(t, []string{".", ".."}, seg, name)
		}
		back, err := objects.Name(key)
		require.NoError(t, err, name)
		assert.Equal(t, name, back)
	}
	assert.Equal(t, "movie.u1.poster.original", objects.Key("movie/u1/poster/original"), "a path's segments are its key's tokens")
	assert.Equal(t, "movie/u1/poster/original@", objects.BlobPrefix("movie/u1/poster/original"))
	_, err := objects.Name("bad=Z1")
	require.Error(t, err)
}

// TestAListOfAnItemReadsOnlyItsRecords: a prefix of whole segments is a
// filtered read of the index, and finds exactly what a scan finds -- a name
// with a dot in a segment, one deeper, none of a neighbour whose name
// shares the prefix's characters but not its segment.
func TestAListOfAnItemReadsOnlyItsRecords(t *testing.T) {
	r := newRig(t)
	s := r.store(r.blobs)
	for _, n := range []string{
		"movie/u1/poster/original", "movie/u1/poster/overlay", "movie/u1/backdrop/a.b",
		"movie/u10/poster/original", "movie/u2/poster/original", "movie/u1x",
	} {
		put(t, s, n, n)
	}
	_, err := s.Put(t.Context(), "movie//u1", strings.NewReader("x"), events.ObjectMeta{})
	require.Error(t, err, "a name with an empty segment is refused")
	got, err := s.List(t.Context(), "movie/u1/")
	require.NoError(t, err)
	var names []string
	for _, o := range got {
		names = append(names, o.Name)
	}
	assert.Equal(t, []string{"movie/u1/backdrop/a.b", "movie/u1/poster/original", "movie/u1/poster/overlay"}, names)
	all, err := s.List(t.Context(), "movie/u1")
	require.NoError(t, err)
	assert.Len(t, all, 5, "a prefix inside a segment reads the index: u1's three, u10's, u1x")
	none, err := s.List(t.Context(), "series/")
	require.NoError(t, err)
	assert.Empty(t, none)
}

// TestABlobOfUnknownLengthRoundTrips: a reader with no Len is counted and
// hashed as it is written.
func TestABlobOfUnknownLengthRoundTrips(t *testing.T) {
	r := newRig(t)
	s := r.store(r.blobs)
	body := bytes.Repeat([]byte("0123456789"), 100_000)
	info, err := s.Put(t.Context(), "big", io.MultiReader(bytes.NewReader(body)), events.ObjectMeta{})
	require.NoError(t, err)
	assert.EqualValues(t, len(body), info.Size)
	assert.Equal(t, string(body), read(t, s, "big"))
}

// TestAStoreWithNoBlobsSaysSo: a process started without object storage.
func TestAStoreWithNoBlobsSaysSo(t *testing.T) {
	r := newRig(t)
	s := objects.New(r.spec, r.index, nil)
	_, err := s.Info(t.Context(), "x")
	require.ErrorIs(t, err, events.ErrNoBlobStore)
	_, err = s.Put(t.Context(), "x", strings.NewReader("y"), events.ObjectMeta{})
	require.ErrorIs(t, err, events.ErrNoBlobStore)
}
