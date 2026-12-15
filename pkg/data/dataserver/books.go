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

// authorService is clustarr.v1.AuthorService.
type authorService struct {
	pb.UnimplementedAuthorServiceServer
	*Server
}

func (s authorService) GetAuthor(ctx context.Context, req *pb.GetAuthorRequest) (*pb.Author, error) {
	return authors.get(ctx, s.Server, req.GetId())
}

func (s authorService) ListAuthors(ctx context.Context, req *pb.ListAuthorsRequest) (*pb.ListAuthorsResponse, error) {
	out, next, total, err := authors.list(ctx, s.Server, req, req.Monitored, "", false)
	if err != nil {
		return nil, err
	}
	return &pb.ListAuthorsResponse{Authors: out, NextPageToken: next, Total: total}, nil
}

func (s authorService) CreateAuthor(ctx context.Context, req *pb.CreateAuthorRequest) (*pb.Author, error) {
	return authors.create(ctx, s.Server, req.GetAuthor(), req.GetSearchOnAdd())
}

func (s authorService) UpdateAuthor(ctx context.Context, req *pb.UpdateAuthorRequest) (*pb.Author, error) {
	return authors.update(ctx, s.Server, req.GetAuthor(), req.GetUpdateMask().GetPaths())
}

func (s authorService) DeleteAuthor(ctx context.Context, req *pb.DeleteAuthorRequest) (*pb.DeleteAuthorResponse, error) {
	return &pb.DeleteAuthorResponse{}, authors.requestDelete(ctx, s.Server, req.GetId(), req.GetDeleteFiles(), req.GetAddExclusion())
}

func (s authorService) RefreshAuthorMetadata(ctx context.Context, req *pb.RefreshAuthorMetadataRequest) (*pb.Author, error) {
	return authors.refresh(ctx, s.Server, req.GetId())
}

func (s authorService) SearchAuthor(ctx context.Context, req *pb.SearchAuthorRequest) (*pb.SearchAuthorResponse, error) {
	id, err := authors.search(ctx, s.Server, req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.SearchAuthorResponse{Search: id}, nil
}

// bookService is clustarr.v1.BookService.
type bookService struct {
	pb.UnimplementedBookServiceServer
	*Server
}

func (s bookService) GetBook(ctx context.Context, req *pb.GetBookRequest) (*pb.Book, error) {
	return books.get(ctx, s.Server, req.GetId())
}

func (s bookService) ListBooks(ctx context.Context, req *pb.ListBooksRequest) (*pb.ListBooksResponse, error) {
	out, next, total, err := books.list(ctx, s.Server, req, req.Monitored, req.GetAuthor(), req.GetIncludeFiles(), hasFile(req.HasFile)...)
	if err != nil {
		return nil, err
	}
	return &pb.ListBooksResponse{Books: out, NextPageToken: next, Total: total}, nil
}

func (s bookService) CreateBook(ctx context.Context, req *pb.CreateBookRequest) (*pb.Book, error) {
	return books.create(ctx, s.Server, req.GetBook(), false)
}

func (s bookService) UpdateBook(ctx context.Context, req *pb.UpdateBookRequest) (*pb.Book, error) {
	return books.update(ctx, s.Server, req.GetBook(), req.GetUpdateMask().GetPaths())
}

func (s bookService) DeleteBook(ctx context.Context, req *pb.DeleteBookRequest) (*pb.DeleteBookResponse, error) {
	return &pb.DeleteBookResponse{}, books.requestDelete(ctx, s.Server, req.GetId(), req.GetDeleteFiles(), req.GetAddExclusion())
}

func (s bookService) RefreshBookMetadata(ctx context.Context, req *pb.RefreshBookMetadataRequest) (*pb.Book, error) {
	return books.refresh(ctx, s.Server, req.GetId())
}

func (s bookService) SearchBook(ctx context.Context, req *pb.SearchBookRequest) (*pb.SearchBookResponse, error) {
	id, err := books.search(ctx, s.Server, req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.SearchBookResponse{Search: id}, nil
}

// audiobookService is clustarr.v1.AudiobookService.
type audiobookService struct {
	pb.UnimplementedAudiobookServiceServer
	*Server
}

func (s audiobookService) GetAudiobook(ctx context.Context, req *pb.GetAudiobookRequest) (*pb.Audiobook, error) {
	return audiobooks.get(ctx, s.Server, req.GetId())
}

func (s audiobookService) ListAudiobooks(ctx context.Context, req *pb.ListAudiobooksRequest) (*pb.ListAudiobooksResponse, error) {
	out, next, total, err := audiobooks.list(ctx, s.Server, req, req.Monitored, req.GetAuthor(), req.GetIncludeFiles())
	if err != nil {
		return nil, err
	}
	return &pb.ListAudiobooksResponse{Audiobooks: out, NextPageToken: next, Total: total}, nil
}

func (s audiobookService) CreateAudiobook(ctx context.Context, req *pb.CreateAudiobookRequest) (*pb.Audiobook, error) {
	return audiobooks.create(ctx, s.Server, req.GetAudiobook(), req.GetSearchOnAdd())
}

func (s audiobookService) UpdateAudiobook(ctx context.Context, req *pb.UpdateAudiobookRequest) (*pb.Audiobook, error) {
	return audiobooks.update(ctx, s.Server, req.GetAudiobook(), req.GetUpdateMask().GetPaths())
}

func (s audiobookService) DeleteAudiobook(ctx context.Context, req *pb.DeleteAudiobookRequest) (*pb.DeleteAudiobookResponse, error) {
	return &pb.DeleteAudiobookResponse{}, audiobooks.requestDelete(ctx, s.Server, req.GetId(), req.GetDeleteFiles(), req.GetAddExclusion())
}

func (s audiobookService) RefreshAudiobookMetadata(ctx context.Context, req *pb.RefreshAudiobookMetadataRequest) (*pb.Audiobook, error) {
	return audiobooks.refresh(ctx, s.Server, req.GetId())
}

func (s audiobookService) SearchAudiobook(ctx context.Context, req *pb.SearchAudiobookRequest) (*pb.SearchAudiobookResponse, error) {
	id, err := audiobooks.search(ctx, s.Server, req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.SearchAudiobookResponse{Search: id}, nil
}
