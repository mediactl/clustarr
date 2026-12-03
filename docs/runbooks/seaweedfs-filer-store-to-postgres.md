# Cutover: the SeaweedFS filers' metadata store from three leveldb2 to one Postgres

**Status:** RUN on talos 2026-12-03, 14:40-15:06Z (see "As run on talos" at the end; it differs
from steps 1 and 2.3 below); rehearsed with docker (below). Every step
that writes to a cluster needs the owner's explicit OK, given for this cutover. The apply is the
deploy owner's: nothing here is automated, and nothing here is run with `helm` by hand.

**Why this exists.** The chart's three filers each kept their own `leveldb2` store and synced
to each other a moment late. An operation that reached another filer than the one before it
could miss an entry: through a `weed mount` given all three filers, 4 of 200 temp-file-then-rename
writes failed (`filer: no entry is found in filer store`), against 0 of 400 through one filer;
the same gap could 404 an S3 GET that follows a PUT on another filer (the S3 Service balances
across the filer pods), though 4,500 such pairs in the docker rehearsal never did. With ONE store there is no gap: the filers' index moves to the `seaweedfs`
database of the chart's CNPG Cluster (`postgres2`, a table per bucket, one `filemeta` table for the
rest). Only the index moves. The bytes stay on the volume servers; nothing is copied but metadata.

**What the change is** (the chart commit that carries this runbook):

- `templates/seaweedfs-filer-store.yaml`: the Secret `clustarr-seaweedfs-filer-store` (basic-auth,
  password generated once, kept by `lookup`, `resource-policy: keep`) and the CNPG `Database`
  `<fullname>-seaweedfs` (`name: seaweedfs`, `owner: seaweedfs`, `LC_COLLATE C`,
  `LC_CTYPE C`, from CNPG's template1, which is UTF8 and C; reclaim policy retain).
- `templates/postgres-cluster.yaml`: `spec.managed.roles` gains the role `seaweedfs` (login,
  `connectionLimit: 40`, password from that Secret).
- `values.yaml`, `seaweedfs.filer`: `WEED_LEVELDB2_ENABLED=false`, `WEED_POSTGRES2_ENABLED=true`,
  host `<fullname>-postgres-rw`, port 5432, database and user `seaweedfs`, `sslmode=require`,
  `CONNECTION_MAX_IDLE=10`, and `WEED_POSTGRES2_PASSWORD` from the Secret
  (`secretExtraEnvironmentVars`).

The role must be `LC_COLLATE C` for S3 listings to come back in byte order (a filer logs a
`postgres: filemeta.name collation ... is not byte-ordered` warning otherwise): the `Database`
resource sets it. The role owns the database, which is all the store needs: it creates its own
tables.

**What is lost.** Nothing, if the steps are followed in order: the window is write-quiesced, so
the saved tree is the whole tree. Objects PUT during the window by anything else would be missing
afterwards (nothing of ours writes then).

**Names used below.** Kube context `admin@talos`, namespace `clustarr-system`, Helm release
`clustarr`. Set `K="kubectl --context admin@talos -n clustarr-system"`. On talos the release is
Terraform's (cluster-bootstrap's HelmChartProxy): values change there, and every change to the
proxy runs Helm on the release. Announce each roll.

## Before the day

1. **The chart exists.** clustarr's chart packaged from the commit that carries this change
   (it still vendors `seaweedfs-4.55.0.tgz` and `cloudnative-pg-0.29.1.tgz`), published the way the
   other releases are, and the CRDs unchanged (the `Database` kind is CNPG's, already installed:
   `$K get crd databases.postgresql.cnpg.io`).
2. **The Postgres has room for connections.** The Cluster allows 100 and the library store uses
   about 40. The filers hold at most 10 idle each and open one per concurrent operation; the role is
   capped at 40, so a burst fails in the filers, never in the manager. Check:
   `$K exec clustarr-postgres-2 -c postgres -- psql -U postgres -Atc 'show max_connections; select count(*) from pg_stat_activity'`.
3. **Both Postgres and SeaweedFS are healthy.** `$K get cluster.postgresql.cnpg.io clustarr-postgres`
   (three instances, healthy), and the filers `3/3`.

## Step 1: the database and the role, filers still on leveldb2

