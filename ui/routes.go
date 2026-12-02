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

package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/paging"
	"github.com/mediactl/clustarr/ui/plex"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// routes builds the route table. It is a method so handlers can close over
// s.opts without package-level state.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.Handle("GET /static/", http.StripPrefix("/static/", staticHandler()))
	mux.HandleFunc("GET /manifest.webmanifest", handleManifest)
	mux.HandleFunc("GET /sw.js", s.handleWorker)
	mux.HandleFunc("GET /offline", handleOffline)
	mux.HandleFunc("GET /launch/{file}", handleLaunchImage)
	mux.HandleFunc("GET /art/{kind}/{uid}/{type}", s.handleArt)
	mux.Handle("GET /art/search", s.searchArt)
	mux.HandleFunc("GET /dashboard", s.handleDashboard)
	mux.HandleFunc("GET /dashboard/summary", s.handleDashboardSummary)
	mux.HandleFunc("GET /dashboard/charts", s.handleDashboardCharts)
	// The Activity group (owner, 2026-11-10): Downloads, Transcodes,
	// Subtitles and Markers, each a tabbed card a poller refreshes. The
	// pages it replaced send old links to it.
	mux.HandleFunc("GET /activity", s.handleActivityIndex)
	mux.HandleFunc("GET /activity/{section}", s.handleActivity)
	mux.HandleFunc("GET /activity/{section}/list", s.handleActivityList)
	mux.HandleFunc("GET /pipeline", redirectTo("/activity"))
	mux.HandleFunc("GET /downloads", redirectTo("/activity/downloads"))
	mux.HandleFunc("GET /downloads/{namespace}/{kind}/{owner}/{entry}/import", s.handleDownloadImport)
	mux.HandleFunc("POST /downloads/{namespace}/{kind}/{owner}/{entry}/{action}", s.handleDownloadAction)
	mux.HandleFunc("GET /library", s.handleLibraryIndex)
	mux.HandleFunc("GET /library/{tab}", s.handleLibrary)
	// Plex collections (docs/superpowers/specs/2026-11-10-plex-collections-design.md).
	mux.HandleFunc("GET /library/collections", s.handleCollections)
	mux.HandleFunc("GET /library/collections/list", s.handleCollectionsList)
	mux.HandleFunc("GET /library/collections/new", s.handleCollectionNew)
	mux.HandleFunc("GET /library/collections/bulk/edit", s.handleCollectionsBulkEdit)
	mux.HandleFunc("POST /library/collections/bulk", s.handleCollectionsBulk)
	mux.HandleFunc("GET /library/collections/{namespace}/{name}/edit", s.handleCollectionEdit)
	mux.HandleFunc("POST /library/collections/editor", s.handleCollectionEditor)
	mux.HandleFunc("GET /library/collections/members", s.handleCollectionMembers)
	mux.HandleFunc("POST /library/collections", s.handleCollectionCreate)
	mux.HandleFunc("POST /library/collections/{namespace}/{name}", s.handleCollectionUpdate)
	mux.HandleFunc("POST /library/collections/{namespace}/{name}/delete", s.handleCollectionDelete)
	// Plex hub layouts (docs/superpowers/specs/2026-11-16-plex-hub-layouts-design.md).
	mux.HandleFunc("GET /library/hubs", s.handleHubs)
	mux.HandleFunc("GET /library/hubs/{namespace}/{name}/section", s.handleHubSection)
	mux.HandleFunc("GET /library/hubs/{namespace}/{name}/hub", s.handleHubSheet)
	mux.HandleFunc("POST /library/hubs/{namespace}/{name}/edit", s.handleHubEdit)
	mux.HandleFunc("POST /library/hubs/{namespace}/{name}/reset", s.handleHubReset)
	mux.HandleFunc("GET /library/find", s.handleFind)
	mux.HandleFunc("GET /library/{tab}/find", s.handleLibraryFind)
	mux.HandleFunc("GET /library/{tab}/filter", s.handleLibraryFilter)
	mux.HandleFunc("GET /library/{tab}/filter/row", s.handleLibraryFilterRow)
	mux.HandleFunc("POST /library/{tab}/cards", s.handleLibraryCards)
	mux.HandleFunc("POST /library/{tab}/bulk", s.handleLibraryBulk)
	mux.HandleFunc("GET /library/{tab}/add", s.handleAddPage)
	mux.HandleFunc("GET /library/{tab}/add/search", s.handleAddSearch)
	mux.HandleFunc("POST /library/{tab}/add", s.handleAddCreate)
	mux.HandleFunc("GET /events/library/{tab}", s.handleLibraryEvents)
	// The SSE art event for a page with no stream of its own (artwork
	// design §B.8 as amended 2026-10-07): the item page's cover and
	// backdrop.
	mux.HandleFunc("GET /events/art", s.handleArtEvents)
	mux.HandleFunc("GET /library/{namespace}/{kind}/{name}", s.handleLibraryItem)
	mux.HandleFunc("GET /library/{namespace}/series/{name}/seasons/{n}", s.handleSeason)
	mux.HandleFunc("POST /library/{namespace}/series/{name}/seasons/{n}/monitor", s.handleSetSeasonMonitored)
	mux.HandleFunc("POST /library/{namespace}/series/{name}/seasons/{n}/search", s.handleSeasonSearch)
	mux.HandleFunc("POST /library/{namespace}/series/{name}/seasons/{n}/search/interactive", s.handleSeasonInteractiveSearch)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/monitor", s.handleSetMonitored)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/edit", s.handleEditItem)
	mux.HandleFunc("GET /library/{namespace}/{kind}/{name}/edit/fields", s.handleEditFields)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/imageset", s.handleImageSet)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/imageset/policy", s.handleImageSetPolicy)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/search", s.handleSearchNow)
	mux.HandleFunc("GET /library/{namespace}/episode/{name}/details", s.handleEpisodeDetails)
	mux.HandleFunc("POST /library/{namespace}/episode/{name}/search/interactive", s.handleInteractiveSearch)
	mux.HandleFunc("GET /library/{namespace}/book/{name}/details", s.handleBookDetails)
	mux.HandleFunc("POST /library/{namespace}/book/{name}/search/interactive", s.handleBookInteractiveSearch)
	mux.HandleFunc("POST /library/{namespace}/movie/{name}/search/interactive", s.handleMovieInteractiveSearch)
	s.libraryKindRoutes(mux)
	mux.HandleFunc("GET /searches/{namespace}/{name}", s.handleSearchPanel)
	mux.HandleFunc("POST /searches/{namespace}/{name}/grab", s.handleGrabRelease)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/refresh", s.handleRefreshMetadata)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/rename", s.handleRenameItem)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/unblock", s.handleUnblockRelease)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/delete", s.handleRequestDelete)
	mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/delete/cancel", s.handleCancelDelete)
	mux.HandleFunc("POST /library/rescan", s.handleRescan)
	mux.HandleFunc("GET /unmatched", s.handleUnmatched)
	mux.HandleFunc("GET /events/unmatched", s.handleUnmatchedEvents)
	mux.HandleFunc("POST /unmatched/assign", s.handleManualAssign)
	mux.HandleFunc("GET /library-scans/{namespace}/{name}", s.handleLibraryScanDetail)
	mux.HandleFunc("GET /import-lists", s.handleImportLists)
	mux.HandleFunc("GET /events/import-lists", s.handleImportListsEvents)
	mux.HandleFunc("POST /import-lists/{namespace}/{name}/enabled", s.handleSetImportListEnabled)
	mux.HandleFunc("GET /settings", s.handleSettings)
	mux.HandleFunc("GET /settings/{kind}", s.handleSettingsKind)
	mux.HandleFunc("GET /settings/indexer-definition", s.handleSettingsDefinition)
	// Select, then one Edit's bulk sheets (style guide §4.5.3).
	mux.HandleFunc("GET /settings/bulk/{kind}/edit", s.handleSettingsBulkEdit)
	mux.HandleFunc("POST /settings/bulk/{kind}", s.handleSettingsBulk)
	mux.HandleFunc("GET /settings/new/{kind}", s.handleSettingsNew)
	mux.HandleFunc("POST /settings/new/{kind}", s.handleSettingsCreate)
	mux.HandleFunc("GET /settings/edit/{kind}/{namespace}/{name}", s.handleSettingsEdit)
	mux.HandleFunc("POST /settings/edit/{kind}/{namespace}/{name}", s.handleSettingsUpdate)
	mux.HandleFunc("POST /settings/delete/{kind}/{namespace}/{name}", s.handleSettingsDelete)
	mux.HandleFunc("POST /settings/rootfolders/{namespace}/{name}", s.handleSetRootFolderScanSchedule)
	mux.HandleFunc("POST /settings/qualityprofiles/{name}", s.handleSetQualityProfileUpgradeAllowed)
	mux.HandleFunc("POST /settings/indexers/{namespace}/{name}", s.handleSetIndexerSettings)
	mux.HandleFunc("POST /settings/downloadclients/{namespace}/{name}", s.handleSetDownloadClientSettings)
	mux.HandleFunc("POST /settings/metadataproviders/{namespace}/{name}", s.handleSetMetadataProviderSettings)
	mux.HandleFunc("POST /settings/subtitleproviders/{namespace}/{name}", s.handleSetSubtitleProviderSettings)
	mux.HandleFunc("POST /settings/subtitleprofiles/{name}", s.handleSetSubtitleProfileDefault)
	mux.HandleFunc("POST /settings/transcodeprofiles/{name}", s.handleSetTranscodeProfilePriority)
	mux.HandleFunc("GET /livetv", s.handleLiveTVIndex)
	mux.HandleFunc("GET /livetv/sources", s.handleLiveTVSources)
	mux.HandleFunc("GET /livetv/sources/tables", s.handleLiveTVSourcesTables)
	mux.HandleFunc("POST /livetv/providers/{namespace}/{name}/refresh", s.handleRefreshLiveTV)
	mux.HandleFunc("POST /livetv/providers/{namespace}/{name}/enabled", s.handleSetProviderEnabled)
	mux.HandleFunc("GET /livetv/channels", s.handleLiveTVChannels)
	mux.HandleFunc("GET /livetv/channels/table", s.handleLiveTVChannelsTable)
	mux.HandleFunc("GET /livetv/channels/playlist", s.handlePlaylistPane)
	mux.HandleFunc("POST /livetv/channels/add", s.handleAddChannel)
	mux.HandleFunc("POST /livetv/channels/bulk", s.handleChannelsBulk)
	mux.HandleFunc("GET /livetv/channels/bulk/edit", s.handleChannelsBulkEdit)
	mux.HandleFunc("POST /livetv/channels/{namespace}/{name}", s.handleEditChannel)
	mux.HandleFunc("POST /livetv/channels/{namespace}/{name}/delete", s.handleDeleteChannel)
	mux.HandleFunc("GET /livetv/channels/{namespace}/{name}/edit", s.handleChannelSheet)
	mux.HandleFunc("GET /livetv/channels/{namespace}/{name}/epg", s.handleChannelEPG)
	mux.HandleFunc("GET /livetv/channels/{namespace}/{name}/plex", s.handleChannelPlex)
	mux.HandleFunc("GET /livetv/channels/{namespace}/{name}/category", s.handleChannelCategory)
	mux.HandleFunc("GET /livetv/guide", s.handleLiveTVGuide)
	mux.HandleFunc("GET /livetv/guide/tile", s.handleLiveTVGuideTile)
	mux.HandleFunc("GET /livetv/guide/programme", s.handleLiveTVProgramme)
	mux.HandleFunc("GET /livetv/logo/{namespace}/{name}/{hash}", s.handleLiveTVLogo)
	mux.HandleFunc("GET /{$}", s.handleIndex)

	if s.opts.Plex != nil {
		mux.Handle("/plex/", plex.Handler(plex.Options{
			ExternalURL: s.opts.Plex.ExternalURL,
			PlexGUIDs:   s.opts.Plex.PlexGUIDs,
			// The music and audiobook roots, whose index NewServer builds
			// under the same flag (2026-11-10 design §7.1).
			MusicProvider: s.opts.Plex.MusicProvider,
			Index:         s.plexIndex.Get,
			Extras:        s.opts.PlexExtras,
			Trailer:       s.opts.PlexTrailer,
			PathMappings:  s.opts.Plex.PathMappings,
			Extended:      s.opts.PlexExtended,
			// Provider-hosted images (person photos, season posters,
			// episode stills) are their own public URLs: PMS fetches a URL
			// it keeps through images.plex.tv and refuses a private one
			// (plexPhotoURL).
			PhotoURL:       plexPhotoURL(s.searchArt),
			ArtContentType: s.artContentType,
			// The compact rendition /art serves at ?size=compact, for the
			// pairing list (plex.CompactPostersPath).
			Compact: s.compactArt,
		}))
	}

	// Routes registered from their own files (addRoutes), the styled 404
	// for everything else, and gzip around it all.
	for _, hook := range routeHooks {
		hook(s, mux)
	}
	mux.HandleFunc("/", notFound)
	// Every request is counted by the route it matched (httpmetrics.go);
	// compress hands the mux the request it was given, so the pattern the
	// mux leaves on it is read out here.
	return requestMetrics(mux, compress(mux))
}

