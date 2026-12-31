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
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// This file is Task G3-4's Settings page (amendment §A3.4): "Root folders,
// quality profiles, indexers, download clients, providers and profiles,
// each rendered from the corresponding resources with an edit form that
// patches spec". Unlike every live page, Settings has "None" for live
// updates, so it asks the data service (ADR-0028) on every GET. Every write
// goes through
// Options.Actions' Settings-page methods and ui/routes.go's finishAction,
// exactly like the Library page's own actions.

// handleSettingsKind renders one Settings category's page (2026-11-28,
// the Liquid Glass redesign: the Settings page lists the categories, each
// opening its own page of cards and Add).
func (s *Server) handleSettingsKind(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if !views.SettingsKind(kind) {
		notFound(w, r)
		return
	}
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.SettingsCategory(kind, s.settingsLists(ctx)).Render(ctx, w); err != nil {
		logging.FromContext(ctx).Error("render settings category", "kind", kind, "err", err)
	}
}

// handleSettings renders the Settings page: every category, with what it
// holds.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	lists := s.settingsLists(ctx)
	if p, ok := principalOf(ctx); ok {
		lists.Account = p.Username
	}
	if s.opts.Data != nil {
		if plex, err := s.plexConfig(ctx); err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "read the Plex configuration for Settings", "err", err)
		} else {
			lists.Plex = &plex
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.Settings(lists).Render(ctx, w); err != nil {
		logging.FromContext(ctx).Error("render settings page", "err", err)
	}
}

// settingsLists are every settings kind's objects, each by name.
func (s *Server) settingsLists(ctx context.Context) views.SettingsLists {
	return views.SettingsLists{
		Namespace:         s.opts.Namespace,
		RootFolders:       s.rootFoldersOf(ctx, pb.RootFolderKind_ROOT_FOLDER_KIND_UNSPECIFIED),
		QualityProfiles:   s.qualityProfiles(ctx),
		Indexers:          s.listIndexers(ctx),
		IndexerProxies:    s.listIndexerProxies(ctx),
		DownloadClients:   s.listDownloadClients(ctx),
		MetadataProviders: s.listMetadataProviders(ctx),
		SubtitleProviders: s.listSubtitleProviders(ctx),
		SubtitleProfiles:  s.listSubtitleProfiles(ctx),
		TranscodeProfiles: s.listTranscodeProfiles(ctx),
		Models:            s.listModels(ctx),
	}
}

// configName is the name of the kind's one a route names by namespace and
// name: a namespaced kind's in the data service's namespace, a
// cluster-scoped one's under none ("" or "-"). Any other is none the ui
// can reach, so not found.
func (s *Server) configName(k actions.ConfigKind, namespace, name string) (string, error) {
	if namespace == clusterScopedNamespace {
		namespace = ""
	}
	want := ""
	if k.Namespaced {
		want = s.opts.Namespace
	}
	if namespace != want || name == "" {
		return "", fmt.Errorf("%w: no %s %s in %q", actions.ErrNotFound, k.Kind, name, namespace)
	}
	return name, nil
}

// setConfigEnabled switches the kind's one a route names on or off.
func (s *Server) setConfigEnabled(ctx context.Context, k actions.ConfigKind, namespace, name string, enabled bool) error {
	name, err := s.configName(k, namespace, name)
	if err != nil {
		return err
	}
	return s.opts.Actions.SetConfigEnabled(ctx, k, name, enabled)
}

// named is a message of a kind the data service names by id.
type named interface{ GetId() string }

// listAll reads every page of one of the data service's lists -- list
// asks for the page after token, listPage at a time -- by id; nil when the
// ui has no data service or the list fails (logged as what).
func listAll[T named, Resp interface{ GetNextPageToken() string }](
	ctx context.Context, s *Server, what string, list func(ctx context.Context, d *dataclient.Client, token string) (Resp, error), items func(Resp) []T,
) []T {
	if s.opts.Data == nil {
		return nil
	}
	var out []T
	token := ""
	for {
		resp, err := list(ctx, s.opts.Data, token)
		if err != nil {
			logging.FromContext(ctx).Error("list "+what, "err", err)
			return nil
		}
		out = append(out, items(resp)...)
		if token = resp.GetNextPageToken(); token == "" {
			slices.SortFunc(out, func(a, b T) int { return strings.Compare(a.GetId(), b.GetId()) })
			return out
		}
	}
}

func (s *Server) listIndexers(ctx context.Context) []*pb.Indexer {
	return listAll(ctx, s, "indexers", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListIndexersResponse, error) {
		return d.Indexers.ListIndexers(ctx, &pb.ListIndexersRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListIndexersResponse).GetIndexers)
}

