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

// Command objects-to-s3 copies the JetStream object stores into the S3
// object stores of ADR-0029, once, for the talos cut-over
// (docs/runbooks/objects-to-seaweedfs.md). It is the one-time tool of that
// cut-over and is deleted after it: no release carries a migration (owner,
// 2026-10-07).
//
// For each store it ensures the blob bucket and the index, reads every
// object's record from the store's metadata index stream (OBJMETA_<store>,
// never a list of the whole bucket, which cost a NATS server 1.5 GB of heap
// on 2026-11-17; the bucket's own stream when there is no index), and
// writes each live object through pkg/events/objects with its ModTime,
// headers and metadata as they were, checking the digest it wrote against
// the one NATS recorded. An object the destination already holds at that
// ModTime or later is skipped, so it can be run again: --since copies only
// what NATS recorded after a time, the pass that follows the roll.
//
// Artwork is written in its final layout (ADR-0029 as amended 2026-12-02)
// through app/catalog/artwork.Write, as its writers write it: each blob
// named for its size and digest, a WebP converted to JPEG or PNG, and each
// original's and overlay's responsive widths scaled from the copy -- so the
// cut-over fetches and draws nothing again. A converted image's digest is
// its new bytes', which an overlay drawn on it notices and is drawn again
// (in the renderer, not at a provider); an artwork object already copied is
// skipped only when its widths are there too.
//
//	NATS_URL=nats://127.0.0.1:4222 CLUSTARR_S3_ENDPOINT=http://127.0.0.1:8333 \
//	CLUSTARR_S3_ACCESS_KEY_ID=... CLUSTARR_S3_SECRET_ACCESS_KEY=... \
//	  go run ./hack/objects-to-s3 [--stores clustarr-artwork,...] [--since 2026-12-02T20:00:00Z] [--dry-run]
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	catalogartwork "github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/app/catalog/artwork/sizes"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/natsbus"
	"github.com/mediactl/clustarr/pkg/events/objects"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "objects-to-s3:", err)
		os.Exit(1)
	}
}

type options struct {
	natsURL  string
	stores   []string
	since    time.Time
	dryRun   bool
	workers  int
	replicas int
}

func parse() (options, error) {
	var o options
	var stores, since string
	flag.StringVar(&o.natsURL, "nats-url", os.Getenv("NATS_URL"), "the NATS that holds the JetStream object stores")
	flag.StringVar(&stores, "stores", "", "comma-separated stores to copy; empty is every store of the default topology")
	flag.StringVar(&since, "since", "", "copy only objects NATS recorded at or after this RFC 3339 time")
	flag.BoolVar(&o.dryRun, "dry-run", false, "count what would be copied, write nothing")
	flag.IntVar(&o.workers, "workers", 8, "objects copied at once")
	flag.IntVar(&o.replicas, "replicas", 0, "the indexes' replicas when this tool creates them; 0 is the topology's (3)")
	flag.Parse()
	if o.natsURL == "" {
		return o, errors.New("--nats-url or $NATS_URL is required")
	}
	if since != "" {
		t, err := time.Parse(time.RFC3339, since)
		if err != nil {
			return o, fmt.Errorf("--since: %w", err)
		}
		o.since = t
	}
	for _, s := range strings.Split(stores, ",") {
		if s = strings.TrimSpace(s); s != "" {
			o.stores = append(o.stores, s)
		}
	}
	o.workers = max(o.workers, 1)
	return o, nil
}