Why first, and as its own roll: the cluster exists, so `bootstrap.initdb` never reruns; the role and
database come from `managed.roles` and a `Database`, and they should be seen working before a window
depends on them. A by-hand `kubectl apply` of the same objects would have Helm refuse them later
(not owned by the release); a chart roll that pins the filers to what they run today is the clean
way.

Raise the chart version in the proxy and set, for this roll only, in the talos values:

```yaml
seaweedfs:
  filer:
    extraEnvironmentVars:
      WEED_LEVELDB2_ENABLED: "true"
      WEED_POSTGRES2_ENABLED: "false"
```

(The filers' environment changes, so the three filers restart one at a time; their leveldb is on
their claims and is kept. Expect a few seconds of S3 errors on each, which the object stores'
callers retry.) Check:

```sh
$K get database.postgresql.cnpg.io                       # clustarr-seaweedfs: APPLIED true
$K get secret clustarr-seaweedfs-filer-store
$K get cluster.postgresql.cnpg.io clustarr-postgres -o jsonpath='{.status.managedRolesStatus}{"\n"}'
                                                         # seaweedfs under "reconciled"
PW=$($K get secret clustarr-seaweedfs-filer-store -o jsonpath='{.data.password}' | base64 -d)
$K exec clustarr-postgres-2 -c postgres -- env PGPASSWORD="$PW" \
  psql -h clustarr-postgres-rw -U seaweedfs -d seaweedfs -Atc \
  "select current_user, datcollate from pg_database where datname = current_database()"
                                                         # seaweedfs|C
```

The last command logs in as the role through the `-rw` Service, over TLS, exactly as a filer will.
If the database is not there: `$K describe database.postgresql.cnpg.io clustarr-seaweedfs`.

## Step 2: the window

Announce it: the object stores (artwork, fingerprints, Live TV playlists and guides, `.nzb`
bodies) are read-only to everything, Live TV streams are cut, the ui does not answer. About 10 to 20
minutes for talos's 3-odd GiB of artwork (about 50,000 entries); the time is the save and the load,
not the bytes.

1. **Quiesce every process that binds an object store.** Note the replicas first:

   ```sh
   $K get deploy -o custom-columns=N:.metadata.name,R:.spec.replicas > /tmp/replicas-before.txt
   for d in clustarr-manager clustarr-ui clustarr-livetv clustarr-agent-catalog clustarr-agent-events \
            clustarr-agent-import clustarr-agent-index clustarr-agent-metadata clustarr-agent-trailers \
            clustarr-agent-caption clustarr-markers usenet-engine; do $K scale deploy/$d --replicas=0; done
   $K scale statefulset/torrent-engine --replicas=0
   ```

   A scaled-to-zero Deployment is left alone by its HPA (an HPA does nothing at zero replicas), and the
   manager, which would recreate things, is among them. The Terraform proxy sets no replicas on these.
   `$K get pods` shows only NATS, SeaweedFS, Postgres, Plex and the Plex remux and transcode pools.
   Nothing writes to S3 now; Plex keeps playing what it has.
2. **Save the whole tree from one filer.** `weed shell` asks the master for a filer and takes any;
   with the writers stopped for a minute the three stores agree, so any one is the whole tree:

   ```sh
   $K exec clustarr-seaweedfs-master-0 -- sh -c 'echo "fs.meta.save -o /tmp/filer.meta.gz /" | \
     weed shell -master=localhost:9333'
   ```

   It prints `total N directories, M files`: write both numbers down. The file is gzip, about 20 bytes
   an entry; on talos, tens of MB. Copy it out of the pod and keep it (it is also the way back):

   ```sh
   $K cp clustarr-seaweedfs-master-0:/tmp/filer.meta.gz ./filer-$(date -u +%Y%m%dT%H%MZ).meta.gz
   ```

   If `fs.du /` agrees with step 4's, that is the same count. The IAM and bucket configuration is in the
   tree (`/etc/iam/...`, `/buckets/<bucket>/` and its `.uploads`/extended attributes): `fs.meta.save`
   takes it all.