func (s *Server) listIndexerProxies(ctx context.Context) []*pb.IndexerProxy {
	return listAll(ctx, s, "indexer proxies", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListIndexerProxiesResponse, error) {
		return d.IndexerProxies.ListIndexerProxies(ctx, &pb.ListIndexerProxiesRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListIndexerProxiesResponse).GetIndexerProxies)
}

func (s *Server) listIndexerDefinitions(ctx context.Context) []*pb.IndexerDefinition {
	return listAll(ctx, s, "indexer definitions", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListIndexerDefinitionsResponse, error) {
		return d.IndexerDefinitions.ListIndexerDefinitions(ctx, &pb.ListIndexerDefinitionsRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListIndexerDefinitionsResponse).GetIndexerDefinitions)
}

func (s *Server) listDownloadClients(ctx context.Context) []*pb.DownloadClient {
	return listAll(ctx, s, "download clients", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListDownloadClientsResponse, error) {
		return d.DownloadClients.ListDownloadClients(ctx, &pb.ListDownloadClientsRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListDownloadClientsResponse).GetDownloadClients)
}

func (s *Server) listMetadataProviders(ctx context.Context) []*pb.MetadataProvider {
	return listAll(ctx, s, "metadata providers", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListMetadataProvidersResponse, error) {
		return d.MetadataProviders.ListMetadataProviders(ctx, &pb.ListMetadataProvidersRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListMetadataProvidersResponse).GetMetadataProviders)
}

func (s *Server) listSubtitleProviders(ctx context.Context) []*pb.SubtitleProvider {
	return listAll(ctx, s, "subtitle providers", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListSubtitleProvidersResponse, error) {
		return d.SubtitleProviders.ListSubtitleProviders(ctx, &pb.ListSubtitleProvidersRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListSubtitleProvidersResponse).GetSubtitleProviders)
}

func (s *Server) listSubtitleProfiles(ctx context.Context) []*pb.SubtitleProfile {
	return listAll(ctx, s, "subtitle profiles", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListSubtitleProfilesResponse, error) {
		return d.SubtitleProfiles.ListSubtitleProfiles(ctx, &pb.ListSubtitleProfilesRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListSubtitleProfilesResponse).GetSubtitleProfiles)
}

func (s *Server) listTranscodeProfiles(ctx context.Context) []*pb.TranscodeProfile {
	return listAll(ctx, s, "transcode profiles", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListTranscodeProfilesResponse, error) {
		return d.TranscodeProfiles.ListTranscodeProfiles(ctx, &pb.ListTranscodeProfilesRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListTranscodeProfilesResponse).GetTranscodeProfiles)
}

func (s *Server) listModels(ctx context.Context) []*pb.Model {
	return listAll(ctx, s, "models", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListModelsResponse, error) {
		return d.Models.ListModels(ctx, &pb.ListModelsRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListModelsResponse).GetModels)
}

func (s *Server) listDelayProfiles(ctx context.Context) []*pb.DelayProfile {
	return listAll(ctx, s, "delay profiles", func(ctx context.Context, d *dataclient.Client, token string) (*pb.ListDelayProfilesResponse, error) {
		return d.DelayProfiles.ListDelayProfiles(ctx, &pb.ListDelayProfilesRequest{PageSize: listPage, PageToken: token})
	}, (*pb.ListDelayProfilesResponse).GetDelayProfiles)
}

// handleSetRootFolderScanSchedule is the RootFolder edit form's action: POST
// /settings/rootfolders/{namespace}/{name} with a "scanSchedule" field.
func (s *Server) handleSetRootFolderScanSchedule(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	err := s.opts.Actions.SetRootFolderScanSchedule(r.Context(), r.PathValue("name"), r.FormValue("scanSchedule"))
	s.finishAction(w, r, err)
}

// handleSetQualityProfileUpgradeAllowed is the QualityProfile edit form's
// action: POST /settings/qualityprofiles/{name} with an "upgradeAllowed"
// field. QualityProfile is cluster-scoped, so the path carries no namespace.
func (s *Server) handleSetQualityProfileUpgradeAllowed(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	err := s.opts.Actions.SetQualityProfileUpgradeAllowed(r.Context(),
		r.PathValue("name"), r.FormValue("upgradeAllowed") == "true")
	s.finishAction(w, r, err)
}

