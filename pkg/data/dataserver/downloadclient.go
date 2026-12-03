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

var downloadClients = settingsOf(mapping.DownloadClients)

// downloadClientService is clustarr.v1.DownloadClientService.
type downloadClientService struct {
	pb.UnimplementedDownloadClientServiceServer
	*Server
}

func (s downloadClientService) GetDownloadClient(ctx context.Context, req *pb.GetDownloadClientRequest) (*pb.DownloadClient, error) {
	return downloadClients.get(ctx, s.Server, req.GetId())
}

func (s downloadClientService) ListDownloadClients(ctx context.Context, req *pb.ListDownloadClientsRequest) (*pb.ListDownloadClientsResponse, error) {
	out, next, err := downloadClients.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListDownloadClientsResponse{DownloadClients: out, NextPageToken: next}, nil
}

func (s downloadClientService) CreateDownloadClient(ctx context.Context, req *pb.CreateDownloadClientRequest) (*pb.DownloadClient, error) {
	return downloadClients.createChecked(ctx, s.Server, req.GetDownloadClient(), req.GetValidateOnly())
}

func (s downloadClientService) UpdateDownloadClient(ctx context.Context, req *pb.UpdateDownloadClientRequest) (*pb.DownloadClient, error) {
	return downloadClients.updateChecked(ctx, s.Server, req.GetDownloadClient(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s downloadClientService) DeleteDownloadClient(ctx context.Context, req *pb.DeleteDownloadClientRequest) (*pb.DeleteDownloadClientResponse, error) {
	return &pb.DeleteDownloadClientResponse{}, downloadClients.remove(ctx, s.Server, req.GetId())
}
