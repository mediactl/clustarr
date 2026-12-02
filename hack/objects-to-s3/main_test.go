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

package main

import (
	"io"
	"strings"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/natsbus"
	"github.com/mediactl/clustarr/pkg/events/s3blobs"
	"github.com/mediactl/clustarr/pkg/events/s3blobs/s3test"
)

// TestTheCopyCarriesEveryLiveObjectAndRunsAgain: a JetStream object store
// as talos holds it -- a metadata index stream beside the bucket, an object
// written twice, one deleted -- is copied whole: every live object's bytes,
// headers, metadata and ModTime, nothing deleted; a second run copies
// nothing, and --since takes only what NATS recorded after it.
func TestTheCopyCarriesEveryLiveObjectAndRunsAgain(t *testing.T) {
	ctx := t.Context()
	srv, err := natsserver.NewServer(&natsserver.Options{
		ServerName: "objects-to-s3", Host: "127.0.0.1", Port: -1, JetStream: true,
		StoreDir: t.TempDir(), JetStreamMaxStore: 1 << 30, NoLog: true, NoSigs: true,
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(20*time.Second))
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	require.NoError(t, err)

	const bucket = events.BucketArtwork
	src, err := js.CreateObjectStore(ctx, jetstream.ObjectStoreConfig{Bucket: bucket})
	require.NoError(t, err)
	_, err = js.CreateStream(ctx, jetstream.StreamConfig{
		Name: "OBJMETA_" + bucket, MaxMsgsPerSubject: 1,
		Sources: []*jetstream.StreamSource{{Name: "OBJ_" + bucket, FilterSubject: "$O." + bucket + ".M.>"}},
	})
	require.NoError(t, err)
	put := func(name, body string, meta map[string]string) {
		t.Helper()
		_, err := src.Put(ctx, jetstream.ObjectMeta{
			Name: name, Headers: nats.Header{"Content-Type": []string{"image/png"}}, Metadata: meta,
		}, strings.NewReader(body))
		require.NoError(t, err)
	}
	big := strings.Repeat("0123456789", 300_000) // chunked across many messages
	put("movie/u1/poster/original", "first", nil)
	put("movie/u1/poster/original", big, map[string]string{"clustarr.io/uid": "u1"})
	put("movie/u2/poster/original", "two", map[string]string{"clustarr.io/uid": "u2"})
	put("movie/u3/poster/original", "gone", nil)
	require.NoError(t, src.Delete(ctx, "movie/u3/poster/original"))
	require.Eventually(t, func() bool {
		s, err := js.Stream(ctx, "OBJMETA_"+bucket)
		return err == nil && s.CachedInfo() != nil && func() bool {
			i, err := s.Info(ctx)
			return err == nil && i.State.NumSubjects == 3
		}()
	}, 10*time.Second, 50*time.Millisecond, "the metadata index caught up")

	cfg := s3test.Server(t)
	blobs, err := s3blobs.New(cfg)
	require.NoError(t, err)
	bus, err := natsbus.New(nc, natsbus.WithBlobs(blobs))
	require.NoError(t, err)
	spec, ok := events.Default().ObjectStore(bucket)
	require.True(t, ok)
	spec.Replicas = 1

	o := options{workers: 4}
	require.NoError(t, copyStore(ctx, o, js, bus, blobs, spec))

	dst := bus.ObjectStore(bucket)
	list, err := dst.List(ctx, "")
	require.NoError(t, err)
	require.Len(t, list, 2, "the deleted object is not copied")
	srcInfo, err := src.GetInfo(ctx, "movie/u1/poster/original")
	require.NoError(t, err)
	info, r, err := dst.Get(ctx, "movie/u1/poster/original")
	require.NoError(t, err)
	got, err := io.ReadAll(r)
	require.NoError(t, r.Close())
	require.NoError(t, err)
	assert.Equal(t, big, string(got), "the latest version, whole")
	assert.Equal(t, "image/png", info.Headers["Content-Type"])
	assert.Equal(t, "u1", info.Metadata["clustarr.io/uid"])
	assert.True(t, info.ModTime.Equal(srcInfo.ModTime), "the ModTime NATS recorded: %s, want %s", info.ModTime, srcInfo.ModTime)

	// Again: nothing to copy.
	before := blobKeys(t, blobs, bucket)
	require.NoError(t, copyStore(ctx, o, js, bus, blobs, spec))
	assert.Equal(t, before, blobKeys(t, blobs, bucket), "a second run writes nothing")

	// --since: only what NATS recorded after it.
	cut := time.Now()
	put("movie/u2/poster/original", "two, again", map[string]string{"clustarr.io/uid": "u2"})
	require.Eventually(t, func() bool {
		recs, err := records(ctx, js, bucket)
		if err != nil {
			return false
		}
		for _, r := range recs {
			if r.Name == "movie/u2/poster/original" && !r.ModTime.Before(cut) {
				return true
			}
		}
		return false
	}, 10*time.Second, 50*time.Millisecond)
	require.NoError(t, copyStore(ctx, options{workers: 2, since: cut}, js, bus, blobs, spec))
	_, r, err = dst.Get(ctx, "movie/u2/poster/original")
	require.NoError(t, err)
	got, err = io.ReadAll(r)
	require.NoError(t, r.Close())
	require.NoError(t, err)
	assert.Equal(t, "two, again", string(got))
}

func blobKeys(t *testing.T, blobs events.BlobStore, bucket string) []string {
	t.Helper()
	var out []string
	require.NoError(t, blobs.ListBlobs(t.Context(), bucket, func(b events.BlobInfo) error {
		out = append(out, b.Key)
		return nil
	}))
	return out
}
