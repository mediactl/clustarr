# Signing in with Plex, and OPDS for books and comics: design

Date: 2026-12-15. Owner: "Add OPDS serving for books and comics in clustarr", then,
asked how readers should reach it: "Create shared authentication provider for
clustarr that permits plex auth". Choices of the same day: the ui serves OPDS (no
new binary) with the media volume mounted read-only; feeds, whole-file downloads
and OPDS-PSE page streaming for comics.

Status: approved 2026-12-15 (owner: readers are `Active` PlexUsers with
`allowDownloads`; admins are the owner and the PlexUsers marked `spec.admin`;
"build it all, in order"). Being built.

## 1. What there is today

- The ui has one auth mode, `anonymous` (design amendment §A3.5): every request is
  served, so the ui must sit behind ingress authentication. On talos it is only on
  the internal Gateway (`clustarr.k8s.appkins.io`, `https-internal`), and the Plex
  provider on Plex's own hostnames (`/plex/*`, public, no auth by protocol).
  §A3.5 left room for another mode "in the same flag".
- The ui is stateless (2026-12-03 design): it reads the data service over gRPC,
  keeps no copy and does no computation over a collection. It mounts no `/data`.
- The data service already answers what the feeds need: `ListAuthors`,
  `ListBooks{author, include_files}`, `ListComics`, `ListIssues{comic,
  include_files}`, `GetFile`. A MediaFile's `status.path` is absolute under `/data`.
- The manager knows who may use the Plex server: PlexSharing `status.owner` (the
  owner's username) and every PlexUser (`status.id`, `username`, `state`,
  `spec.share.allowDownloads`), synced from plex.tv on the owner's token.
- `rardecode/v2` (our fork) and `archive/zip` are in the module.

## 2. Authentication: `pkg/auth` and the ui's `plex` mode

One provider, shared by every surface of the ui, so the web pages and the OPDS
feeds sign in the same people the same way.

### 2.1 Who someone is: Plex sign-in

`pkg/auth/plex` holds the plex.tv side; it is not specific to the ui.

1. `GET /auth/login` creates a strong PIN, `POST https://plex.tv/api/v2/pins?strong=true`,
   with this install's `X-Plex-Client-Identifier` and product "clustarr", and
   redirects to `https://app.plex.tv/auth#?clientID=…&code=…&forwardUrl=<ui>/auth/callback?pin=<id>`.
   The PIN id is carried in a short-lived signed cookie, so the ui stores nothing.
2. `GET /auth/callback` reads `GET https://plex.tv/api/v2/pins/{id}` for the
   `authToken`, then `GET https://plex.tv/api/v2/user` with it for the account's
   `id`, `uuid` and `username`. The Plex token is dropped after this call; the
   ui never keeps or forwards it.
3. The account is authorised (§2.2) and a session cookie is set.

### 2.2 What someone may do: roles from the manager

A new data-service RPC, `Authorize(plex_account_id) -> {role, username}`, answers
from what the manager already syncs:

| Role | Who | May |
| --- | --- | --- |
| `admin` | the server's owner, and a PlexUser in state `Active` with `spec.admin` | everything the ui serves today |
| `reader` | a PlexUser in state `Active` with `spec.share.allowDownloads` | OPDS only |
| none | anyone else | nothing (403 page naming the account) |

The owner is matched by account id, not username: PlexSharing gains
`status.ownerID` (`TV.Owner` already reads the account; the manager writes it).
Any PlexUser that is `Active` but has `allowDownloads` off is refused OPDS with
a reason that names the switch.

### 2.3 Sessions: signed cookies, no store

`clustarr_session` holds `{account id, role, issued, checked}`, HMAC-SHA256 signed
with a key from a chart-generated Secret (`<fullname>-ui-auth`, as
`ui-art-signing-key` is). `HttpOnly; Secure; SameSite=Lax`; lifetime 30 days.
When `checked` is older than 15 minutes the middleware asks `Authorize` again and
re-signs, so removing a PlexUser or switching off its downloads takes effect within 15
minutes, with no cache in the ui. `POST /auth/logout` clears it.

### 2.4 OPDS readers: per-account app passwords