// handleHealthz answers the liveness probe, unconditionally. It must not
// depend on the cluster, NATS, or anything else that could be down while the
// process itself is fine -- a probe that fails for the wrong reason causes
// Kubernetes to restart a healthy process. /readyz is where a dependency
// belongs; this one never gates on Options.Reader or anything else.
func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// handleReadyz answers the readiness probe. Ruling R2:
// config/manager/ui.yaml used to point both probes at /healthz with a
// comment that ui "has no external dependency yet" -- Options.Reader makes
// that untrue, so a probe that stopped meaning anything would report a UI
// whose caches never finish their initial List as Ready forever, serving
// empty pages indefinitely with no signal anything is wrong.
//
// It answers 503 while Options.WaitForSync reports the cache has not
// finished syncing or Options.Projected reports no projection round has
// completed, and 200 once both have. A nil Options (no cluster
// configured at all) defaults WaitForSync to a function that always returns
// true -- see [NewServer] -- so this never blocks a cluster-less `clustarr
// ui` from becoming Ready.
func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if !s.opts.WaitForSync(r.Context()) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("cluster reader is not synced yet"))
		return
	}
	if !s.opts.Projected() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("the first projection round has not completed yet"))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// handleIndex sends "/" to the Dashboard (2026-10-22), the home page: what
