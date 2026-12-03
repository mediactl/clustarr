/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

// Package ui is the server-rendered web UI (§A3): templ for markup, htmx and
// SSE for live updates, never a status field manager and never a CRD of its
// own. Every user action either patches a spec field or creates a
// short-lived resource (a Search, a LibraryScan, ...), all of it in
// ui/actions and nothing of it anywhere else, so anything this service does,
// kubectl can do too.
package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/objindex"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/metadata/extended"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/trailers"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/mediakind"
	"github.com/mediactl/clustarr/ui/mirror"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/prom"
)

// DefaultBindAddress is what [Run] listens on when Options.BindAddress is
// empty.
const DefaultBindAddress = ":8080"

// DefaultMetricsBindAddress is `--metrics-bind-address`'s default, the
// port the installers name "metrics" on the ui's container.
const DefaultMetricsBindAddress = ":8081"

// AuthMode is how the ui authenticates a request (design amendment
// §A3.5). It is chosen explicitly: Options.Validate refuses an empty one,
// so a process started without `--auth-mode` serves nothing, and the
// chart's `ui.auth.mode` is what makes a Helm install choose. Anonymous is
// the only mode so far.
type AuthMode string

// AuthModeAnonymous serves every request without a login. The ui then
// exposes the whole library and every action to whoever reaches its
// Service, so it must sit behind whatever ingress authentication the
// cluster already runs and must never be exposed directly.
const AuthModeAnonymous AuthMode = "anonymous"

// authModes is every mode Validate admits, in the order the error lists
// them.
var authModes = []AuthMode{AuthModeAnonymous}

// authWarning is logged once, at startup, because it is the one thing an
// operator deploying this service must not miss: under the anonymous mode
// it has no login of its own (§A3.5) and must sit behind whatever ingress
// authentication the cluster already runs.
const authWarning = "ui authentication mode is anonymous: every request is served without a login; " +
	"it must sit behind ingress authentication and must never be exposed directly " +
	"(design amendment §A3.5, docs/superpowers/specs/2026-09-18-clustarr-design-amendment-1.md)"

// PlexOptions configures the Plex Custom Metadata Provider (design spec
// §D.1), ui/plex's own Options threaded through from cmd/ui.
type PlexOptions struct {
	// ExternalURL is the absolute base every thumb, art and Image[].url the
	// provider hands Plex is built on (`--external-url`, env
	// CLUSTARR_EXTERNAL_URL). Empty means the flag was never set: the
	// provider roots answer 503 (spec §D.1) rather than publish a relative
	// URL Plex could never fetch, and [NewServer] logs
	// [plexExternalURLWarning] once at startup so an operator sees this
	// before the first request does.
	ExternalURL string

	// PlexGUIDs answers items Plex knows with their plex:// GUIDs
	// (`--plex-guids`, plex.Options.PlexGUIDs).
	PlexGUIDs bool

	// PathMappings say where Plex mounts each directory of the media
	// volume clustarr mounts (`--plex-path-map`), so the extras route can
	// name an item's own trailer file to Plex (plex.Options.PathMappings).
	// None answers Plex's own extras alone.
	PathMappings []trailers.PathMapping

	// MusicProvider also serves the provider's music and audiobook roots,
	// /plex/music and /plex/audiobooks (`--plex-music-provider`,
	// plex.Options.MusicProvider; 2026-11-10 design §7.1). The catalogue
	// index the roots read through is then built with
	// projection.IndexOptions.Music, so the Artist, Album, Author and
	// Audiobook lookups exist. Off by default: PMS through 1.43.5.11079
	// refuses a custom provider declaring types 8, 9 or 10 (§7.6).
	MusicProvider bool
}

// plexExternalURLWarning is logged once, at startup, when the Plex provider
// is enabled without an external URL configured: every request to its
// roots will 503 until one is set (spec §D.1), and that is easy to miss in
// a sea of per-request logs.
const plexExternalURLWarning = "the Plex Custom Metadata Provider (--plex-provider) has no --external-url " +
	"configured: every request to /plex/movies and /plex/tv will answer 503 until $CLUSTARR_EXTERNAL_URL " +
	"or --external-url is set (design spec §D.1)"

