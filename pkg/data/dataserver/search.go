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
	searches = settingsOf(mapping.Searches)
)

// searchService is clustarr.v1.SearchService.
type searchService struct {
	pb.UnimplementedSearchServiceServer
	*Server
}

func (s searchService) GetSearch(ctx context.Context, req *pb.GetSearchRequest) (*pb.Search, error) {
	return searches.get(ctx, s.Server, req.GetId())
}

func (s searchService) ListSearches(ctx context.Context, req *pb.ListSearchesRequest) (*pb.ListSearchesResponse, error) {
	var where []data.Match
	if v := req.GetMedia(); v != "" {
		where = append(where, data.Match{Path: "spec.mediaRef.name", Values: []string{v}})
	}
	out, next, err := searches.list(ctx, s.Server, req, where...)
	if err != nil {
		return nil, err
	}
	return &pb.ListSearchesResponse{Searches: out, NextPageToken: next}, nil
}

func (s searchService) DeleteSearch(ctx context.Context, req *pb.DeleteSearchRequest) (*pb.DeleteSearchResponse, error) {
	return &pb.DeleteSearchResponse{}, searches.remove(ctx, s.Server, req.GetId())
}