// is running, waiting, failed and skipped, and the metrics' charts.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/dashboard", http.StatusFound)
}

// downloadClients is every DownloadClient through Options.Reader, sorted
// by name. A nil Reader or a List error is "nothing to show", never a 500.
func (s *Server) downloadClients(ctx context.Context) []downloadv1.DownloadClient {
	if s.opts.Reader == nil {
		return nil
	}
	var clientList downloadv1.DownloadClientList
	if err := s.opts.Reader.List(ctx, &clientList); err != nil {
		logging.FromContext(ctx).Error("list download clients", "err", err)
	}
	clients := clientList.Items
	sort.Slice(clients, func(i, j int) bool { return clients[i].Name < clients[j].Name })
	return clients
}

// findDownload is the grab row the path names: namespace, owner kind,
// owner and entry id.
func (s *Server) findDownload(ctx context.Context, r *http.Request) (projection.DownloadRow, bool) {
	if s.opts.Reader == nil {
		return projection.DownloadRow{}, false
	}
	rows, err := projection.ListDownloadRows(ctx, s.opts.Reader)
	if err != nil {
		logging.FromContext(ctx).Error("list grab rows", "err", err)
		return projection.DownloadRow{}, false
	}
	ns, kind, owner, entry := r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("owner"), r.PathValue("entry")
	for _, row := range rows {
		if row.Owner.Namespace == ns && string(row.OwnerKind) == kind && row.Owner.Name == owner && row.Entry.ID == entry {
			return row, true
		}
	}
	return projection.DownloadRow{}, false
}

