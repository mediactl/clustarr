# Markers and trailers

## Markers

Markers are the positions of a file's intro and credits, which let Plex offer **Skip Intro** and
**Skip Credits**. Clustarr finds them in two ways.

- **Lookup.** The seeded `theintrodb` [metadata provider](../01_library/03_metadata-providers.md)
  supplies markers people have already contributed for an episode.
- **Detection.** The `markers` workload decodes the file in process and analyses it: it reads
  the file's chapters, compares a season's episodes for the audio they share, and looks for
  credits in the picture, with a text detector on ONNX Runtime where cheaper signals are weak.

Detection needs no configuration. The workload is on by default (`markers.enabled`), reads
`/data` read-only, and scales from zero on its backlog, at most one pod on each matching node.
Each pod runs several analyses at once, sized from its CPUs:

```yaml
markers:
  coresPerSlot: 2               # CPUs given to each analysis
  resources:
    limits:
      memory: 4Gi               # 256Mi and 448Mi for each analysis a pod may run
```

A file's markers are recorded on the file and shown on its item's page; **Activity → Markers**
lists the analyses in flight.

> [!NOTE]
> Markers reach Plex through [cluster-plex](../04_plex/02_server-and-libraries.md), which writes
> them into Plex's library. Plex's own intro and credits detection can stay off.

## Trailers

Plex shows trailers for the films and series its own metadata service has them for. For the
rest, the optional trailers agent fetches one from the video page TMDB or TheTVDB names for the
item, and the [Plex provider](../04_plex/01_metadata-provider.md) answers it to Plex as an extra.

```yaml
agents:
  trailers:
    enabled: true
ui:
  plex:
    pathMappings:
      - {clustarr: /data/media, plex: /media}
```

A trailer is kept under its item's root folder, at `.clustarr/trailers/`, and is a few tens of
megabytes. The path mapping is needed because Plex reads the file from its own mount of the
library, and has to be told where that is.
