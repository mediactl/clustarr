# Subtitles

The caption agent finds subtitles for the languages you want and writes them beside the video as
`.srt` sidecars, where Plex picks them up. Two resources describe it: a `SubtitleProvider` per
source, and a `SubtitleProfile` for the languages.

## Providers

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: opensubtitles
  namespace: clustarr-system
stringData:
  apiKey: <your API consumer key>
  username: <your account>
  password: <your password>
---
apiVersion: subtitle.clustarr.io/v1alpha1
kind: SubtitleProvider
metadata:
  name: opensubtitles
  namespace: clustarr-system
spec:
  type: opensubtitlescom
  secretRef:
    name: opensubtitles
---
apiVersion: subtitle.clustarr.io/v1alpha1
kind: SubtitleProvider
metadata:
  name: embedded
  namespace: clustarr-system
spec:
  type: embedded
  priority: 10                  # the file's own subtitles first
```

| `type` | Source | Secret keys |
| --- | --- | --- |
| `opensubtitlescom` | opensubtitles.com | `apiKey`, `username`, `password` |
| `subdl` | subdl.com | `apiKey` |
| `subsource` | subsource.net | `apiKey` |
| `gestdown` | gestdown.info, for series | none |
| `embedded` | Text subtitle tracks inside the file | none |
| `ocr` | Image subtitles beside the file, read into text | none |

`type` cannot be changed after creation. `whisper` is in the schema for speech-to-text and is
not supported yet.

| Field | Default | Meaning |
| --- | --- | --- |
| `enabled` | `true` | Search this provider |
| `priority` | `50` | The order providers are searched in when a profile does not list them; lower first |
| `languages` | all | Ask this provider only for these languages |
| `requestsPerSecondMilli` | `5000` | The client-side rate limit, in thousandths of a request per second |
| `endpoint` | | Another base URL, for a mirror or a local instance |
| `options` | | Non-secret provider settings |

### Local sources

`embedded` and `ocr` reach no service. Declare one of each to use them.

- **`embedded`** writes a matching text track from inside the file out as a sidecar, instead of
  searching for one.
- **`ocr`** reads an image subtitle into text. The [transcode](01_transcoding.md) writes a PGS
  track that no text track covers as a `.sup` file beside the video, and this provider turns
  that into an `.srt`.

### Status

```bash
kubectl -n clustarr-system get subtitleproviders
```

`Ready` is true when the provider is enabled, authenticated and not throttled. A provider that
answered with a rate limit is `Throttled` until `status.throttledUntil`, with the reason in
`status.throttleReason`; `Quota` is what the provider says is left of the day's downloads.

## Profiles

A `SubtitleProfile` is cluster-scoped. It lists the languages wanted for the video files it
selects.

```yaml
apiVersion: subtitle.clustarr.io/v1alpha1
kind: SubtitleProfile
metadata:
  name: english
spec:
  default: true                 # for every video file no other profile selects
  languages:
    - key: en
      language: en
      audioExclude: true        # not wanted where the audio is already English
    - key: en:forced
      language: en
      forced: true              # foreign-dialogue-only subtitles
  cutoff: en
```

Each entry of `languages` has a `key` of the form `<language>[:forced][:hi]` and these fields:

| Field | Default | Meaning |
| --- | --- | --- |
| `language` | | The BCP-47 tag wanted: `en`, `pt-BR`, `zh-Hant` |
| `forced` | `false` | Want only forced subtitles for this entry |
| `hi` | `prefer` | Hearing-impaired subtitles: `required`, `prefer` or `excluded` |
| `audioExclude` | `false` | Skip this entry when the file has audio in the same language |
| `audioOnlyInclude` | `false` | Want this entry only when the file has audio in the same language |

`cutoff` is the key whose satisfaction stops further searching for a file. Unset, any wanted
language satisfies it.

### Which files

As with a transcode profile, `selector` matches video files by their
[labels](01_transcoding.md#which-files), and one profile may be the `default`.

### Scoring and filtering

A candidate subtitle is scored by how well its release matches the file's. One below the
threshold is not downloaded.

| Field | Default | Meaning |
| --- | --- | --- |
| `minScorePercent.movie` | `70` | The least score, as a percentage of the best possible, for a movie |
| `minScorePercent.episode` | `90` | The same for an episode |
| `providers` | every enabled provider | The providers searched, in this order |
| `mustContain`, `mustNotContain` | | Regular expressions the candidate's release information must, or must not, match |
| `languageEquals` | | `<from>:<to>` pairs treated as one language, such as `pt-BR:pt` |
| `mods` | | Clean-ups applied to a downloaded subtitle, in order: `removeHI`, `removeTags`, `ocrFixes`, `common`, `fixUppercase`, `reverseRTL`, `color` |
| `hiExtension` | `sdh` | The infix of a hearing-impaired sidecar's name: `sdh`, `hi` or `cc` |

### Embedded tracks

| Field | Default | Meaning |
| --- | --- | --- |
| `embedded.extract` | `true` | Write a matching embedded track out instead of searching for it |
| `embedded.skipCommentary` | `true` | Ignore tracks titled as commentary |
| `embedded.ignorePGS`, `ignoreVobSub`, `ignoreASS` | `false` | Ignore tracks of that format when matching |

### Pace

A language still wanted is searched again every `search.interval` (default `6h`). Once a file is
older than `search.adaptiveDelay` (default `504h`, three weeks) the interval becomes
`search.adaptiveDelta` (default `168h`).

A subtitle already written can be replaced by a better one: `upgrade.enabled` (default `true`)
searches again every `upgrade.interval` (`12h`) for `upgrade.lookbackDays` (`7`) after the first
download, and takes a candidate that scores at least `upgrade.minDeltaPoints` (`3`) higher.

Re-timing (`sync`) and generation (`whisper`) are in the schema and not supported yet.

## What you see

Sidecars are named `<name>.<lang>[.forced|.sdh].srt`, the layout Plex reads. In the web UI,
**Activity → Subtitles** lists the searches in flight and an item's page shows each file's
subtitle state.
