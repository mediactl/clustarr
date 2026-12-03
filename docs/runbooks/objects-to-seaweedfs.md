# Cutover: the object stores from JetStream to SeaweedFS

**Status:** written 2026-12-02, not yet run. Every step that writes to a cluster needs the
owner's explicit OK, given for this cutover. Nothing in this document is automated.

**Why this exists.** ADR-0029: an object store's bytes are blobs in S3 (the chart's SeaweedFS)
and its records a NATS KV bucket, `<store>-index`. The release that carries it has no migration
(owner, 2026-10-07: cold turkey): it never reads a JetStream object store. What talos holds in
the four JetStream object stores is copied across once, here, with `hack/objects-to-s3`, and the
`OBJ_*` and `OBJMETA_*` streams are then deleted.

**What is copied.** Every live object of `clustarr-artwork`, `clustarr-fingerprints`,
`clustarr-livetv` and `clustarr-payloads`: its bytes, headers, metadata and the ModTime NATS
stamped it with, checked against the digest NATS recorded. Nothing is fetched or rendered again.

**What is lost.** Nothing an item needs. Objects written to NATS after the second copy and
before the new images run (none, if the steps are followed in order) would be written again by
their writers.

**Names used below.** Kube context `admin@talos`, namespace `clustarr-system`, Helm release
`clustarr`. Set `K="kubectl --context admin@talos -n clustarr-system"`. On talos the release is
Terraform's (cluster-bootstrap's HelmChartProxy): values change there, never with `helm` by hand,
and every change to the proxy runs Helm on the release. Announce the roll before it.

## Before the day

1. **The chart and images exist.** clustarr's chart packaged from the commit that carries
   ADR-0029 (it vendors `seaweedfs-4.55.0.tgz`; `make chart-deps`), and the `clustarr` and
   `native` images from the same commit.
2. **The control planes have room.** SeaweedFS runs one master, one volume server and one filer
   on each control-plane node, each on a `local-path` claim -- on the partition etcd lives on.
   The volume server's ceiling is 40 volumes of 256 MB (10 GiB); what it will hold is about two
   thirds of the four stores (replication `001`: every blob on two of the three servers). Read
   the stores' size and each node's free space first:
   `$K exec deploy/clustarr-nats-box -- nats stream ls -a` (the `OBJ_*` rows), and
   `talosctl -n <node> usage /var --depth 1` on each control plane.
3. **NATS has nothing to give up yet.** The `OBJ_*` streams stay until the last step; the new
   indexes are small (a few hundred bytes an object).
4. **The artwork's public host.** Pick the host Plex and the browsers load artwork from (Plex
   refuses a private image URL) and give the release, in cluster-bootstrap's talos values:
   `objectStorage.publicURL: https://<host>` and `objectStorage.publicRoute: {enabled: true,
   parentRefs: [<the Gateway listener the ui's route uses>], hostnames: [<host>]}`, with the
   host's DNS record. Until it is set, status carries no artwork URLs and everything keeps
   reading `/art`, so this can follow the cut-over.
5. **The CRDs.** status.artwork and status.overlay gained `renditions`: apply
   `config/crd/bases/` by hand (`kubectl apply --server-side`) before the roll of step 3.

## The cutover

1. **SeaweedFS, with the old images.** Raise the chart version in the proxy and keep
   `image.clustarr.tag`, `image.native.tag` and `image.livetv.tag` as they are: the running
   binaries ignore `CLUSTARR_S3_*`, so this roll changes no behaviour, and it brings up nine
   SeaweedFS pods and their Secret. Check:
   `$K get statefulset -l app.kubernetes.io/name=seaweedfs` (three `3/3`), and
   `$K get secret clustarr-seaweedfs-s3-secret`. One master leads:
   `$K exec clustarr-seaweedfs-master-0 -- wget -qO- localhost:9333/cluster/status`.
