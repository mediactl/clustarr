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

package records_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records"
)

// All answers what Keys and a Get of each key do: every record a Get reads,
// at Get's revision, and nothing a Get reads as absent.
func TestReaderAllReadsWhatGetReadsOfEveryKey(t *testing.T) {
	bus := newBus(t)
	kv := bus.KV(bucket)
	w := records.NewWriter(kv, spec(), "writer", "v1")
	uids := []string{"uid-a", "uid-b", "uid-c"}
	for i, uid := range uids {
		r := &rec{RecordHeader: schema.RecordHeader{MediaFile: schema.Ref{Namespace: "media", Name: uid, UID: uid}, Seq: int64(i + 1), State: records.StateAnswered}, Result: uid}
		_, err := w.Write(t.Context(), events.RecordKey(uid), r)
		require.NoError(t, err)
	}
	// What a Get reads as absent: bytes that are no record, a record under
	// another file's key, and a deleted key.
	_, err := kv.Put(t.Context(), events.RecordKey("uid-garbage"), []byte("{"))
	require.NoError(t, err)
	seed(t, bus, &rec{RecordHeader: schema.RecordHeader{MediaFile: schema.Ref{UID: "uid-elsewhere"}, Seq: 1, State: records.StateAnswered}})
	require.NoError(t, kv.Delete(t.Context(), events.RecordKey("uid-b")))

	reader := records.NewReader(kv, spec())
	all, err := reader.All(t.Context())
	require.NoError(t, err)

	var got []string
	for _, s := range all {
		got = append(got, s.Record.MediaFile.UID)
		want, rev, ok, err := reader.Get(t.Context(), events.RecordKey(s.Record.MediaFile.UID))
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, rev, s.Revision)
		assert.Equal(t, want, s.Record)
	}
	assert.Equal(t, []string{"uid-a", "uid-c"}, got, "in revision order, without the absent")
}

// TestFollowHandsOnTheBucketThenEveryWrite: a follower is handed what the
// bucket held when it began, told when that is all of it, then handed each
// write and each delete as it lands.
func TestFollowHandsOnTheBucketThenEveryWrite(t *testing.T) {
	kv := newBus(t).KV(bucket)
	sp := spec()
	w := records.NewWriter(kv, sp, "writer", "v1")
	record := func(uid string, seq int64) *rec {
		return &rec{RecordHeader: schema.RecordHeader{MediaFile: schema.Ref{Namespace: "media", Name: uid, UID: uid}, Seq: seq, State: records.StateAnswered}, Result: uid}
	}
	for _, uid := range []string{"a", "b"} {
		_, err := w.Write(t.Context(), events.RecordKey(uid), record(uid, 1))
		require.NoError(t, err)
	}

	type seen struct {
		key string
		seq int64
		ok  bool
	}
	got := make(chan seen, 16)
	synced := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- records.NewReader(kv, sp).Follow(ctx, func(key string, r *rec, ok bool) {
			s := seen{key: key, ok: ok}
			if ok {
				s.seq = r.Seq
			}
			got <- s
		}, func() { close(synced) })
	}()
	next := func() seen {
		select {
		case s := <-got:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("the follower was handed nothing")
			return seen{}
		}
	}
	assert.Equal(t, seen{events.RecordKey("a"), 1, true}, next())
	assert.Equal(t, seen{events.RecordKey("b"), 1, true}, next())
	select {
	case <-synced:
	case <-time.After(5 * time.Second):
		t.Fatal("the follower was never told it held the bucket")
	}
	_, err := w.Write(t.Context(), events.RecordKey("a"), record("a", 2))
	require.NoError(t, err)
	assert.Equal(t, seen{events.RecordKey("a"), 2, true}, next())
	require.NoError(t, kv.Delete(t.Context(), events.RecordKey("b")))
	assert.Equal(t, seen{events.RecordKey("b"), 0, false}, next())

	cancel()
	require.NoError(t, <-done, "a follower whose context ended reports no error")
}
