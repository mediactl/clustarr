# Transcoding

Clustarr transcodes to one fixed standard, chosen so that Plex can direct-play the result on
nearly every client. You do not pick codecs or containers; a `TranscodeProfile` says which files
are transcoded, on what hardware and at what quality.

## The standard

| Part | Result |
| --- | --- |
| Container | One `.mp4` |
| Video | HEVC, tagged `hvc1`: Main 10, or 8-bit Main for SDR at 1080p or less. Compliant HEVC is copied, not encoded again |
| Audio, per language | An AAC stereo track first, then a Dolby surround track: E-AC-3 or AC-3 is copied, anything else becomes AC-3 5.1. A mono or stereo source gets the AAC track alone |
| Subtitles | Text tracks become `.srt` files beside the video, named `<name>.<lang>[.forced\|.sdh].srt` |
| Image subtitles | A PGS track no text track covers is written as a `.sup` sidecar, which the [`ocr` subtitle provider](02_subtitles.md#local-sources) can read into text |

An encode runs in the pod's scratch space, is verified, and only then replaces the original. With
`policy.recycleBin` (the default) the replaced file goes to the root folder's
[recycle bin](../01_library/01_root-folders.md).

## A profile

```yaml
apiVersion: transcode.clustarr.io/v1alpha1
kind: TranscodeProfile
metadata:
  name: standard
spec:
  default: true                 # used by every video file no other profile selects
  hardware: auto                # a GPU when one is free, else the CPU
  audio:
    languages: [original, en]
  subtitles:
    languages: [en]
  policy:
    keepCodecs: [h264]          # copy 8-bit SDR H.264 instead of encoding it
```

`TranscodeProfile` is cluster-scoped. None exists until you create one, and a file no profile
selects is left as it is.

### Which files

A profile applies to the video files its `selector` matches, by the labels every file carries:

| Label | Values |
| --- | --- |
| `catalog.clustarr.io/kind` | `movie`, `episode` |
| `catalog.clustarr.io/resolution` | `2160`, `1080`, `720`, ... |
| `catalog.clustarr.io/source` | `bluray`, `webdl`, `webrip`, `tv`, ... |
| `catalog.clustarr.io/modifier` | `remux`, ... |
| `catalog.clustarr.io/video-codec` | the probed codec |
| `catalog.clustarr.io/hdr` | the probed HDR format |
| `catalog.clustarr.io/original` | `true` for a file not yet transcoded |

```yaml
spec:
  selector:
    matchLabels:
      catalog.clustarr.io/resolution: "2160"
  hardware: gpu
```

One profile may set `default: true`; it takes the files no selector matches.

### Hardware

| `hardware` | Meaning |
| --- | --- |
| `auto` (default) | Chosen per file among the classes with a free slot, falling back to the CPU |
| `gpu` | A GPU class, waiting for a free one instead of encoding on the CPU |
| `cpu`, `nvidia`, `intel` | Pinned to that class |

How many files encode at once per class is the manager's admission budget, set with the chart's
`manager.slots` (default `cpu=2,nvidia=1,intel=1`). `maxConcurrent` on a profile caps that
profile's own files across every class. Preparing nodes with NVIDIA or Intel hardware is covered
in [GPU nodes](../07_operations/05_gpu-nodes.md).

### Quality and policy

| Field | Default | Meaning |
| --- | --- | --- |
| `quality` | | The standard's one quality setting, `0` (best) to `51` (smallest), mapped to each encoder's own control |
| `priority` | `50` | Orders work between profiles; higher runs first |
| `audio.languages` | all | Keep only audio in these languages. `original` is the item's original language |
| `subtitles.languages` | all | Keep only subtitles in these languages |
| `policy.keepCodecs` | | Source codecs copied instead of encoded. HEVC is always kept; `h264` also keeps 8-bit SDR H.264 |
| `policy.maxVideoBitrateKbps` | | Encode an HEVC source that would be copied when its bitrate, normalised to 1080p, is above this |
| `policy.maxOutputToSourcePercent` | `100` | Fail an encode larger than this share of its source |
| `policy.minDuration` | `1m` | The shortest file considered |
| `policy.replaceSource` | `true` | Replace the source with the result |
| `policy.recycleBin` | `true` | Keep the replaced source in the recycle bin |
| `resources` | 8 CPU, 4Gi | The encode container's resources; the defaults suit 1080p |
| `scratch` | `20Gi` | The encode pod's scratch space |
| `activeDeadline` | `48h` | The longest one file may take |

## A transcoded file is final

An item whose file has been brought to the standard reads **Transcoded**, and is not upgraded:
a better release is not grabbed over it. Two things still replace it: a release you pick
yourself in an [interactive search](../02_search-and-downloads/03_searches.md#searching-by-hand),
and, where the profile marks the file's quality tier a last resort, a release of a better tier.

A good file is also protected before it is ever transcoded: an HDR file is not replaced by a
release with no HDR, nor an HEVC file by an H.264 release of no greater resolution.

## Watching it work

```bash
kubectl get transcodeprofiles
```

| Column | Meaning |
| --- | --- |
| `Matching` | Files the profile selects |
| `Pending`, `Running` | Files admitted and waiting for a slot, and encoding now |
| `Waiting` | Files selected but not yet admitted; a profile works through its backlog a window at a time |

In the web UI, **Activity → Transcodes** lists the encodes running and waiting, and an item's
page shows each file's transcode state, with the reason when one failed.