Readers (KOReader, Panels, Chunky, Marvin) speak HTTP Basic, not a browser
redirect, and a Plex password cannot be checked without plex.tv's password
sign-in, which 2FA accounts cannot use. So each account gets an **app password**
on a new `/account` page:

    password = base32(HMAC-SHA256(opds key, "opds\x00" + account id + "\x00" + generation))

- Derived, not stored: the ui recomputes it to check a Basic credential
  (username = the Plex username or account id; constant-time compare), then
  calls `Authorize` as §2.2.
- `generation` is a new PlexUser `spec.opdsGeneration` (int, default 0) and, for the
  owner, PlexSharing `spec.opdsGeneration`; "Reset app password" on `/account`
  raises it, a spec patch through `ui/actions` like any other. Every older
  password stops working at once.
- Revoking a person is what it is today: remove the PlexUser or turn off its
  downloads.

### 2.5 The middleware

`--auth-mode=plex` (chart `ui.auth.mode: plex`) wraps the mux:

- **Open, as today:** `/healthz`, `/readyz`, `/static/`, `/manifest.webmanifest`,
  `/sw.js`, `/offline`, `/launch/`, `/join/` (invite links), `/plex/` (the Plex
  provider: PMS calls it without credentials), `/art/` (PMS and readers fetch
  covers; it answers 302 to the public artwork host), `/auth/`.
- **`/opds/`:** a session cookie or HTTP Basic (§2.4), role `reader` or `admin`. A
  missing credential answers 401 with `WWW-Authenticate: Basic realm="clustarr"`.
- **Everything else:** a session with role `admin`; no session redirects an
  HTML request to `/auth/login?next=…` and answers 401 to an htmx one
  (`HX-Redirect`).
- The POST routes also check `Origin` against the request's host (the cookie is
  `SameSite=Lax`, so this is defence in depth).

`anonymous` stays, unchanged, and stays the chart default.

With `plex` on, the ui can be put on the public Gateway as well; that is a
values change, not part of this design.

## 3. OPDS (`ui/opds`)

OPDS 1.2 (Atom), the version every reader named above speaks; OPDS 2 is left for
later. Every feed is one data-service page (`page_size` 50, `next` links from
`page_token`), mapped one message at a time to entries, so the ui keeps its rule.

| Path | Feed | From |
| --- | --- | --- |
| `/opds` | navigation: Books, Comics, Recent books, Recent issues, search | — |
| `/opds/authors` | navigation, one entry per author with books on disk | `ListAuthors` |
| `/opds/authors/{ns}/{name}` | acquisition: the author's books with a file | `ListBooks{author, include_files}` |
| `/opds/comics` | navigation, one entry per comic with issues on disk | `ListComics` |
| `/opds/comics/{ns}/{name}` | acquisition: the comic's issues by number | `ListIssues{comic, include_files}` |
| `/opds/recent/books`, `/opds/recent/issues` | acquisition, newest import first | `ListBooks` / `ListIssues` ordered by import |
| `/opds/search?q=` + `/opds/search.xml` (OpenSearch) | acquisition across books and issues | the `query` of both lists |

A list RPC that cannot yet filter "has a file" or order by import time gains
that filter or order in SQL (data service), not in the ui.

**An entry** has the title, authors (a book's authors; an issue's comic and its
credits), summary, published date, language, `http://opds-spec.org/image` and
`…/image/thumbnail` links to `/art/…`, and one
`http://opds-spec.org/acquisition` link per file: `/opds/files/{file id}` with the
format's media type (`application/epub+zip`, `application/x-mobipocket-ebook`
for AZW3/MOBI, `application/pdf`, `application/vnd.comicbook+zip`,
`application/vnd.comicbook-rar`).

**A file** is `GetFile` → `status.path`, opened under the read-only mount: the
path must be under the mount root after `filepath.Clean` and `EvalSymlinks`,
or the request answers 404. It is served by `http.ServeContent` (ranges,
`Last-Modified`), with a `Content-Disposition` filename from the path.
The file must also be the file of a book or issue (`media_kind` is Book or
Issue), so `/opds/files/` cannot read a film.

**Page streaming (OPDS-PSE 1.2)** for CBZ and CBR issues: the entry carries
`<link rel="http://vaemendis.net/opds-pse/stream" type="image/jpeg"
href="/opds/pages/{file id}/{pageNumber}" pse:count="N"/>`.