// handleDownloadImport renders an entry's import records
// (Options.ImportDetail): what the inspect found and what the execute
// placed.
func (s *Server) handleDownloadImport(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findDownload(r.Context(), r)
	if !ok {
		notFound(w, r)
		return
	}
	var inspect, execute *schema.ImportRecord
	if s.opts.ImportDetail != nil {
		if rec, ok, err := s.opts.ImportDetail(r.Context(), row.Entry.UID, schema.ImportSubInspect); err == nil && ok {
			inspect = &rec
		}
		if rec, ok, err := s.opts.ImportDetail(r.Context(), row.Entry.UID, schema.ImportSubExecute); err == nil && ok {
			execute = &rec
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.DownloadImport(row, inspect, execute).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render download import page", "err", err)
	}
}

// handleDownloadAction is an entry's action (ADR-0019 §6.10): POST
// /downloads/{namespace}/{kind}/{owner}/{entry}/{action}, each a patch of
// one download.clustarr.io annotation on the owner through
// Options.Actions:
//
//   - pause: paused=true|false toggles the entry in the standing paused
//     list, kept against the owner's current value and resourceVersion;
//   - priority: priority=high|normal|low, likewise;
//   - resume: releases a health hold;
//   - remove: data and blocklist ride along when true;
//   - retry-import: imports again, to target=<kind>/<name> when set, with
//     override when true.
func (s *Server) handleDownloadAction(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	ns, kind, owner, entry := r.PathValue("namespace"), commonv1.MediaKind(r.PathValue("kind")), r.PathValue("owner"), r.PathValue("entry")
	var (
		err  error
		done string
	)
	switch r.PathValue("action") {
	case "pause":
		paused := r.FormValue("paused") != "false"
		var cur actions.Standing
		cur, err = s.standing(ctx, ns, kind, owner, catalogv1.AnnotationDownloadPaused)
		if err == nil {
			err = s.opts.Actions.PauseDownload(ctx, ns, kind, owner, entry, paused, cur)
		}
		done = "Paused"
		if !paused {
			done = "Unpaused"
		}
	case "priority":
		var cur actions.Standing
		cur, err = s.standing(ctx, ns, kind, owner, catalogv1.AnnotationDownloadPriority)
		if err == nil {
			err = s.opts.Actions.SetDownloadPriority(ctx, ns, kind, owner, entry, r.FormValue("priority"), cur)
		}
		done = "Priority set"
	case "resume":
		// A paused row's one Resume: the person's pause cleared, and a
		// health hold released (the command re-issued with its override).
		var cur actions.Standing
		cur, err = s.standing(ctx, ns, kind, owner, catalogv1.AnnotationDownloadPaused)
		if err == nil {
			err = s.opts.Actions.PauseDownload(ctx, ns, kind, owner, entry, false, cur)
		}
		if err == nil {
			err = s.opts.Actions.ResumeDownload(ctx, ns, kind, owner, entry)
		}
		done = "Resumed"
	case "remove":
		err = s.opts.Actions.RemoveDownload(ctx, ns, kind, owner, entry,
			r.FormValue("data") == "true", r.FormValue("blocklist") == "true")
		done = "Removal queued"
	case "retry-import":
		var target *actions.ImportTarget
		if t := r.FormValue("target"); t != "" {
			k, n, ok := strings.Cut(t, "/")
			if !ok {
				s.finishAction(w, r, fmt.Errorf("%w: target wants <kind>/<name>", actions.ErrInvalid))
				return
			}
			target = &actions.ImportTarget{Kind: commonv1.MediaKind(strings.ToLower(k)), Name: n}
		}
		err = s.opts.Actions.RetryImport(ctx, ns, kind, owner, entry, target, r.FormValue("override") == "true")
		done = "Import queued"
	default:
		notFound(w, r)
		return
	}
	s.finishActionWith(w, r, err, done)
}

// handleUnblockRelease lifts a release's block for an item (or every item
// with global=true): POST /library/{namespace}/{kind}/{name}/unblock with
// release=<infoHash> or <indexer>/<guid>.
func (s *Server) handleUnblockRelease(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	err := s.opts.Actions.UnblockRelease(r.Context(), r.PathValue("namespace"), commonv1.MediaKind(r.PathValue("kind")),
		r.PathValue("name"), r.FormValue("release"), r.FormValue("global") == "true")
	s.finishActionWith(w, r, err, "Unblock queued")
}

// standing reads a standing download annotation off the owner through the
// cache, with the owner's resourceVersion, so a toggle keeps every other
// entry and conflicts rather than overwrite a change it did not see.
func (s *Server) standing(ctx context.Context, ns string, kind commonv1.MediaKind, owner, key string) (actions.Standing, error) {
	if s.opts.Reader == nil {
		return actions.Standing{}, actions.ErrNoWriter
	}
	obj, ok := ownerObject(kind)
	if !ok {
		return actions.Standing{}, fmt.Errorf("%w: a %s holds no grabs", actions.ErrInvalid, kind)
	}
	if err := s.opts.Reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: owner}, obj); err != nil {
		return actions.Standing{}, err
	}
	return actions.Standing{Value: obj.GetAnnotations()[key], ResourceVersion: obj.GetResourceVersion()}, nil
}

// ownerObject is an empty object of a grab owner kind.
func ownerObject(kind commonv1.MediaKind) (client.Object, bool) {
	switch kind {
	case commonv1.MediaKindMovie:
		return &catalogv1.Movie{}, true
	case commonv1.MediaKindSeries:
		return &catalogv1.Series{}, true
	case commonv1.MediaKindAlbum:
		return &catalogv1.Album{}, true
	case commonv1.MediaKindBook:
		return &catalogv1.Book{}, true
	case commonv1.MediaKindAudiobook:
		return &catalogv1.Audiobook{}, true
	case commonv1.MediaKindComic:
		return &catalogv1.Comic{}, true
	}
	return nil, false
}

