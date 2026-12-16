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
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// recommendationService serves each person's recommendations from the
// recommend buckets (the recommendations design, 2026-12-16).
type recommendationService struct {
	pb.UnimplementedRecommendationServiceServer
	*Server
}

func (s recommendationService) store() (*recommend.Store, error) {
	if s.recommend == nil {
		return nil, status.Error(codes.Unavailable, "recommendations are not served here")
	}
	st := s.recommend()
	if st == nil {
		return nil, status.Error(codes.Unavailable, "recommendations are not served yet: the bus is not up")
	}
	return st, nil
}

func (s recommendationService) List(ctx context.Context, req *pb.ListRecommendationsRequest) (*pb.Recommendations, error) {
	if req.GetPlexAccountId() == 0 {
		return nil, status.Error(codes.InvalidArgument, "the request names no account")
	}
	st, err := s.store()
	if err != nil {
		return nil, err
	}
	picks, built, err := st.List(ctx, req.GetPlexAccountId())
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	out := &pb.Recommendations{Built: built, Model: picks.Model}
	if !picks.BuiltAt.IsZero() {
		out.BuiltAt = timestamppb.New(picks.BuiltAt)
	}
	for _, p := range picks.Picks {
		out.Items = append(out.Items, &pb.Recommendation{
			Key: p.Key(), Kind: string(p.Kind), Title: p.Title, Year: p.Year,
			TmdbId: p.TmdbID, TvdbId: p.TvdbID, Reason: p.Reason, Because: p.Because, Rank: int32(p.Rank), //nolint:gosec // a rank is at most recommend.MaxPicks
			InLibrary: p.InLibrary, Poster: p.Poster,
		})
	}
	return out, nil
}

func (s recommendationService) Dismiss(ctx context.Context, req *pb.DismissRecommendationRequest) (*pb.DismissRecommendationResponse, error) {
	if req.GetPlexAccountId() == 0 || req.GetKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "the request names no account or no title")
	}
	if _, err := recommend.ParseKey(req.GetKey()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	st, err := s.store()
	if err != nil {
		return nil, err
	}
	if err := st.Dismiss(ctx, req.GetPlexAccountId(), req.GetKey()); err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	return &pb.DismissRecommendationResponse{}, nil
}
