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
	indexers           = settingsOf(mapping.Indexers)
	indexerDefinitions = settingsOf(mapping.IndexerDefinitions)
	indexerProxies     = settingsOf(mapping.IndexerProxies)
)

// indexerService is clustarr.v1.IndexerService.
type indexerService struct {
	pb.UnimplementedIndexerServiceServer
	*Server
}

func (s indexerService) GetIndexer(ctx context.Context, req *pb.GetIndexerRequest) (*pb.Indexer, error) {
	return indexers.get(ctx, s.Server, req.GetId())
}

func (s indexerService) ListIndexers(ctx context.Context, req *pb.ListIndexersRequest) (*pb.ListIndexersResponse, error) {
	out, next, err := indexers.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListIndexersResponse{Indexers: out, NextPageToken: next}, nil
}

func (s indexerService) CreateIndexer(ctx context.Context, req *pb.CreateIndexerRequest) (*pb.Indexer, error) {
	return indexers.createChecked(ctx, s.Server, req.GetIndexer(), req.GetValidateOnly())
}

func (s indexerService) UpdateIndexer(ctx context.Context, req *pb.UpdateIndexerRequest) (*pb.Indexer, error) {
	return indexers.updateChecked(ctx, s.Server, req.GetIndexer(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s indexerService) DeleteIndexer(ctx context.Context, req *pb.DeleteIndexerRequest) (*pb.DeleteIndexerResponse, error) {
	return &pb.DeleteIndexerResponse{}, indexers.remove(ctx, s.Server, req.GetId())
}

// indexerDefinitionService is clustarr.v1.IndexerDefinitionService.
type indexerDefinitionService struct {
	pb.UnimplementedIndexerDefinitionServiceServer
	*Server
}

func (s indexerDefinitionService) GetIndexerDefinition(ctx context.Context, req *pb.GetIndexerDefinitionRequest) (*pb.IndexerDefinition, error) {
	return indexerDefinitions.get(ctx, s.Server, req.GetId())
}

func (s indexerDefinitionService) ListIndexerDefinitions(ctx context.Context, req *pb.ListIndexerDefinitionsRequest) (*pb.ListIndexerDefinitionsResponse, error) {
	out, next, err := indexerDefinitions.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListIndexerDefinitionsResponse{IndexerDefinitions: out, NextPageToken: next}, nil
}

func (s indexerDefinitionService) CreateIndexerDefinition(ctx context.Context, req *pb.CreateIndexerDefinitionRequest) (*pb.IndexerDefinition, error) {
	return indexerDefinitions.create(ctx, s.Server, req.GetIndexerDefinition())
}

func (s indexerDefinitionService) UpdateIndexerDefinition(ctx context.Context, req *pb.UpdateIndexerDefinitionRequest) (*pb.IndexerDefinition, error) {
	return indexerDefinitions.update(ctx, s.Server, req.GetIndexerDefinition(), req.GetUpdateMask().GetPaths())
}

func (s indexerDefinitionService) DeleteIndexerDefinition(ctx context.Context, req *pb.DeleteIndexerDefinitionRequest) (*pb.DeleteIndexerDefinitionResponse, error) {
	return &pb.DeleteIndexerDefinitionResponse{}, indexerDefinitions.remove(ctx, s.Server, req.GetId())
}

// indexerProxyService is clustarr.v1.IndexerProxyService.
type indexerProxyService struct {
	pb.UnimplementedIndexerProxyServiceServer
	*Server
}

func (s indexerProxyService) GetIndexerProxy(ctx context.Context, req *pb.GetIndexerProxyRequest) (*pb.IndexerProxy, error) {
	return indexerProxies.get(ctx, s.Server, req.GetId())
}

func (s indexerProxyService) ListIndexerProxies(ctx context.Context, req *pb.ListIndexerProxiesRequest) (*pb.ListIndexerProxiesResponse, error) {
	out, next, err := indexerProxies.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListIndexerProxiesResponse{IndexerProxies: out, NextPageToken: next}, nil
}

func (s indexerProxyService) CreateIndexerProxy(ctx context.Context, req *pb.CreateIndexerProxyRequest) (*pb.IndexerProxy, error) {
	return indexerProxies.createChecked(ctx, s.Server, req.GetIndexerProxy(), req.GetValidateOnly())
}

func (s indexerProxyService) UpdateIndexerProxy(ctx context.Context, req *pb.UpdateIndexerProxyRequest) (*pb.IndexerProxy, error) {
	return indexerProxies.updateChecked(ctx, s.Server, req.GetIndexerProxy(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s indexerProxyService) DeleteIndexerProxy(ctx context.Context, req *pb.DeleteIndexerProxyRequest) (*pb.DeleteIndexerProxyResponse, error) {
	return &pb.DeleteIndexerProxyResponse{}, indexerProxies.remove(ctx, s.Server, req.GetId())
}