func run(ctx context.Context) error {
	o, err := parse()
	if err != nil {
		return err
	}
	blobs, err := busconn.BlobsFromEnv(nil)
	if err != nil {
		return err
	}
	if blobs == nil {
		return errors.New("$CLUSTARR_S3_ENDPOINT is required: the S3 to copy into")
	}
	nc, err := nats.Connect(o.natsURL, nats.Name("objects-to-s3"))
	if err != nil {
		return fmt.Errorf("connect to %s: %w", o.natsURL, err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc, jetstream.WithDefaultTimeout(30*time.Second))
	if err != nil {
		return fmt.Errorf("jetstream: %w", err)
	}
	bus, err := natsbus.New(nc, natsbus.WithBlobs(blobs))
	if err != nil {
		return fmt.Errorf("bus: %w", err)
	}
	defer func() { _ = bus.Close() }()

	top := events.Default()
	names := o.stores
	if len(names) == 0 {
		names = top.ObjectStoreNames()
	}
	var errs []error
	for _, name := range names {
		spec, ok := top.ObjectStore(name)
		if !ok {
			errs = append(errs, fmt.Errorf("%s is no object store of the topology", name))
			continue
		}
		if o.replicas > 0 {
			spec.Replicas = o.replicas
		}
		if err := copyStore(ctx, o, js, bus, blobs, spec); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// copyStore copies one store.
func copyStore(ctx context.Context, o options, js jetstream.JetStream, bus *natsbus.Bus, blobs events.BlobStore, spec events.ObjectStoreSpec) error {
	src, err := js.ObjectStore(ctx, spec.Name)
	if err != nil {
		return fmt.Errorf("bind the JetStream object store: %w", err)
	}
	infos, err := records(ctx, js, spec.Name)
	if err != nil {
		return err
	}
	if !o.dryRun {
		if err := blobs.EnsureBucket(ctx, spec.Name); err != nil {
			return err //nolint:wrapcheck // s3blobs names the bucket
		}
		if _, err := js.CreateOrUpdateKeyValue(ctx, events.KeyValueConfig(spec.IndexBucket())); err != nil {
			return fmt.Errorf("ensure the index %s: %w", spec.IndexBucket().Name, err)
		}
	}
	index := bus.KV(events.ObjectIndexBucket(spec.Name))

	var copied, skipped, failed atomic.Int64
	var bytes atomic.Uint64
	var mu sync.Mutex
	var errs []error
	work := make(chan jetstream.ObjectInfo)
	var wg sync.WaitGroup
	for range o.workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for info := range work {
				// A record whose chunks are gone stalls a Get until its
				// context ends: each object has two minutes, and one that
				// takes them is a failure, not a frozen worker.
				octx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				n, did, err := copyObject(octx, o, src, index, blobs, spec, info)
				if err != nil && errors.Is(octx.Err(), context.DeadlineExceeded) {
					err = fmt.Errorf("hollow or stalled: %w", err)
				}
				cancel()
				switch {
				case err != nil:
					failed.Add(1)
					mu.Lock()
					if len(errs) < 20 {
						errs = append(errs, fmt.Errorf("%s: %w", info.Name, err))
					}
					mu.Unlock()
				case did:
					copied.Add(1)
					bytes.Add(n)
				default:
					skipped.Add(1)
				}
				if done := copied.Load() + skipped.Load() + failed.Load(); done%1000 == 0 {
					fmt.Fprintf(os.Stderr, "%s: %d of %d\n", spec.Name, done, len(infos))
				}
			}
		}()
	}
	for _, info := range infos {
		select {
		case work <- info:
		case <-ctx.Done():
		}
	}
	close(work)
	wg.Wait()
	verb := "copied"
	if o.dryRun {
		verb = "would copy"
	}
	fmt.Printf("%s: %d objects, %s %d (%d bytes), skipped %d, failed %d\n",
		spec.Name, len(infos), verb, copied.Load(), bytes.Load(), skipped.Load(), failed.Load())
	if err := ctx.Err(); err != nil {
		return err //nolint:wrapcheck // interrupted
	}
	return errors.Join(errs...)
}

// copyObject copies info's object unless the destination holds it at its
// ModTime or later, or it is older than --since. It returns the bytes it
// copied and whether it did.
func copyObject(ctx context.Context, o options, src jetstream.ObjectStore, index events.KV, blobs events.BlobStore,
	spec events.ObjectStoreSpec, info jetstream.ObjectInfo,
) (uint64, bool, error) {
	if !o.since.IsZero() && info.ModTime.Before(o.since) {
		return 0, false, nil // the index recorded it before --since, so NATS did too
	}
	// The record as the bucket holds it now, with the ModTime NATS
	// stamped it with (a direct get of one message, not a scan).
	cur, err := src.GetInfo(ctx, info.Name)
	if errors.Is(err, jetstream.ErrObjectNotFound) {
		return 0, false, nil // deleted since the index was read
	}
	if err != nil {
		return 0, false, fmt.Errorf("its record in NATS: %w", err)
	}
	info = *cur
	modTime := info.ModTime
	dst := objects.New(spec, index, blobs, objects.WithClock(func() time.Time { return modTime }))
	if cur, err := dst.Info(ctx, info.Name); err == nil && !info.ModTime.After(cur.ModTime) && complete(ctx, dst, spec.Name, info.Name, cur) {
		return 0, false, nil
	} else if err != nil && !errors.Is(err, events.ErrObjectNotFound) && !o.dryRun {
		return 0, false, err //nolint:wrapcheck // objects names the object
	}
	if o.dryRun {
		return info.Size, true, nil
	}
	want, err := jetstream.DecodeObjectDigest(info.Digest)
	if err != nil {
		return 0, false, fmt.Errorf("its digest %q: %w", info.Digest, err)
	}
	r, err := src.Get(ctx, info.Name)
	if err != nil {
		return 0, false, fmt.Errorf("read it from NATS: %w", err)
	}
	defer func() { _ = r.Close() }()
	meta := events.ObjectMeta{Headers: headers(info.Headers), Metadata: info.Metadata}
	if kind, uid, t, variant, ok := artworkKey(spec.Name, info.Name); ok {
		return copyArtwork(ctx, dst, r, kind, uid, t, variant, want, info, meta)
	}
	got, err := dst.Put(ctx, info.Name, r, meta)
	if err != nil {
		return 0, false, err //nolint:wrapcheck // objects names the object
	}
	if got.Digest != hex.EncodeToString(want) || uint64(got.Size) != info.Size {
		return 0, false, fmt.Errorf("wrote %d bytes hashing to %s, NATS recorded %d and %x", got.Size, got.Digest, info.Size, want)
	}
	return info.Size, true, nil
}

// artworkKey splits an artwork object's name, "<kind>/<uid>/<type>/<variant>"
// (events.ArtworkKey); false for any other store or name.
func artworkKey(store, name string) (commonv1.MediaKind, types.UID, catalogv1alpha1.ImageType, string, bool) {
	if store != events.BucketArtwork {
		return "", "", "", "", false
	}
	p := strings.Split(name, "/")
	if len(p) != 4 || p[0] == "" || p[1] == "" || p[2] == "" || !events.KnownArtworkVariant(p[3]) {
		return "", "", "", "", false
	}
	return commonv1.MediaKind(p[0]), types.UID(p[1]), catalogv1alpha1.ImageType(p[2]), p[3], true
}

// copyArtwork writes one artwork object as its writer would
// (catalogartwork.Write), its bytes checked against what NATS recorded
// before any conversion.
func copyArtwork(ctx context.Context, dst events.ObjectStore, r io.Reader, kind commonv1.MediaKind, uid types.UID,
	t catalogv1alpha1.ImageType, variant string, want []byte, info jetstream.ObjectInfo, meta events.ObjectMeta,
) (uint64, bool, error) {
	body, err := io.ReadAll(io.LimitReader(r, events.ArtworkMaxImageBytes+1))
	if err != nil {
		return 0, false, fmt.Errorf("read it from NATS: %w", err)
	}
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:], want) {
		return 0, false, fmt.Errorf("read %d bytes hashing to %x, NATS recorded %x", len(body), sum, want)
	}
	img, err := sizes.Storable(body, meta.Headers[events.HeaderContentType])
	if err != nil {
		return 0, false, err //nolint:wrapcheck // catalogartwork says what failed
	}
	if _, err := sizes.Write(ctx, dst, kind, uid, t, variant, img, meta); err != nil {
		return 0, false, err //nolint:wrapcheck // catalogartwork names the key
	}
	return info.Size, true, nil
}

