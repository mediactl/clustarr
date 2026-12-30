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
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	subtitlev1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// MetadataProvider and SubtitleProvider. A provider's type is its name, a
// string: the set of them grows with each provider added.
var (
	_ = enum[catalogv1.ImageQuality, pb.ImageQuality](catalogv1.ImageQualityOptimized, catalogv1.ImageQualityOriginal)

	MetadataProviders = Kind[catalogv1.MetadataProvider, *catalogv1.MetadataProvider, *pb.MetadataProvider]{
		GVK: catalogv1.GroupVersion.WithKind("MetadataProvider"),
	}
	SubtitleProviders = Kind[subtitlev1.SubtitleProvider, *subtitlev1.SubtitleProvider, *pb.SubtitleProvider]{
		GVK: subtitlev1.GroupVersion.WithKind("SubtitleProvider"),
	}
)

// ImportList, ImportExclusion, BacklogSearch and LibraryScan.
var (
	_ = enum[catalogv1.SyncLevel, pb.SyncLevel](
		catalogv1.SyncLevelDisabled, catalogv1.SyncLevelLogOnly, catalogv1.SyncLevelKeepAndUnmonitor,
		catalogv1.SyncLevelRemoveAndKeep, catalogv1.SyncLevelRemoveAndDelete)
	_ = enum[catalogv1.TraktListType, pb.TraktListType](
		catalogv1.TraktListTypeWatchlist, catalogv1.TraktListTypeList, catalogv1.TraktListTypeCollection,
		catalogv1.TraktListTypePopular, catalogv1.TraktListTypeTrending)
	_ = enum[catalogv1.CustomListFormat, pb.CustomListFormat](catalogv1.CustomListFormatJSON, catalogv1.CustomListFormatRSS)
	_ = enum[catalogv1.PlexAccounts, pb.PlexAccounts](catalogv1.PlexAccountsOwn, catalogv1.PlexAccountsManaged)
	_ = enum[catalogv1.DeviceAuthState, pb.DeviceAuthState](
		catalogv1.DeviceAuthStateNone, catalogv1.DeviceAuthStatePending, catalogv1.DeviceAuthStateAuthorized, catalogv1.DeviceAuthStateExpired)
	_ = enum[catalogv1.ExclusionKind, pb.ExclusionKind](
		catalogv1.ExclusionKindMovie, catalogv1.ExclusionKindSeries, catalogv1.ExclusionKindArtist, catalogv1.ExclusionKindAlbum,
		catalogv1.ExclusionKindAuthor, catalogv1.ExclusionKindBook, catalogv1.ExclusionKindAudiobook, catalogv1.ExclusionKindComic)
	_ = enum[catalogv1.ScanMode, pb.ScanMode](catalogv1.ScanModeFull, catalogv1.ScanModeIncremental)
	_ = enum[catalogv1.ScanPhase, pb.ScanPhase](
		catalogv1.ScanPhasePending, catalogv1.ScanPhaseRunning, catalogv1.ScanPhaseCompleted, catalogv1.ScanPhaseFailed)
	_ = enum[catalogv1.ScanRename, pb.ScanRename](catalogv1.ScanRenameOff, catalogv1.ScanRenameDryRun, catalogv1.ScanRenameApply)

	ImportLists = Kind[catalogv1.ImportList, *catalogv1.ImportList, *pb.ImportList]{
		GVK: catalogv1.GroupVersion.WithKind("ImportList"),
	}
	ImportExclusions = Kind[catalogv1.ImportExclusion, *catalogv1.ImportExclusion, *pb.ImportExclusion]{
		GVK: catalogv1.GroupVersion.WithKind("ImportExclusion"),
	}
	BacklogSearches = Kind[catalogv1.BacklogSearch, *catalogv1.BacklogSearch, *pb.BacklogSearch]{
		GVK: catalogv1.GroupVersion.WithKind("BacklogSearch"),
	}
	LibraryScans = Kind[catalogv1.LibraryScan, *catalogv1.LibraryScan, *pb.LibraryScan]{
		GVK: catalogv1.GroupVersion.WithKind("LibraryScan"),
	}
)
