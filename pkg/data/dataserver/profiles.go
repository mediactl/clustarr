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

package dataserver

import (
	"context"

	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var (
	qualityProfiles   = settingsOf(mapping.QualityProfiles)
	delayProfiles     = settingsOf(mapping.DelayProfiles)
	transcodeProfiles = settingsOf(mapping.TranscodeProfiles)
	subtitleProfiles  = settingsOf(mapping.SubtitleProfiles)
	overlayProfiles   = settingsOf(mapping.OverlayProfiles)
)

// qualityProfileService is clustarr.v1.QualityProfileService.
type qualityProfileService struct {
	pb.UnimplementedQualityProfileServiceServer
	*Server
}

func (s qualityProfileService) GetQualityProfile(ctx context.Context, req *pb.GetQualityProfileRequest) (*pb.QualityProfile, error) {
	return qualityProfiles.get(ctx, s.Server, req.GetId())
}

func (s qualityProfileService) ListQualityProfiles(ctx context.Context, req *pb.ListQualityProfilesRequest) (*pb.ListQualityProfilesResponse, error) {
	out, next, err := qualityProfiles.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListQualityProfilesResponse{QualityProfiles: out, NextPageToken: next}, nil
}

func (s qualityProfileService) CreateQualityProfile(ctx context.Context, req *pb.CreateQualityProfileRequest) (*pb.QualityProfile, error) {
	return qualityProfiles.createChecked(ctx, s.Server, req.GetQualityProfile(), req.GetValidateOnly())
}

func (s qualityProfileService) UpdateQualityProfile(ctx context.Context, req *pb.UpdateQualityProfileRequest) (*pb.QualityProfile, error) {
	return qualityProfiles.updateChecked(ctx, s.Server, req.GetQualityProfile(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s qualityProfileService) DeleteQualityProfile(ctx context.Context, req *pb.DeleteQualityProfileRequest) (*pb.DeleteQualityProfileResponse, error) {
	return &pb.DeleteQualityProfileResponse{}, qualityProfiles.remove(ctx, s.Server, req.GetId())
}

// delayProfileService is clustarr.v1.DelayProfileService.
type delayProfileService struct {
	pb.UnimplementedDelayProfileServiceServer
	*Server
}

func (s delayProfileService) GetDelayProfile(ctx context.Context, req *pb.GetDelayProfileRequest) (*pb.DelayProfile, error) {
	return delayProfiles.get(ctx, s.Server, req.GetId())
}

func (s delayProfileService) ListDelayProfiles(ctx context.Context, req *pb.ListDelayProfilesRequest) (*pb.ListDelayProfilesResponse, error) {
	out, next, err := delayProfiles.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListDelayProfilesResponse{DelayProfiles: out, NextPageToken: next}, nil
}

func (s delayProfileService) CreateDelayProfile(ctx context.Context, req *pb.CreateDelayProfileRequest) (*pb.DelayProfile, error) {
	return delayProfiles.create(ctx, s.Server, req.GetDelayProfile())
}

func (s delayProfileService) UpdateDelayProfile(ctx context.Context, req *pb.UpdateDelayProfileRequest) (*pb.DelayProfile, error) {
	return delayProfiles.update(ctx, s.Server, req.GetDelayProfile(), req.GetUpdateMask().GetPaths())
}

func (s delayProfileService) DeleteDelayProfile(ctx context.Context, req *pb.DeleteDelayProfileRequest) (*pb.DeleteDelayProfileResponse, error) {
	return &pb.DeleteDelayProfileResponse{}, delayProfiles.remove(ctx, s.Server, req.GetId())
}

// transcodeProfileService is clustarr.v1.TranscodeProfileService.
type transcodeProfileService struct {
	pb.UnimplementedTranscodeProfileServiceServer
	*Server
}

func (s transcodeProfileService) GetTranscodeProfile(ctx context.Context, req *pb.GetTranscodeProfileRequest) (*pb.TranscodeProfile, error) {
	return transcodeProfiles.get(ctx, s.Server, req.GetId())
}

func (s transcodeProfileService) ListTranscodeProfiles(ctx context.Context, req *pb.ListTranscodeProfilesRequest) (*pb.ListTranscodeProfilesResponse, error) {
	out, next, err := transcodeProfiles.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListTranscodeProfilesResponse{TranscodeProfiles: out, NextPageToken: next}, nil
}

func (s transcodeProfileService) CreateTranscodeProfile(ctx context.Context, req *pb.CreateTranscodeProfileRequest) (*pb.TranscodeProfile, error) {
	return transcodeProfiles.createChecked(ctx, s.Server, req.GetTranscodeProfile(), req.GetValidateOnly())
}

func (s transcodeProfileService) UpdateTranscodeProfile(ctx context.Context, req *pb.UpdateTranscodeProfileRequest) (*pb.TranscodeProfile, error) {
	return transcodeProfiles.updateChecked(ctx, s.Server, req.GetTranscodeProfile(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s transcodeProfileService) DeleteTranscodeProfile(ctx context.Context, req *pb.DeleteTranscodeProfileRequest) (*pb.DeleteTranscodeProfileResponse, error) {
	return &pb.DeleteTranscodeProfileResponse{}, transcodeProfiles.remove(ctx, s.Server, req.GetId())
}

// subtitleProfileService is clustarr.v1.SubtitleProfileService.
type subtitleProfileService struct {
	pb.UnimplementedSubtitleProfileServiceServer
	*Server
}

func (s subtitleProfileService) GetSubtitleProfile(ctx context.Context, req *pb.GetSubtitleProfileRequest) (*pb.SubtitleProfile, error) {
	return subtitleProfiles.get(ctx, s.Server, req.GetId())
}

func (s subtitleProfileService) ListSubtitleProfiles(ctx context.Context, req *pb.ListSubtitleProfilesRequest) (*pb.ListSubtitleProfilesResponse, error) {
	out, next, err := subtitleProfiles.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListSubtitleProfilesResponse{SubtitleProfiles: out, NextPageToken: next}, nil
}

func (s subtitleProfileService) CreateSubtitleProfile(ctx context.Context, req *pb.CreateSubtitleProfileRequest) (*pb.SubtitleProfile, error) {
	return subtitleProfiles.createChecked(ctx, s.Server, req.GetSubtitleProfile(), req.GetValidateOnly())
}

func (s subtitleProfileService) UpdateSubtitleProfile(ctx context.Context, req *pb.UpdateSubtitleProfileRequest) (*pb.SubtitleProfile, error) {
	return subtitleProfiles.updateChecked(ctx, s.Server, req.GetSubtitleProfile(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s subtitleProfileService) DeleteSubtitleProfile(ctx context.Context, req *pb.DeleteSubtitleProfileRequest) (*pb.DeleteSubtitleProfileResponse, error) {
	return &pb.DeleteSubtitleProfileResponse{}, subtitleProfiles.remove(ctx, s.Server, req.GetId())
}

// overlayProfileService is clustarr.v1.OverlayProfileService.
type overlayProfileService struct {
	pb.UnimplementedOverlayProfileServiceServer
	*Server
}

func (s overlayProfileService) GetOverlayProfile(ctx context.Context, req *pb.GetOverlayProfileRequest) (*pb.OverlayProfile, error) {
	return overlayProfiles.get(ctx, s.Server, req.GetId())
}

func (s overlayProfileService) ListOverlayProfiles(ctx context.Context, req *pb.ListOverlayProfilesRequest) (*pb.ListOverlayProfilesResponse, error) {
	out, next, err := overlayProfiles.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListOverlayProfilesResponse{OverlayProfiles: out, NextPageToken: next}, nil
}

func (s overlayProfileService) CreateOverlayProfile(ctx context.Context, req *pb.CreateOverlayProfileRequest) (*pb.OverlayProfile, error) {
	return overlayProfiles.create(ctx, s.Server, req.GetOverlayProfile())
}

func (s overlayProfileService) UpdateOverlayProfile(ctx context.Context, req *pb.UpdateOverlayProfileRequest) (*pb.OverlayProfile, error) {
	return overlayProfiles.update(ctx, s.Server, req.GetOverlayProfile(), req.GetUpdateMask().GetPaths())
}

func (s overlayProfileService) DeleteOverlayProfile(ctx context.Context, req *pb.DeleteOverlayProfileRequest) (*pb.DeleteOverlayProfileResponse, error) {
	return &pb.DeleteOverlayProfileResponse{}, overlayProfiles.remove(ctx, s.Server, req.GetId())
}
