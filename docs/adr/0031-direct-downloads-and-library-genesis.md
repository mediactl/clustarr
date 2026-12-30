# ADR-0031: A third transfer protocol, `direct`, for files fetched over HTTP; Library Genesis is its first indexer

**Status:** Built, 2026-12-08, on the owner's request ("We need to greatly expand the search
horizon for books and audio books. Currently, we receive very limited results from our nzb
indexers. Add complete support for library genesis - using a client that includes all known
mirrors and domains"). The rulings under "Decisions" are the implementer's, made while
building; each stands until the owner says otherwise. **Not deployed, and not yet proven on
kind**: the CRDs, the image and the two objects a library needs (an `Indexer` with
`spec.libgen`, a `DownloadClient` of protocol `direct`) wait on the owner's word.

## Context

Books and comics are searched on the Newznab indexers the video libraries use, and those
carry few of them. Library Genesis is a catalogue of several million books and comics with a
search page, a JSON interface and download mirrors. It fits none of the two transfers
clustarr has:

- A release is **one file fetched over HTTP**, not an NZB or a torrent. The file's address
  is not in the search result: a mirror's download page hands out a link with a short-lived
  key, at the moment of the download.
- The catalogue is **one database behind several domains that come and go**. The shelf.xh
  family went dark in December 2024; several other domains were taken from the project and
  now answer for whoever holds them. A client that knows one domain stops working the day
  that domain does.
- It has **no feed and no account**: nothing to poll, nothing to log in to.

## Decisions

1. **`direct` is a third value of `Protocol`**, beside `torrent` and `usenet`
   (`api/common/v1alpha1`): a file fetched over HTTP(S) from one of several sources. It is a
   protocol and not a flavour of usenet because every protocol-shaped rule differs: no
   seeding, no articles, no repair, a different stall, a different client.

2. **The payload of a direct download is a manifest** (`pkg/download/direct/manifest`,
   media type `application/vnd.clustarr.direct+json`): the file's name, its size and MD5
   when known, and its sources in the order to try them. A source is an address, or a page
   address with a regular expression that finds the file's address on it. It is to the
   direct engine what an `.nzb` is to the usenet engine, and it travels the same way: the
   engine asks the index agent for the release's payload (`rpc.index.download`), and the
   index agent, which holds the site's logic, answers with the manifest. **The engine knows
   no site**; a second direct indexer is an indexer adapter and nothing in the engine.

3. **A new agent domain, `direct-engine`** (`app/grab/agent/direct`,
   `app/grab/engine/direct`, `pkg/download/direct`), on the engine runtime the other two
   use: engine commands in, transfer and engine records out, no Kubernetes write. The
   manager's DownloadClient controller renders it from `DownloadClient.spec.direct` as a
   StatefulSet of one, under the engines' shared ServiceAccount.
   - **One engine a client** (the CRD holds `replicas` to 1): its transfers are small and
     bound by the mirrors' patience, not by a node's link.
   - Memory limit 512Mi unless `spec.resources` says otherwise; there is no manager flag for
     it. The engine streams to disk and holds no file in memory.
   - A transfer asks each source in turn. A source that does not have the file (404, a page
     with no link, a body of another size or checksum, a page where the file should be) is
     left for good; one that fails in passing (timeout, 5xx, 429, a challenge) is asked
     again in a later round, with a growing wait. Every source without the file is
     `payloadUnavailable`, which blocklists the release.
   - With an MD5 the part file is kept across sources and restarts and resumed with a Range
     request; the checksum of the whole proves the splice.
   - **The engine connects to public addresses only.** A mirror's page names the address
     the file is fetched from, so a hostile mirror, or a domain that changed hands, could
     name one inside the cluster. The dial refuses loopback, private, link-local and shared
     (RFC 6598) addresses after the name is resolved; with an egress proxy in the
     environment the proxy's rules decide instead.
   - Each host is paced at one request every 2 s (burst 2) inside the engine.

4. **The stall and the deadline are the manager's**, as for usenet: it reads the transfer
   record's last-byte time. `spec.direct.stallTimeout` defaults to **30 minutes** ("0s" is
   never); `spec.direct.downloadTimeout` is opt-in. Time spent waiting for a slot does not
   count. Neither restarts the engine when changed.

