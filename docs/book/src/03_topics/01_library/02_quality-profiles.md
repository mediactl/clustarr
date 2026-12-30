# Quality and delay profiles

A quality profile decides which releases are acceptable, which of two is better, and where
upgrading stops. A delay profile decides how long to wait before taking one.

## Quality profiles

A `QualityProfile` (short name `qp`) is cluster-scoped. It is a ranking of quality tiers and
custom formats built on a strict subset of the TRaSH Guides.

### The built-in profiles

The manager seeds these at start and keeps them current. They are enough for most libraries.

| Profile | Media | Tiers, best first | Cutoff |
| --- | --- | --- | --- |
| `hd-bluray-web` | video | Bluray-1080p, WEB 1080p, Bluray-720p | Bluray-1080p |
| `uhd-bluray-web` | video | Bluray-2160p, WEB 2160p | Bluray-2160p |
| `remux-web-1080p` | video | Remux-1080p, WEB 1080p | Remux-1080p |
| `remux-web-2160p` | video | Remux-2160p, WEB 2160p | Remux-2160p |
| `web-1080p` | video | WEB 1080p | WEB 1080p |
| `web-2160p` | video | WEB 2160p | WEB 2160p |
| `anime-web-1080p` | video | Bluray 1080p, WEB 1080p, Remux 1080p, then 720p and below | WEB 1080p |
| `anime-remux-1080p` | video | Remux 1080p, WEB 1080p, then 720p and below | Remux 1080p |
| `music-lossless` | music | WAV, 24bit Lossless, FLAC, then lossy | FLAC |
| `music-standard` | music | WAV, 24bit Lossless, FLAC, then lossy | MP3-192 |
| `ebook` | book | AZW3, EPUB, MOBI, PDF | MOBI |
| `audiobook` | audiobook | FLAC, M4B, MP3 | MP3 |
| `comic` | comic | CBZ, CBR, PDF | CBZ |

```sh
kubectl get qualityprofiles
```

> [!NOTE]
> A built-in profile is immutable: an edit is refused. To change one, copy it under a new name
> without `builtIn` and `seedHash`, and point your root folders at the copy.

### Writing your own

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: QualityProfile
metadata:
  name: hd-small
spec:
  mediaKind: video
  tiers:                        # best first
    - name: WEB 1080p
      qualities: [WEBDL-1080p, WEBRip-1080p]
    - name: Bluray-1080p
      qualities: [Bluray-1080p]
    - name: WEB 720p
      qualities: [WEBDL-720p, WEBRip-720p]
      lastResort: true          # only when nothing better exists
  cutoff: WEB 1080p
  upgradeAllowed: true
  language: original
  preferredProtocol: usenet
  preferSmallest: true
  sizeTable: movie
  enabledFormatGroups: [streamingBoost]
  formatScores:
    - format: x265-hd
      score: 0
```

| Field | Default | Meaning |
| --- | --- | --- |
| `mediaKind` | required | `video`, `music`, `book`, `audiobook` or `comic`. Immutable. |
| `tiers` | required | Quality tiers, best first. Each names the canonical qualities in it. |
| `cutoff` | required | The tier at which upgrading stops. It must be one of the tiers. |
| `upgradeAllowed` | `true` | Whether an imported item may be replaced by a better release |
| `language` | `original` | The accepted language: `original`, `any` or a BCP-47 tag |
| `preferredProtocol` | `any` | Ranks `usenet` or `torrent` above the other. A ranking key only; delays are a delay profile's. |
| `properPolicy` | `preferAndUpgrade` | How propers and repacks are treated |
| `scoreSet` | `default` | Which TRaSH score column applies: `default`, `anime-radarr` or `anime-sonarr` |
| `minFormatScore` | `0` | The lowest custom-format score a release may have |
| `cutoffFormatScore` | `10000` | The score at which format upgrading stops |
| `minUpgradeFormatScore` | `1` | The score improvement an upgrade must deliver |
| `enabledFormatGroups` | none | Optional custom-format families: `audio`, `movieVersions`, `streamingBoost`, `seasonPack`, `unwantedOptional` |
| `formatScores` | none | Overrides of individual catalogue scores, by custom-format slug |
| `sizeTable` | `movie` | The built-in size limit table: `movie`, `series`, `anime` or `none` |
| `sizeLimits` | none | Size limits per quality, in MB per minute of runtime |
| `bitrateLimits` | none | Bitrate bounds per resolution |
| `preferSmallest` | unset | Among releases otherwise equal, rank the smallest first |

A custom format is named by its slug in the bundled catalogue. An unknown slug in `formatScores`
raises the profile's `Invalid` condition, and `status.resolvedFormats` lists what the profile
resolved to.

### Last-resort tiers

A tier marked `lastResort` is taken only when nothing better exists, and a file of that tier is
never final: the item stays below its cutoff until a release of a better tier replaces it, even
after the file has been transcoded. `lastResortFormats` does the same for named custom formats
whose scores would otherwise put a release below `minFormatScore`.

### Audio languages

For video, `spec.audio` states the audio a file must carry. When set it replaces `language` in
the release decision. It is how the anime profiles ask for dual audio.

```yaml
spec:
  audio:
    languages: [en, original]   # BCP-47 tags, or "original" for the item's own language
    completeFirst: true         # a release with every language ranks ahead of quality
    graft: true                 # complete a file from another release's audio
    default: en                 # the track marked default in a grafted file
```

With `graft`, a release missing one of the languages can be completed with the audio of another
release.

### Status

`Ready` says the profile resolved. `status.qualityOrder` and `status.resolvedFormats` show the
ranking and scores in force, and `status.catalogueVersion` the catalogue they were resolved
against.

## Delay profiles

A `DelayProfile` (short name `dp`) holds a grab back for a while so that a better release can
appear on the preferred protocol first.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: DelayProfile
metadata:
  name: prefer-usenet
  namespace: clustarr-system
spec:
  order: 100
  preferredProtocol: usenet
  usenetDelayMinutes: 0
  torrentDelayMinutes: 120
  bypassIfHighestQuality: true
```

| Field | Default | Meaning |
| --- | --- | --- |
| `tags` | none | Matches the tags on an item; empty makes the profile a catch-all |
| `order` | `100` | Breaks ties between profiles that match the same item; lowest wins |
| `preferredProtocol` | `usenet` | The protocol preferred once both delays have expired |
| `usenetDelayMinutes`, `torrentDelayMinutes` | `0` | How long to wait before grabbing on each protocol |
| `enableUsenet`, `enableTorrent` | `true` | Whether releases of each protocol may be grabbed for matching items |
| `bypassIfHighestQuality` | `true` | Grab at once when the release is already in the profile's top tier |
| `bypassIfAboveFormatScore`, `minimumFormatScore` | `false`, `0` | Grab at once when the release scores at or above the minimum |

An item takes the profile its `delayProfileRef` pins, else the matching profile with the lowest
`order`. `status.pendingCount` is how many grabs the profile is holding back.