// handleLibraryIndex sends /library to its first tab: the library is one
// tab per media type (spec 2026-09-23-library-page-design), and a bare
// /library has no grid of its own.
// handleLibraryIndex renders the Library root (2026-11-28, the Liquid Glass
// redesign): every library with its count, Plex's collections and hubs, and
// the library's health -- the phone's and the tablet's way into them.
func (s *Server) handleLibraryIndex(w http.ResponseWriter, r *http.Request) {
	counts := map[projection.Tab]int{}
	if s.opts.Library != nil {
		for _, it := range s.opts.Library(r.Context()) {
			counts[it.Tab]++
		}
	}
	unmatched := 0
	if s.opts.Unmatched != nil {
		unmatched = len(s.opts.Unmatched(r.Context()))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.LibraryRoot(views.LibraryRootRows(counts, unmatched)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the library root", "err", err)
	}
}

// listRootFolders lists every RootFolder through Options.Reader, sorted by
// name for a stable render -- downloadClients' own pattern for config-like
// data that does not need to ride the shared projection's live stream.
func (s *Server) listRootFolders(ctx context.Context) []catalogv1.RootFolder {
	if s.opts.Reader == nil {
		return nil
	}

	var list catalogv1.RootFolderList
	if err := s.opts.Reader.List(ctx, &list); err != nil {
		logging.FromContext(ctx).Error("list root folders", "err", err)
		return nil
	}
	rootFolders := list.Items
	sort.Slice(rootFolders, func(i, j int) bool { return rootFolders[i].Name < rootFolders[j].Name })
	return rootFolders
}

// kindPage is the page handler of a kind with a page of its own, registered
// on its literal route (ui/routes_library_kinds.go: an artist's, an
// album's, an author's, a book's, a comic's, an issue's, an audiobook's;
// 2026-11-10 design §9), which wins over the shared {kind} route under
// ServeMux's precedence; an episode's is handleEpisodePage. handleLibraryItem
// delegates to it too, so the shared route reaches the same page however it
// is called. A movie and a series are the shared route's own.
func (s *Server) kindPage(kind commonv1.MediaKind) (http.HandlerFunc, bool) {
	switch kind {
	case commonv1.MediaKindEpisode:
		return s.handleEpisodePage, true
	case commonv1.MediaKindArtist:
		return s.handleArtistPage, true
	case commonv1.MediaKindAlbum:
		return s.handleAlbumPage, true
	case commonv1.MediaKindAuthor:
		return s.handleAuthorXPage, true
	case commonv1.MediaKindBook:
		return s.handleBookXPage, true
	case commonv1.MediaKindComic:
		return s.handleComicPage, true
	case commonv1.MediaKindIssue:
		return s.handleIssuePage, true
	case commonv1.MediaKindAudiobook:
		return s.handleAudiobookPage, true
	}
	return nil, false
}

// handleLibraryItem renders one catalog item's detail view (§A3.4's "detail
// modal", Task G3-3). It looks the item up in the current library
// projection rather than reading the cluster directly a second time, so the
// detail view and the grid it was reached from always agree -- and so this
// handler needs no per-kind Get, which ui/projection's describeLibraryItem
// already solves once for the whole package. A kind with a page of its own
// (kindPage) is sent to it: the cards link to /library/{ns}/{kind}/{name},
// the shape the pages' literal routes serve.
func (s *Server) handleLibraryItem(w http.ResponseWriter, r *http.Request) {
	if page, ok := s.kindPage(commonv1.MediaKind(r.PathValue("kind"))); ok {
		page(w, r)
		return
	}
	item, ok := findLibraryItem(s.opts.Library(r.Context()),
		r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	if !ok {
		// An item Add New just created is in the cluster before the
		// library view's next rebuild: say so and reload, not 404.
		if s.justAdded(r.Context(), r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name")) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if err := views.AddPending(r.PathValue("name")).Render(r.Context(), w); err != nil {
				logging.FromContext(r.Context()).Error("render add pending page", "err", err)
			}
			return
		}
		notFound(w, r)
		return
	}
	preloadable(w)
	if item.Kind == commonv1.MediaKindSeries {
		s.renderSeriesPage(w, r, item)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.LibraryDetail(s.itemDetail(r.Context(), item)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render library detail page", "err", err)
	}
}

// findLibraryItem finds the item in items matching namespace, kind and name
// -- kind compared as a plain string against LibraryItem.Kind, since the URL
// path value is untyped input and any string a caller sends is a legal
// (if non-matching) MediaKind to compare against.
func findLibraryItem(items []projection.LibraryItem, namespace, kind, name string) (projection.LibraryItem, bool) {
	for _, item := range items {
		if item.Ref.Namespace == namespace && string(item.Kind) == kind && item.Ref.Name == name {
			return item, true
		}
	}
	return projection.LibraryItem{}, false
}

// handleSetMonitored is the "monitor"/"unmonitor" action (§A3.2) reached
// from the Library detail page's own form: POST
// /library/{namespace}/{kind}/{name}/monitor with a "monitored" field of
// "true" or "false". It calls Options.Actions.SetMonitored -- and nothing
// else in ui/ ever calls actions.Writer's Create or Patch, per ui/guard_test.go
// -- and renders any failure visibly through finishAction, including
// actions.ErrNoWriter from a ui process with no cluster configured (a nil
// Options.Actions), rather than silently doing nothing.
func (s *Server) handleSetMonitored(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	monitored := r.FormValue("monitored") == "true"

	kind := commonv1.MediaKind(r.PathValue("kind"))
	patched, err := s.setMonitored(r.Context(), r.PathValue("namespace"), kind, r.PathValue("name"), monitored)
	if cardAction(r) {
		s.finishActionWith(w, r, err, monitoredTitle(monitored))
		return
	}
	// A row's toggle on a series', an artist's, an author's or a comic's
	// page swaps the row, not the page: each child kind's row as its page
	// draws it (2026-11-10 design §9.6). An Audiobook has no row anywhere
	// -- an author's page lists its books, a book's its editions and files
	// -- so its toggle, the audiobook page's own bookmark, takes the
	// redirect below as a movie's does.
	if isHTMX(r) {
		ns, name := r.PathValue("namespace"), r.PathValue("name")
		switch kind {
		case commonv1.MediaKindEpisode:
			s.replyEpisodeRow(w, r, ns, name, patched, err)
			return
		case commonv1.MediaKindBook:
			s.replyBookRow(w, r, ns, name, patched, err)
			return
		case commonv1.MediaKindAlbum:
			s.replyAlbumRow(w, r, ns, name, patched, err)
			return
		case commonv1.MediaKindIssue:
			s.replyIssueRow(w, r, ns, name, patched, err)
			return
		}
	}
	s.finishAction(w, r, err)
}

// setMonitored is the monitor toggle every page and the bulk editor share:
// a Series switched from unmonitored to monitored monitors every season but
// the specials as well (owner, 2026-10-27; actions.MonitorSeries); anything
// else, a series already monitored included, is spec.monitored alone.
func (s *Server) setMonitored(ctx context.Context, ns string, kind commonv1.MediaKind, name string, monitored bool) (client.Object, error) {
	if ser := s.unmonitoredSeries(ctx, ns, kind, name, monitored); ser != nil {
		patched, err := s.opts.Actions.MonitorSeries(ctx, ser)
		if err != nil {
			return nil, err
		}
		return patched, nil
	}
	return s.opts.Actions.SetMonitored(ctx, ns, kind, name, monitored)
}

// unmonitoredSeries is the Series ns/name as read when kind is a series a
// person is switching to monitored and it is unmonitored now, else nil.
func (s *Server) unmonitoredSeries(ctx context.Context, ns string, kind commonv1.MediaKind, name string, monitored bool) *catalogv1.Series {
	if kind != commonv1.MediaKindSeries || !monitored || s.opts.Reader == nil {
		return nil
	}
	var ser catalogv1.Series
	if err := s.opts.Reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &ser); err != nil {
		return nil
	}
	if ser.Spec.Monitored == nil || *ser.Spec.Monitored {
		return nil
	}
	return &ser
}

// handleEditItem is the item page's Edit dialog (views.editDialog, Radarr's
// Edit Movie): POST /library/{namespace}/{kind}/{name}/edit with
// "qualityProfile", "monitored" ("true" when the switch is on, after the
// form's "false"), a series' "seriesType" or a movie's
// "minimumAvailability", and the non-video kinds' own fields when the
// dialog's kind block was loaded (editRequest, ui/editfields.go). It
// calls Options.Actions.EditItem and finishes as every toolbar form does,
// back on the page.
func (s *Server) handleEditItem(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	kind := commonv1.MediaKind(r.PathValue("kind"))
	req, err := editRequest(r, kind)
	if err != nil {
		s.finishAction(w, r, err)
		return
	}
	if ser := s.unmonitoredSeries(r.Context(), r.PathValue("namespace"), kind, r.PathValue("name"), *req.Monitored); ser != nil {
		req.Seasons, req.ResourceVersion = actions.AllSeasonsMonitored(ser), ser.ResourceVersion
	}
	if kind == commonv1.MediaKindSeries && req.SeriesType != "" {
		// A series is anime by the root folder it is stored under (anime
		// library design, 2026-11-25, §1): the dialog cannot make one
		// anime, nor an anime something else. Move does both, with the
		// root folder.
		item, found := findLibraryItem(s.opts.Library(r.Context()), r.PathValue("namespace"), string(kind), r.PathValue("name"))
		anime := string(catalogv1.SeriesTypeAnime)
		switch {
		case !found:
		case item.Tab == projection.TabAnime:
			req.SeriesType = ""
		case req.SeriesType == anime && item.SeriesType != anime:
			s.finishAction(w, r, fmt.Errorf("%w: a series becomes anime by moving it to the Anime library", actions.ErrInvalid))
			return
		}
	}
	_, err = s.opts.Actions.EditItem(r.Context(), r.PathValue("namespace"), kind, r.PathValue("name"), req)
	s.finishAction(w, r, err)
}

// handleRequestDelete is the Delete dialog (docs/superpowers/specs/
// 2026-09-30-library-delete-design.md): POST
// /library/{namespace}/{kind}/{name}/delete with "files" and "exclude"
// ("true" when ticked), calling Options.Actions.RequestDelete; import
// carries it out. The outcome is finishAction's.
func (s *Server) handleRequestDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	_, err := s.opts.Actions.RequestDelete(r.Context(), r.PathValue("namespace"),
		commonv1.MediaKind(r.PathValue("kind")), r.PathValue("name"),
		r.FormValue("files") == "true", r.FormValue("exclude") == "true")
	s.finishAction(w, r, err)
}

