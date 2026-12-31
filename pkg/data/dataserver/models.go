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

var models = settingsOf(mapping.Models)

// modelService is clustarr.v1.ModelService.
type modelService struct {
	pb.UnimplementedModelServiceServer
	*Server
}

func (s modelService) GetModel(ctx context.Context, req *pb.GetModelRequest) (*pb.Model, error) {
	return models.get(ctx, s.Server, req.GetId())
}

func (s modelService) ListModels(ctx context.Context, req *pb.ListModelsRequest) (*pb.ListModelsResponse, error) {
	out, next, err := models.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListModelsResponse{Models: out, NextPageToken: next}, nil
}

func (s modelService) CreateModel(ctx context.Context, req *pb.CreateModelRequest) (*pb.Model, error) {
	return models.createChecked(ctx, s.Server, req.GetModel(), req.GetValidateOnly())
}

func (s modelService) UpdateModel(ctx context.Context, req *pb.UpdateModelRequest) (*pb.Model, error) {
	return models.updateChecked(ctx, s.Server, req.GetModel(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s modelService) DeleteModel(ctx context.Context, req *pb.DeleteModelRequest) (*pb.DeleteModelResponse, error) {
	return &pb.DeleteModelResponse{}, models.remove(ctx, s.Server, req.GetId())
}
