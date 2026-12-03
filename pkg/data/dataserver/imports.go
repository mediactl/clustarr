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

	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var (
	importLists      = settingsOf(mapping.ImportLists)
	importExclusions = settingsOf(mapping.ImportExclusions)
	backlogSearches  = settingsOf(mapping.BacklogSearches)
	libraryScans     = settingsOf(mapping.LibraryScans)
)

// importListService is clustarr.v1.ImportListService.
type importListService struct {
	pb.UnimplementedImportListServiceServer
	*Server
}

func (s importListService) GetImportList(ctx context.Context, req *pb.GetImportListRequest) (*pb.ImportList, error) {
	return importLists.get(ctx, s.Server, req.GetId())
}

func (s importListService) ListImportLists(ctx context.Context, req *pb.ListImportListsRequest) (*pb.ListImportListsResponse, error) {
	out, next, err := importLists.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListImportListsResponse{ImportLists: out, NextPageToken: next}, nil
}

func (s importListService) CreateImportList(ctx context.Context, req *pb.CreateImportListRequest) (*pb.ImportList, error) {
	return importLists.createChecked(ctx, s.Server, req.GetImportList(), req.GetValidateOnly())
}

func (s importListService) UpdateImportList(ctx context.Context, req *pb.UpdateImportListRequest) (*pb.ImportList, error) {
	return importLists.updateChecked(ctx, s.Server, req.GetImportList(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s importListService) DeleteImportList(ctx context.Context, req *pb.DeleteImportListRequest) (*pb.DeleteImportListResponse, error) {
	return &pb.DeleteImportListResponse{}, importLists.remove(ctx, s.Server, req.GetId())
}

// importExclusionService is clustarr.v1.ImportExclusionService.
type importExclusionService struct {
	pb.UnimplementedImportExclusionServiceServer
	*Server
}

func (s importExclusionService) GetImportExclusion(ctx context.Context, req *pb.GetImportExclusionRequest) (*pb.ImportExclusion, error) {
	return importExclusions.get(ctx, s.Server, req.GetId())
}

func (s importExclusionService) ListImportExclusions(ctx context.Context, req *pb.ListImportExclusionsRequest) (*pb.ListImportExclusionsResponse, error) {
	out, next, err := importExclusions.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListImportExclusionsResponse{ImportExclusions: out, NextPageToken: next}, nil
}

func (s importExclusionService) CreateImportExclusion(ctx context.Context, req *pb.CreateImportExclusionRequest) (*pb.ImportExclusion, error) {
	return importExclusions.create(ctx, s.Server, req.GetImportExclusion())
}

func (s importExclusionService) UpdateImportExclusion(ctx context.Context, req *pb.UpdateImportExclusionRequest) (*pb.ImportExclusion, error) {
	return importExclusions.update(ctx, s.Server, req.GetImportExclusion(), req.GetUpdateMask().GetPaths())
}

func (s importExclusionService) DeleteImportExclusion(ctx context.Context, req *pb.DeleteImportExclusionRequest) (*pb.DeleteImportExclusionResponse, error) {
	return &pb.DeleteImportExclusionResponse{}, importExclusions.remove(ctx, s.Server, req.GetId())
}

// backlogSearchService is clustarr.v1.BacklogSearchService.
type backlogSearchService struct {
	pb.UnimplementedBacklogSearchServiceServer
	*Server
}

func (s backlogSearchService) GetBacklogSearch(ctx context.Context, req *pb.GetBacklogSearchRequest) (*pb.BacklogSearch, error) {
	return backlogSearches.get(ctx, s.Server, req.GetId())
}

func (s backlogSearchService) ListBacklogSearches(ctx context.Context, req *pb.ListBacklogSearchesRequest) (*pb.ListBacklogSearchesResponse, error) {
	out, next, err := backlogSearches.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListBacklogSearchesResponse{BacklogSearches: out, NextPageToken: next}, nil
}

func (s backlogSearchService) CreateBacklogSearch(ctx context.Context, req *pb.CreateBacklogSearchRequest) (*pb.BacklogSearch, error) {
	return backlogSearches.create(ctx, s.Server, req.GetBacklogSearch())
}

func (s backlogSearchService) UpdateBacklogSearch(ctx context.Context, req *pb.UpdateBacklogSearchRequest) (*pb.BacklogSearch, error) {
	return backlogSearches.update(ctx, s.Server, req.GetBacklogSearch(), req.GetUpdateMask().GetPaths())
}

func (s backlogSearchService) DeleteBacklogSearch(ctx context.Context, req *pb.DeleteBacklogSearchRequest) (*pb.DeleteBacklogSearchResponse, error) {
	return &pb.DeleteBacklogSearchResponse{}, backlogSearches.remove(ctx, s.Server, req.GetId())
}

// libraryScanService is clustarr.v1.LibraryScanService.
type libraryScanService struct {
	pb.UnimplementedLibraryScanServiceServer
	*Server
}

func (s libraryScanService) GetLibraryScan(ctx context.Context, req *pb.GetLibraryScanRequest) (*pb.LibraryScan, error) {
	return libraryScans.get(ctx, s.Server, req.GetId())
}

func (s libraryScanService) ListLibraryScans(ctx context.Context, req *pb.ListLibraryScansRequest) (*pb.ListLibraryScansResponse, error) {
	var where []data.Match
	if v := req.GetRootFolder(); v != "" {
		where = append(where, data.Match{Path: "spec.rootFolderRef", Values: []string{v}})
	}
	out, next, err := libraryScans.list(ctx, s.Server, req, where...)
	if err != nil {
		return nil, err
	}
	return &pb.ListLibraryScansResponse{LibraryScans: out, NextPageToken: next}, nil
}

func (s libraryScanService) DeleteLibraryScan(ctx context.Context, req *pb.DeleteLibraryScanRequest) (*pb.DeleteLibraryScanResponse, error) {
	return &pb.DeleteLibraryScanResponse{}, libraryScans.remove(ctx, s.Server, req.GetId())
}