- The page order is the archive's image entries (`.jpg .jpeg .png .webp .gif`,
  no `__MACOSX/` or dot-files) in natural order; page N is the Nth.
- **The count is the MediaFile's `status.mediaInfo.pageCount`**, which the
  import agent's probe already writes for every comic archive and PDF
  (`pkg/mediainfo/pagecount`, 2026-11-10 design D9); no archive is opened while a
  feed is listed. An issue without a count gets no PSE link, only its download.
- Pages are the entries `pagecount.IsPage` admits, so page N is drawn from the
  set the count counted (`pkg/mediainfo/pages`); .cbz, .cbr, .cb7 and .cbt.
- A page request opens the one archive: a CBZ by its central directory, a CBR
  read through to the Nth entry (rardecode, solid archives included). The
  bytes are served as they are, with the entry's image type; `maxWidth` is
  ignored (PSE allows it), so the ui never decodes an image.
- PDF issues and books are downloads only.

### 3.1 The shapes readers are built against (owner, 2026-12-15)

Owner: "Update the OPDS server implementation to properly group comic
issues by comic series - mirroring the behavior of komga/kavita so that the
panels reader properly displays series metadata instead of folder icons.
The same principles should be applied to the books OPDS following best
practices of a full calibre installment."

- **Why Panels drew folders.** Every series entry already carried a cover,
  but the `http://opds-spec.org/image` link was a host-relative `/art/...`
  path and the thumbnail an absolute `s3.appkins.io` URL. Panels has
  resolved a relative image URL wrongly before (Kavita discussion #2823),
  and the object store refuses any request carrying an `Authorization`
  header (403 for Basic, 501 for Bearer; checked on talos), which a reader
  signed in with Basic sends. So every link is now absolute (the request's
  own host), and a cover is `/art/...?v=<digest>&nowebp=1&inline=1`:
  JPEG or PNG, its bytes sent by the ui (`cards.ArtInline`), never a
  redirect to the store. Plex's and the pages' `/art` links keep the
  redirect.
- **Comics as Kavita and Komga serve them (OPDS 1.2).** `/opds/comics` is a
  navigation feed of series; a series is a `subsection` link of kind
  navigation (as both servers write it) with its cover, summary (the
  provider's HTML read as prose), publisher, language, genres, first year
  (`dc:issued`) and "N issues · publisher · status". Its feed carries the
  series' cover as `<icon>` and its issues by number, each "Series #N:
  Title" with its date, summary, credits, "CBZ · 34.2 MB · 24 pages", the
  file's `length`, its PSE stream, and a cover: the provider's, else the
  archive's first page (`/opds/pages/{file}/0`), else the series'.
  OPDS 2's `belongsTo.series` is not written: Panels reads OPDS 1.x only
  (its guide: OPDS 2 "waiting on ... adoption"), and 1.2 has no series
  element, the feed's structure being the grouping.
- **Books as calibre's content server lays them out.** The start offers
  Newest books (`/opds/books/new`), Books by title (`/opds/books`), Books
  by author, then by series, publisher, language and subject
  (`/opds/books/{series,publishers,languages,subjects}` and `/{value}`),
  a field shown only when some book on disk holds a value of it. A value's
  entry shows its book count and its first book's cover; a series' books
  are in series order. A book entry carries its author, `dc:issued`,
  `urn:isbn:` of the chosen edition as `dc:identifier`, publisher,
  language, subjects as categories (at most 12, a provider's key=value
  left out), each file's `length`, and calibre's HTML content block:
  SERIES [n], RATING in stars, TAGS, PAGES, then the description.
- **The data service's `BookService.BrowseBooks`** answers these: the books
  with a file read whole (as the library tabs read theirs) and grouped,
  ordered and paged in the data service (`pkg/data/dataserver/browse.go`),
  so the ui computes nothing over the library. "Newest" is the order books
  were added to the catalog. A ui ahead of a manager without the RPC
  leaves the field entries off its start; the book feeds need the manager
  rolled with it.
- **Open:** no book on talos carries series links or genres yet (158
  books, 2026-12-15): Books by series appears once the book metadata
  fills them.

## 4. Chart and deployment

- `ui.auth.mode: plex`, `ui.auth.plexClientID` (default: the release's UID, so
  it is stable), and the generated Secret `<fullname>-ui-auth` (session and
  OPDS keys, 32 bytes each, kept across upgrades with `lookup` as the art
  signing key is).
- `ui.opds.enabled`: mounts the data claim read-only at `/data` (subPath as
  the other pods); off by default.
- RBAC: none new (the ui calls the data service, which already holds the token).
- talos: a values change (mode `plex`, OPDS on) and one CRD apply by hand for
  the PlexUser and PlexSharing fields, before Terraform, as every CRD change
  there is.

## 5. Tests and proof

- `pkg/auth`: cookie sign/verify/expiry/tamper; app password derive/compare,
  generation bump; plex.tv PIN and user calls against an `httptest` plex.tv.
- Middleware: a table of every route group × {no credential, Basic good, Basic
  stale generation, cookie admin, cookie reader} → status; `TestUINeverWrites`
  still passes (the reset is a spec patch in `ui/actions`).
- `Authorize`: envtest/store test over PlexSharing + PlexUsers (owner, active
  with and without downloads, pending, unknown).
- OPDS: feeds validated against the OPDS 1.2 Relax NG schema; path escape
  (`../`, symlink out of the mount) answers 404; a CBZ and a CBR fixture under
  `test/data/opds/` give the same page order; a solid CBR.
- In a browser: sign-in round trip against real plex.tv on the rig.
- End to end on kind (`test/e2e`): an imported comic issue read page by page with
  a Basic credential, and a book downloaded.

## 6. Order of work

1. `pkg/auth` (cookies, app passwords, plex.tv client) and `Authorize` with
   PlexSharing `status.ownerID` and the `opdsGeneration` fields.
2. The ui's `plex` mode: middleware, `/auth/*`, `/account`, chart Secret.
3. `ui/opds` feeds and file downloads, the read-only mount.
4. `pkg/mediainfo/pages`, PSE links and the page route.
5. kind proof, then talos.

## 7. Owner rulings, 2026-12-15

1. **Readers** are `Active` PlexUsers with `spec.share.allowDownloads`.
2. **Admins** are the owner and every `Active` PlexUser with a new `spec.admin`
   (bool, default false; a toggle on the user's edit page).
3. Sessions: 30 days, re-checked every 15 minutes.

## 8. As built, 2026-12-15

Steps 1 to 4 are built and committed on main; nothing is rolled, and the kind
proof (step 5) is owed.

- `AccessService.Authorize` (`pkg/data/dataserver/access.go`) answers by account
  id or login; the owner's username alone grants nothing until
  PlexSharing `status.ownerID` is known, since an app password is derived
  from the id.
- The ui's routes under `--auth-mode=plex` are `/auth/login` (a page with
  the button; POST starts plex.tv's PIN), `/auth/callback`, `/auth/logout`,
  `/account` and `/account/password/reset`. A reader on an admin's page
  is shown their account link, not a refusal.
  **Since 2026-12-16** the account page is one of Settings' pages,
  `/settings/account` and `/settings/account/password/reset` (owner: "Move
  the account page into a settings page that mirrors other existing
  settings pages in the UI"); `/account` is no page. An admin's is in the
  app's shell under Settings; a reader's stands alone
  (`docs/claude/ui.md`).
- The user editor's save and the sharing defaults' save now name the fields
  they hold (an update mask): a full replace would have reset
  `opdsGeneration` and brought a revoked app password back.
- OPDS (`ui/opds.go`): `/opds`, `/opds/authors`, `/opds/authors/{id}`,
  `/opds/books` (every book on disk, by title), `/opds/comics`,
  `/opds/comics/{id}`, `/opds/search?q=`, `/opds/search.xml`,
  `/opds/files/{file id}` and `/opds/pages/{file id}/{n}`.
  - **Not built:** the "recent" feeds. No item carries its import time to
    order by; `/opds/books` takes their place in the root.
  - `ListBooks` and `ListIssues` gained `has_file`; the authors and comics
    lists cannot filter on a file count (the store matches by equality), so
    they list every author and comic with its count of files on disk.
  - An issue's cover is its provider `cover_url`, else its comic's poster.
- The chart's `ui.opds.enabled` mounts the media claim at `/data` read-only
  and passes `--opds-root=/data`.
