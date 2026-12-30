# Glossary

**Agent.** A worker process that runs one domain's work (`catalog`, `metadata`, `import`,
`index`, `caption`, a download engine). Agents take tasks from NATS and answer there; they write
nothing to Kubernetes.

**Backlog.** The monitored items with no file, and those whose file is below their profile's
cutoff. A `BacklogSearch` works through it a few searches at a time.

**Block.** A group of at most 400 Live TV channels presented to Plex as one tuner and one DVR.

**Blocklist.** The releases that failed for an item and will not be grabbed for it again.

**Cardigann definition.** A YAML description of how to search one indexer site. A bundled set
ships in the image; an `IndexerDefinition` adds or replaces one.

**cluster-plex.** The companion project that runs Plex in the cluster and applies the Plex
resources Clustarr declares.

**Container.** An item that has children and gates their monitoring: a series (episodes), an
artist (albums), an author (books and audiobooks), a comic (issues).

**Custom format.** A named pattern over a release's title and properties, scored by a quality
profile. Clustarr's are a subset of the TRaSH Guides'.

**Cutoff.** The quality at which a profile stops looking for upgrades.

**Delay profile.** A rule that holds an acceptable release back for a while, so a better one or
one on the preferred protocol can appear first.

**Domain.** One area of the system and its internal name: `catalog`, `import`, `index`, `grab`,
`transcode`, `caption`, `markers`.

**Engine.** A download client's pod: the BitTorrent, usenet or direct HTTP downloader the
manager runs for a `DownloadClient`.

**Executor.** The Live TV pod that runs the tuners, relays the streams and serves the guides.

**Grab.** The act of sending a chosen release to a download client. An item's grabs are its
`status.downloads[]`.

**Hub.** A row on a Plex library's Recommended tab or on Home.

**Import.** Moving a finished download into a root folder under its proper name, by hardlink or
rename, and recording it as a `MediaFile`.

**Item.** Anything in the library: a movie, series, episode, artist, album, author, book,
audiobook, comic or issue. Items are rows in the library store.

**Library store.** The Postgres database that holds the items.

**Lineup.** The set of Live TV channels shown in Plex, with their numbers.

**Manager.** The control plane: the one process that runs every controller, plans every file's
work and writes every resource's status.

**Marker.** The position of an intro or credits in a file, which lets Plex offer to skip it.

**MediaFile.** One file on disk, with what a probe found in it and the state of its transcode,
subtitles and markers.

**Monitored.** Wanted: a monitored item is searched for and upgraded. An unmonitored one is
left as it is.

**Object store.** An S3 bucket of things that can be fetched or computed again: artwork,
fingerprints, guides, `.nzb` files.

**Pack.** A release holding more than one item: a season, a discography, a comic volume.

**Phase.** Where an item stands: `Wanted`, `Downloading`, `Imported`, `CutoffUnmet`,
`Transcoded` and so on.

**Probe.** Reading a file's streams, codecs, languages and duration, in process on FFmpeg's
libraries.

**Projected library.** A Plex library whose contents Clustarr writes into Plex, as opposed to a
*native* one that Plex scans itself.

**Quality.** A release's source and resolution, such as `WEBDL-1080p` or `Bluray-2160p`.

**Quality profile.** Which qualities are allowed, in what order, with what custom-format scores,
and where to stop.

**Record.** A worker's answer to a task, written to NATS with compare-and-swap so a stale answer
cannot overwrite a newer one.

**Release.** One posting on an indexer: a torrent or an NZB, with a title that says what it is.

**Release index.** The local database of every release the indexers' feeds have listed, which
later searches read instead of asking the indexers again.

**Remediation loop.** The manager's loop over each file: compare what the file is with what the
profiles ask for, plan the next step, hand it to a worker, merge the answer.

**Root folder.** A directory under `/data/media` that holds one kind of media, with its naming
rules and defaults.

**Scan.** Walking a root folder and reconciling what is on disk with the library.

**Settings.** Everything you declare: profiles, folders, indexers, clients, providers, lists.
Settings are custom resources.

**Sidecar.** A file beside a video that belongs to it: a subtitle (`.srt`), an image subtitle
(`.sup`).

**Standard.** The one output of a transcode: HEVC in MP4, an AAC stereo and a Dolby surround
track per language, subtitles as sidecars.

**Tier.** One step of a quality profile's ladder: a group of qualities treated as equal.

**Unmatched.** A file a scan or an import found and could not attribute to exactly one item.
Clustarr never guesses; a person resolves it.