5. **Library Genesis is an Indexer source of its own, `spec.libgen`**, the fourth beside
   `definition`, `definitionRef` and `generic` (exactly one may be set). Its client is
   `pkg/libgen`; its adapter is `app/indexer/clients/libgen.go`.
   - **Mirrors** (replaced by the amendment of 2026-12-29, below: the tree names no
     mirror). `spec.baseURL` is the mirror asked first. `spec.libgen.mirrors` are the
     others, asked in order; unset means every mirror of the shelf.xa family known to
     answer (`libgen.DefaultMirrors`: shelf.xa, .xc, .xb, .xd, .xe, .xo, probed
     2026-12-08), a list a release may change. A request goes to the mirror that answered
     last, then to each of the others: a timeout, a refusal, a challenge, a server error or
     a page that is not the site's own moves on.
   - **Dead and seized domains are known and never asked by default** (removed by the
     amendment of 2026-12-30, below: the list went with the addresses)
     (`libgen.RetiredDomains`): the shelf.xh family and its download hosts, parked
     domains, and the domains taken from the project. A seized domain serves whatever its
     holder chooses; it is not a mirror.
   - **Searches only**: no RSS poll (`IndexerSpec.PollsFeed`), and the caps the controller
     writes are the adapter's own (`LibgenCaps`): free-text search, category Books (7000)
     with E-books (7020) and Comics (7030). The indexer is Ready once any mirror serves the
     site.
   - **A release is one file.** Its GUID is `md5:<md5>`. Its link is the first mirror's
     download page with the file name and exact size in the URL fragment, which no site is
     ever sent, so the manifest is built at grab time without asking the site anything. The
     manifest has one source a mirror: the mirror's download page and the pattern of its
     keyed link.
   - **Only formats the importer reads are offered** (`pkg/fsops.MediaExtensions`): epub,
     mobi, azw, azw3, pdf, fb2, djvu for books; cbz, cbr, cb7, cbt, pdf for comics.
   - **The catalogue's metadata is its contributors'** and often wrong: an author cell
     holding the title, a title cell holding a series. Titles are projected into the shapes
     the release parser already reads (`Author - Title (Year) [EXT]`, `Series 001
     (Year).ext`) and judged by the identity check every release takes. Nothing is special
     for this indexer in `pkg/decision`.
   - `spec.proxyRef` applies to the indexer's searches. The engine fetches the file itself.
   - A generic Newznab/Torznab upstream cannot claim protocol `direct` (CEL).

6. **How the release rules treat `direct`:**
   - A quality profile's preferred protocol orders usenet against torrent. **A direct
     release always counts as a match**: it loses nothing to the preference.
   - **A delay profile has no switch and no delay for it.** Disabling the DownloadClient or
     the Indexer turns it off.
   - As for any protocol, an automatic search asks a direct indexer and approves its
     releases only while an enabled DownloadClient of that protocol exists.

## Consequences

- **E-books and comics gain a very large source. Audiobooks gain nothing.** Library Genesis
  holds no audiobook collection worth the name: a few hundred zip and rar archives of MP3s,
  which the importer does not unpack and the parser reads as albums. The adapter advertises
  no audio category, so an audiobook search does not ask it. Widening audiobooks needs a
  different source (an audiobook tracker definition, or more usenet indexers with audio
  categories).
- A third member in `DownloadClient` and a fourth in `Indexer`; the protocol enum of every
  kind that carries a release gains `direct` (nine library schemas, `Search`,
  `IndexerDefinition`). The data service's messages gain `DirectSettings`, `LibgenIndexer`
  and `PROTOCOL_DIRECT`. The Settings forms gain a Direct section and an indexer source
  choice.
- The manager links `pkg/download/direct/manifest` (through `app/indexer/clients`); the
  dependency guard lets that package alone through and keeps the engine itself out.
- A published file is `<publishDir>/<category>/<entry>/<name>`, on the data volume, read by
  the importer as any completed download.
- The default mirror list ages. When a mirror dies the indexer keeps working on the others
  and logs which answered; when the family moves, `spec.libgen.mirrors` replaces the list
  without a release.

## Not done

- The kind end-to-end proof (`test/e2e`): search, grab, download, import of one book
  against a stub mirror.
