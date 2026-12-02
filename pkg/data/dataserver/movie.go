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
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
)

var (
	movieKind     = catalogv1.GroupVersion.WithKind("Movie")
	mediaFileKind = catalogv1.GroupVersion.WithKind("MediaFile")
	searchKind    = catalogv1.GroupVersion.WithKind("Search")
)

// movieService is clustarr.v1.MovieService: a Movie is a custom resource
// and its file a row of the library store, read through the layer and
// answered as one message.
type movieService struct {
	pb.UnimplementedMovieServiceServer
	*Server
}

// file reads the file a status names, nil when it names none or the file
// is gone (a reference outlives its file for a moment at a delete).
func (s *Server) file(ctx context.Context, ref *string) (*catalogv1.MediaFile, error) {
	if ref == nil || *ref == "" {
		return nil, nil
	}
	var mf catalogv1.MediaFile
	err := s.read(ctx, mediaFileKind, *ref, &mf)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &mf, nil
}

// movie maps m with its file.
func (s movieService) movie(ctx context.Context, m *catalogv1.Movie, withFiles bool) (*pb.Movie, error) {
	var files []*catalogv1.MediaFile
	if withFiles {
		f, err := s.file(ctx, m.Status.FileRef)
		if err != nil {
			return nil, err
		}
		if f != nil {
			files = append(files, f)
		}
	}
	return mapping.Movie(m, files), nil
}

// GetMovie implements clustarr.v1.MovieService.
func (s movieService) GetMovie(ctx context.Context, req *pb.GetMovieRequest) (*pb.Movie, error) {
	var m catalogv1.Movie
	if err := s.read(ctx, movieKind, req.GetId(), &m); err != nil {
		return nil, refusal(err)
	}
	out, err := s.movie(ctx, &m, true)
	return out, refusal(err)
}

// movieQuery is a list request as the layer reads it, its page aside.
func movieQuery(namespace string, req *pb.ListMoviesRequest) (data.Query, error) {
	q := data.Query{Namespace: namespace}
	if text := req.GetQuery(); text != "" {
		q.Search, q.SearchPaths = text, []string{"status.metadata.title", "status.metadata.originalTitle"}
	}
	if req.Monitored != nil {
		q.Where = append(q.Where, boolMatch("spec.monitored", req.GetMonitored()))
	}
	if req.HasFile != nil {
		q.Where = append(q.Where, boolMatch("status.hasFile", req.GetHasFile()))
	}
	if len(req.GetPhases()) > 0 {
		m := data.Match{Path: "status.phase"}
		for _, p := range req.GetPhases() {
			name := mapping.MoviePhaseName(p)
			if name == "" {
				return q, status.Errorf(codes.InvalidArgument, "phase %d is no phase of a movie", p)
			}
			m.Values = append(m.Values, name)
		}
		q.Where = append(q.Where, m)
	}
	if v := req.GetRootFolder(); v != "" {
		q.Where = append(q.Where, data.Match{Path: "spec.rootFolderRef", Values: []string{v}})
	}
	if v := req.GetQualityProfile(); v != "" {
		q.Where = append(q.Where, data.Match{Path: "spec.qualityProfileRef", Values: []string{v}})
	}
	switch req.GetOrderBy() {
	case pb.MovieOrder_MOVIE_ORDER_UNSPECIFIED, pb.MovieOrder_MOVIE_ORDER_TITLE:
		q.OrderBy = []data.Order{{Path: "status.metadata.sortTitle", Descending: req.GetDescending()}}
	case pb.MovieOrder_MOVIE_ORDER_YEAR:
		q.OrderBy = []data.Order{{Path: "status.metadata.year", Descending: req.GetDescending(), Numeric: true}}
	case pb.MovieOrder_MOVIE_ORDER_ADDED:
		q.OrderBy = []data.Order{{Path: "metadata.creationTimestamp", Descending: req.GetDescending()}}
	default:
		return q, status.Errorf(codes.InvalidArgument, "order %d is no order of movies", req.GetOrderBy())
	}
	return q, nil
}