// handleCancelDelete withdraws a pending or refused delete: POST
// /library/{namespace}/{kind}/{name}/delete/cancel, calling
// Options.Actions.CancelDelete; the outcome is finishAction's.
func (s *Server) handleCancelDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	_, err := s.opts.Actions.CancelDelete(r.Context(), r.PathValue("namespace"),
		commonv1.MediaKind(r.PathValue("kind")), r.PathValue("name"))
	s.finishAction(w, r, err)
}

// handleRefreshMetadata is the "refresh metadata" action (design
// 2026-09-23-library-page-design, "Metadata refresh"): POST
// /library/{namespace}/{kind}/{name}/refresh, calling
// Options.Actions.RefreshMetadata, which writes the refresh annotation
// catalog's refresher consumes; the outcome is finishAction's.
func (s *Server) handleRefreshMetadata(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ns, kind, name := r.PathValue("namespace"), commonv1.MediaKind(r.PathValue("kind")), r.PathValue("name")
	_, err := s.opts.Actions.RefreshMetadata(r.Context(), ns, kind, name)
	// Radarr's "Refresh & Scan" (design 2026-09-24): scan=true also
	// rescans the item's own folder under its RootFolder, when it has one
	// on disk; an item with no folder yet gets the refresh alone.
	if err == nil && r.FormValue("scan") == "true" {
		if root, sub, ok := s.itemFolder(r.Context(), ns, kind, name); ok {
			_, err = s.opts.Actions.RescanPath(r.Context(), ns, root, sub)
		}
	}
	s.finishActionWith(w, r, err, "Refresh queued")
}

