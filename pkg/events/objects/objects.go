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

// Package objects is the one implementation of events.ObjectStore
// (ADR-0029): an object's record -- its size, digest, headers, metadata and
// the key of its bytes -- is a value of the store's index, a KV bucket
// (events.ObjectIndexBucket), and its bytes are a blob of an
// events.BlobStore, written once under a key no other write uses.
//
// A Put writes the blob, then the record, by compare-and-swap, then deletes
// the blob the record it replaced named. A reader reads the record, then
// the blob it names: a record never names a blob still being written, and a
// blob is never rewritten in place, so the bytes a reader gets are the
// bytes the record describes (the read checks the digest at its end). A
// Watch is the index's watch, so it replays and follows exactly what the
// index records.
//
// natsbus binds it to NATS KV and S3 (pkg/events/s3blobs), membus to its
// own KV and MemoryBlobs. Both run the one contract suite
// (pkg/events/contracttest) over it.
package objects

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// DefaultBlobWait is how long a Get waits for a blob its record names to be
// readable. A SeaweedFS filer learns of a blob another filer wrote a moment
// later (its metadata follows its peers asynchronously), so a read through
// one filer of a blob just written through another can miss it; a record
// whose blob is still missing after the wait is answered ErrObjectNotFound.
const DefaultBlobWait = 3 * time.Second

// casAttempts bounds a compare-and-swap loop on one record: past it another
// writer is rewriting the object without pause.
const casAttempts = 16

// cleanupTimeout bounds the deletes a write does after it has answered
// (the replaced blob) or failed (its own blob): they run past the caller's
// context, which may be what ended.
const cleanupTimeout = 10 * time.Second

