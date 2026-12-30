# Troubleshooting

Start from what is stuck, and follow it to the resource that says why. Nearly every failure is
recorded on a resource's conditions or on the item itself.

## Nothing starts

**The data claim is `Pending`.** The StorageClass cannot provide `ReadWriteMany`. Set
`storage.data.storageClass` to one that can, or `storage.data.existingClaim`; see
[Storage](01_storage.md).

```bash
kubectl -n clustarr-system get pvc
kubectl -n clustarr-system describe pvc clustarr-data
```

**The manager, the web UI and some agents wait on a Secret.** They are waiting for the library
store's `<release>-postgres-app` Secret, which exists once the CloudNativePG `Cluster` is up.
Check the operator is running and the cluster is healthy:

```bash
kubectl -n clustarr-system get clusters.postgresql.cnpg.io
```

**`helm` refuses to render.** The chart checks combinations that cannot work: an access mode
other than `ReadWriteMany`, the operator and its `Cluster` in one first install, image tags set
for some images and not others. The message names the value to change.

**The manager restarts every few minutes.** It gives up its leader lease when it cannot reach
the Kubernetes API in time, and exits by design. Look at the API server and etcd, not at
Clustarr.

## An item stays Wanted

Work through the path a search takes.

1. **Is any indexer usable?** `kubectl -n clustarr-system get indexers`. An indexer that is not
   `Healthy` is backed off: `status.disabledUntil` and `status.lastFailure` say until when and
   why.
2. **Was anything found?** Open the item in the web UI and run **Search**. Every release is
   listed with its rejections. A quality the profile does not allow, a delay still running and a
   release that is no upgrade are the profile working as declared; see
   [How a release is chosen](../02_search-and-downloads/03_searches.md#how-a-release-is-chosen).
3. **Is there a download client for that protocol?** A usenet release needs a `usenet`
   `DownloadClient` that is `Ready`, a torrent a `torrent` one.
4. **Has it only been searched once?** An item is searched live once and then matched against
   new releases as they are posted. For older releases, create a
   [`BacklogSearch`](../02_search-and-downloads/03_searches.md#the-backlog).

## A download does not finish

Look at **Activity → Downloads**; a failed row says why.

- **Stalled or timed out.** The release is blocklisted and the item searched again. Nothing to
  do unless every release fails, which points at the client: no peers reachable for torrents
  (check `listenPort` and `publicIP`), or missing articles for usenet (add a provider on another
  backbone as a `backup`).
- **Health below the floor.** With `healthAction: pause` the download waits for you; choose
  **Remove and Blocklist** to move on.
- **Completed but not imported.** The row shows what the importer could not decide, most often
  a file it could not attribute to an item. **Import Again** retries it.

## Files on disk are not in the library

A scan never guesses. A file it cannot attribute to exactly one item is listed under
**Library Health → Unmatched** with the reason, for you to resolve by picking the item. A folder
is matched by the identifier in its name first, so naming folders with one avoids the question;
see [Scans](../01_library/01_root-folders.md#scans).

## A file is not transcoded

- No `TranscodeProfile` selects it. One profile with `default: true` covers every file.
- It already meets the standard: compliant HEVC is copied into the layout, not encoded again.
- It is waiting: `kubectl get transcodeprofiles` shows `Waiting` files, and the hardware class
  it needs may have no free slot (`manager.slots`) or no node; see
  [GPU nodes](05_gpu-nodes.md).
- It failed. The file shows the reason on its item's page. An encode larger than its source is
  refused by `policy.maxOutputToSourcePercent`.

## Subtitles do not arrive

```bash
kubectl -n clustarr-system get subtitleproviders
```

A provider that is `Throttled` has been rate limited and says until when. No candidate scoring
above `minScorePercent` is not an error: the search runs again on the profile's interval.

## Plex shows nothing, or no images

- **The provider answers `503`.** `ui.plex.externalURL` is not set.
- **Titles match but posters are missing.** Plex refuses image addresses that are not public.
  The address in `externalURL`, or `objectStorage.publicURL`, must be one Plex can fetch.
- **A collection is not synced.** Its `Synced` condition names the rule Plex refused, often a
  filter value no item in the library carries yet.
- **A user's restrictions are not kept.** The account has a Plex restriction profile, which
  plex.tv does not let a server edit.

## Live TV

- **A channel plays elsewhere but not through Plex.** Check the provider's `Tuners`: the account
  may allow one stream, and something else is using it.
- **A guide change has not appeared.** Plex takes guide changes on its own schedule; give it
  half an hour.
- **Streams drop during an upgrade.** Every stream passes through the one Live TV executor pod,
  so rolling it cuts them.

## Looking closer

```bash
# What a controller last said about a resource
kubectl -n clustarr-system describe indexer my-indexer

# One process's errors
kubectl -n clustarr-system logs deploy/clustarr-manager | jq -c 'select(.level=="ERROR")'

# More detail from one subsystem, without a restart
kubectl -n clustarr-system edit configmap clustarr-logging
```

For an item's own state, read [the library store](02_library-store.md#reading-it-with-sql). When
you report a problem, the item's row, the resource's conditions and the log lines carrying the
same `trace_id` are what a maintainer will ask for.
