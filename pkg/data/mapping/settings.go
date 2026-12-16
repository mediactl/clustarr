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

package mapping

import (
	"encoding/json"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The enums the settings kinds share, registered for the mapping by name.
var (
	_ = enum[metav1.ConditionStatus, pb.ConditionStatus](metav1.ConditionTrue, metav1.ConditionFalse, metav1.ConditionUnknown)
	_ = enumTable(seriesTypes)
	_ = enumTable(minimumAvailabilities)
	_ = enum[catalogv1.MonitorNewItemsMode, pb.MonitorNewItems](
		catalogv1.MonitorNewItemsAll, catalogv1.MonitorNewItemsNone, catalogv1.MonitorNewItemsNew)
)

// RootFolder.
var (
	_ = enum[catalogv1.RootFolderKind, pb.RootFolderKind](
		catalogv1.RootFolderKindMovie, catalogv1.RootFolderKindSeries, catalogv1.RootFolderKindMusic,
		catalogv1.RootFolderKindBook, catalogv1.RootFolderKindAudiobook, catalogv1.RootFolderKindComic)
	_ = enum[catalogv1.NamingDialect, pb.NamingDialect](
		catalogv1.NamingDialectJellyfin, catalogv1.NamingDialectPlex, catalogv1.NamingDialectEmby, catalogv1.NamingDialectKodi)
	_ = enum[catalogv1.ColonReplacement, pb.ColonReplacement](
		catalogv1.ColonReplacementDelete, catalogv1.ColonReplacementDash, catalogv1.ColonReplacementSpaceDash,
		catalogv1.ColonReplacementSpaceDashSpace, catalogv1.ColonReplacementSmart)
	_ = enum[catalogv1.MultiEpisodeStyle, pb.MultiEpisodeStyle](
		catalogv1.MultiEpisodeStyleExtend, catalogv1.MultiEpisodeStyleDuplicate, catalogv1.MultiEpisodeStyleRepeat,
		catalogv1.MultiEpisodeStyleScene, catalogv1.MultiEpisodeStyleRange, catalogv1.MultiEpisodeStylePrefixedRange)

	RootFolders = Kind[catalogv1.RootFolder, *catalogv1.RootFolder, *pb.RootFolder]{GVK: catalogv1.GroupVersion.WithKind("RootFolder")}
)

// RootFolderKindName is the kind a list of root folders filters by.
func RootFolderKindName(v pb.RootFolderKind) string { return EnumName[catalogv1.RootFolderKind](v) }

// PlexCollection and PlexHubLayout.
var (
	_ = enum[catalogv1.PlexItemType, pb.PlexItemType](
		catalogv1.PlexItemMovie, catalogv1.PlexItemShow, catalogv1.PlexItemSeason, catalogv1.PlexItemEpisode)
	_ = enum[catalogv1.PlexMatch, pb.PlexMatch](catalogv1.PlexMatchAll, catalogv1.PlexMatchAny)
	_ = enum[catalogv1.PlexOperator, pb.PlexOperator](
		catalogv1.PlexOpIs, catalogv1.PlexOpIsNot, catalogv1.PlexOpContains, catalogv1.PlexOpDoesNotContain,
		catalogv1.PlexOpBeginsWith, catalogv1.PlexOpEndsWith, catalogv1.PlexOpGreaterThan, catalogv1.PlexOpLessThan,
		catalogv1.PlexOpBefore, catalogv1.PlexOpAfter, catalogv1.PlexOpIsTrue, catalogv1.PlexOpIsFalse)
	_ = enum[catalogv1.PlexCollectionMode, pb.PlexCollectionMode](
		catalogv1.PlexModeDefault, catalogv1.PlexModeHideCollection, catalogv1.PlexModeHideItems, catalogv1.PlexModeShowCollectionAndItems)
	_ = enum[catalogv1.PlexCollectionOrder, pb.PlexCollectionOrder](catalogv1.PlexOrderReleaseDate, catalogv1.PlexOrderAlphabetical)
	_ = enum[catalogv1.PlexHubKind, pb.PlexHubKind](catalogv1.PlexHubBuiltin, catalogv1.PlexHubCollection)

	PlexCollections = Kind[catalogv1.PlexCollection, *catalogv1.PlexCollection, *pb.PlexCollection]{
		GVK: catalogv1.GroupVersion.WithKind("PlexCollection"),
	}
	PlexHubLayouts = Kind[catalogv1.PlexHubLayout, *catalogv1.PlexHubLayout, *pb.PlexHubLayout]{
		GVK: catalogv1.GroupVersion.WithKind("PlexHubLayout"), Computed: []string{"state.reset_requested"},
		Read: func(l *catalogv1.PlexHubLayout, p *pb.PlexHubLayout) {
			if p.State == nil {
				p.State = &pb.PlexHubLayoutState{}
			}
			p.State.ResetRequested = l.Annotations[catalogv1.AnnotationPlexHubsReset]
		},
	}
	// The Plex users, invites and sharing (the 2026-12-02 plex users
	// design): every field by name. A PlexUser's and a PlexSharing's status
	// is the manager's; a PlexInvite has none.
	PlexUsers = Kind[catalogv1.PlexUser, *catalogv1.PlexUser, *pb.PlexUser]{
		GVK: catalogv1.GroupVersion.WithKind("PlexUser"),
	}
	PlexInvites = Kind[catalogv1.PlexInvite, *catalogv1.PlexInvite, *pb.PlexInvite]{
		GVK: catalogv1.GroupVersion.WithKind("PlexInvite"),
	}
	PlexSharings = Kind[catalogv1.PlexSharing, *catalogv1.PlexSharing, *pb.PlexSharing]{
		GVK: catalogv1.GroupVersion.WithKind("PlexSharing"),
	}
	// The Plex server's settings and libraries (ADR-0032): every field by
	// name; the status of each is the manager's, from cluster-plex's answer.
	PlexServers = Kind[catalogv1.PlexServer, *catalogv1.PlexServer, *pb.PlexServer]{
		GVK: catalogv1.GroupVersion.WithKind("PlexServer"),
	}
	PlexLibraries = Kind[catalogv1.PlexLibrary, *catalogv1.PlexLibrary, *pb.PlexLibrary]{
		GVK: catalogv1.GroupVersion.WithKind("PlexLibrary"),
	}
)

// HubsResetAt is a reset's request as its annotation carries it: when it
// was asked.
func HubsResetAt(at time.Time) string { return at.UTC().Format(time.RFC3339) }

// HubsResetPatch is the merge patch that asks for a Plex library's rows to
// be put back as Plex ships them: the annotation cluster-plex acts on, and
// the layout's own list cleared so it does not put back what the reset
// undoes.
func HubsResetPatch(at time.Time) ([]byte, error) {
	return json.Marshal(map[string]any{
		"metadata": map[string]any{"annotations": map[string]any{catalogv1.AnnotationPlexHubsReset: HubsResetAt(at)}},
		"spec":     map[string]any{"hubs": nil},
	})
}
