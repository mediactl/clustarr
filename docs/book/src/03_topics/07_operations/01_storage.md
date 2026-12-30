# Storage

## One volume for everything

Every pod that touches media mounts the same claim at `/data`: the manager, the import and
caption agents, markers, the download engines and the transcode pools. That is deliberate. A
finished download is imported by hardlink or atomic rename, which only works inside one
filesystem, and a transcode replaces a file the same way.

| Path | Holds |
| --- | --- |
| `/data/media/` | Your [root folders](../01_library/01_root-folders.md): `/data/media/movies`, `/data/media/tv` and so on |
| `/data/torrents/` | Torrents, while they seed |
| elsewhere under `/data` | The usenet and direct engines' finished downloads, until they are imported |

The claim must be `ReadWriteMany`, on a filesystem with real hardlinks and atomic renames.

| Works | Does not |
| --- | --- |
| CephFS (preferred), NFS, Longhorn RWX | exFAT and SMB, which have neither hardlinks nor atomic renames |

## Letting the chart create it

```yaml
storage:
  data:
    storageClass: cephfs        # your ReadWriteMany class
    size: 2Ti
```

> [!WARNING]
> Always set `storageClass` (or `existingClaim`). Most clusters' default StorageClass provisions
> `ReadWriteOnce` block storage, which cannot satisfy this claim: the PVC then sits `Pending`
> and nothing tells you. After installing, check it:
>
> ```bash
> kubectl -n clustarr-system get pvc clustarr-data
> ```

## Using a library you already have

Point the chart at a claim of your own. For an NFS export that already holds your media:

```yaml
apiVersion: v1
kind: PersistentVolume
metadata:
  name: media
spec:
  capacity:
    storage: 10Ti
  accessModes: [ReadWriteMany]
  persistentVolumeReclaimPolicy: Retain
  mountOptions: [nfsvers=4.1, hard]
  nfs:
    server: nas.example
    path: /volume1/media
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: media
  namespace: clustarr-system
spec:
  accessModes: [ReadWriteMany]
  storageClassName: ""
  volumeName: media
  resources:
    requests:
      storage: 10Ti
```

```yaml
storage:
  data:
    existingClaim: media
```

The export's top level is what the pods see as `/data`, so your films would be at
`/data/media/movies` when the export holds `media/movies`. Then declare root folders over the
directories and [scan them](../01_library/01_root-folders.md#scans).

### File ownership

The pods run as user and group `1000`, with a umask that lets them rewrite each other's files.
The files on the volume must be writable by that user. On NFS, either own the tree by `1000` or
have the export map every client to the owner it already has.

```yaml
podSecurityContext:
  runAsUser: 1000
  runAsGroup: 1000
  fsGroup: 1000
```

## Scratch space

Two kinds of work want fast local disk rather than the shared volume.

- **Usenet downloads** are assembled, repaired and unpacked in a scratch area; see
  [Scratch space](../02_search-and-downloads/02_download-clients.md#scratch-space).
- **Transcodes** encode into the pod's scratch `emptyDir` (`TranscodeProfile.spec.scratch`,
  default `20Gi`) and move the result to `/data` only once it is verified.

Both use node storage by default, so leave the nodes that run them room for it.

## The release index

The index agent keeps the releases its feeds have seen in a small database of its own, on a
second claim (`storage.index`, `5Gi`, `ReadWriteOnce`). It is why the index agent runs as one
replica. The claim is kept on uninstall, with everything the feeds collected.

`postgres.enabled: true` keeps the release index in Postgres instead, and the claim is then not
created.

## What survives an uninstall

`helm uninstall` leaves the data claim, the index claim and the library store's database. Remove
them yourself when you mean to.