// record is an object's value in its store's index.
type record struct {
	Blob     string            `json:"blob"`
	Size     int64             `json:"size"`
	Digest   string            `json:"digest"`
	ModTime  time.Time         `json:"modTime"`
	Headers  map[string]string `json:"headers,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// Store is one object store over its index and a BlobStore.
type Store struct {
	name     string
	index    events.KV
	blobs    events.BlobStore
	maxBytes int64
	now      func() time.Time
	blobWait time.Duration
}

var _ events.ObjectStore = (*Store)(nil)

// Option configures a Store.
type Option func(*Store)

// WithClock is the clock a Put and a SetMeta stamp ModTime from (membus's,
// so a test's fake clock orders objects).
func WithClock(now func() time.Time) Option { return func(s *Store) { s.now = now } }

// WithBlobWait is how long a Get waits for a missing blob (DefaultBlobWait).
func WithBlobWait(d time.Duration) Option { return func(s *Store) { s.blobWait = d } }

// New binds the object store spec describes to index, its records' bucket,
// and blobs, which holds its bytes in a bucket named spec.Name. A nil blobs
// is a store whose every method is events.ErrNoBlobStore.
func New(spec events.ObjectStoreSpec, index events.KV, blobs events.BlobStore, opts ...Option) *Store {
	s := &Store{
		name: spec.Name, index: index, blobs: blobs, maxBytes: spec.MaxBytes,
		now: time.Now, blobWait: DefaultBlobWait,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

func (s *Store) usable() error {
	if s.blobs == nil {
		return fmt.Errorf("objects: %s: %w", s.name, events.ErrNoBlobStore)
	}
	return nil
}

// newBlobKey is the blob key a Put of name writes: BlobPrefix(name) and 26
// random characters. "@" is escaped in a name, so the suffix is
// unambiguous, and no two writes share a key.
func newBlobKey(name string) string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24)
	return BlobPrefix(name) + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}

// read returns name's record and its revision.
func (s *Store) read(ctx context.Context, op, name string) (record, uint64, error) {
	e, err := s.index.Get(ctx, Key(name))
	if err != nil {
		if errors.Is(err, events.ErrKeyNotFound) {
			return record{}, 0, fmt.Errorf("objects: %s %s/%s: %w", op, s.name, name, events.ErrObjectNotFound)
		}
		return record{}, 0, fmt.Errorf("objects: %s %s/%s: %w", op, s.name, name, err)
	}
	rec, err := decode(e.Value)
	if err != nil {
		return record{}, 0, fmt.Errorf("objects: %s %s/%s: %w", op, s.name, name, err)
	}
	return rec, e.Revision, nil
}

func decode(v []byte) (record, error) {
	var rec record
	if err := json.Unmarshal(v, &rec); err != nil {
		return record{}, fmt.Errorf("decode record: %w", err)
	}
	if rec.Blob == "" {
		return record{}, errors.New("decode record: it names no blob")
	}
	return rec, nil
}

func infoOf(name string, rec record) events.ObjectInfo {
	return events.ObjectInfo{
		Name:     name,
		Blob:     rec.Blob,
		Size:     rec.Size,
		Digest:   rec.Digest,
		ModTime:  rec.ModTime,
		Headers:  cloneMap(rec.Headers),
		Metadata: cloneMap(rec.Metadata),
	}
}

func cloneMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

// Get reads name's record, then the blob it names. A missing blob is
// looked for again, the record first: a record a Put replaced meanwhile
// names a new blob, which is read at once; the same record is read again
// for up to the store's blob wait, so a filer that had not yet learned of
// the blob learns of it. The wait is the wall clock's, never the store's
// clock (a test's fake one would never let it end).
func (s *Store) Get(ctx context.Context, name string) (events.ObjectInfo, io.ReadCloser, error) {
	if err := s.usable(); err != nil {
		return events.ObjectInfo{}, nil, err
	}
	start := time.Now()
	delay := 50 * time.Millisecond
	missing := ""
	for {
		rec, _, err := s.read(ctx, "get", name)
		if err != nil {
			return events.ObjectInfo{}, nil, err
		}
		rc, err := s.blobs.GetBlob(ctx, s.name, rec.Blob)
		if err == nil {
			if missing == rec.Blob {
				metrics.ObjectBlobWaitsTotal.WithLabelValues(s.name, "found").Inc()
			}
			return infoOf(name, rec), &reader{rc: rc, ctx: ctx, h: sha256.New(), rec: rec, bucket: s.name, name: name}, nil
		}
		if !errors.Is(err, events.ErrObjectNotFound) {
			return events.ObjectInfo{}, nil, readError(ctx, s.name, name, err)
		}
		if missing != rec.Blob {
			// The first miss of this blob: the record may have moved on.
			missing = rec.Blob
			start = time.Now()
			continue
		}
		if time.Since(start) >= s.blobWait {
			metrics.ObjectBlobWaitsTotal.WithLabelValues(s.name, "missing").Inc()
			return events.ObjectInfo{}, nil, fmt.Errorf("objects: get %s/%s: its record names blob %s, which the blob store does not hold: %w",
				s.name, name, rec.Blob, events.ErrObjectNotFound)
		}
		select {
		case <-ctx.Done():
			return events.ObjectInfo{}, nil, fmt.Errorf("objects: get %s/%s: %w", s.name, name, ctx.Err())
		case <-time.After(delay):
		}
		delay = min(delay*2, time.Second)
	}
}

// reader is a blob being read: it fails at its end when what it read is not
// the record's size and digest, and once ctx is done a failed read is
// ctx.Err().
type reader struct {
	rc           io.ReadCloser
	ctx          context.Context
	h            hash.Hash
	n            int64
	rec          record
	bucket, name string
}

func (r *reader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	r.h.Write(p[:n])
	r.n += int64(n)
	if errors.Is(err, io.EOF) {
		if r.n != r.rec.Size || hex.EncodeToString(r.h.Sum(nil)) != r.rec.Digest {
			return n, fmt.Errorf("objects: read %s/%s: %d bytes hashing to %s, where its record says %d and %s",
				r.bucket, r.name, r.n, hex.EncodeToString(r.h.Sum(nil)), r.rec.Size, r.rec.Digest)
		}
		return n, err
	}
	if err != nil {
		return n, readError(r.ctx, r.bucket, r.name, err)
	}
	return n, nil
}

func (r *reader) Close() error { return r.rc.Close() }

// readError names a failed read: ctx's own error once ctx is done, the
// blob store's words kept in the message.
func readError(ctx context.Context, bucket, name string, err error) error {
	if cerr := ctx.Err(); cerr != nil && !errors.Is(err, cerr) {
		return fmt.Errorf("objects: read %s/%s: %w (%v)", bucket, name, cerr, err) //nolint:errorlint // the store's words, not its error
	}
	return fmt.Errorf("objects: read %s/%s: %w", bucket, name, err)
}

// counter counts and hashes what passes through it.
type counter struct {
	r io.Reader
	h hash.Hash
	n int64
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.h.Write(p[:n])
	c.n += int64(n)
	return n, err //nolint:wrapcheck // a reader passes its source's io.EOF through bare
}

// Put writes r as a new blob, then name's record naming it, then deletes
// the blob of the record it replaced. A Put that fails after its blob was
// written deletes that blob; one whose delete fails leaves it to the orphan
// purge.
func (s *Store) Put(ctx context.Context, name string, r io.Reader, meta events.ObjectMeta) (events.ObjectInfo, error) {
	if err := s.usable(); err != nil {
		return events.ObjectInfo{}, err
	}
	if err := validName(name); err != nil {
		return events.ObjectInfo{}, err
	}
	size := int64(-1)
	if l, ok := r.(interface{ Len() int }); ok {
		size = int64(l.Len())
	}
	blob := newBlobKey(name)
	if meta.BlobName != "" {
		if !validBlobName(meta.BlobName) {
			return events.ObjectInfo{}, fmt.Errorf("objects: put %s/%s: blob name %q: letters, digits, '.', '-' and '_', at most 128, from a letter or digit",
				s.name, name, meta.BlobName)
		}
		blob = strings.TrimSuffix(BlobPrefix(name), "@") + "/" + meta.BlobName
	}
	c := &counter{r: r, h: sha256.New()}
	// A named blob may be the one the current record names (the same bytes
	// written again): a failure never deletes it, and the purge takes it if
	// nothing names it.
	named := meta.BlobName != ""
	if err := s.blobs.PutBlob(ctx, s.name, blob, c, size, meta.Headers["Content-Type"]); err != nil {
		metrics.ObjectPutErrorsTotal.WithLabelValues(s.name, putFailure(ctx, "blob")).Inc()
		if !named {
			s.dropBlob(ctx, blob)
		}
		return events.ObjectInfo{}, fmt.Errorf("objects: put %s/%s: write its bytes: %w", s.name, name, err)
	}
	rec := record{
		Blob: blob, Size: c.n, Digest: hex.EncodeToString(c.h.Sum(nil)), ModTime: s.now().UTC(),
		Headers: cloneMap(meta.Headers), Metadata: cloneMap(meta.Metadata),
	}
	replaced, err := s.swap(ctx, name, func(record, bool) (record, error) { return rec, nil })
	if err != nil {
		metrics.ObjectPutErrorsTotal.WithLabelValues(s.name, putFailure(ctx, "index")).Inc()
		if !named {
			s.dropBlob(ctx, blob)
		}
		return events.ObjectInfo{}, fmt.Errorf("objects: put %s/%s: %w", s.name, name, err)
	}
	if replaced != "" && replaced != blob {
		s.dropBlob(ctx, replaced)
	}
	return infoOf(name, rec), nil
}

// putFailure is a failed Put's reason label (clustarr_object_put_errors_total):
// "timeout" when the caller's context ended, else the step that failed.
func putFailure(ctx context.Context, step string) string {
	if ctx.Err() != nil {
		return "timeout"
	}
	return step
}

// dropBlob deletes blob after a write, past ctx: best effort, the orphan
// purge takes what it leaves.
func (s *Store) dropBlob(ctx context.Context, blob string) {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if err := s.blobs.DeleteBlob(dctx, s.name, blob); err != nil {
		logging.FromContext(ctx).Warn("objects: could not delete a blob no record names; the orphan purge will",
			"bucket", s.name, "blob", blob, "err", err)
	}
}

// swap writes name's record by compare-and-swap: next is given the current
// record (and whether there is one) and returns the one to write. It
// returns the blob the replaced record named, "" when there was none.
func (s *Store) swap(ctx context.Context, name string, next func(cur record, ok bool) (record, error)) (string, error) {
	key := Key(name)
	for range casAttempts {
		var cur record
		var rev uint64
		e, err := s.index.Get(ctx, key)
		switch {
		case err == nil:
			if cur, err = decode(e.Value); err != nil {
				// A record nothing can read is replaced; its blob, if
				// any, is the orphan purge's.
				cur = record{}
			}
			rev = e.Revision
		case errors.Is(err, events.ErrKeyNotFound):
		default:
			return "", err
		}
		rec, err := next(cur, rev != 0 && cur.Blob != "")
		if err != nil {
			return "", err
		}
		v, err := json.Marshal(rec)
		if err != nil {
			return "", fmt.Errorf("encode record: %w", err)
		}
		if rev == 0 {
			_, err = s.index.Create(ctx, key, v)
		} else {
			_, err = s.index.Update(ctx, key, v, rev)
		}
		switch {
		case err == nil:
			return cur.Blob, nil
		case errors.Is(err, events.ErrKeyExists), errors.Is(err, events.ErrRevisionMismatch):
			continue // another writer moved it: read it again
		default:
			return "", err
		}
	}
	return "", fmt.Errorf("record of %s rewritten %d times while this write tried: %w", name, casAttempts, events.ErrRevisionMismatch)
}

// SetMeta replaces name's headers and metadata, its bytes untouched. A
// compare-and-swap, so a record a Put wrote meanwhile is never replaced by
// one naming the blob that Put deleted.
func (s *Store) SetMeta(ctx context.Context, name string, meta events.ObjectMeta) error {
	if err := s.usable(); err != nil {
		return err
	}
	_, err := s.swap(ctx, name, func(cur record, ok bool) (record, error) {
		if !ok {
			return record{}, events.ErrObjectNotFound
		}
		cur.Headers = cloneMap(meta.Headers)
		cur.Metadata = cloneMap(meta.Metadata)
		cur.ModTime = s.now().UTC()
		return cur, nil
	})
	if err != nil {
		return fmt.Errorf("objects: set meta %s/%s: %w", s.name, name, err)
	}
	return nil
}

// Delete removes name's record, by compare-and-swap, then its blob.
func (s *Store) Delete(ctx context.Context, name string) error {
	if err := s.usable(); err != nil {
		return err
	}
	for range casAttempts {
		rec, rev, err := s.read(ctx, "delete", name)
		if err != nil {
			return err
		}
		err = s.index.DeleteRevision(ctx, Key(name), rev)
		if errors.Is(err, events.ErrRevisionMismatch) {
			continue
		}
		if err != nil {
			return fmt.Errorf("objects: delete %s/%s: %w", s.name, name, err)
		}
		s.dropBlob(ctx, rec.Blob)
		return nil
	}
	return fmt.Errorf("objects: delete %s/%s: record rewritten %d times while this delete tried: %w",
		s.name, name, casAttempts, events.ErrRevisionMismatch)
}

// Info returns name's record.
func (s *Store) Info(ctx context.Context, name string) (events.ObjectInfo, error) {
	if err := s.usable(); err != nil {
		return events.ObjectInfo{}, err
	}
	rec, _, err := s.read(ctx, "info", name)
	if err != nil {
		return events.ObjectInfo{}, err
	}
	return infoOf(name, rec), nil
}

// entry is one live record of the index.
type entry struct {
	name string
	key  string
	rev  uint64
	at   time.Time
	rec  record
}

// entries reads every live record. One that cannot be read is logged and
// skipped: it names no object a reader could use.
func (s *Store) entries(ctx context.Context) ([]entry, error) {
	all, err := s.index.Entries(ctx)
	if err != nil {
		return nil, fmt.Errorf("objects: read the index of %s: %w", s.name, err)
	}
	out := make([]entry, 0, len(all))
	for _, e := range all {
		name, err := Name(e.Key)
		if err != nil {
			logging.FromContext(ctx).Warn("objects: an index key names no object", "bucket", s.name, "key", e.Key, "err", err)
			continue
		}
		rec, err := decode(e.Value)
		if err != nil {
			logging.FromContext(ctx).Warn("objects: an index record cannot be read", "bucket", s.name, "object", name, "err", err)
			continue
		}
		out = append(out, entry{name: name, key: e.Key, rev: e.Revision, at: e.Created, rec: rec})
	}
	return out, nil
}

// matching reads the live records whose keys match pattern: the index's
// watch to its Synced mark.
func (s *Store) matching(ctx context.Context, pattern string) ([]entry, error) {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := s.index.Watch(wctx, pattern, events.WatchMarkSynced())
	if err != nil {
		return nil, fmt.Errorf("objects: read %s of %s: %w", pattern, s.name, err)
	}
	var out []entry
	for e := range ch {
		switch e.Operation {
		case events.KVSynced:
			return out, nil
		case events.KVDelete, events.KVPurge:
			continue
		}
		name, err := Name(e.Key)
		if err != nil {
			continue
		}
		rec, err := decode(e.Value)
		if err != nil {
			continue
		}
		out = append(out, entry{name: name, key: e.Key, rev: e.Revision, at: e.Created, rec: rec})
	}
	if err := ctx.Err(); err != nil {
		return nil, err //nolint:wrapcheck // the caller's own context
	}
	return nil, fmt.Errorf("objects: read %s of %s: the watch ended before it synced", pattern, s.name)
}

// List returns every object whose name starts with prefix, by name. A
// prefix of whole segments ("movie/<uid>/") reads only its records, the
// index's watch filtered to Key(prefix)+".>"; any other reads the index.
func (s *Store) List(ctx context.Context, prefix string) ([]events.ObjectInfo, error) {
	if err := s.usable(); err != nil {
		return nil, err
	}
	var all []entry
	var err error
	if p := strings.TrimSuffix(prefix, "/"); p != prefix && validName(p) == nil {
		all, err = s.matching(ctx, Key(p)+".>")
	} else {
		all, err = s.entries(ctx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]events.ObjectInfo, 0, len(all))
	for _, e := range all {
		if strings.HasPrefix(e.name, prefix) {
			out = append(out, infoOf(e.name, e.rec))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Watch is the index's watch, each entry an object event.
func (s *Store) Watch(ctx context.Context, opts ...events.WatchOption) (<-chan events.ObjectEvent, error) {
	if err := s.usable(); err != nil {
		return nil, err
	}
	wo := events.ResolveWatchOptions(opts)
	if wo.FromRevision != 0 {
		return nil, fmt.Errorf("objects: watch %s from revision %d: %w", s.name, wo.FromRevision, events.ErrWatchOptionUnsupported)
	}
	var ko []events.WatchOption
	if wo.UpdatesOnly {
		ko = append(ko, events.WatchUpdatesOnly())
	} else {
		ko = append(ko, events.WatchMarkSynced())
	}
	in, err := s.index.Watch(ctx, ">", ko...)
	if err != nil {
		return nil, fmt.Errorf("objects: watch %s: %w", s.name, err)
	}
	out := make(chan events.ObjectEvent)
	go func() {
		defer close(out)
		for e := range in {
			ev, ok := s.event(ctx, e)
			if !ok {
				continue
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// event is e as an object event; ok is false for an entry that names no
// object.
func (s *Store) event(ctx context.Context, e events.Entry) (events.ObjectEvent, bool) {
	if e.Operation == events.KVSynced {
		return events.ObjectEvent{Synced: true}, true
	}
	name, err := Name(e.Key)
	if err != nil {
		logging.FromContext(ctx).Warn("objects: an index key names no object", "bucket", s.name, "key", e.Key, "err", err)
		return events.ObjectEvent{}, false
	}
	if e.Operation == events.KVDelete || e.Operation == events.KVPurge {
		return events.ObjectEvent{Deleted: true, Info: events.ObjectInfo{Name: name}}, true
	}
	rec, err := decode(e.Value)
	if err != nil {
		logging.FromContext(ctx).Warn("objects: an index record cannot be read", "bucket", s.name, "object", name, "err", err)
		return events.ObjectEvent{}, false
	}
	return events.ObjectEvent{Info: infoOf(name, rec)}, true
}

// Created is when the index was created: its bucket's state, none of its
// records.
func (s *Store) Created(ctx context.Context) (time.Time, error) {
	if err := s.usable(); err != nil {
		return time.Time{}, err
	}
	st, err := s.index.Status(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("objects: creation time of %s: %w", s.name, err)
	}
	return st.Created, nil
}

// Status is the index's creation time and the sum of its records' sizes: a
// whole read of the index.
func (s *Store) Status(ctx context.Context) (events.ObjectStoreStatus, error) {
	if err := s.usable(); err != nil {
		return events.ObjectStoreStatus{}, err
	}
	st, err := s.index.Status(ctx)
	if err != nil {
		return events.ObjectStoreStatus{}, fmt.Errorf("objects: status of %s: %w", s.name, err)
	}
	all, err := s.entries(ctx)
	if err != nil {
		return events.ObjectStoreStatus{}, err
	}
	var size uint64
	for _, e := range all {
		size += uint64(max(e.rec.Size, 0))
	}
	return events.ObjectStoreStatus{
		Bucket: s.name, Created: st.Created, Bytes: size, MaxBytes: uint64(max(s.maxBytes, 0)),
	}, nil
}