- Deployment: CRDs applied, the image rolled, the two objects created.
- Archives (zip, rar) are not offered and not unpacked.
- No other direct source (Anna's Archive, Z-Library, a plain HTTP index). The manifest and
  the engine were shaped so that one is an indexer adapter.

## Amendment, 2026-12-29: no mirror is named in the tree; the site names its own

Owner, 2026-12-29, on how a public repository should carry this indexer: "we should
follow option A - but we should also attempt to retrieve mirrors from
https://${baseurl}/mirrors or other known urls when none are provided". Option A was the
way LazyLibrarian carries the same indexer: the client and the feature stay, off until a
person configures them, and the tree holds no address of the site. This replaces the
"Mirrors" decision above and the consequence "The default mirror list ages".

- **`libgen.DefaultMirrors` is gone.** `pkg/libgen` and `app/indexer/clients` name no
  mirror, and a `libgen.Client` given none has no one to ask (`ErrNoMirrors`). The
  settings form presets no base URL and names none in its help: `spec.baseURL` is the
  person's to give, as a tracker's is.
- **With `spec.libgen.mirrors` unset, the mirrors are the ones the site names.** The
  site's home page (`/index.php`, the page the reachability probe already reads) carries
  a line "alternative domains:" of links to the domains it is served under, the dead ones
  struck through. `libgen.AlternativeDomains` reads it and `Client.Probe` returns it; the
  Indexer controller keeps it in a new `status.mirrors` (at most 16), and
  `idxclients.LibgenMirrors` is `spec.baseURL`, then `spec.libgen.mirrors`, or with none
  `status.mirrors`. The index agent builds its client, its pace and its manifests from
  the same Indexer, so a file is fetched from a found mirror too. Set,
  `spec.libgen.mirrors` is the whole list and `status.mirrors` is released.
- **`/mirrors` is not that list.** The page the owner named exists (`/mirrors`, also
  `/mirrors.php`; 311 rows on 2026-12-29) and is the site's table of the links a file is
  offered under -- its own `get.php`, torrents, IPFS gateways, other sites' pages -- not
  of its domains. It is not read. The home page is the "other known url".
- **A page is not trusted to send the client anywhere** (`libgen.Alternative`). A found
  mirror is an https origin with no port, path, query or account, whose host is the base
  URL's own but for the top-level domain. An address, a host of the cluster or another
  site's name on the page is not a mirror, and a base URL that is an address finds none.
  The rule is held again when the list is read from status, so a base URL edited to
  another site's asks none of the old one's domains.
- **The list is kept, not derived each time.** A probe whose page lists domains replaces
  `status.mirrors`, the mirror that served the page kept in; a probe that reads no list,
  or fails, leaves it. So a mirror outlives the base URL that named it, and a new manager
  that finds the base URL down asks what the status kept. The cost: a site that drops the
  line from its page is asked on the last list read, until the spec names its mirrors.
- **`libgen.RetiredDomains` is unchanged**: known, and still asked by nothing. (Removed
  by the amendment of 2026-12-30, below.)
- **Guard tests:** `pkg/libgen/mirrors_test.go` (the home page as served on 2026-12-29,
  its hosts replaced one for one, `test/data/libgen/home.html`; a client with no mirror
  asks no one), `TestLibgenMirrors` and `TestLibgenFoundMirrors` (`app/indexer/clients`),
  and the envtest `TestALibgenIndexerAsksTheMirrorsItsSiteNames`: found, asked by a new
  manager with the base URL down, released when the spec names its own.
- **Not done:** the kind proof, as above. The data service carries `status.mirrors`
  (`IndexerState.mirrors`) and no page of the ui shows it yet
  (`kubectl get indexer <name> -o jsonpath='{.status.mirrors}'`). The Indexer CRD has a
  new status field, so it is applied before a manager built from this is rolled.

## Amendment, 2026-12-30: the site's addresses are placeholders, here and in the history

Owner, 2026-12-29, after the first history rewrite left them in place: "Re-perform the
history rewrite with the libgen changes". The amendment above took the addresses out of
what a release does; this one takes them out of what the repository says.

- **No address of the site is written anywhere in the tree or its history**: not in a
  record, a comment, a test or a saved page. `shelf.x?` stands for the site's name under
  one top-level domain, one letter a domain and the same letter everywhere (`shelf.xa` is
  the mirror this record called the family's first, `shelf.xh` the older family that went
  dark in December 2024); `shelfexample.onion` for its onion address. `site-a.example` to
  `site-n.example` stand for the other hosts the site's pages link: its former download
  hosts and the other libraries and trackers in its menus. The feature keeps its name: a
  person who wants the indexer types the address, as the amendment above decided.
- **The saved pages under `test/data/libgen/` are the pages as served with the hosts
  replaced**, one for one, so every parser test reads what it read before. Hosts of public
  reference sites the pages link (library catalogues, a wiki, a CDN) are as they were.
- **`libgen.RetiredDomains` and `libgen.Retired` are removed.** A list of the site's dead
  domains is a list of its addresses, nothing in the tree ever asked it, and a list of
  placeholders can refuse nothing. A dead domain is passed over as any mirror that does
  not answer is; a seized one is refused by the check that a page is the site's own. In
  the history the list reads as placeholders.
- **The history was rewritten a second time for it**, with the first rewrite's rules and
  these together (`docs/claude/gotchas.md`, "Every commit id changed on 2026-12-30").