const artSigningKeyWarning = "no $CLUSTARR_ART_SIGNING_KEY is configured: the photo URLs the Plex provider " +
	"hands Plex are signed with a per-process key, so every one Plex stored stops loading (403) when the ui " +
	"restarts, and differs between replicas"

// Options configures a [Server].
// MetadataSearch is Options.MetadataSearch's type.
type MetadataSearch func(ctx context.Context, req schema.MetadataRequest) (schema.MetadataResponse, error)

type Options struct {
	// BindAddress is the address the HTTP server listens on, e.g. ":8080".
	// [Run] defaults it to [DefaultBindAddress] when empty.
	BindAddress string

	// MetricsBindAddress is the address /metrics is served on, apart from
	// BindAddress (`--metrics-bind-address`, ":8081" from the command): the
	// request series of httpmetrics.go with the Go runtime's and the
	// process's. Empty serves none, which is what a test building Options
	// by hand gets.
	MetricsBindAddress string

	// PprofBindAddress is the address net/http/pprof is served on
	// (`--pprof-bind-address`, DefaultPprofBindAddress from the command).
	// Empty serves none, which is what a test building Options by hand gets.
	PprofBindAddress string

	// AuthMode is the authentication mode the operator chose (`--auth-mode`
	// on `ui` (cmd/ui), the chart's
	// `ui.auth.mode`). It has no default: [Validate] refuses an empty or
	// unknown mode, and [Run] validates before it binds, so the ui never
	// serves by omission. [NewServer] does not check it -- a test builds
	// Options by hand and gets a handler regardless -- which is why the
	// check sits on the production path and not on construction.
	AuthMode AuthMode

	// Reader is ui's one seam onto the cluster: an informer-backed
	// [client.Reader], normally built by [NewClusterReader]. It is
	// client.Reader and never client.Client or client.Writer on purpose --
	// CLAUDE.md: "The UI never writes status and owns no CRD" -- so the type
	// itself is the guard against ui ever reaching for Create, Update,
	// Patch or Delete.
	//
	// Reader is nil whenever `clustarr ui` could not reach a cluster (no
	// kubeconfig, no in-cluster config) or when a test builds Options
	// directly. That is legal and stays legal: every read of it checks for
	// nil first, so pages render with no rows and the library-scan detail
	// page answers 404.
	//
	// Server reads it directly for data that does not ride the shared
	// projection: the Downloads activity page's DownloadClients, the
	// RootFolders behind the Library page's rescan toolbar, the Settings
	// page's lists and the library-scan detail page. cmd/ui hands the same
	// reader to ui/projection, which backs Dashboard, Library, Unmatched
	// and ImportLists and their streams.
	Reader client.Reader

	// Artwork is the object store GET /art (ui/art.go's handleArt) serves
	// every artwork image from -- B1's events.ObjectStore bound to
	// events.BucketArtwork, connected in cmd/ui (ui never imports
	// pkg/k8s, ui/guard_test.go), and handed here as an interface so this
	// package still needs nothing from pkg/events/natsbus. It is the one
	// seam through which any catalog item's poster, fanart or other image
	// reaches a page: [projection.ArtURL] and ui/detail.go's backdropArt
	// build every image link as a URL into this route, never a provider's
	// own URL, so the browser's request always lands here (ADR-0011).
	//
	// A nil Artwork (no NATS endpoint reachable, or a test that only cares
	// about routing) is legal and stays legal: handleArt answers 404 for
	// every request, the same "missing dependency degrades, does not fail
	// the process" pattern a nil Reader already has for the library-scan
	// detail page.
	Artwork events.ObjectStore

	// LiveTV is the clustarr-livetv object store the Live TV pages read the
	// tuner's objects from (the direct-tuners and ui design §5.1): each
	// provider's playlist, its guide's channels, its guide index and the
	// processed channel logos (pkg/iptv/livetvstore), bound in cmd/ui like
	// Artwork and read through Info and Get alone. A nil LiveTV is legal:
	// the pages say what is not fetched yet and logos show as numbers.
	LiveTV events.ObjectStore

	// ArtCacheBytes bounds the digest-keyed byte cache /art serves from
	// (artwork design §B.8 as amended 2026-10-07); 0 disables it. cmd/ui's
	// --art-cache-bytes sets it, DefaultArtCacheBytes by default.
	ArtCacheBytes int64

	// MetadataSearch asks catalog's metadata gateway to search one kind
	// by title (Add New, 2026-09-29). cmd/ui binds it to
	// rpc.catalog.metadata.search; the ui never holds a bus requester, so
	// it can ask nothing but the requests cmd/ui binds here (this,
	// MetadataLookup and PlexExtras; ui/guard_test.go). nil renders the Add
	// page's search as unavailable.
	MetadataSearch MetadataSearch

	// MetadataLookup asks catalog's metadata gateway for one item by its
	// ids: Add New's audiobook author link (2026-11-10 design D11, §5.6),
	// an Audible author by ASIN whose name picks the Author the audiobook
	// is linked to. cmd/ui binds it to rpc.catalog.metadata.lookup exactly
	// as it binds MetadataSearch, so the ui still holds no requester
	// (ui/guard_test.go). nil links no author.
	MetadataLookup MetadataLookup

	// PlexExtended reads an item's people and similar titles from the
	// clustarr-metadata-extended bucket for the Plex provider (full-metadata
	// spec 2026-09-30 §4). cmd/ui builds it as a closure over the ui's
	// read-only bus connection, so ui never holds a KV handle it could write
	// through (ui/guard_test.go). nil serves no people.
	PlexExtended func(ctx context.Context, kind mediakind.Kind, uid string) (extended.Doc, bool, error)

	// PlexExtras asks catalog's metadata gateway for the extras Plex's
	// metadata service holds for a Plex id, which the gateway answers from
	// the clustarr-plex-extras bucket and fetches from Plex on a miss.
	// cmd/ui binds it to rpc.catalog.metadata.extras, so the ui
	// holds neither a requester nor a Plex token (ui/guard_test.go). nil
	// answers the Plex provider's extras route 503 for an item Plex knows.
	PlexExtras func(ctx context.Context, plexID string) ([]json.RawMessage, error)

	// PlexTrailer reads a Movie's or Series' own trailer record from the
	// clustarr-trailers bucket the trailers agent writes (pkg/trailers),
	// false when it has none. cmd/ui builds it as a closure over the
	// bucket's Get alone (ui/guard_test.go). nil answers no own trailer.
	PlexTrailer func(ctx context.Context, kind, uid string) (trailers.Entry, bool, error)

	// ArtSigningKey signs the /art/search URLs the ui hands out. Plex
	// stores the provider photo URLs it is given and loads them later, so
	// the key must outlive the process and be shared by every replica:
	// cmd/ui reads it from $CLUSTARR_ART_SIGNING_KEY, which the chart
	// fills from a Secret it creates once. Empty signs with a per-process
	// key, good until the ui restarts.
	ArtSigningKey []byte

	// Plex configures the Plex Custom Metadata Provider (design spec §D):
	// two read-only roots, /plex/movies and /plex/tv, over the same
	// catalog data every other page reads through Options.Reader. A nil
	// Plex means `--plex-provider` is off: ui/routes.go never registers
	// "/plex/" at all, so a request there answers 404 exactly like any
	// other unregistered path -- the same "absent means the feature does
	// not exist yet" shape Options.Actions and Options.Artwork already
	// have, one level up (a whole feature rather than one dependency).
	//
	// cmd/ui builds a non-nil *PlexOptions whenever `--plex-provider`
	// is on (the default), whatever `--external-url` holds -- an empty
	// ExternalURL is a legal, if unusable, value: the provider roots
	// answer 503 for it (spec §D.1) rather than the flag's absence
	// silently turning the whole feature off.
	Plex *PlexOptions

	// Actions is ui's one write seam, and deliberately a separate field from
	// Reader: Reader stays a client.Reader, so every read path is read-only
	// by type, and the only writes ui can make are the actions behind this
	// value -- §A3.2's search now, rescan and monitor, the Unmatched page's
	// manual assignment and the Settings page's spec patches (ui/actions'
	// package doc). An *actions.Actions exposes those methods and holds its
	// writer unexported, so nothing here can reach Create or Patch for
	// anything else; ui/guard_test.go bans those calls outside ui/actions and
	// bans every status write everywhere in ui/, ui/actions included.
	//
	// cmd/ui builds it (actions.New over a client.Client) whenever a
	// kubeconfig resolves.
	// A nil Actions is legal -- no cluster configured, or a test that only
	// reads -- and every method on it returns actions.ErrNoWriter.
	Actions *actions.Actions

	// Data is the manager's data service (ADR-0028): what a page moved off
	// Reader reads, as the typed messages of clustarr.v1. The owner's
	// ruling (2026-12-02) is that the ui ends with this and no client of
	// the cluster; the pages move one at a time (ui/data.go). A nil Data is
	// legal, as a nil Reader is: what is read of it is then not found.
	Data *dataclient.Client

	// Namespace is the namespace this process runs in (the --namespace
	// flag, from POD_NAMESPACE): the Settings page's forms create a
	// namespaced kind there unless the form names another. Empty renders
	// the namespace input blank.
	Namespace string

	// Dashboard reads the projection's per-state lists of downloads,
	// transcodes, subtitles and markers (projection.Projection.Dashboard),
	// which the dashboard and the Activity pages show. A nil Dashboard
	// renders every list empty.
	Dashboard func(context.Context) projection.Dashboard

	// Mirror is the projection's mirror of the data service
	// (projection.Projection.Mirror): what the Plex provider's index is
	// built from. A nil Mirror answers Plex from an empty index.
	Mirror *mirror.Mirror

	// Downloads reads the projection's grab rows
	// (projection.Projection.Downloads): what an entry's import page and
	// actions find their row among. A nil Downloads finds none.
	Downloads func(context.Context) []projection.DownloadRow

	// Metrics answers the dashboard charts' range queries against a
	// Prometheus-compatible API (--metrics-url). One without a URL
	// (prom.New("")) renders the charts' "not configured" card.
	Metrics prom.Querier

	// TransferProgress reads an entry's 1 Hz transfer telemetry from
	// clustarr-progress (download.<entry uid>), bound in cmd/ui to the
	// read-only bus under a short deadline; false when there is none. A nil
	// TransferProgress renders rows without telemetry.
	TransferProgress func(ctx context.Context, entryUID string) (schema.DownloadProgress, bool, error)

	// ImportDetail reads one of an entry's import records from
	// clustarr-imports (phase "inspect" or "execute"), bound in cmd/ui to
	// the read-only bus; false when there is none. A nil ImportDetail shows
	// no record.
	ImportDetail func(ctx context.Context, entryUID, phase string) (schema.ImportRecord, bool, error)

	// Library returns the current library projection for the Library page
	// (Task G3-3) and its SSE stream: production wiring backs this with the
	// shared ui/projection.Projection (ruling R4 -- one list round, no
	// separate cluster read of its own), tests inject a fixture directly. A
	// nil Library behaves as if it always returned no rows.
	Library func(context.Context) []projection.LibraryItem

	// SubscribeLibrary is a channel that receives the current library
	// projection immediately upon subscribing, and again whenever it
	// changes, plus a func that unsubscribes. A nil SubscribeLibrary --
	// every test in this package that sets only Library, and any `clustarr
	// ui` process too short-lived to have wired one -- defaults in
	// [NewServer] to a per-connection poll of Library.
	SubscribeLibrary func() (<-chan []projection.LibraryItem, func())

	// Unmatched returns the current unmatched-files projection for the
	// Unmatched page (Task G3-3, amendment §A3.4) and its SSE stream:
	// LibraryScan.status.unmatched flattened across every current scan. A
	// nil Unmatched behaves as if it always returned no rows.
	Unmatched func(context.Context) []projection.UnmatchedEntry

	// SubscribeUnmatched is SubscribeLibrary's Unmatched-page counterpart,
	// with the same nil-defaults-to-a-per-connection-poll fallback.
	SubscribeUnmatched func() (<-chan []projection.UnmatchedEntry, func())

	// ImportLists returns the current import-list projection for the Import
	// Lists page (Task G3-4, amendment §A3.4: "each list, its schedule, last
	// sync, item counts, and the Trakt device-code flow when authorization is
	// pending") and its SSE stream, mirroring Library and Unmatched. A nil
	// ImportLists behaves as if it always returned no rows.
	ImportLists func(context.Context) []projection.ImportListEntry

	// SubscribeImportLists is SubscribeLibrary's Import Lists page
	// counterpart, with the same nil-defaults-to-a-per-connection-poll
	// fallback.
	SubscribeImportLists func() (<-chan []projection.ImportListEntry, func())

	// WaitForSync reports whether Reader's cache has completed its initial
	// sync -- typically [NewClusterReader]'s own WaitForCacheSync. The
	// /readyz handler polls it: 503 while it returns false, 200 once it
	// returns true. A nil WaitForSync defaults to a function that always
	// returns true, matching a nil Reader: nothing to sync means nothing to
	// wait for, and a ui with no cluster configured must still become
	// Ready.
	WaitForSync func(context.Context) bool

	// Projected reports whether the shared projection has completed its
	// first round -- projection.Projection.Projected. /readyz answers 503
	// until it returns true as well as WaitForSync: a synced cache is not
	// yet a projection, and without this gate a fresh pod reported Ready
	// and served empty pages until the first round landed. A nil Projected
	// defaults to always true, like a nil WaitForSync.
	Projected func() bool

	// Logging configures the root logger [Run] builds and installs on the
	// context every request descends from. The zero value is a reasonable
	// default: JSON to stderr at info level.
	//
	// There is no Logger field, and [Server] has no logger of its own:
	// handlers log through logging.FromContext(r.Context()), which in
	// production is the logger Run put on the server's BaseContext and in
	// httptest is the discard logger. A test that wants the lines injects a
	// context, not a struct field.
	Logging logging.Options

	// Tracing configures the OpenTelemetry SDK. The zero value is a valid,
	// sampling TracerProvider that exports nowhere -- see
	// pkg/obs/tracing.Setup. ui has no controller-runtime manager of its
	// own, so [Run], not [NewServer], is what calls tracing.Setup.
	Tracing tracing.Options
}