// handleSetIndexerSettings is the Indexer edit form's action: POST
// /settings/indexers/{namespace}/{name} with "enabled" and "priority"
// fields.
func (s *Server) handleSetIndexerSettings(w http.ResponseWriter, r *http.Request) {
	enabled, priority, err := parseEnabledPriorityForm(r)
	if err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	err = s.opts.Actions.SetIndexerSettings(r.Context(), r.PathValue("name"), enabled, priority)
	s.finishAction(w, r, err)
}

// handleSetDownloadClientSettings is the DownloadClient edit form's action:
// POST /settings/downloadclients/{namespace}/{name} with "enabled" and
// "priority" fields.
func (s *Server) handleSetDownloadClientSettings(w http.ResponseWriter, r *http.Request) {
	enabled, priority, err := parseEnabledPriorityForm(r)
	if err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	err = s.opts.Actions.SetDownloadClientSettings(r.Context(), r.PathValue("name"), enabled, priority)
	s.finishAction(w, r, err)
}

// handleSetMetadataProviderSettings is the MetadataProvider edit form's
// action: POST /settings/metadataproviders/{namespace}/{name} with
// "enabled" and "priority" fields.
func (s *Server) handleSetMetadataProviderSettings(w http.ResponseWriter, r *http.Request) {
	enabled, priority, err := parseEnabledPriorityForm(r)
	if err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	err = s.opts.Actions.SetMetadataProviderSettings(r.Context(), r.PathValue("name"), enabled, priority)
	s.finishAction(w, r, err)
}

// handleSetSubtitleProviderSettings is the SubtitleProvider edit form's
// action: POST /settings/subtitleproviders/{namespace}/{name} with
// "enabled" and "priority" fields.
func (s *Server) handleSetSubtitleProviderSettings(w http.ResponseWriter, r *http.Request) {
	enabled, priority, err := parseEnabledPriorityForm(r)
	if err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	err = s.opts.Actions.SetSubtitleProviderSettings(r.Context(), r.PathValue("name"), enabled, priority)
	s.finishAction(w, r, err)
}

// handleSetSubtitleProfileDefault is the SubtitleProfile edit form's action:
// POST /settings/subtitleprofiles/{name} with a "default" field.
// SubtitleProfile is cluster-scoped, so the path carries no namespace.
func (s *Server) handleSetSubtitleProfileDefault(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	err := s.opts.Actions.SetSubtitleProfileDefault(r.Context(),
		r.PathValue("name"), r.FormValue("default") == "true")
	s.finishAction(w, r, err)
}

// handleSetTranscodeProfilePriority is the TranscodeProfile edit form's
// action: POST /settings/transcodeprofiles/{name} with a "priority" field.
// TranscodeProfile is cluster-scoped, so the path carries no namespace.
func (s *Server) handleSetTranscodeProfilePriority(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	priority, err := strconv.ParseInt(r.FormValue("priority"), 10, 32)
	if err != nil {
		http.Error(w, "invalid priority", http.StatusBadRequest)
		return
	}
	err = s.opts.Actions.SetTranscodeProfilePriority(r.Context(), r.PathValue("name"), int32(priority))
	s.finishAction(w, r, err)
}

// parseEnabledPriorityForm parses the shared "enabled"/"priority" form body
// (ui/views/settings.templ's enabledPriorityForm) that Indexer,
// DownloadClient, MetadataProvider and SubtitleProvider's edit forms all
// submit, so the four handlers above share one parse instead of repeating
// it.
func parseEnabledPriorityForm(r *http.Request) (enabled bool, priority int32, err error) {
	if err := r.ParseForm(); err != nil {
		return false, 0, err
	}
	p, err := strconv.ParseInt(r.FormValue("priority"), 10, 32)
	if err != nil {
		return false, 0, err
	}
	return r.FormValue("enabled") == "true", int32(p), nil
}

// handleSetImportListEnabled is a list card's Enabled switch (2026-11-28,
// the Liquid Glass redesign): spec.enabled through the settings forms' one
// patch, as the Live TV providers' switch.
func (s *Server) handleSetImportListEnabled(w http.ResponseWriter, r *http.Request) {
	var enabled bool
	switch v := r.FormValue("enabled"); v {
	case "true", "false":
		enabled = v == "true"
	default:
		s.finishActionWith(w, r, fmt.Errorf("%w: enabled %q is neither true nor false", actions.ErrInvalid, v), "")
		return
	}
	k, _ := actions.ConfigKindBySlug("importlists")
	err := s.setConfigEnabled(r.Context(), k, r.PathValue("namespace"), r.PathValue("name"), enabled)
	done := "Disabled"
	if enabled {
		done = "Enabled"
	}
	s.finishActionWith(w, r, err, done)
}