3. **Switch the filers.** Remove the step 1 override (so the chart's own values stand:
   `WEED_LEVELDB2_ENABLED=false`, `WEED_POSTGRES2_ENABLED=true`) and roll the proxy. The three filers
   restart and each logs `configured filer store to postgres2` and the same `existing filer.store.id`
   (the first creates it). They start with an EMPTY store: S3 lists no buckets until step 4.

   ```sh
   $K logs clustarr-seaweedfs-filer-1 | grep -i 'configured filer store\|filer.store.id\|collation'
   ```

   No `collation` warning. A filer that cannot log in crash-loops with the reason in its log; fix
   the Secret or the role (step 1), not the filer.
4. **Load the tree.** Through whichever filer the shell picks; the store is the one every filer shares:

   ```sh
   $K cp ./filer-<stamp>.meta.gz clustarr-seaweedfs-master-0:/tmp/filer.meta.gz
   $K exec clustarr-seaweedfs-master-0 -- sh -c 'echo "fs.meta.load -v=false /tmp/filer.meta.gz" | \
     weed shell -master=localhost:9333'
   ```

   It ends `/tmp/filer.meta.gz is loaded.` and the same `total N directories, M files` as step 2. A load
   can be run again: it replaces an entry with the same entry.
5. **Check, before anything is started.**
   - Counts: `weed shell` `fs.du /` (blocks and logical size) and `fs.meta.save` on the new store give
     step 2's numbers (a few `/topics/.system/log` entries differ: they are the filer's own metadata
     log, rewritten as the filer runs).
   - The database: `$K exec clustarr-postgres-2 -c postgres -- psql -U postgres -d seaweedfs -Atc '\dt'`
     lists `filemeta` and one table per bucket (`clustarr-artwork`, `clustarr-fingerprints`,
     `clustarr-livetv`, `clustarr-payloads`).
   - Buckets and bytes: with the admin keys (`clustarr-seaweedfs-s3-secret`), list the four buckets and
     GET a few objects of each through the S3 Service, and again with another filer pod as the
     endpoint (`kubectl port-forward pod/clustarr-seaweedfs-filer-2 18333:8333`); the same bytes
     both times. The artwork bucket's anonymous read still answers 200 for a known key.
   - The IAM config: `echo s3.configure | weed shell ...` prints the same identities as before.
6. **Unquiesce.** Scale everything back to the replicas of `/tmp/replicas-before.txt`
   (`$K scale deploy/<name> --replicas=<n>`; the usenet fleet and `clustarr-markers`, `clustarr-agent-caption`
   were at 0 and stay). Start the manager first, then the agents, the ui and livetv last (a roll of
   `clustarr-livetv` cuts streams; they were cut already).