// handleSearchNow is the "search now" action (§A3.2): POST
// /library/{namespace}/{kind}/{name}/search, calling Options.Actions.SearchNow.
func (s *Server) handleSearchNow(w http.ResponseWriter, r *http.Request) {
	_, err := s.opts.Actions.SearchNow(r.Context(),
		r.PathValue("namespace"), commonv1.MediaKind(r.PathValue("kind")), r.PathValue("name"))
	s.finishActionWith(w, r, err, "Search queued")
}

// handleRenameItem is the per-item "Rename" action (design
// 2026-09-24-probe-driven-naming §5): POST
// /library/{namespace}/{kind}/{name}/rename with a "rename" field of
// "dryRun" or "apply". It resolves the item's own folder exactly as
// "Refresh & Scan" does (itemFolder) and calls Options.Actions.RenameFiles
// restricted to it -- an item with no folder on disk yet, or a "rename"
// field naming neither mode, is ErrInvalid, so nothing is created.
func (s *Server) handleRenameItem(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	mode := r.FormValue("rename")
	if mode != "dryRun" && mode != "apply" {
		s.finishAction(w, r, fmt.Errorf("%w: rename needs \"rename\"=dryRun or apply, got %q", actions.ErrInvalid, mode))
		return
	}
	ns, kind, name := r.PathValue("namespace"), commonv1.MediaKind(r.PathValue("kind")), r.PathValue("name")
	root, sub, ok := s.itemFolder(r.Context(), ns, kind, name)
	if !ok {
		s.finishAction(w, r, fmt.Errorf("%w: %s %s/%s has no folder on disk yet", actions.ErrInvalid, kind, ns, name))
		return
	}
	_, err := s.opts.Actions.RenameFiles(r.Context(), ns, root, sub, mode == "dryRun")
	s.finishAction(w, r, err)
}

// handleRescan is the "rescan" action (§A3.2): POST /library/rescan. The
// Library page's single "Rescan" (2026-09-24) posts the "tab" it shows, and
// the action fans out to every RootFolder of that tab's kinds
// (projection.RootFolderKinds), one LibraryScan each through
// Options.Actions.Rescan -- rescan stays RootFolder-scoped, the page just
// asks for all of its folders at once. A form naming one "rootFolder" (with
// its "namespace") still rescans that folder alone, which is what kubectl's
// equivalent does. A tab with no RootFolder is refused as ErrInvalid so
// the reader sees why nothing happened.
func (s *Server) handleRescan(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	if name := r.FormValue("rootFolder"); name != "" {
		_, err := s.opts.Actions.Rescan(r.Context(), r.FormValue("namespace"), name)
		s.finishActionWith(w, r, err, "Scan requested")
		return
	}
	tab, ok := projection.ParseTab(r.FormValue("tab"))
	if !ok {
		s.finishAction(w, r, fmt.Errorf("%w: unknown library %q", actions.ErrInvalid, r.FormValue("tab")))
		return
	}
	folders := rootFoldersFor(s.listRootFolders(r.Context()), tab)
	if len(folders) == 0 {
		s.finishAction(w, r, fmt.Errorf("%w: no root folder holds %s yet", actions.ErrInvalid, tab))
		return
	}
	for _, rf := range folders {
		if _, err := s.opts.Actions.Rescan(r.Context(), rf.Namespace, rf.Name); err != nil {
			s.finishAction(w, r, fmt.Errorf("rescan %s: %w", rf.Name, err))
			return
		}
	}
	s.finishActionWith(w, r, nil, "Scan requested")
}

// rootFoldersFor keeps the RootFolders whose kind belongs to tab
// (projection.RootFolderKinds), in their existing order.
func rootFoldersFor(folders []catalogv1.RootFolder, tab projection.Tab) []catalogv1.RootFolder {
	out := make([]catalogv1.RootFolder, 0, len(folders))
	for i := range folders {
		if projection.RootFolderOnTab(&folders[i], tab) {
			out = append(out, folders[i])
		}
	}
	return out
}

// finishAction is the tail of a write action whose page shows what it
// changed (an edit, a rename, a delete, a bulk action): finish with
// redraw, so an htmx form aimed at #action-status has its page redrawn in
// place, or is sent to its return, and a plain form is redirected there.
// A failure is said where it can be seen (finish).
func (s *Server) finishAction(w http.ResponseWriter, r *http.Request, err error) {
	s.finish(w, r, err, "Done", true)
}

// cardAction is whether r is an action posted with #action-status as its
// target: a library card's (views.cardActions), an action bar's form, a
// row's.
func cardAction(r *http.Request) bool {
	return isHTMX(r) && r.Header.Get("HX-Target") == "action-status"
}

// finishActionWith is the tail of a write action that changes nothing the
// page shows at once, or whose page updates itself (a search, a refresh,
// a toggle that swaps its own row): the done toast, no redraw.
func (s *Server) finishActionWith(w http.ResponseWriter, r *http.Request, err error, done string) {
	s.finish(w, r, err, done, false)
}