2. **The first copy.** Note the time first: `T0=$(date -u +%Y-%m-%dT%H:%M:%SZ)`. Then, from a
   checkout of the cutover's commit, with both services forwarded:

   ```sh
   $K port-forward svc/clustarr-nats 14222:4222 &
   $K port-forward svc/clustarr-seaweedfs-s3 18333:8333 &
   export NATS_URL=nats://127.0.0.1:14222 CLUSTARR_S3_ENDPOINT=http://127.0.0.1:18333
   export CLUSTARR_S3_ACCESS_KEY_ID=$($K get secret clustarr-seaweedfs-s3-secret -o jsonpath='{.data.admin_access_key_id}' | base64 -d)
   export CLUSTARR_S3_SECRET_ACCESS_KEY=$($K get secret clustarr-seaweedfs-s3-secret -o jsonpath='{.data.admin_secret_access_key}' | base64 -d)
   go run ./hack/objects-to-s3 --dry-run
   go run ./hack/objects-to-s3
   ```

   It prints one line a store: objects, copied, skipped, failed. A failure is named; run it
   again, which copies only what is missing. It reads each store's records from its
   `OBJMETA_` index stream and each object by its chunks, never the whole bucket.

   Artwork is written in its final layout (ADR-0029's amendment): every original and overlay
   with its responsive widths, each blob named `<W>x<H>-<digest>.<ext>`, every WebP converted
   to JPEG or PNG. It costs a decode and a few encodes an image in this process, nothing at a
   provider; an overlay drawn on a converted original is drawn again by the renderer after the
   roll. Expect the artwork store's copy to take its time: talos's 3-odd GiB is some tens of
   thousands of images.
3. **The new images.** Set the three image tags to the cutover's commit. The manager ensures the
   buckets and indexes (they exist), and from now on every process reads and writes SeaweedFS.
   Rolling `image.livetv.tag` cuts the streams being watched: announce it.
4. **The second copy.** What the old writers put in NATS between `T0` and the roll:
   `go run ./hack/objects-to-s3 --since "$T0"`. An object a new writer wrote since is newer
   and is skipped.
5. **Check.**
   - The ui's Library shows posters; Plex's art loads. With `objectStorage.publicURL` set, a
     Movie's `status.artwork[].renditions` carry `https://<host>/clustarr-artwork/...` URLs
     within a pass, `curl -I` of one answers 200 `immutable`, and Plex downloads each image
     once more, from its new URL. Without it, both keep `/art`.
   - The manager logs no `ErrNoBlobStore` and no `objects:` errors:
     `$K logs deploy/clustarr-manager | grep -c 'objects:'`.
   - `clustarr_object_put_errors_total` is flat, `clustarr_object_blob_waits_total{outcome="missing"}`
     is zero or near it, and `clustarr_object_store_bytes` matches the `OBJ_*` sizes of step
     two, less the chunk overhead.
   - The indexes hold what the buckets held:
     `$K exec deploy/clustarr-nats-box -- nats kv ls clustarr-artwork-index | wc -l`
     against the copy's count for the store.
6. **Delete the JetStream object stores.** Only once step 5 is good: this is the step with no way
   back.

   ```sh
   for s in clustarr-artwork clustarr-fingerprints clustarr-livetv clustarr-payloads; do
     $K exec deploy/clustarr-nats-box -- nats stream rm -f "OBJMETA_$s"
     $K exec deploy/clustarr-nats-box -- nats stream rm -f "OBJ_$s"
   done
   ```

   The file-store reservations they held (12 GiB a server) are free; `nats.config.jetstream.
   fileStore` can come down at a later roll, which needs the StatefulSet recreated with
   `--cascade=orphan` (`docs/claude/gotchas.md`).

## The way back

Until step 6, set the image tags back to the ones before step 3: the old binaries read the
JetStream object stores, which still hold everything they held at `T0`, and what was written
since is written again by its writers. SeaweedFS can stay; nothing reads it. After step 6 there
is no way back but a fetch and render of every image again.

## As run on talos (2026-12-03)

The cutover rolled with main a7604fd4, the data service's merge (ADR-0028), which the steps
above predate. What differed:

- **Step 1's chart is not main's.** Main's chart hands the manager `--data-bind-address` and
  `--trailers`, and takes the ui's library DSN away: the running images (sha-3b15561) refuse the
  first and the ui reads nothing without the second, so "main's chart with the old tags" does not
  start. Step 1 rolled **0.6.25 = the published 0.6.24 plus the seaweedfs subchart and main's
  `seaweedfs:` values** (and its schema entry), and step 3 rolled **0.6.26 = main's chart**, both
  with 0.6.24's `deployments` rule so the usenet fleet stays off.
- **Resources.** talos-10-1-40-33 had 20m of CPU requests free, so the third volume server stayed
  Pending until `seaweedfs.volume.resources.requests.cpu: 10m` (and clustarr-f2's in-place
  resizes there). The filers were OOM-killed five times each at the chart's 512Mi during the
  first copy; the talos values give them `limits.memory: 1536Mi`, `requests.memory: 256Mi`.
- **The copy ran in the cluster, not through port-forwards.** Through them it moved about
  0.5 MB/s, and its read of an index stream ended early and called it the end (1568 of 25132
  artwork records). The tool was fixed (ae58b19c: a plain pull consumer, every record counted
  against the stream's subjects, a lagging source refused, a deadline an object), built static
  (`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./hack/objects-to-s3`) and run in a pod
  (`busybox:1.37`, non-root, the S3 admin keys from `clustarr-seaweedfs-s3-secret`, `NATS_URL`
  and `CLUSTARR_S3_ENDPOINT` the in-cluster Services) with `kubectl cp` and `kubectl exec`;
  delete the pod after step 4. Its dry run read every store in 4 minutes.
- **The run.** Step 1 at 05:35Z (rev 349-351), the copy at 06:03Z: fingerprints 26992,
  artwork 24809 (3.43 GB, 519 failed on the OOM-killed filers), livetv 11074 (27 failed),
  payloads 290; the rerun after the filers' raise filled all 546, none failed. CRDs at 06:37Z,
  0.6.26 with sha-a7604fd at 06:37:43Z (rev 352): the Live TV executor served every plan at
  06:38:19, the ui was ready once its first listing through the data service finished (about
  100 s of the manager's work at its 500m limit). The `--since` pass found nothing newer. Checks:
  no `objects:` or `ErrNoBlobStore` in any workload's log, the indexes hold 26992, 11074 and
  290 records (artwork 49029: each width is its own), the library's posters are served from S3.
  The `OBJ_*`/`OBJMETA_*` streams are kept (step 6 waits on the owner's word); no public
  artwork host yet, so pages and Plex read `/art`.
- **Step 6, on the owner's word, about 07:30Z.** Before it: no consumer on any of the eight
  streams, each last written before the roll, and each store's newest record found in its new
  index. Fingerprints deleted in NATS after `T0` are still in the new index, because the copy
  carries no delete; the index's 90-day TTL removes them. All eight `OBJ_*`/`OBJMETA_*` streams
  were removed through nats-box, and nothing logged an error after. The account's storage fell
  to 1.6 GiB across three replicas. The 12 GiB it still shows reserved is the remaining streams'
  `max_bytes`, so `nats.config.jetstream.fileStore` can come down only with them.