7. **Check the stack.**
   - The manager logs no `objects:` or `ErrNoBlobStore`: `$K logs deploy/clustarr-manager | grep -c 'objects:'`.
   - `clustarr_object_put_errors_total` is flat and `clustarr_object_blob_waits_total{outcome="missing"}`
     is zero or near it.
   - The ui's Library shows posters; Plex's art loads.
   - The filers' connections: `$K exec clustarr-postgres-2 -c postgres -- psql -U postgres -Atc
     "select usename, count(*) from pg_stat_activity group by 1"` shows `seaweedfs` well under 40.
   - Everything the old setup left on the filers' claims (`/data/filerldb2`, a few hundred MB) stays on
     disk, unused, until a later round has run clean for a week; then delete it (`rm -rf
     /data/filerldb2` in each filer pod) and the way back below is gone.

## The way back

Until the leveldb directories are deleted: roll the proxy with `seaweedfs.filer.extraEnvironmentVars`
`WEED_LEVELDB2_ENABLED: "true"` and `WEED_POSTGRES2_ENABLED: "false"` (step 1's override). The filers
come back on their own old leveldb, which holds what it held at step 2 plus what the peers synced:
anything written after the switch is NOT there. If anything wrote during the new setup and must be
kept, `fs.meta.save` it from the Postgres-backed filer first and `fs.meta.load` it into one leveldb
filer (its peers sync it); the sizes are the same as above. The `seaweedfs` role, database and Secret
can stay; nothing reads them.

If the leveldb is gone, the way back is the saved `filer-<stamp>.meta.gz` from step 2 loaded into
filers on leveldb2 that are empty (delete the filers' claims and roll), with
the same loss of whatever was written since.

## As rehearsed with docker (2026-12-03)

`chrislusf/seaweedfs:4.55` (the chart's version), `postgres:17`: one master, one volume server, three
filers with S3, and a `weed mount -filer=a:8888,b:8888,c:8888`.

- **The failure.** Three filers, own leveldb2 stores: 7 `rename err` (`input/output error`; the mount
  logs `filer: no entry is found in filer store`) in 6 runs of 400 renames at 20 ms. One filer, or the
  same three on one Postgres: none, in 6 runs of 400 (below).
- **The migration.** 9 buckets of 500 objects, an S3 identity added with `s3.configure` (so `/etc/iam`
  is in the tree), `fs.meta.save -o x.meta.gz /` (20 directories, 4502 files), the filers recreated on an
  empty `postgres2` store, `fs.meta.load -v=false x.meta.gz`: 20 directories, 4502 files again;
  `fs.du /buckets` 4500 blocks, 10,338,750 bytes; every object read back byte for byte through a
  `weed mount`; the signed S3 listing and GETs identical to before (digest of the bucket list, of 4
  objects a bucket, of each bucket's key count), `s3.configure` identical, anonymous GET still 403.
- **The tables.** One `filemeta` and one table a bucket, in the `public` schema of a `LC_COLLATE C`
  database the role owns; the role needs nothing else (no `CREATEDB`, no other schema).
- **A database that is not `LC_COLLATE C`** makes a filer log `postgres: filemeta.name collation
  "en_US.utf8" is not byte-ordered` and fall back to a slower sort: create it with `lc_collate 'C'`.

## As run on talos (2026-12-03, owner: "Commit and cutover")

No chart bump: chart 0.6.29 (live) already takes `seaweedfs.filer.*EnvironmentVars` and
`seaweedfs.volume.dataDirs` as values, and a version bump restarts every pod (the manager, Plex).
Steps 1 and 2.3 were done differently:

- **Step 1 by kubectl, no restart (14:3xZ):** Secret `clustarr-seaweedfs-filer-store` and
  Database `clustarr-seaweedfs`, both with Helm adoption metadata (`app.kubernetes.io/managed-by:
  Helm`, `meta.helm.sh/release-name: clustarr`, `meta.helm.sh/release-namespace: clustarr-system`), so
  a chart from this commit on adopts them; the role by a merge patch of the Cluster's
  `spec.managed.roles`, which 0.6.29's manifest does not name, so Helm leaves it alone. Checked: role
  reconciled, database applied, a TLS login as `seaweedfs` through `-rw` reads collation `C`.
- **Step 2.3 by kubectl, not the proxy:** a Helm run inside the window would have scaled the
  Deployments whose replicas the chart names (manager, livetv, the metadata, index and trailers
  agents) back up while the filers were half switched. The filer StatefulSet's env was replaced with
  the env `helm template` renders for the new values (`kubectl patch --type=json`), so the proxy
  patch after the window found the filers already as rendered and did not restart them.
- **Numbers:** quiesced 14:40:05Z; `fs.meta.save` 46 s, 77,510 directories and 87,408 files
  (20.6 MB gzip), `/buckets` 87,450 blocks, 5,528,273,807 bytes; filers rolled 14:41-14:45Z;
  `fs.meta.load` 12 min 16 s (about 220 entries a second; the window's long pole), the same counts;
  `fs.du /buckets` identical through filer-1 and filer-2; 35 objects across the four buckets
  byte-identical through two filers (curl's `--aws-sigv4` needs `@` and `=` percent-encoded, or it
  reads SignatureDoesNotMatch); anonymous artwork GET 200, fingerprints 403; unquiesced 15:01:51Z;
  no object errors in the manager, livetv, metadata or ui logs.
- **After:** proxy `valuesTemplate` patched at 15:04Z (rev 363: the filer env and `maxVolumes: 200`),
  which restarted only the volume servers; 600 volume slots, 492 free; the filers hold about 12
  connections. A filer starting on the new store while its peers were still on leveldb began an
  "initial metadata sync" from them, cut short by the roll: the load that follows overwrites
  whatever it copied.
- The leveldb directories (`/data/filerldb2`) are still on the filers' claims: the way back stands
  until they are deleted. The save is in the session scratchpad, not durable.
