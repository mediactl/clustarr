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

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// comicService is clustarr.v1.ComicService.
type comicService struct {
	pb.UnimplementedComicServiceServer
	*Server
}

func (s comicService) GetComic(ctx context.Context, req *pb.GetComicRequest) (*pb.Comic, error) {
	return comics.get(ctx, s.Server, req.GetId())
}

func (s comicService) ListComics(ctx context.Context, req *pb.ListComicsRequest) (*pb.ListComicsResponse, error) {
	out, next, total, err := comics.list(ctx, s.Server, req, req.Monitored, "", false)
	if err != nil {
		return nil, err
	}
	return &pb.ListComicsResponse{Comics: out, NextPageToken: next, Total: total}, nil
}

func (s comicService) CreateComic(ctx context.Context, req *pb.CreateComicRequest) (*pb.Comic, error) {
	return comics.create(ctx, s.Server, req.GetComic(), req.GetSearchOnAdd())
}

func (s comicService) UpdateComic(ctx context.Context, req *pb.UpdateComicRequest) (*pb.Comic, error) {
	return comics.update(ctx, s.Server, req.GetComic(), req.GetUpdateMask().GetPaths())
}

func (s comicService) DeleteComic(ctx context.Context, req *pb.DeleteComicRequest) (*pb.DeleteComicResponse, error) {
	return &pb.DeleteComicResponse{}, comics.requestDelete(ctx, s.Server, req.GetId(), req.GetDeleteFiles(), req.GetAddExclusion())
}

func (s comicService) RefreshComicMetadata(ctx context.Context, req *pb.RefreshComicMetadataRequest) (*pb.Comic, error) {
	return comics.refresh(ctx, s.Server, req.GetId())
}

func (s comicService) SearchComic(ctx context.Context, req *pb.SearchComicRequest) (*pb.SearchComicResponse, error) {
	id, err := comics.search(ctx, s.Server, req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.SearchComicResponse{Search: id}, nil
}

// issueService is clustarr.v1.IssueService.
type issueService struct {
	pb.UnimplementedIssueServiceServer
	*Server
}

func (s issueService) GetIssue(ctx context.Context, req *pb.GetIssueRequest) (*pb.Issue, error) {
	return issues.get(ctx, s.Server, req.GetId())
}

func (s issueService) ListIssues(ctx context.Context, req *pb.ListIssuesRequest) (*pb.ListIssuesResponse, error) {
	out, next, total, err := issues.list(ctx, s.Server, req, req.Monitored, req.GetComic(), req.GetIncludeFiles(), hasFile(req.HasFile)...)
	if err != nil {
		return nil, err
	}
	return &pb.ListIssuesResponse{Issues: out, NextPageToken: next, Total: total}, nil
}

func (s issueService) UpdateIssue(ctx context.Context, req *pb.UpdateIssueRequest) (*pb.Issue, error) {
	return issues.update(ctx, s.Server, req.GetIssue(), req.GetUpdateMask().GetPaths())
}

func (s issueService) SearchIssue(ctx context.Context, req *pb.SearchIssueRequest) (*pb.SearchIssueResponse, error) {
	id, err := issues.search(ctx, s.Server, req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.SearchIssueResponse{Search: id}, nil
}