// actionErrorCode maps an ui/actions error to the stable machine-readable
// code views.ActionError renders on data-action-error (ruling R8) and to the
// HTTP status finishAction answers with.
func actionErrorCode(err error) (code string, status int) {
	switch {
	case errors.Is(err, actions.ErrNoWriter):
		return "no-writer", http.StatusServiceUnavailable
	case errors.Is(err, actions.ErrInvalid), apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		// The apiserver's own rejection (a CEL rule, a required field) reads
		// as invalid too: the settings forms show its message.
		return "invalid", http.StatusBadRequest
	case apierrors.IsNotFound(err):
		return "not-found", http.StatusNotFound
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		return "conflict", http.StatusConflict
	case apierrors.IsForbidden(err):
		return "forbidden", http.StatusForbidden
	default:
		return "failed", http.StatusInternalServerError
	}
}

// handleUnmatched renders the Unmatched page (amendment §A3.4, Task G3-3)
// from the current unmatched-files projection returned by Options.Unmatched.
// Read-only in this task: no action handler here reaches
// Options.Actions -- the manual-assign action's mechanism is being defined
// by G2-4 in import, and G3-4 adds it once that lands.
func (s *Server) handleUnmatched(w http.ResponseWriter, r *http.Request) {
	entries := s.opts.Unmatched(r.Context())
	p := paging.Parse(r.URL.Query()).Page(len(entries))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.Unmatched(p, paging.Window(entries, p)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render unmatched page", "err", err)
	}
}

// handleManualAssign is the Unmatched page's "assign" action (Task G3-4,
// mechanism from G2-4: app/import/worker/rescan/doc.go, "Manual
// assignment"): POST /unmatched/assign with "namespace", "rootFolder",
// "subpath", "kind", "name" and "key" fields, one submitted by each row's
// own form (views.manualAssignForm). It calls Options.Actions.ManualAssign
// -- and nowhere else in ui/ calls actions.Writer's Create or Patch, per
// ui/guard_test.go.
//
// On failure -- actions.ErrNoWriter (Options.Actions unset: a ui process
// with no cluster configured), actions.ErrInvalid (a
// malformed target), or the apiserver's own error -- it renders through
// finishAction exactly like the Library page's own actions, so the failure
// is visible rather than silent. On success it does NOT use finishAction's
// generic "return" redirect: it sends the user to the newly created
// LibraryScan's own detail page (handleLibraryScanDetail) instead, per this
// task's own instruction ("point the user at the resulting LibraryScan so
// they can see whether the worker accepted it") -- the worker's verdict
// lands on that scan's own status, which this handler never touches; it
// only reads back the name and namespace the apiserver returned from the
// create.
func (s *Server) handleManualAssign(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	target := actions.ManualAssignTarget{
		Kind: commonv1.MediaKind(r.FormValue("kind")),
		Name: r.FormValue("name"),
		Key:  r.FormValue("key"),
	}
	scan, err := s.opts.Actions.ManualAssign(r.Context(),
		r.FormValue("namespace"), r.FormValue("rootFolder"), r.FormValue("subpath"), target)
	if err != nil {
		s.finishAction(w, r, err)
		return
	}
	seeOther(w, r, libraryScanDetailPath(scan.Namespace, scan.Name))
}

// libraryScanDetailPath builds a LibraryScan's detail page path, matching
// "GET /library-scans/{namespace}/{name}" below.
func libraryScanDetailPath(namespace, name string) string {
	return fmt.Sprintf("/library-scans/%s/%s", namespace, name)
}

// handleLibraryScanDetail renders one LibraryScan's status (Task G3-4): a
// single Get through Options.Reader, exactly the same read-only seam every
// other page uses -- this is where a manual assignment's outcome (accepted,
// or refused with a reason) becomes visible, per this task's own
// instruction, and it is a read: the UI never writes status, and reading
// one object's status here is no different from the Library and Downloads
// pages already rendering status fields they never write.
//
// A nil Reader answers 404 as if the scan does not exist, mirroring
// handleLibraryItem's own "nothing to show without a cluster" behaviour --
// there being no cluster and the scan being genuinely absent look the same
// to a caller with no other way to tell them apart.
func (s *Server) handleLibraryScanDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.opts.Reader == nil {
		notFound(w, r)
		return
	}

	var scan catalogv1.LibraryScan
	key := client.ObjectKey{Namespace: r.PathValue("namespace"), Name: r.PathValue("name")}
	if err := s.opts.Reader.Get(ctx, key, &scan); err != nil {
		if apierrors.IsNotFound(err) {
			notFound(w, r)
			return
		}
		logging.FromContext(ctx).Error("get library scan", "err", err)
		http.Error(w, "failed to load library scan", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.LibraryScanDetail(scan).Render(ctx, w); err != nil {
		logging.FromContext(ctx).Error("render library scan detail page", "err", err)
	}
}

// monitoredTitle is a monitor toggle's done line.
func monitoredTitle(monitored bool) string {
	if monitored {
		return "Monitored"
	}
	return "Unmonitored"
}

// preloadable marks a page htmx's preload extension may fetch before it is
// asked for (2026-10-21: layout.templ enables it on <body>; a library card's
// link carries preload="mouseover", so a hover fetches the page the click
// will open). The sidebar's rows no longer use it: ui/static/navcache.js
// fetches their pages and answers the click from that fetch (2026-12-02). The browser answers that
// click from its cache only when the response allows it, so the page is
// cacheable for a few seconds, private to the reader, and varied on
// HX-Request, since the same URL answers htmx a fragment and a navigation
// the whole page. The reader can see a page a few seconds stale -- a card
// hovered, its Monitor pressed, then opened -- which the item's own page
// corrects at its next load; a reload revalidates.
func preloadable(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, max-age=10")
	w.Header().Add("Vary", "HX-Request")
	// The shell is rendered from two cookies (the sidebar's state): a page
	// preloaded before a toggle must not be reused after it.
	w.Header().Add("Vary", "Cookie")
}
