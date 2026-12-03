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

package actions

import (
	"context"

	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// This file is the Settings page's quick edits (Task G3-4; amendment
// §A3.4's "Settings" row): the one or two settings of a kind its row's own
// form changes -- an enabled switch, a priority, a schedule -- each asked
// of the kind's service in the data service (ADR-0028) as an update of the
// settings its mask names, every other setting of the object as it is.
// What a setting may be is the kind's schema's to say, and the service's
// refusal is shown as it reads (routes.go's finishAction). The forms that
// make, edit and remove a settings object whole are config.go's.

// only is the mask of an update that changes these settings and no other.
func only(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

// SetRootFolderScanSchedule sets when a root folder is scanned: a cron
// schedule, or empty for never on its own.
func (a *Actions) SetRootFolderScanSchedule(ctx context.Context, name, schedule string) error {
	_, err := ask(ctx, a, "SetRootFolderScanSchedule", rootFolderService, func(ctx context.Context, c pb.RootFolderServiceClient) (*pb.RootFolder, error) {
		return c.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{
			RootFolder: &pb.RootFolder{Id: name, ScanSchedule: schedule}, UpdateMask: only("scan_schedule"),
		})
	})
	return err
}

// SetQualityProfileUpgradeAllowed sets whether a quality profile replaces
// a file with a better one.
func (a *Actions) SetQualityProfileUpgradeAllowed(ctx context.Context, name string, upgradeAllowed bool) error {
	_, err := ask(ctx, a, "SetQualityProfileUpgradeAllowed", func(d Data) pb.QualityProfileServiceClient { return d.QualityProfiles },
		func(ctx context.Context, c pb.QualityProfileServiceClient) (*pb.QualityProfile, error) {
			return c.UpdateQualityProfile(ctx, &pb.UpdateQualityProfileRequest{
				QualityProfile: &pb.QualityProfile{Id: name, UpgradeAllowed: &upgradeAllowed}, UpdateMask: only("upgrade_allowed"),
			})
		})
	return err
}

// enabledPriority are the two settings the four provider kinds' rows edit.
var enabledPriority = only("enabled", "priority")

// SetIndexerSettings sets whether an indexer is searched, and its place
// among the indexers.
func (a *Actions) SetIndexerSettings(ctx context.Context, name string, enabled bool, priority int32) error {
	_, err := ask(ctx, a, "SetIndexerSettings", func(d Data) pb.IndexerServiceClient { return d.Indexers },
		func(ctx context.Context, c pb.IndexerServiceClient) (*pb.Indexer, error) {
			return c.UpdateIndexer(ctx, &pb.UpdateIndexerRequest{
				Indexer: &pb.Indexer{Id: name, Enabled: &enabled, Priority: priority}, UpdateMask: enabledPriority,
			})
		})
	return err
}

// SetDownloadClientSettings sets whether a download client is given
// grabs, and its place among the clients.
func (a *Actions) SetDownloadClientSettings(ctx context.Context, name string, enabled bool, priority int32) error {
	_, err := ask(ctx, a, "SetDownloadClientSettings", func(d Data) pb.DownloadClientServiceClient { return d.DownloadClients },
		func(ctx context.Context, c pb.DownloadClientServiceClient) (*pb.DownloadClient, error) {
			return c.UpdateDownloadClient(ctx, &pb.UpdateDownloadClientRequest{
				DownloadClient: &pb.DownloadClient{Id: name, Enabled: &enabled, Priority: priority}, UpdateMask: enabledPriority,
			})
		})
	return err
}

// SetMetadataProviderSettings sets whether a metadata provider is asked,
// and its place among the providers.
func (a *Actions) SetMetadataProviderSettings(ctx context.Context, name string, enabled bool, priority int32) error {
	_, err := ask(ctx, a, "SetMetadataProviderSettings", func(d Data) pb.MetadataProviderServiceClient { return d.MetadataProviders },
		func(ctx context.Context, c pb.MetadataProviderServiceClient) (*pb.MetadataProvider, error) {
			return c.UpdateMetadataProvider(ctx, &pb.UpdateMetadataProviderRequest{
				MetadataProvider: &pb.MetadataProvider{Id: name, Enabled: &enabled, Priority: priority}, UpdateMask: enabledPriority,
			})
		})
	return err
}

// SetSubtitleProviderSettings sets whether a subtitle provider is
// searched, and its place among the providers.
func (a *Actions) SetSubtitleProviderSettings(ctx context.Context, name string, enabled bool, priority int32) error {
	_, err := ask(ctx, a, "SetSubtitleProviderSettings", func(d Data) pb.SubtitleProviderServiceClient { return d.SubtitleProviders },
		func(ctx context.Context, c pb.SubtitleProviderServiceClient) (*pb.SubtitleProvider, error) {
			return c.UpdateSubtitleProvider(ctx, &pb.UpdateSubtitleProviderRequest{
				SubtitleProvider: &pb.SubtitleProvider{Id: name, Enabled: &enabled, Priority: priority}, UpdateMask: enabledPriority,
			})
		})
	return err
}

// SetSubtitleProfileDefault sets whether a subtitle profile is the one an
// item with none of its own takes.
func (a *Actions) SetSubtitleProfileDefault(ctx context.Context, name string, isDefault bool) error {
	_, err := ask(ctx, a, "SetSubtitleProfileDefault", func(d Data) pb.SubtitleProfileServiceClient { return d.SubtitleProfiles },
		func(ctx context.Context, c pb.SubtitleProfileServiceClient) (*pb.SubtitleProfile, error) {
			return c.UpdateSubtitleProfile(ctx, &pb.UpdateSubtitleProfileRequest{
				SubtitleProfile: &pb.SubtitleProfile{Id: name, Default: isDefault}, UpdateMask: only("default"),
			})
		})
	return err
}

// SetTranscodeProfilePriority sets a transcode profile's place among the
// profiles a file may match.
func (a *Actions) SetTranscodeProfilePriority(ctx context.Context, name string, priority int32) error {
	_, err := ask(ctx, a, "SetTranscodeProfilePriority", func(d Data) pb.TranscodeProfileServiceClient { return d.TranscodeProfiles },
		func(ctx context.Context, c pb.TranscodeProfileServiceClient) (*pb.TranscodeProfile, error) {
			return c.UpdateTranscodeProfile(ctx, &pb.UpdateTranscodeProfileRequest{
				TranscodeProfile: &pb.TranscodeProfile{Id: name, Priority: priority}, UpdateMask: only("priority"),
			})
		})
	return err
}