// complete reports whether the artwork object named name, at cur, has every
// width rendition its size calls for, each scaled from it.
func complete(ctx context.Context, dst events.ObjectStore, store, name string, cur events.ObjectInfo) bool {
	_, _, t, variant, ok := artworkKey(store, name)
	if !ok || (variant != events.ArtworkVariantOriginal && variant != events.ArtworkVariantOverlay) {
		return true
	}
	w, _ := strconv.Atoi(cur.Metadata[events.ArtworkMetaKeyWidth])
	for i, wkey := range catalogartwork.WidthKeys(name, t) {
		if catalogartwork.RenditionWidths(t)[i] >= w {
			continue
		}
		wi, err := dst.Info(ctx, wkey)
		if err != nil || wi.Metadata[events.ArtworkMetaKeyRenditionOf] != cur.Digest {
			return false
		}
	}
	return true
}

func headers(h nats.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	m := make(map[string]string, len(h))
	for k, v := range h {
		if len(v) > 0 {
			m[k] = v[0]
		}
	}
	return m
}

// records reads every live object's record of bucket: the latest message
// of each metadata subject of its metadata index stream, else of its own,
// each with its message's time for a ModTime.
func records(ctx context.Context, js jetstream.JetStream, bucket string) ([]jetstream.ObjectInfo, error) {
	stream := "OBJMETA_" + bucket
	want := uint64(0)
	if st, err := js.Stream(ctx, stream); err != nil {
		if !errors.Is(err, jetstream.ErrStreamNotFound) {
			return nil, fmt.Errorf("look up %s: %w", stream, err)
		}
		fmt.Fprintf(os.Stderr, "%s: no metadata index; reading the bucket's own stream\n", bucket)
		stream = "OBJ_" + bucket
	} else {
		info := st.CachedInfo()
		// The index is sourced from the bucket's stream: one that lags
		// would leave out the newest records, silently.
		for _, src := range info.Sources {
			if src != nil && src.Lag > 0 {
				return nil, fmt.Errorf("%s: its source %s lags by %d messages; wait for it to catch up", stream, src.Name, src.Lag)
			}
		}
		// Every subject is one object's last record, a deleted one's
		// included (MaxMsgsPerSubject 1): a read that ends with fewer
		// messages is a read cut short, never the store's end.
		want = info.State.NumSubjects
	}
	// A plain pull consumer: an ordered one resets after a stall and starts
	// again by sequence, which brings older records of a name back, and it
	// asks to be made by a subject that ends in the filter's wildcard.
	cons, err := js.CreateConsumer(ctx, stream, jetstream.ConsumerConfig{
		FilterSubjects:    []string{"$O." + bucket + ".M.>"},
		DeliverPolicy:     jetstream.DeliverLastPerSubjectPolicy,
		AckPolicy:         jetstream.AckNonePolicy,
		MemoryStorage:     true,
		Replicas:          1,
		InactiveThreshold: 5 * time.Minute,
	})
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", stream, err)
	}
	defer func() { _ = js.DeleteConsumer(context.WithoutCancel(ctx), stream, cons.CachedInfo().Name) }()
	latest := map[string]jetstream.ObjectInfo{}
	seqOf := map[string]uint64{}
	seen, idle := uint64(0), 0
	for {
		batch, err := cons.Fetch(500, jetstream.FetchMaxWait(5*time.Second))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", stream, err)
		}
		got, done := 0, false
		for msg := range batch.Messages() {
			got++
			var info jetstream.ObjectInfo
			if err := json.Unmarshal(msg.Data(), &info); err != nil {
				return nil, fmt.Errorf("decode a record of %s: %w", stream, err)
			}
			md, err := msg.Metadata()
			if err != nil {
				return nil, fmt.Errorf("a record's metadata: %w", err)
			}
			seen++
			// A record carries no ModTime of its own: it is its message's
			// time. The index's copy is stamped when the index took it, at
			// or after the bucket's, which is what --since needs; copyObject
			// reads the bucket's own.
			info.ModTime = md.Timestamp
			if md.Sequence.Stream > seqOf[info.Name] {
				seqOf[info.Name] = md.Sequence.Stream
				latest[info.Name] = info
			}
			if md.NumPending == 0 {
				done = true
			}
		}
		if err := batch.Error(); err != nil && !errors.Is(err, nats.ErrTimeout) && !errors.Is(err, jetstream.ErrNoMessages) {
			return nil, fmt.Errorf("read %s: %w", stream, err)
		}
		switch {
		case done:
		case got > 0:
			idle = 0
			continue
		case seen == 0 && want == 0:
			return nil, nil // an empty bucket
		default:
			// A stall is waited out; a minute of nothing is an error, not
			// the end.
			if idle++; idle < 12 {
				continue
			}
			return nil, fmt.Errorf("read %s: %d of %d records, then nothing for a minute", stream, seen, want)
		}
		if seen < want {
			return nil, fmt.Errorf("read %s: %d of %d records", stream, seen, want)
		}
		out := make([]jetstream.ObjectInfo, 0, len(latest))
		for _, info := range latest {
			if !info.Deleted {
				out = append(out, info)
			}
		}
		return out, nil
	}
}