// ListMovies implements clustarr.v1.MovieService.
func (s movieService) ListMovies(ctx context.Context, req *pb.ListMoviesRequest) (*pb.ListMoviesResponse, error) {
	q, err := movieQuery(s.namespace, req)
	if err != nil {
		return nil, err
	}
	resp := &pb.ListMoviesResponse{}
	if req.GetIncludeTotal() {
		if resp.Total, err = s.layer.Count(ctx, movieKind, q); err != nil {
			return nil, refusal(err)
		}
	}
	q.Limit, q.Continue = pageSize(req.GetPageSize()), req.GetPageToken()
	var movies []*catalogv1.Movie
	meta, err := s.layer.List(ctx, movieKind, q, func(o data.Object) error {
		m := &catalogv1.Movie{}
		if err := decodeObject(o, m); err != nil {
			return err
		}
		movies = append(movies, m)
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	// The files are read after the list, which may hold a snapshot open.
	for _, m := range movies {
		out, err := s.movie(ctx, m, req.GetIncludeFiles())
		if err != nil {
			return nil, refusal(err)
		}
		resp.Movies = append(resp.Movies, out)
	}
	resp.NextPageToken = meta.Continue
	return resp, nil
}

// CreateMovie implements clustarr.v1.MovieService.
func (s movieService) CreateMovie(ctx context.Context, req *pb.CreateMovieRequest) (*pb.Movie, error) {
	p := req.GetMovie()
	if p == nil {
		return nil, status.Error(codes.InvalidArgument, "the request carries no movie")
	}
	name := p.GetId()
	if name == "" {
		if p.GetTitle() == "" {
			return nil, status.Error(codes.InvalidArgument, "a new movie names its id, or the title its id is made from")
		}
		name = names.Movie(p.GetTitle(), p.GetTmdbId())
	}
	m, err := mapping.NewMovie(p, s.namespace, name)
	if err != nil {
		return nil, refusal(err)
	}
	if req.GetSearchOnAdd() {
		m.Spec.AddOptions.SearchForMovie = new(true)
	}
	if err := s.create(ctx, movieKind, m); err != nil {
		return nil, refusal(err)
	}
	return mapping.Movie(m, nil), nil
}

// patched applies a merge patch to a Movie and answers it as it then stands.
func (s movieService) patched(ctx context.Context, id string, patch []byte, err error) (*pb.Movie, error) {
	if err != nil {
		return nil, refusal(err)
	}
	var m catalogv1.Movie
	if err := s.patch(ctx, movieKind, id, patch, &m); err != nil {
		return nil, refusal(err)
	}
	out, err := s.movie(ctx, &m, true)
	return out, refusal(err)
}

// UpdateMovie implements clustarr.v1.MovieService.
func (s movieService) UpdateMovie(ctx context.Context, req *pb.UpdateMovieRequest) (*pb.Movie, error) {
	patch, err := mapping.MoviePatch(req.GetMovie(), req.GetUpdateMask().GetPaths())
	return s.patched(ctx, req.GetMovie().GetId(), patch, err)
}

// DeleteMovie implements clustarr.v1.MovieService: it asks for the removal,
// which the library-delete controller carries out.
func (s movieService) DeleteMovie(ctx context.Context, req *pb.DeleteMovieRequest) (*pb.DeleteMovieResponse, error) {
	patch, err := mapping.DeletePatch(req.GetDeleteFiles(), req.GetAddExclusion())
	if _, err := s.patched(ctx, req.GetId(), patch, err); err != nil {
		return nil, err
	}
	return &pb.DeleteMovieResponse{}, nil
}

// RefreshMetadata implements clustarr.v1.MovieService.
func (s movieService) RefreshMetadata(ctx context.Context, req *pb.RefreshMovieMetadataRequest) (*pb.Movie, error) {
	patch, err := mapping.RefreshPatch(s.now())
	return s.patched(ctx, req.GetId(), patch, err)
}

// Search implements clustarr.v1.MovieService: a Search request object for
// the Movie, which the search controller acts on, grabbing the best release.
func (s movieService) Search(ctx context.Context, req *pb.SearchMovieRequest) (*pb.SearchMovieResponse, error) {
	var m catalogv1.Movie
	if err := s.read(ctx, movieKind, req.GetId(), &m); err != nil {
		return nil, refusal(err)
	}
	id, err := s.search(ctx, commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: m.Name}, nil)
	if err != nil {
		return nil, refusal(err)
	}
	return &pb.SearchMovieResponse{Search: id}, nil
}