// Validate is what [Run] checks before it binds, and what the installer guards'
// deploy-manifest test calls on the options every Deployment's argv
// produces. The one rule is the explicit authentication mode: an empty
// AuthMode is refused with the flag to set and the modes that exist, and
// so is a mode this build does not know. ui takes no --role, and reaching
// a cluster is always optional (Reader may be nil), so nothing else is
// checked.
func (o Options) Validate() error {
	if o.AuthMode == "" {
		return fmt.Errorf("ui: --auth-mode is not set: the ui serves nothing until an authentication "+
			"mode is chosen explicitly; the modes are %s, and anonymous serves every request without a "+
			"login, so it must sit behind ingress authentication (design amendment §A3.5)", authModeList())
	}
	if !slices.Contains(authModes, o.AuthMode) {
		return fmt.Errorf("ui: --auth-mode %q is not a mode this build knows; the modes are %s",
			string(o.AuthMode), authModeList())
	}
	return nil
}

// authModeList renders authModes for an error message.
func authModeList() string {
	names := make([]string, len(authModes))
	for i, m := range authModes {
		names[i] = string(m)
	}
	return strings.Join(names, ", ")
}

// Server is the ui service's whole surface: an HTTP handler and nothing
// else. It holds no client, no cache and no field manager of its own (its
// only writes are Options.Actions', made in ui/actions) -- the projection's
// functions (Options.Dashboard, Library, ...) are how it sees cluster
// state, and Options.WaitForSync is the only way /readyz does. They are
// deliberately just functions, not interfaces, so a test can supply
// cluster state, or its absence, without a cluster.
type Server struct {
	opts Options

	// plexIndex memoises the catalogue index the Plex provider reads
	// through, one per Server so every Handler() shares it.
	plexIndex *projection.IndexMemo

	// searchArt serves Add New's search posters (GET /art/search) with a
	// per-process signing key.
	searchArt *searchArt

	// addSearchTimeout bounds one Add New metadata search.
	addSearchTimeout time.Duration

	// artIndex is the read-only index of Options.Artwork's bucket /art
	// chooses from, kept by one watch (pkg/events/objindex); nil without
	// Artwork.
	artIndex *objindex.Index

	// artCache holds whole artwork objects by digest, ArtCacheBytes of them.
	artCache *artCache

	// artUnreadable is the overlays /art could not read and passes over.
	artUnreadable unreadableArt

	// artEvents turns artIndex's changes into SSE art events; nil without
	// Artwork.
	artEvents *artEvents

	// settingsForms are the settings kinds' forms as the data service
	// served them, by slug (servedForm).
	settingsForms sync.Map

	// liveTV reads Options.LiveTV's objects for the Live TV pages.
	liveTV *liveTVStore

	// now is the clock the Live TV pages read; time.Now outside tests.
	now func() time.Time
}

