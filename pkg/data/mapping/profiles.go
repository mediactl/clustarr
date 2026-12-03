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
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	subtitlev1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	transcodev1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var _ = enum[commonv1.MediaKind, pb.MediaKind](
	commonv1.MediaKindMovie, commonv1.MediaKindSeries, commonv1.MediaKindEpisode, commonv1.MediaKindArtist, commonv1.MediaKindAlbum,
	commonv1.MediaKindAuthor, commonv1.MediaKindBook, commonv1.MediaKindAudiobook, commonv1.MediaKindComic, commonv1.MediaKindIssue)

// QualityProfile and DelayProfile.
var (
	_ = enum[catalogv1.ProfileMediaKind, pb.ProfileMediaKind](
		catalogv1.ProfileMediaKindVideo, catalogv1.ProfileMediaKindMusic, catalogv1.ProfileMediaKindBook,
		catalogv1.ProfileMediaKindAudiobook, catalogv1.ProfileMediaKindComic)
	_ = enum[catalogv1.ProperPolicy, pb.ProperPolicy](
		catalogv1.ProperPolicyPreferAndUpgrade, catalogv1.ProperPolicyDoNotUpgrade, catalogv1.ProperPolicyDoNotPrefer)
	_ = enum[catalogv1.SizeTable, pb.SizeTable](
		catalogv1.SizeTableMovie, catalogv1.SizeTableSeries, catalogv1.SizeTableAnime, catalogv1.SizeTableNone)
	_ = enum[catalogv1.PreferredProtocol, pb.PreferredProtocol](
		catalogv1.PreferredProtocolUsenet, catalogv1.PreferredProtocolTorrent, catalogv1.PreferredProtocolAny)
	_ = enum[catalogv1.DelayPreferredProtocol, pb.DelayProtocol](
		catalogv1.DelayPreferredProtocolUsenet, catalogv1.DelayPreferredProtocolTorrent)

	// A quality profile's seed hash is the seeder's own mark of what it
	// last wrote.
	QualityProfiles = Kind[catalogv1.QualityProfile, *catalogv1.QualityProfile, *pb.QualityProfile]{
		GVK: catalogv1.GroupVersion.WithKind("QualityProfile"), Unexposed: []string{"spec.seedHash"},
	}
	DelayProfiles = Kind[catalogv1.DelayProfile, *catalogv1.DelayProfile, *pb.DelayProfile]{
		GVK: catalogv1.GroupVersion.WithKind("DelayProfile"),
	}
)

// TranscodeProfile.
var (
	_ = enum[transcodev1.Container, pb.TranscodeContainer](transcodev1.ContainerMKV, transcodev1.ContainerMP4)
	_ = enum[transcodev1.Hardware, pb.Hardware](
		transcodev1.HardwareCPU, transcodev1.HardwareNVIDIA, transcodev1.HardwareIntel, transcodev1.HardwareAuto, transcodev1.HardwareGPU)

	// A pod's resource claims are no setting of a transcode.
	TranscodeProfiles = Kind[transcodev1.TranscodeProfile, *transcodev1.TranscodeProfile, *pb.TranscodeProfile]{
		GVK: transcodev1.GroupVersion.WithKind("TranscodeProfile"), Unexposed: []string{"spec.resources.claims"},
	}
)

// SubtitleProfile.
var (
	_ = enum[subtitlev1.HIPolicy, pb.HearingImpaired](subtitlev1.HIPolicyRequired, subtitlev1.HIPolicyPrefer, subtitlev1.HIPolicyExcluded)
	_ = enum[subtitlev1.HIExtension, pb.HearingImpairedExtension](
		subtitlev1.HIExtensionSDH, subtitlev1.HIExtensionHI, subtitlev1.HIExtensionCC)
	_ = enum[subtitlev1.SubtitleMod, pb.SubtitleMod](
		subtitlev1.SubtitleModRemoveHI, subtitlev1.SubtitleModRemoveTags, subtitlev1.SubtitleModOCRFixes, subtitlev1.SubtitleModCommon,
		subtitlev1.SubtitleModFixUppercase, subtitlev1.SubtitleModReverseRTL, subtitlev1.SubtitleModColor)
	_ = enum[subtitlev1.SyncTool, pb.SubtitleSyncTool](subtitlev1.SyncToolFFSubsync, subtitlev1.SyncToolAlass)

	SubtitleProfiles = Kind[subtitlev1.SubtitleProfile, *subtitlev1.SubtitleProfile, *pb.SubtitleProfile]{
		GVK: subtitlev1.GroupVersion.WithKind("SubtitleProfile"),
	}
)

// OverlayProfile.
var (
	_ = enum[catalogv1.OverlayCorner, pb.OverlayCorner](
		catalogv1.OverlayCornerBottomRight, catalogv1.OverlayCornerBottomLeft, catalogv1.OverlayCornerTopRight, catalogv1.OverlayCornerTopLeft)
	_ = enum[catalogv1.OverlayAnime, pb.OverlayAnime](catalogv1.OverlayAnimeOnly, catalogv1.OverlayAnimeExclude)

	OverlayProfiles = Kind[catalogv1.OverlayProfile, *catalogv1.OverlayProfile, *pb.OverlayProfile]{
		GVK: catalogv1.GroupVersion.WithKind("OverlayProfile"),
	}
)
