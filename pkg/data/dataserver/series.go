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
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/fields"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
)

var (
	seriesKind  = catalogv1.GroupVersion.WithKind("Series")
	episodeKind = catalogv1.GroupVersion.WithKind("Episode")
)

// seasonRetries is how often a season's change is made again after another
// writer changed the Series between its read and its patch.
const seasonRetries = 3

// seriesService is clustarr.v1.SeriesService. A Series is a custom
// resource; its seasons are a part of it; its episodes and their files are
// rows of the library store, found by the Series they name.
type seriesService struct {
	pb.UnimplementedSeriesServiceServer
	*Server
}

// GetSeries implements clustarr.v1.SeriesService.
func (s seriesService) GetSeries(ctx context.Context, req *pb.GetSeriesRequest) (*pb.Series, error) {
	var m catalogv1.Series
	if err := s.read(ctx, seriesKind, req.GetId(), &m); err != nil {
		return nil, refusal(err)
	}
	return mapping.Series(&m), nil
}

func seriesQuery(namespace string, req *pb.ListSeriesRequest) (data.Query, error) {
	q := data.Query{Namespace: namespace}
	if text := req.GetQuery(); text != "" {
		q.Search, q.SearchPaths = text, []string{"status.metadata.title"}
	}
	if req.Monitored != nil {
		q.Where = append(q.Where, boolMatch("spec.monitored", req.GetMonitored()))
	}
	if len(req.GetSeriesTypes()) > 0 {
		m := data.Match{Path: "spec.seriesType"}
		for _, t := range req.GetSeriesTypes() {
			name := mapping.SeriesTypeName(t)
			if name == "" {
				return q, status.Errorf(codes.InvalidArgument, "series type %d is no type of series", t)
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
	case pb.SeriesOrder_SERIES_ORDER_UNSPECIFIED, pb.SeriesOrder_SERIES_ORDER_TITLE:
		q.OrderBy = []data.Order{{Path: "status.metadata.sortTitle", Descending: req.GetDescending()}}
	case pb.SeriesOrder_SERIES_ORDER_YEAR:
		q.OrderBy = []data.Order{{Path: "status.metadata.year", Descending: req.GetDescending(), Numeric: true}}
	case pb.SeriesOrder_SERIES_ORDER_ADDED:
		q.OrderBy = []data.Order{{Path: "metadata.creationTimestamp", Descending: req.GetDescending()}}
	case pb.SeriesOrder_SERIES_ORDER_NEXT_AIRING:
		q.OrderBy = []data.Order{{Path: "status.nextAiring", Descending: req.GetDescending()}}
	default:
		return q, status.Errorf(codes.InvalidArgument, "order %d is no order of series", req.GetOrderBy())
	}
	return q, nil
}

// ListSeries implements clustarr.v1.SeriesService.
func (s seriesService) ListSeries(ctx context.Context, req *pb.ListSeriesRequest) (*pb.ListSeriesResponse, error) {
	q, err := seriesQuery(s.namespace, req)
	if err != nil {
		return nil, err
	}
	resp := &pb.ListSeriesResponse{}
	if req.GetIncludeTotal() {
		if resp.Total, err = s.layer.Count(ctx, seriesKind, q); err != nil {
			return nil, refusal(err)
		}
	}
	q.Limit, q.Continue = pageSize(req.GetPageSize()), req.GetPageToken()
	meta, err := s.layer.List(ctx, seriesKind, q, func(o data.Object) error {
		m := &catalogv1.Series{}
		if err := decodeObject(o, m); err != nil {
			return err
		}
		resp.Series = append(resp.Series, mapping.Series(m))
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	resp.NextPageToken = meta.Continue
	return resp, nil
}

// CreateSeries implements clustarr.v1.SeriesService.
func (s seriesService) CreateSeries(ctx context.Context, req *pb.CreateSeriesRequest) (*pb.Series, error) {
	p := req.GetSeries()
	if p == nil {
		return nil, status.Error(codes.InvalidArgument, "the request carries no series")
	}
	name := p.GetId()
	if name == "" {
		if p.GetTitle() == "" {
			return nil, status.Error(codes.InvalidArgument, "a new series names its id, or the title its id is made from")
		}
		name = names.Series(p.GetTitle(), p.GetTvdbId())
	}
	m, err := mapping.NewSeries(p, s.namespace, name)
	if err != nil {
		return nil, refusal(err)
	}
	if req.GetSearchOnAdd() {
		m.Spec.AddOptions.SearchForMissing = new(true)
	}
	if err := s.create(ctx, seriesKind, m); err != nil {
		return nil, refusal(err)
	}
	return mapping.Series(m), nil
}

func (s seriesService) patched(ctx context.Context, id string, patch []byte, err error) (*pb.Series, error) {
	if err != nil {
		return nil, refusal(err)
	}
	var m catalogv1.Series
	if err := s.patch(ctx, seriesKind, id, patch, &m); err != nil {
		return nil, refusal(err)
	}
	return mapping.Series(&m), nil
}

// UpdateSeries implements clustarr.v1.SeriesService.
func (s seriesService) UpdateSeries(ctx context.Context, req *pb.UpdateSeriesRequest) (*pb.Series, error) {
	patch, err := mapping.SeriesPatch(req.GetSeries(), req.GetUpdateMask().GetPaths())
	return s.patched(ctx, req.GetSeries().GetId(), patch, err)
}

// DeleteSeries implements clustarr.v1.SeriesService: it asks for the
// removal, which the library-delete controller carries out.
func (s seriesService) DeleteSeries(ctx context.Context, req *pb.DeleteSeriesRequest) (*pb.DeleteSeriesResponse, error) {
	patch, err := mapping.DeletePatch(req.GetDeleteFiles(), req.GetAddExclusion())
	if _, err := s.patched(ctx, req.GetId(), patch, err); err != nil {
		return nil, err
	}
	return &pb.DeleteSeriesResponse{}, nil
}

// RefreshSeriesMetadata implements clustarr.v1.SeriesService.
func (s seriesService) RefreshSeriesMetadata(ctx context.Context, req *pb.RefreshSeriesMetadataRequest) (*pb.Series, error) {
	patch, err := mapping.RefreshPatch(s.now())
	return s.patched(ctx, req.GetId(), patch, err)
}

// searched asks for a search of what ref names, once the Series (or the
// episode) it names is known to be there.
func (s seriesService) searched(ctx context.Context, ref commonv1.MediaRef, season *int32) (*pb.SearchSeriesResponse, error) {
	id, err := s.search(ctx, ref, season)
	if err != nil {
		return nil, refusal(err)
	}
	return &pb.SearchSeriesResponse{Search: id}, nil
}

// SearchSeries implements clustarr.v1.SeriesService.
func (s seriesService) SearchSeries(ctx context.Context, req *pb.SearchSeriesRequest) (*pb.SearchSeriesResponse, error) {
	var m catalogv1.Series
	if err := s.read(ctx, seriesKind, req.GetId(), &m); err != nil {
		return nil, refusal(err)
	}
	return s.searched(ctx, commonv1.MediaRef{Kind: commonv1.MediaKindSeries, Name: m.Name}, nil)
}

// ListSeasons implements clustarr.v1.SeriesService.
func (s seriesService) ListSeasons(ctx context.Context, req *pb.ListSeasonsRequest) (*pb.ListSeasonsResponse, error) {
	var m catalogv1.Series
	if err := s.read(ctx, seriesKind, req.GetSeries(), &m); err != nil {
		return nil, refusal(err)
	}
	return &pb.ListSeasonsResponse{Seasons: mapping.Seasons(&m)}, nil
}

// season is the season of m a number names, NOT_FOUND when m has none.
func season(m *catalogv1.Series, number int32) (*pb.Season, error) {
	for _, sn := range mapping.Seasons(m) {
		if sn.GetNumber() == number {
			return sn, nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "series %s has no season %d", m.Name, number)
}

// GetSeason implements clustarr.v1.SeriesService.
func (s seriesService) GetSeason(ctx context.Context, req *pb.GetSeasonRequest) (*pb.Season, error) {
	var m catalogv1.Series
	if err := s.read(ctx, seriesKind, req.GetSeries(), &m); err != nil {
		return nil, refusal(err)
	}
	return season(&m, req.GetNumber())
}

// UpdateSeason implements clustarr.v1.SeriesService: the Series' list of
// seasons with this one's monitoring set, patched at the version it was
// read at, and read and patched again when another writer got in between.
func (s seriesService) UpdateSeason(ctx context.Context, req *pb.UpdateSeasonRequest) (*pb.Season, error) {
	want := req.GetSeason()
	if want.GetSeries() == "" || want.GetNumber() < 0 {
		return nil, status.Error(codes.InvalidArgument, "a season is named by its series and its number")
	}
	var err error
	for range seasonRetries {
		var m catalogv1.Series
		if err = s.read(ctx, seriesKind, want.GetSeries(), &m); err != nil {
			break
		}
		if _, err := season(&m, want.GetNumber()); err != nil {
			return nil, err
		}
		var patch []byte
		if patch, err = mapping.SeasonPatch(&m, want.GetNumber(), want.GetMonitored()); err != nil {
			break
		}
		if err = s.patch(ctx, seriesKind, m.Name, patch, &m); err == nil {
			return season(&m, want.GetNumber())
		}
		if !apierrors.IsConflict(err) {
			break
		}
	}
	return nil, refusal(err)
}

// SearchSeason implements clustarr.v1.SeriesService.
func (s seriesService) SearchSeason(ctx context.Context, req *pb.SearchSeasonRequest) (*pb.SearchSeriesResponse, error) {
	var m catalogv1.Series
	if err := s.read(ctx, seriesKind, req.GetSeries(), &m); err != nil {
		return nil, refusal(err)
	}
	if req.GetNumber() < 0 {
		return nil, status.Errorf(codes.InvalidArgument, "season %d is not a season", req.GetNumber())
	}
	n := req.GetNumber()
	return s.searched(ctx, commonv1.MediaRef{Kind: commonv1.MediaKindSeries, Name: m.Name}, &n)
}

// episode maps e with its file.
func (s seriesService) episode(ctx context.Context, e *catalogv1.Episode, withFiles bool) (*pb.Episode, error) {
	var files []*catalogv1.MediaFile
	if withFiles {
		f, err := s.file(ctx, e.Status.FileRef)
		if err != nil {
			return nil, err
		}
		if f != nil {
			files = append(files, f)
		}
	}
	return mapping.Episode(e, files), nil
}

// episodesOf is the query of a Series' episodes, of one season when
// named, in the order of their numbers: by the Series they name, which the
// store indexes.
func episodesOf(namespace, series string, seasonNumber *int32) data.Query {
	q := data.Query{
		Namespace: namespace, Fields: fields.OneTermEqualSelector("spec.seriesRef", series),
		OrderBy: []data.Order{{Path: "spec.seasonNumber", Numeric: true}, {Path: "spec.episodeNumber", Numeric: true}},
	}
	if seasonNumber != nil {
		q.Where = append(q.Where, data.Match{Path: "spec.seasonNumber", Values: []string{strconv.Itoa(int(*seasonNumber))}})
	}
	return q
}

// ListEpisodes implements clustarr.v1.SeriesService.
func (s seriesService) ListEpisodes(ctx context.Context, req *pb.ListEpisodesRequest) (*pb.ListEpisodesResponse, error) {
	if req.GetSeries() == "" {
		return nil, status.Error(codes.InvalidArgument, "episodes are listed by their series")
	}
	q := episodesOf(s.namespace, req.GetSeries(), req.SeasonNumber)
	if req.Monitored != nil {
		q.Where = append(q.Where, boolMatch("spec.monitored", req.GetMonitored()))
	}
	if req.HasFile != nil {
		q.Where = append(q.Where, boolMatch("status.hasFile", req.GetHasFile()))
	}
	if len(req.GetPhases()) > 0 {
		m := data.Match{Path: "status.phase"}
		for _, p := range req.GetPhases() {
			name := mapping.EpisodePhaseName(p)
			if name == "" {
				return nil, status.Errorf(codes.InvalidArgument, "phase %d is no phase of an episode", p)
			}
			m.Values = append(m.Values, name)
		}
		q.Where = append(q.Where, m)
	}
	resp := &pb.ListEpisodesResponse{}
	var err error
	if req.GetIncludeTotal() {
		if resp.Total, err = s.layer.Count(ctx, episodeKind, q); err != nil {
			return nil, refusal(err)
		}
	}
	q.Limit, q.Continue = pageSize(req.GetPageSize()), req.GetPageToken()
	var episodes []*catalogv1.Episode
	meta, err := s.layer.List(ctx, episodeKind, q, func(o data.Object) error {
		e := &catalogv1.Episode{}
		if err := decodeObject(o, e); err != nil {
			return err
		}
		episodes = append(episodes, e)
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	// The files are read after the list, which holds a snapshot open.
	for _, e := range episodes {
		out, err := s.episode(ctx, e, req.GetIncludeFiles())
		if err != nil {
			return nil, refusal(err)
		}
		resp.Episodes = append(resp.Episodes, out)
	}
	resp.NextPageToken = meta.Continue
	return resp, nil
}

// find reads the episode a request names: by its id, or by its series,
// season and number.
func (s seriesService) find(ctx context.Context, id, series string, seasonNumber, episodeNumber int32) (*catalogv1.Episode, error) {
	e := &catalogv1.Episode{}
	if id != "" {
		return e, s.read(ctx, episodeKind, id, e)
	}
	if series == "" {
		return nil, status.Error(codes.InvalidArgument, "an episode is named by its id, or by its series, season and number")
	}
	q := episodesOf(s.namespace, series, &seasonNumber)
	q.Where = append(q.Where, data.Match{Path: "spec.episodeNumber", Values: []string{strconv.Itoa(int(episodeNumber))}})
	q.Limit = 1
	found := false
	if _, err := s.layer.List(ctx, episodeKind, q, func(o data.Object) error {
		found = true
		return decodeObject(o, e)
	}); err != nil {
		return nil, err
	}
	if !found {
		return nil, status.Errorf(codes.NotFound, "series %s has no episode %d of season %d", series, episodeNumber, seasonNumber)
	}
	return e, nil
}

// GetEpisode implements clustarr.v1.SeriesService.
func (s seriesService) GetEpisode(ctx context.Context, req *pb.GetEpisodeRequest) (*pb.Episode, error) {
	e, err := s.find(ctx, req.GetId(), req.GetSeries(), req.GetSeasonNumber(), req.GetEpisodeNumber())
	if err != nil {
		return nil, refusal(err)
	}
	out, err := s.episode(ctx, e, true)
	return out, refusal(err)
}

// UpdateEpisode implements clustarr.v1.SeriesService.
func (s seriesService) UpdateEpisode(ctx context.Context, req *pb.UpdateEpisodeRequest) (*pb.Episode, error) {
	p := req.GetEpisode()
	patch, err := mapping.MonitoredPatch(p.GetMonitored(), p.GetVersion())
	if err != nil {
		return nil, refusal(err)
	}
	var e catalogv1.Episode
	if err := s.patch(ctx, episodeKind, p.GetId(), patch, &e); err != nil {
		return nil, refusal(err)
	}
	out, err := s.episode(ctx, &e, true)
	return out, refusal(err)
}

// SearchEpisode implements clustarr.v1.SeriesService.
func (s seriesService) SearchEpisode(ctx context.Context, req *pb.SearchEpisodeRequest) (*pb.SearchSeriesResponse, error) {
	var e catalogv1.Episode
	if err := s.read(ctx, episodeKind, req.GetId(), &e); err != nil {
		return nil, refusal(err)
	}
	return s.searched(ctx, commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: e.Name}, nil)
}
