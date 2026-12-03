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

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/fields"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// fileService is clustarr.v1.FileService. A file is a row of the library
// store; what a person asks of one is an annotation on it, which the
// remediation loop's planners act on.
type fileService struct {
	pb.UnimplementedFileServiceServer
	*Server
}

// GetFile implements clustarr.v1.FileService.
func (s fileService) GetFile(ctx context.Context, req *pb.GetFileRequest) (*pb.MediaFile, error) {
	var mf catalogv1.MediaFile
	if err := s.read(ctx, mediaFileKind, req.GetId(), &mf); err != nil {
		return nil, refusal(err)
	}
	return mapping.MediaFile(&mf), nil
}

// ListFiles implements clustarr.v1.FileService: by the item the files
// name, which the store indexes, or every file, by id, for none.
func (s fileService) ListFiles(ctx context.Context, req *pb.ListFilesRequest) (*pb.ListFilesResponse, error) {
	q := data.Query{Namespace: s.namespace, Limit: pageSize(req.GetPageSize()), Continue: req.GetPageToken()}
	switch {
	case req.GetMedia() != "":
		of := fields.OneTermEqualSelector("spec.mediaRef.name", req.GetMedia())
		if req.GetMediaKind() != pb.MediaKind_MEDIA_KIND_UNSPECIFIED {
			kind := mapping.MediaKindName(req.GetMediaKind())
			if kind == "" {
				return nil, status.Errorf(codes.InvalidArgument, "kind %d is no kind of item", req.GetMediaKind())
			}
			of = fields.AndSelectors(of, fields.OneTermEqualSelector("spec.mediaRef.kind", kind))
		}
		q.Fields, q.OrderBy = of, []data.Order{{Path: "spec.path"}}
	case req.GetMediaKind() != pb.MediaKind_MEDIA_KIND_UNSPECIFIED:
		return nil, status.Error(codes.InvalidArgument, "a kind of item names no item without its id")
	}
	resp := &pb.ListFilesResponse{}
	meta, err := s.layer.List(ctx, mediaFileKind, q, func(o data.Object) error {
		mf := &catalogv1.MediaFile{}
		if err := decodeObject(o, mf); err != nil {
			return err
		}
		resp.Files = append(resp.Files, mapping.MediaFile(mf))
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	resp.NextPageToken = meta.Continue
	return resp, nil
}

// asked applies a request's patch to a file and answers the file as it
// then stands.
func (s fileService) asked(ctx context.Context, id string, patch []byte, err error) (*pb.MediaFile, error) {
	if err != nil {
		return nil, refusal(err)
	}
	var mf catalogv1.MediaFile
	if err := s.patch(ctx, mediaFileKind, id, patch, &mf); err != nil {
		return nil, refusal(err)
	}
	return mapping.MediaFile(&mf), nil
}

// RetryTranscode implements clustarr.v1.FileService.
func (s fileService) RetryTranscode(ctx context.Context, req *pb.RetryTranscodeRequest) (*pb.MediaFile, error) {
	patch, err := mapping.FileRequestPatch(mapping.RetryTranscode, s.now())
	return s.asked(ctx, req.GetId(), patch, err)
}

// CancelTranscode implements clustarr.v1.FileService.
func (s fileService) CancelTranscode(ctx context.Context, req *pb.CancelTranscodeRequest) (*pb.MediaFile, error) {
	patch, err := mapping.FileRequestPatch(mapping.CancelTranscode, s.now())
	return s.asked(ctx, req.GetId(), patch, err)
}

// SetTranscodeOptions implements clustarr.v1.FileService.
func (s fileService) SetTranscodeOptions(ctx context.Context, req *pb.SetTranscodeOptionsRequest) (*pb.MediaFile, error) {
	patch, err := mapping.TranscodeOptionsPatch(req)
	return s.asked(ctx, req.GetId(), patch, err)
}

// SearchSubtitles implements clustarr.v1.FileService.
func (s fileService) SearchSubtitles(ctx context.Context, req *pb.SearchSubtitlesRequest) (*pb.MediaFile, error) {
	patch, err := mapping.FileRequestPatch(mapping.SearchSubtitles, s.now())
	return s.asked(ctx, req.GetId(), patch, err)
}

// ReprobeFile implements clustarr.v1.FileService.
func (s fileService) ReprobeFile(ctx context.Context, req *pb.ReprobeFileRequest) (*pb.MediaFile, error) {
	patch, err := mapping.FileRequestPatch(mapping.Reprobe, s.now())
	return s.asked(ctx, req.GetId(), patch, err)
}
