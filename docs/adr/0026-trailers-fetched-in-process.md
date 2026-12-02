# ADR-0026: A trailer's page is fetched in process by kkdai/youtube asking as yt-dlp's visionOS client, and the trailers agent runs on the native image

**Status:** Accepted, 2026-12-02 (owner: "Replace yt-dlp exec usage with go code based on
https://github.com/lvcoi/ytdl-go", then, told that a pure-Go fetch reached 360p only, "Can
we use upstream kkdai/youtube and borrow the yt solver code from
https://github.com/yt-dlp/yt-dlp?"). Supersedes ADR-0023's decision 3; its decisions 1, 2
and 4 stand. Built on main the same day; not deployed, and not proven on kind.

## Context

ADR-0023 made yt-dlp the one program clustarr runs besides the par2 child, in a `trailers`
image of its own, on the premise that nothing in Go reads a YouTube page reliably. That
premise was tested on 2026-12-02 from a home connection, with probes kept out of the tree:

1. **ytdl-go** (`lvcoi/ytdl-go`, MIT) is a CLI whose code is all under `internal/`. It
   drives `lvcoi/ytdl-lib`, a fork of kkdai/youtube three commits ahead of upstream (the
   client type exported, a chunk retry, a module rename) and 27 behind it (without
   upstream's November n-parameter and bot-check fixes). Its stack -- a cookie jar, a
   browser User-Agent, a placeholder PO token made in goja -- fetched the 360p MP4 holding
   picture and sound (itag 18) and the AAC sound alone; every DASH picture, 720p and
   1080p, answered 403.
2. **Upstream kkdai/youtube v2.10.8, as its own clients:** ANDROID and ANDROID_VR listed
   the formats and answered 403 on every DASH stream; IOS answered 400; WEB,
   WEB_EMBEDDED_PLAYER, TVHTML5 and MWEB failed with "cipher not found": its decipher
   cannot read today's player script.
3. **yt-dlp's answer** has two parts: its client table (by default it asks as
   `tv_samsung` and `visionos`) and its JavaScript challenge solver, `yt-dlp/ejs` 0.8.0
   (Unlicense; it bundles meriyah, ISC, and astring, MIT), which yt-dlp runs in deno,
   node, bun or QuickJS. Raw Innertube requests carrying the site's visitor id:
   `tv_samsung`'s addresses carry an n challenge, which the ejs solver, unmodified in
   goja, solved in about 15 s (goja parsing a 2.5 MB player); `visionos`'s come signed
   and carry none. Both fetched 1080p H.264 (itag 137) and AAC (itag 140) whole, in
   ranges, for three trailers.
4. **Upstream kkdai/youtube, unmodified, with `DefaultClient` set to yt-dlp's `visionos`
   values:** the same 1080p picture and sound, 41 MB in 1.5 s.

## Decision

1. **`pkg/ytfetch` fetches a trailer in process** with `github.com/kkdai/youtube/v2`
   v2.10.8, asking as yt-dlp's `visionos` client. The values are taken from yt-dlp's
   `yt_dlp/extractor/youtube/_base.py` at commit 971d8790 (2026-12-02); `deviceMake`,
   `osName` and `osVersion` are not sent, since kkdai/youtube has no field for them.
   The fetch takes the sharpest H.264 picture up to 1080 lines and the best AAC sound,
   each alone: the video's own track, and the full range before its compressed (drc)
   twin. Where the site has no such pair, it takes an MP4 holding both. It passes over a
   format that must be deciphered and reads each stream in 2 MiB ranges into the fetch's
   directory. The sweeper's contract is unchanged: `Fetched{Video, Audio}`,
   `ErrUnavailable` (the next video is tried, and the item counts as final), and
   `ErrThrottled` (every fetch pauses for an hour), which now covers a stream answered
   403. The join, the probe and the placing are ADR-0023's.
2. **No production code starts a process but the par2 child.** `pkg/ytdlp` and its
   `exec.go` are gone, and the exec guard allows `pkg/par2child/exec.go` alone.
   `TestOnlyTheFetcherLinksTheYouTubeClient` holds that only `pkg/ytfetch` links
   kkdai/youtube (it sets two of the library's package globals: the client asked as and
   the logger) and that only `app/trailers` links `pkg/ytfetch`.
3. **The trailers agent runs on the native image.** These are removed: the `trailers`
   image, its Dockerfile target, its release matrix rows, its `yt-dlp` image check, the
   agent's `--ytdlp-path` and the chart's `image.trailers`. The chart's schema retires
   `image.trailers` with a message, as it retired `image.controller`.
4. **Vimeo is not fetched from:** `trailers.Video.URL` builds YouTube pages only. ADR-0023
   found that Vimeo serves nothing to a client that is not signed in.
5. **The solver is not wired.** kkdai/youtube has no hook for an outside solver: its
   client type is unexported apart from the package's `DefaultClient`, it sends no
   `signatureTimestamp`, and it deciphers inside `GetStreamURL`. Wiring the ejs solver
   needs a `mediactl/youtube` fork, rebased on the upstream tag with the PR opened (the
   dependency policy), that exports the client and takes a solver. It is built when
   `visionos` stops being answered and no other unchallenged client in yt-dlp's table
   works.

## Alternatives considered

- **ytdl-go as it is:** a CLI with nothing importable, and 360p only (Context 1).
- **`lvcoi/ytdl-lib`:** it exports the client type but is 27 commits behind upstream, and
  the dependency policy takes upstream where upstream serves.
- **Our own Innertube client** (the raw probe of Context 3, about 300 lines): every field
  yt-dlp sends, with the solver hook in our hands. It re-implements kkdai/youtube's format
  model, visitor id and ranged reads, and the owner asked for upstream.
- **The TV client with the ejs solver in goja, now:** it works today, but it needs the
  fork above and about 15 s of CPU per player script read. It is the next step
  (Decision 5).
- **Keep yt-dlp:** the program the owner wanted gone, at the cost of an image and an exec
  exception for one optional domain.

## Consequences

- The fetch is as fragile as yt-dlp's choice of client, without yt-dlp's release cadence
  behind it. When YouTube stops answering `visionos`, every fetch fails (`ErrThrottled`
  for a refusal, else a plain error and backoff) until `visionOS` in `pkg/ytfetch` is
  moved to what yt-dlp's table holds then. `TestALiveFetch` and
  `TestALiveTrailerIsFetchedJoinedReadAndPlaced` (`CLUSTARR_YTFETCH_LIVE=1`) prove such a
  change against the real site before it ships. The unit tests run on a recorded answer
  with its addresses scrubbed (`test/data/ytfetch/player-visionos.json`).
- A refused stream (403) now pauses every fetch for an hour; under yt-dlp it was one
  video's failure. Once a client is no longer served, a 403 is a refusal of the client,
  not of the video.
- The `agent` binary carries kkdai/youtube and goja (the library's decipher engine) in
  every native image. The manager, ui, markers and transcode binaries do not (checked
  with `go list -deps`).
- Besides the player answer, kkdai/youtube reads the home page (the visitor id, at most
  once in ten hours per client), the watch page (1.5 MB, for a publish date nothing uses)
  and the embed page and player script (the script at most once in five minutes). The
  agent keeps one client.
- **Deploying:** talos sets `image.trailers` in its values (cluster-bootstrap). The first
  chart with this change refuses to render until that key is deleted, after which
  `agents.trailers` runs the native tag. The `trailers` packages on ghcr are left as they
  are.

## Revisit triggers

- `visionos` stops being answered and no unchallenged client in yt-dlp's table is: build
  the solver (Decision 5).
- kkdai/youtube exports its client type or takes a solver upstream: drop the global.
- YouTube requires a PO token for every client's streams. Then neither this nor yt-dlp
  without a token provider fetches anything, and ADR-0023's premise has to be weighed
  again.