// DefaultArtCacheBytes is --art-cache-bytes' default: 64 MiB of artwork kept
// in memory by digest, inside the ui's 256 MiB limit (split spec §3.6 as
// amended 2026-10-07).
const DefaultArtCacheBytes = 64 << 20

// NewServer builds a Server from opts and logs [authWarning] through the
// logger ctx carries. Construction never fails and never touches the
// network; call [Server.Handler] to get something an http.Server (or
// httptest) can serve.
//
// ctx is not retained on the struct: CLAUDE.md's logging invariant is that
// the logger travels in the context, never on a struct, and the warning is
// the one line this service logs outside a request. Everything else logs
// through logging.FromContext(r.Context()). With Options.Artwork set, ctx
// also bounds the artwork index's watch, started here and stopped when ctx
// ends ([Run] cancels it on shutdown).
func NewServer(ctx context.Context, opts Options) *Server {
	ctx = logging.Subsystem(ctx, "ui")
	if opts.Library == nil {
		opts.Library = func(context.Context) []projection.LibraryItem { return nil }
	}
	if opts.SubscribeLibrary == nil {
		// Defaulted from the already-defaulted Library above.
		opts.SubscribeLibrary = defaultSubscribeLibrary(opts.Library)
	}
	if opts.Unmatched == nil {
		opts.Unmatched = func(context.Context) []projection.UnmatchedEntry { return nil }
	}
	if opts.SubscribeUnmatched == nil {
		opts.SubscribeUnmatched = defaultSubscribeUnmatched(opts.Unmatched)
	}
	if opts.ImportLists == nil {
		opts.ImportLists = func(context.Context) []projection.ImportListEntry { return nil }
	}
	if opts.SubscribeImportLists == nil {
		opts.SubscribeImportLists = defaultSubscribeImportLists(opts.ImportLists)
	}
	if opts.WaitForSync == nil {
		opts.WaitForSync = func(context.Context) bool { return true }
	}
	if opts.Projected == nil {
		opts.Projected = func() bool { return true }
	}
	logging.FromContext(ctx).Warn(authWarning)
	if opts.Plex != nil && opts.Plex.ExternalURL == "" {
		logging.FromContext(ctx).Warn(plexExternalURLWarning)
	}
	if opts.Plex != nil && len(opts.ArtSigningKey) == 0 {
		logging.FromContext(ctx).Warn(artSigningKeyWarning)
	}
	s := &Server{
		opts:             opts,
		plexIndex:        projection.NewIndexMemoOf(opts.Mirror, opts.Namespace, projection.IndexOptions{Music: opts.Plex != nil && opts.Plex.MusicProvider}),
		searchArt:        newSearchArt(opts.ArtSigningKey),
		addSearchTimeout: defaultAddSearchTimeout, artCache: newArtCache(opts.ArtCacheBytes),
		liveTV: newLiveTVStore(opts.LiveTV), now: time.Now,
	}
	if opts.Artwork != nil {
		// One read-only watch per process (artwork design §B.8 as amended
		// 2026-10-07): /art chooses from it, and the SSE art event follows
		// its changes.
		s.artIndex = objindex.New(opts.Artwork)
		s.artEvents = newArtEvents(s.artIndex)
		go s.artEvents.run(ctx)
		go func() { _ = s.artIndex.Run(ctx) }()
	}
	return s
}

// Handler returns the composed HTTP handler for every route this service
// exposes, behind the standard library's cross-origin protection: a
// state-changing request a browser marks cross-site (Sec-Fetch-Site, or an
// Origin that is not the Host) is refused with 403, so no other page can
// post the ui's actions -- a library delete with files is permanent.
// Same-origin requests and non-browser clients pass; GETs are untouched.
func (s *Server) Handler() http.Handler {
	return http.NewCrossOriginProtection().Handler(withShellState(s.routes()))
}
