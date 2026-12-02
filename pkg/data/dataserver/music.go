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

// artistService is clustarr.v1.ArtistService.
type artistService struct {
	pb.UnimplementedArtistServiceServer
	*Server
}

func (s artistService) GetArtist(ctx context.Context, req *pb.GetArtistRequest) (*pb.Artist, error) {
	return artists.get(ctx, s.Server, req.GetId())
}

func (s artistService) ListArtists(ctx context.Context, req *pb.ListArtistsRequest) (*pb.ListArtistsResponse, error) {
	out, next, total, err := artists.list(ctx, s.Server, req, req.Monitored, "", false)
	if err != nil {
		return nil, err
	}
	return &pb.ListArtistsResponse{Artists: out, NextPageToken: next, Total: total}, nil
}

func (s artistService) CreateArtist(ctx context.Context, req *pb.CreateArtistRequest) (*pb.Artist, error) {
	return artists.create(ctx, s.Server, req.GetArtist(), req.GetSearchOnAdd())
}

func (s artistService) UpdateArtist(ctx context.Context, req *pb.UpdateArtistRequest) (*pb.Artist, error) {
	return artists.update(ctx, s.Server, req.GetArtist(), req.GetUpdateMask().GetPaths())
}

func (s artistService) DeleteArtist(ctx context.Context, req *pb.DeleteArtistRequest) (*pb.DeleteArtistResponse, error) {
	return &pb.DeleteArtistResponse{}, artists.requestDelete(ctx, s.Server, req.GetId(), req.GetDeleteFiles(), req.GetAddExclusion())
}

func (s artistService) RefreshArtistMetadata(ctx context.Context, req *pb.RefreshArtistMetadataRequest) (*pb.Artist, error) {
	return artists.refresh(ctx, s.Server, req.GetId())
}

func (s artistService) SearchArtist(ctx context.Context, req *pb.SearchArtistRequest) (*pb.SearchArtistResponse, error) {
	id, err := artists.search(ctx, s.Server, req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.SearchArtistResponse{Search: id}, nil
}

// albumService is clustarr.v1.AlbumService.
type albumService struct {
	pb.UnimplementedAlbumServiceServer
	*Server
}

func (s albumService) GetAlbum(ctx context.Context, req *pb.GetAlbumRequest) (*pb.Album, error) {
	return albums.get(ctx, s.Server, req.GetId())
}

func (s albumService) ListAlbums(ctx context.Context, req *pb.ListAlbumsRequest) (*pb.ListAlbumsResponse, error) {
	out, next, total, err := albums.list(ctx, s.Server, req, req.Monitored, req.GetArtist(), req.GetIncludeFiles())
	if err != nil {
		return nil, err
	}
	return &pb.ListAlbumsResponse{Albums: out, NextPageToken: next, Total: total}, nil
}

func (s albumService) UpdateAlbum(ctx context.Context, req *pb.UpdateAlbumRequest) (*pb.Album, error) {
	return albums.update(ctx, s.Server, req.GetAlbum(), req.GetUpdateMask().GetPaths())
}

func (s albumService) DeleteAlbum(ctx context.Context, req *pb.DeleteAlbumRequest) (*pb.DeleteAlbumResponse, error) {
	return &pb.DeleteAlbumResponse{}, albums.requestDelete(ctx, s.Server, req.GetId(), req.GetDeleteFiles(), req.GetAddExclusion())
}

func (s albumService) RefreshAlbumMetadata(ctx context.Context, req *pb.RefreshAlbumMetadataRequest) (*pb.Album, error) {
	return albums.refresh(ctx, s.Server, req.GetId())
}

func (s albumService) SearchAlbum(ctx context.Context, req *pb.SearchAlbumRequest) (*pb.SearchAlbumResponse, error) {
	id, err := albums.search(ctx, s.Server, req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.SearchAlbumResponse{Search: id}, nil
}
