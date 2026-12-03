# ADR-0029: Object stores keep their bytes in S3 (SeaweedFS) and their records in NATS KV

**Status:** Accepted, 2026-12-02 (owner: "Migrate all object storage using Nats.io for files, images, etc to SeaweedFS"). Supersedes ADR-0011's choice of a JetStream object store (its one bucket, two writers split by variant and self-describing objects stand), and ADR-0020 §5's chunk sizes.

## Context

Four object stores hold clustarr's files: `clustarr-artwork` (originals,
overlays and their compact twins, 3.2 GiB on talos and doubling in ten
days), `clustarr-fingerprints` (segment detection's audio windows),
`clustarr-livetv` (playlists, guides, renders, logos) and
`clustarr-payloads` (fetched `.nzb` bodies). Since ADR-0011 each was a
JetStream object store: an object's bytes as chunk messages and its record
as a metadata message, in one stream on the three NATS servers that also
carry every work queue, KV bucket and event stream.

That cost more each month (`docs/claude/gotchas.md` has the record):

- A watch or a list of a bucket made the server read the whole stream for
  its metadata records: 1.5 GB of a NATS server's heap for 15 MB of records
  at every ui and manager start (2026-11-17), answered with a derived index
  stream per bucket (`OBJMETA_*`).
- Writing an object again made nats-server read every block written to the
  bucket since that object was last written: streams stalled 6 to 14 s
  several times a day, and every reader and writer waited it out.
- nats.go's `Put` is not atomic: a slow acknowledgement left a record whose
  chunks were purged, which read as present and could not be read (31
  posters on talos in ten days), answered with a hollow-record check after
  every failed `Put` and in the purge.
- A stream at its byte limit refused every write, and nothing said so (the
  fingerprint store, 2026-11-28), answered with eviction.
- The stores' 12 GiB of reservations sat on every NATS server's claim, on
  the control planes, beside etcd.

Each answer was a mechanism to keep working around a store that is not built
for blobs. NATS is very good at the small, ordered, compare-and-swap records
the stores need for their indexes and watches; it is the bytes that do not
belong there.

## Options

1. **Keep the JetStream object store** and the mechanisms above. Rejected:
   the stalls and the heap cost grow with the library.
2. **S3 alone**: bytes and metadata as the S3 object and its user metadata.
   S3 has no watch, and the manager's and the ui's artwork index
   (`pkg/events/objindex`) is a replay followed by every change, in order;
   polling a bucket of 50,000 objects (a `HeadObject` each for its
   metadata) is the whole-bucket read again. Rejected.
3. **S3 with SeaweedFS's filer notifications** for the change feed.
   Asynchronous, configured outside the chart's values, and a second
   ordering to reconcile with the writes. Rejected.
4. **Records in Postgres** beside the library store. The agents, markers and
   the Live TV executor would all need the database, which ADR-0024 keeps to
   four domains, and a feed of changes to it. Rejected.
5. **Bytes in S3, records in a NATS KV bucket per store.** Chosen.

## Decision

1. **An object store is two things** (`events.ObjectStoreSpec`): its
   **index**, the KV bucket `<store>-index` -- one record per live object:
   size, hex SHA-256, ModTime, headers, metadata and the key of its blob --
   and a **blob bucket** of the store's name in S3. The `events.ObjectStore`
   interface is unchanged for its callers.
2. **One implementation** (`pkg/events/objects`) over any `events.KV` and
   `events.BlobStore`: natsbus binds it to NATS KV and S3
   (`pkg/events/s3blobs`, minio-go, path-style, unsigned payloads), membus to
   its own KV and `objects.MemoryBlobs`. The one contract suite runs over
   both, natsbus's through the S3 adapter.
3. **A blob is written once under a key no other write uses**
   (`<escaped name>@<26 random characters>`) and never replaced. A `Put`
   writes the blob, then the record by compare-and-swap, then deletes the
   blob the replaced record named; `SetMeta` and `Delete` are
   compare-and-swaps too. A reader reads the record, then the blob it names,
   and checks the digest at the end: the bytes a reader gets are always the
   bytes the record describes, and an overwrite mid-read is the old version
   whole.
4. **A watch is the index's watch**; `List` and `Info` read the index. No
   read of a store touches S3 but a `Get`. An index key is the name's
   segments as NATS tokens (`movie/<uid>/poster/original` is
   `movie.<uid>.poster.original`; a literal `.` and every byte that is not a
   letter, digit, `-` or `_` is escaped as `=XX`), so a `List` of a prefix of
   whole segments -- the reaper's per-item delete -- reads only its records
   through a filtered watch; a name with an empty segment is refused.
5. **A missing blob is waited for**, up to `objects.DefaultBlobWait` (3 s),
   the record read again each time: a SeaweedFS filer learns of a blob
   another filer wrote a moment later. A blob still missing is
   `ErrObjectNotFound`.
6. **The orphan purge** (`ObjectStoreAdmin.PurgeOrphanBlobs`, the manager's
   maintenance loop and the artwork reaper) deletes a blob no record names
   past the grace, and a record past the grace whose blob is neither listed
   nor readable. A blob older than the index is kept (an index lost and made
   again names none of the bytes); a pass that would remove at least 100
   records and over a quarter of them removes none (a filer still learning
   its peers lists less than it holds).
7. **`MaxBytes` is a budget, not a limit**: nothing refuses a write past it;
   the maintenance loop reports a store nearing it and evicts a cache
   store's oldest. `MaxAge` is the index's TTL; the purge takes the blobs.
8. **The chart runs SeaweedFS** (subchart 4.55.0) for its S3 API alone:
   three masters, volume servers and filers (S3 embedded, each filer its own
   leveldb), one of each per control-plane node by node affinity, toleration
   and required hostname anti-affinity, replication `001` (every blob on
   two servers), 256 MB volumes and at most 40 a server, generated keys in a
   Secret the chart keeps. `objectStorage.endpoint` points at any other S3.
   The kustomize tree (kind, `make deploy`) runs one anonymous SeaweedFS
   server (`config/seaweedfs`).
9. **Every process that binds a store reads `CLUSTARR_S3_ENDPOINT`** and its
   keys (`busconn.BlobsFromEnv`); the manager, which creates the buckets
   before their indexes, markers and the Live TV executor refuse to start
   without it; a store of a process without it answers
   `events.ErrNoBlobStore`.

## Consequences

- NATS holds no bytes of an object: the four stores' 12 GiB of reservations
  leave the NATS servers, and nothing about an object write stalls a work
  queue.
- An object's record and its bytes are two writes to two systems. The
  orders above keep every reader consistent; what a crash between them
  leaves -- a blob no record names, or a record whose blob is gone -- is the
  purge's.
- A read through a filer that trails another waits up to 3 s
  (`clustarr_object_blob_waits_total`).
- S3 is a hard dependency of the manager, as NATS and Postgres are.
- The JetStream object-store code (`natsbus` object store and metadata
  index, the hollow-record check, `ObjectChunkSize`) is gone; nothing reads
  `OBJ_*` or `OBJMETA_*` streams. The talos cut-over copies them across
  once (`hack/objects-to-s3`, `docs/runbooks/objects-to-seaweedfs.md`) and
  deletes them.

## Amendment, 2026-12-02: every artwork size in S3, its URL in status

Owner: "All media artwork for all sizes should be stored in s3 with the image
size in the name. An http url to the s3 image should be referenced in the
media's metadata instead of using urls from the UI", and on the choices put to
them: a public GET route, `/art` kept as the fallback, responsive widths.

1. **Every size is an object, its blob named for its size.** A writer names
   its blob (`ObjectMeta.BlobName`): `<object path>/<W>x<H>-<first 16 of the
   digest>.<ext>`, so a URL changes exactly when its bytes do and every blob is
   served `Cache-Control: public, max-age=31536000, immutable`. A named blob
   names those bytes alone; a failed `Put` never deletes one, since it may be
   the blob the current record names.
2. **Responsive widths** (`artwork.RenditionWidths`): a poster original or
   overlay is also stored 185 and 342 wide, a background, thumb or
   screenshot 780 wide, never wider than the image, as `original-w185`,
   `overlay-w342`..., each recording the digest it was scaled from
   (`clustarr.io/rendition-of`). One write stores them all
   (`app/catalog/artwork/sizes.Write`, which the manager does not link); a
   width the image is not wider than is deleted.
3. **A WebP is stored converted** (JPEG, or PNG with transparency): Plex
   decodes none, and the stored image's URL is what it is handed.
4. **Status carries the URLs.** `status.artwork[].renditions` and
   `status.overlay.renditions` list each stored size -- variant, width,
   height, URL -- under `CLUSTARR_S3_PUBLIC_URL` (`objectStorage.publicURL`,
   the manager's alone); a width scaled from an earlier image is left out.
   The ui's pages take the narrowest size at least as wide as they draw
   (`projection.Rendition`: 185 in a row, 342 on a card, the full size on a
   detail page), and the Plex provider hands Plex the full size, overlay
   first. With no public URL, or an image status names no URL for, both use
   `/art`, which stays.
5. **The public route** (`objectStorage.publicRoute`) is a Gateway API
   HTTPRoute that sends GET and HEAD under `/clustarr-artwork/` to the
   SeaweedFS S3 Service and nothing else; the bucket reads anonymously (the
   subchart's `createBuckets` hook, `anonymousRead`), lists nothing and
   takes no write, and every other bucket stays keyed and in-cluster
   (proven on the smoke cluster: an anonymous GET and HEAD 200, a listing,
   another bucket and a PUT 403).
6. **cluster-plex's compact twins stay `/art` paths**: its proxy fetches a
   twin only from the ui (`plexposters.twinPath`); the poster URL each pairs
   with is the stored one, built by the same function.
7. **The cut-over copies artwork into this layout** (`hack/objects-to-s3`
   through `sizes.Write`): every size, every WebP converted, before the roll,
   so nothing is fetched or drawn again but the overlay of a converted
   original.

## As built (2026-12-02)

`pkg/events/objects` (store, keys, purge, `MemoryBlobs`),
`pkg/events/s3blobs` (and `s3test`, gofakes3 for tests),
`pkg/events/contracttest/blobstore.go`; natsbus `WithBlobs`, busconn's
environment; the chart's `seaweedfs` dependency and `objectStorage` values;
`config/seaweedfs`; `test/guards`'s `TestEveryObjectStoreUserCarriesTheS3`.
The blob contract passed against SeaweedFS 4.55 itself (anonymous and with
keys) as well as gofakes3. On kind, 2026-12-03, a fresh cluster: the new
`TestArtworkIsStoredAtEverySizeInS3` passes (a poster fetched, stored at
500x750, 342x513 and 185x278, each URL in status served at its size,
`Cache-Control` immutable), as do the Live TV scenarios, whose plans and
renders live in `clustarr-livetv`, and every download scenario. Not rolled to
talos.
