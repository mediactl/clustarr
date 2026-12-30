# Download clients

A `DownloadClient` (short name `dlclient`) is a download engine. You do not install one: the
manager runs each as a StatefulSet of engine pods, built into Clustarr, and assigns grabs to it.

There are three protocols, one engine each. `spec.protocol` picks one and cannot be changed
afterwards; the block of the same name configures it.

| Protocol | Engine | Fetches |
| --- | --- | --- |
| [`torrent`](#torrent) | BitTorrent | A `.torrent` or magnet link |
| [`usenet`](#usenet) | NNTP | An NZB, with par2 repair and unpacking |
| [`direct`](#direct) | HTTP | One file from an ordered list of sources |

Every engine mounts the shared data volume at `/data`, the same volume the importer and your
library are on, so a finished download is imported by hardlink or rename and never copied across
volumes. See [Storage](../07_operations/01_storage.md).

## Torrent

```yaml
apiVersion: download.clustarr.io/v1alpha1
kind: DownloadClient
metadata:
  name: torrent
  namespace: clustarr-system
spec:
  protocol: torrent
  torrent:
    listenPort: 42069
    seed:
      ratio: "1"
      seedTime: 168h
      packSeedTime: 336h
      inactiveTime: 24h
```

| Field | Default | Meaning |
| --- | --- | --- |
| `listenPort` | `42069` | The TCP and uTP port the engine listens on for peers |
| `publicIP` | autodetect | The address advertised to peers and trackers, for an engine behind NAT |
| `enableDHT`, `enablePEX` | `true` | Peer discovery through the DHT and peer exchange |
| `maxActive` | `200` | The most torrents transferring at once, per replica |
| `maxSeeding` | | The most completed torrents seeding at once; past it, the longest-seeded count as done |
| `downloadLimitBps`, `uploadLimitBps` | unlimited | Rate caps, in bytes per second |
| `seed` | ratio `1`, 168h, packs 336h, inactive 24h | The seed goal; an indexer's `seedCriteria` overrides it |
| `removeCompleted` | `true` | Remove a torrent once it is imported and its seed goal is met |
| `stallTimeout` | `24h` | An unfinished torrent that downloads nothing for this long fails, and its release is blocklisted |
| `publishDir` | `/data/torrents` | Where torrents live, as `<publishDir>/<category>/<name>` |
| `scratch` | | Keep a torrent in a working area until it is complete, then move it to `publishDir` |

### Through a proxy

`torrent.proxy` sends the engine's traffic through a SOCKS5 proxy: trackers, web seeds, its own
`.torrent` fetches and, unless `peerConnections` is `false`, every peer connection.

```yaml
spec:
  torrent:
    proxy:
      host: socks.example
      port: 1080
      secretRef:
        name: socks-login       # keys: username, password
```

With `udp: true` (the default) the DHT, uTP and UDP trackers go through the proxy's UDP
association. Where the proxy refuses UDP, those three are left off; they are never sent directly.

## Usenet

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: news-login
  namespace: clustarr-system
stringData:
  username: <your account>
  password: <your password>
---
apiVersion: download.clustarr.io/v1alpha1
kind: DownloadClient
metadata:
  name: usenet
  namespace: clustarr-system
spec:
  protocol: usenet
  usenet:
    providers:
      - name: main
        host: news.example
        port: 563
        connections: 30
        secretRef:
          name: news-login
      - name: fill
        host: fill.example
        backup: true            # asked only for articles the others could not supply
        secretRef:
          name: news-login
    scratch:
      sizeLimit: 200Gi
      storageClassName: fast-local
```

### Providers

At least one provider that is not a backup is required.

| Field | Default | Meaning |
| --- | --- | --- |
| `name` | | Identifies the provider within the client |
| `host`, `port`, `tls` | port `563`, TLS on | The NNTP server |
| `connections` | `8` | The most simultaneous connections the plan allows |
| `priority` | `1` | Orders providers of the same class; lower wins |
| `backup` | `false` | A fill provider: never used for the bulk of a download |
| `secretRef` | | A Secret with the keys `username` and `password` |
| `quotaBytes`, `quotaPeriod` | unmetered | A plan's transfer allowance, counted per account. The period is `Month` or `Never` (a block account) |
| `pool` | | Names an entry of `connectionPools`: one account's hosts sharing one connection cap |

### Health, repair and unpacking

| Field | Default | Meaning |
| --- | --- | --- |
| `preCheck` | `false` | Check that an NZB's first articles exist before committing to it |
| `propagationDelay` | | Wait this long after a release is posted before starting it |
| `abortHealthPercent` | `90` | The article-health floor, as a percentage |
| `healthAction` | `pause` | What happens below the floor: `pause` or `delete` |
| `postProcess.par2` | `true` | Repair from par2 recovery volumes |
| `postProcess.unpack` | `true` | Extract rar, 7z and zip archives |
| `postProcess.deleteArchives` | `true` | Remove the archives and par2 volumes after unpacking |
| `postProcess.cleanupPatterns` | | Globs of junk to remove, such as `*.nfo` or `*sample*` |
| `maxActive` | | How many downloads transfer at once |
| `maxPostProcess` | `1` | How many downloads verify, repair and unpack at once |
| `stallTimeout`, `downloadTimeout` | | A download that makes no progress, or takes longer than this in all, fails and its release is blocklisted |

### Scratch space

A usenet download is assembled, repaired and unpacked in a working area, then published under
`publishDir`. `usenet.scratch` places that area.

| Setting | Gives |
| --- | --- |
| nothing | An `emptyDir` on the node, capped at `sizeLimit` (default `50Gi`) |
| `storageClassName` | A claim per replica, of `sizeLimit`, from that StorageClass |
| `existingClaim` | That claim, as it is; needs one replica |
| `volumeName` | A claim bound to an existing PersistentVolume; needs one replica |
| `path` | A directory on the shared data volume, such as `/data/usenet/incomplete`, and no scratch volume at all |

Fast local disk is worth it here: repair and unpacking are the slow part on a network volume.

### More than one engine

`replicas` runs several engines, one to a node, and each download stays on the engine it started
on. `usenet.autoscale` sets the count from the backlog instead:

```yaml
spec:
  usenet:
    autoscale:
      minReplicas: 0            # an idle client runs no engine
      maxReplicas: 3
```

`usenet.bandwidth` budgets the engines' download rate by their nodes' links, so several engines
do not together saturate one uplink.

## Direct

The direct engine fetches one file over HTTP or HTTPS, trying a release's sources in order. It
serves the [Library Genesis indexer](01_indexers.md#library-genesis).

```yaml
apiVersion: download.clustarr.io/v1alpha1
kind: DownloadClient
metadata:
  name: direct
  namespace: clustarr-system
spec:
  protocol: direct
  direct: {}
```

A direct client runs exactly one engine. `direct.maxActive` (default `2`) is how many files
transfer at once, `maxFileSize` (default `8Gi`) is the largest file fetched, and `sourceTimeout`
(default `60s`) is how long a silent source is waited on before the next is tried.

## Common fields

| Field | Default | Meaning |
| --- | --- | --- |
| `enabled` | `true` | A disabled client finishes what it has and is given nothing new |
| `priority` | `1` | Orders clients of one protocol; lower wins |
| `replicas` | `1` | The number of engine pods |
| `categories` | the kind's name | Maps a media kind to the subdirectory its downloads are written to |
| `resources` | | The engine's resources. With no memory limit set, a usenet engine gets `8Gi` and a torrent engine `2Gi` |
| `nodeSelector`, `tolerations` | | Where the engine pods may run |

## Status

```bash
kubectl -n clustarr-system get downloadclients
```

The columns show the protocol, whether the client is ready, its ready engine replicas, and the
downloads active and queued. `Unidentified` counts transfers the engine holds that no item
claims. `status.quotas` reports what each metered provider has used.

## When a download fails

A download that stalls, times out or cannot be completed is marked failed, its release is
blocklisted for that item, and the item is searched again. You can do the
same by hand: **Remove and Blocklist** on a row under **Activity → Downloads** removes the transfer
and its data, and that release is not grabbed for the item again.
