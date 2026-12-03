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

package dataserver_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
)

// show is a Series as the library holds one.
type show struct {
	name, title string
	year        int32
	tvdb        int64
	monitored   bool
	kind        catalogv1.SeriesType
	root        string
	next        *time.Time
	// seasons are what a person set; counted what the Series counts.
	seasons []catalogv1.SeasonSpec
	counted []catalogv1.SeasonStatus
}

func (r *rig) addShow(s show) {
	r.t.Helper()
	root := s.root
	if root == "" {
		root = "tv"
	}
	m := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: s.name, Namespace: ns, CreationTimestamp: metav1.NewTime(time.Date(2026, 2, int(s.tvdb%28)+1, 0, 0, 0, 0, time.UTC))},
		Spec: catalogv1.SeriesSpec{
			TvdbID: s.tvdb, Monitored: ptr.To(s.monitored), SeriesType: s.kind, QualityProfileRef: "hd", RootFolderRef: root,
			Seasons: s.seasons,
		},
	}
	require.NoError(r.t, r.api.Create(r.t.Context(), m))
	m.Status = catalogv1.SeriesStatus{
		Phase: catalogv1.SeriesPhaseReady, Seasons: s.counted,
		Metadata: &catalogv1.SeriesMetadata{
			Title: s.title, SortTitle: s.title, Year: s.year,
			SeasonTitles: []catalogv1.SeasonTitle{{Season: 1, Title: "The First"}},
		},
	}
	if s.next != nil {
		m.Status.NextAiring = ptr.To(metav1.NewTime(*s.next))
	}
	require.NoError(r.t, r.api.Status().Update(r.t.Context(), m))
}

func (r *rig) show(name string) *catalogv1.Series {
	r.t.Helper()
	var m catalogv1.Series
	require.NoError(r.t, r.api.Get(r.t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &m))
	return &m
}

// addEpisode puts an episode row in the library store as the Series'
// controller and the loop would have left it.
func (r *rig) addEpisode(series string, season, number int32, monitored bool, phase catalogv1.EpisodePhase, file string) string {
	r.t.Helper()
	ctx := r.t.Context()
	name := fmt.Sprintf("%s-s%02de%02d", series, season, number)
	e := &catalogv1.Episode{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1.EpisodeSpec{SeriesRef: series, SeasonNumber: season, EpisodeNumber: number, Monitored: ptr.To(monitored)},
	}
	require.NoError(r.t, r.api.Create(ctx, e))
	require.NoError(r.t, r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, e))
	e.Status.Phase, e.Status.Title, e.Status.HasFile = phase, fmt.Sprintf("Chapter %d.%d", season, number), file != ""
	if file != "" {
		e.Status.FileRef = &file
	}
	require.NoError(r.t, r.api.Status().Update(ctx, e))
	return name
}

func showIDs(in []*pb.Series) []string {
	out := []string{}
	for _, m := range in {
		out = append(out, m.GetId())
	}
	return out
}

func episodeIDs(in []*pb.Episode) []string {
	out := []string{}
	for _, e := range in {
		out = append(out, e.GetId())
	}
	return out
}

// TestASeriesIsReadDownToItsEpisodesAndTheirFiles (ADR-0028, the design's
// §3A): a Series is a custom resource, its seasons a part of it, and its
// episodes and their files rows of the library store. The service answers
// the three as a tree: the Series' seasons, a season's episodes in the
// order of their numbers, an episode by its id or by where it stands, and
// an episode's file with it.
func TestASeriesIsReadDownToItsEpisodesAndTheirFiles(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	r.addShow(show{
		name: "the-wire", title: "The Wire", year: 2002, tvdb: 79126, monitored: true,
		seasons: []catalogv1.SeasonSpec{{Number: 0, Monitored: ptr.To(false)}},
		counted: []catalogv1.SeasonStatus{{Number: 1, Monitored: true, EpisodeCount: 3, EpisodeFileCount: 1}, {Number: 2, Monitored: true, EpisodeCount: 2}},
	})
	r.addShow(show{name: "treme", title: "Treme", year: 2010, tvdb: 121361, monitored: true})
	// Out of order, as rows are written.
	r.addEpisode("the-wire", 2, 1, true, catalogv1.EpisodePhaseWanted, "")
	r.addEpisode("the-wire", 1, 10, true, catalogv1.EpisodePhaseWanted, "")
	r.addEpisode("the-wire", 1, 2, false, catalogv1.EpisodePhaseUnmonitored, "")
	first := r.addEpisode("the-wire", 1, 1, true, catalogv1.EpisodePhaseImported, "wire-s01e01-file")
	r.addEpisode("the-wire", 2, 2, true, catalogv1.EpisodePhaseUnaired, "")
	r.addEpisode("treme", 1, 1, true, catalogv1.EpisodePhaseWanted, "")
	require.NoError(t, r.api.Create(ctx, &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "wire-s01e01-file", Namespace: ns},
		Spec: catalogv1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: first},
			Path:     "/data/media/tv/The Wire/Season 01/The Wire - S01E01.mp4", SizeBytes: 2 << 30,
			Quality: commonv1.Quality{Name: "WEBDL-1080p", Source: commonv1.SourceWebDL, Resolution: 1080},
		},
	}))

	// The Series' own seasons are what a person set; its seasons as they
	// stand -- the ones it counts and the one a person set, in order -- are
	// listed of it.
	got, err := r.c.Series.GetSeries(ctx, &pb.GetSeriesRequest{Id: "the-wire"})
	require.NoError(t, err)
	assert.Equal(t, "The Wire", got.GetMetadata().GetTitle())
	require.Len(t, got.GetState().GetSeasons(), 2)
	seasons, err := r.c.Series.ListSeasons(ctx, &pb.ListSeasonsRequest{Series: "the-wire"})
	require.NoError(t, err)
	require.Len(t, seasons.GetSeasons(), 3)
	assert.Equal(t, []int32{0, 1, 2}, []int32{seasons.GetSeasons()[0].GetNumber(), seasons.GetSeasons()[1].GetNumber(), seasons.GetSeasons()[2].GetNumber()})
	assert.False(t, seasons.GetSeasons()[0].GetMonitored())
	one, err := r.c.Series.GetSeason(ctx, &pb.GetSeasonRequest{Series: "the-wire", Number: 1})
	require.NoError(t, err)
	assert.Equal(t, "The First", one.GetTitle())
	assert.Equal(t, int32(3), one.GetEpisodeCount())
	assert.Equal(t, int32(1), one.GetEpisodeFileCount())
	assert.True(t, one.GetMonitored())
	_, err = r.c.Series.GetSeason(ctx, &pb.GetSeasonRequest{Series: "the-wire", Number: 7})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = r.c.Series.ListSeasons(ctx, &pb.ListSeasonsRequest{Series: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// A Series' episodes, and no other's, by season then number: 10 after 2.
	all, err := r.c.Series.ListEpisodes(ctx, &pb.ListEpisodesRequest{Series: "the-wire", IncludeTotal: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"the-wire-s01e01", "the-wire-s01e02", "the-wire-s01e10", "the-wire-s02e01", "the-wire-s02e02"}, episodeIDs(all.GetEpisodes()))
	assert.Equal(t, int64(5), all.GetTotal())
	assert.Empty(t, all.GetEpisodes()[0].GetFiles(), "a list carries no files unless asked")
	assert.Equal(t, "Chapter 1.1", all.GetEpisodes()[0].GetTitle())

	two, err := r.c.Series.ListEpisodes(ctx, &pb.ListEpisodesRequest{Series: "the-wire", SeasonNumber: ptr.To(int32(2))})
	require.NoError(t, err)
	assert.Equal(t, []string{"the-wire-s02e01", "the-wire-s02e02"}, episodeIDs(two.GetEpisodes()))

	for name, c := range map[string]struct {
		req  *pb.ListEpisodesRequest
		want []string
	}{
		"with a file":   {&pb.ListEpisodesRequest{HasFile: ptr.To(true)}, []string{"the-wire-s01e01"}},
		"unmonitored":   {&pb.ListEpisodesRequest{Monitored: ptr.To(false)}, []string{"the-wire-s01e02"}},
		"by phase":      {&pb.ListEpisodesRequest{Phases: []pb.EpisodePhase{pb.EpisodePhase_EPISODE_PHASE_WANTED, pb.EpisodePhase_EPISODE_PHASE_UNAIRED}}, []string{"the-wire-s01e10", "the-wire-s02e01", "the-wire-s02e02"}},
		"missing in s1": {&pb.ListEpisodesRequest{SeasonNumber: ptr.To(int32(1)), HasFile: ptr.To(false), Monitored: ptr.To(true)}, []string{"the-wire-s01e10"}},
	} {
		c.req.Series = "the-wire"
		got, err := r.c.Series.ListEpisodes(ctx, c.req)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, episodeIDs(got.GetEpisodes()), name)
	}

	// A page at a time, nothing twice or missing.
	var paged []string
	token := ""
	for range 4 {
		page, err := r.c.Series.ListEpisodes(ctx, &pb.ListEpisodesRequest{Series: "the-wire", PageSize: 2, PageToken: token, IncludeFiles: true})
		require.NoError(t, err)
		paged = append(paged, episodeIDs(page.GetEpisodes())...)
		if len(paged) <= 2 {
			require.Len(t, page.GetEpisodes()[0].GetFiles(), 1, "the first episode carries its file when asked")
		}
		if token = page.GetNextPageToken(); token == "" {
			break
		}
	}
	assert.Equal(t, episodeIDs(all.GetEpisodes()), paged)

	// One episode, by its id or by where it stands, with its file.
	byID, err := r.c.Series.GetEpisode(ctx, &pb.GetEpisodeRequest{Id: first})
	require.NoError(t, err)
	require.Len(t, byID.GetFiles(), 1)
	assert.Equal(t, int32(1080), byID.GetFiles()[0].GetQuality().GetResolution())
	assert.Equal(t, pb.EpisodePhase_EPISODE_PHASE_IMPORTED, byID.GetState().GetPhase())
	byNumber, err := r.c.Series.GetEpisode(ctx, &pb.GetEpisodeRequest{Series: "the-wire", SeasonNumber: 1, EpisodeNumber: 10})
	require.NoError(t, err)
	assert.Equal(t, "the-wire-s01e10", byNumber.GetId())
	_, err = r.c.Series.GetEpisode(ctx, &pb.GetEpisodeRequest{Series: "the-wire", SeasonNumber: 1, EpisodeNumber: 3})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = r.c.Series.GetEpisode(ctx, &pb.GetEpisodeRequest{Series: "treme", SeasonNumber: 1, EpisodeNumber: 10})
	assert.Equal(t, codes.NotFound, status.Code(err), "another series' episode is not this one's: %v", err)
	_, err = r.c.Series.GetEpisode(ctx, &pb.GetEpisodeRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	// With no series, every episode, every series'; a season names none
	// without its series.
	every, err := r.c.Series.ListEpisodes(ctx, &pb.ListEpisodesRequest{PageSize: 500, IncludeTotal: true})
	require.NoError(t, err)
	assert.EqualValues(t, all.GetTotal()+1, every.GetTotal(), "the wire's and treme's")
	assert.Len(t, every.GetEpisodes(), int(every.GetTotal()))
	_, err = r.c.Series.ListEpisodes(ctx, &pb.ListEpisodesRequest{SeasonNumber: ptr.To(int32(1))})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	// An episode's monitoring is what a person sets of it: the row's spec,
	// its status left as the loop wrote it.
	changed, err := r.c.Series.UpdateEpisode(ctx, &pb.UpdateEpisodeRequest{Episode: &pb.Episode{Id: first, Monitored: ptr.To(false), Title: "ignored"}})
	require.NoError(t, err)
	assert.False(t, changed.GetMonitored())
	assert.Equal(t, "Chapter 1.1", changed.GetTitle())
	var e catalogv1.Episode
	require.NoError(t, r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: first}, &e))
	assert.False(t, ptr.Deref(e.Spec.Monitored, true))
	assert.Equal(t, catalogv1.EpisodePhaseImported, e.Status.Phase)
	_, err = r.c.Series.UpdateEpisode(ctx, &pb.UpdateEpisodeRequest{Episode: &pb.Episode{Id: first, Monitored: ptr.To(true), Version: "1"}})
	assert.Equal(t, codes.Aborted, status.Code(err), "an update read at an older version is refused: %v", err)
	_, err = r.c.Series.UpdateEpisode(ctx, &pb.UpdateEpisodeRequest{Episode: &pb.Episode{Id: "nothing"}})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// A search of one episode is a Search request object naming it.
	found, err := r.c.Series.SearchEpisode(ctx, &pb.SearchEpisodeRequest{Id: first})
	require.NoError(t, err)
	var search catalogv1.Search
	require.NoError(t, r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: found.GetSearch()}, &search))
	assert.Equal(t, &commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: first}, search.Spec.MediaRef)
	assert.Nil(t, search.Spec.Season)
	_, err = r.c.Series.SearchEpisode(ctx, &pb.SearchEpisodeRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
}

// TestSeriesAreListedByFilterInOrder (§3A): a list of Series is filtered
// by title, monitored, type, root folder and profile, and ordered by
// title, year, when added or what airs next.
func TestSeriesAreListedByFilterInOrder(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	soon, later := time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC), time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)
	r.addShow(show{name: "the-wire", title: "The Wire", year: 2002, tvdb: 79126, monitored: true})
	r.addShow(show{name: "frieren", title: "Frieren", year: 2023, tvdb: 424536, monitored: true, kind: catalogv1.SeriesTypeAnime, root: "anime", next: &later})
	r.addShow(show{name: "the-daily-show", title: "The Daily Show", year: 1996, tvdb: 71256, monitored: false, kind: catalogv1.SeriesTypeDaily, next: &soon})
	r.addShow(show{name: "treme", title: "Treme", year: 2010, tvdb: 121361, monitored: true, kind: catalogv1.SeriesTypeStandard})

	for name, c := range map[string]struct {
		req  *pb.ListSeriesRequest
		want []string
	}{
		"by title":      {&pb.ListSeriesRequest{}, []string{"frieren", "the-daily-show", "the-wire", "treme"}},
		"by year, down": {&pb.ListSeriesRequest{OrderBy: pb.SeriesOrder_SERIES_ORDER_YEAR, Descending: true}, []string{"frieren", "treme", "the-wire", "the-daily-show"}},
		"when added":    {&pb.ListSeriesRequest{OrderBy: pb.SeriesOrder_SERIES_ORDER_ADDED}, []string{"frieren", "treme", "the-daily-show", "the-wire"}},
		"titled":        {&pb.ListSeriesRequest{Query: "the"}, []string{"the-daily-show", "the-wire"}},
		"unmonitored":   {&pb.ListSeriesRequest{Monitored: ptr.To(false)}, []string{"the-daily-show"}},
		"anime":         {&pb.ListSeriesRequest{SeriesTypes: []pb.SeriesType{pb.SeriesType_SERIES_TYPE_ANIME}}, []string{"frieren"}},
		"anime or daily": {
			&pb.ListSeriesRequest{SeriesTypes: []pb.SeriesType{pb.SeriesType_SERIES_TYPE_ANIME, pb.SeriesType_SERIES_TYPE_DAILY}},
			[]string{"frieren", "the-daily-show"},
		},
		"in a root": {&pb.ListSeriesRequest{RootFolder: "anime"}, []string{"frieren"}},
		"a profile": {&pb.ListSeriesRequest{QualityProfile: "uhd"}, []string{}},
	} {
		got, err := r.c.Series.ListSeries(ctx, c.req)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, showIDs(got.GetSeries()), name)
	}

	// What airs next first, among the Series with something to air.
	next, err := r.c.Series.ListSeries(ctx, &pb.ListSeriesRequest{OrderBy: pb.SeriesOrder_SERIES_ORDER_NEXT_AIRING, PageSize: 2, IncludeTotal: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"the-daily-show", "frieren"}, showIDs(next.GetSeries()))
	assert.Equal(t, int64(4), next.GetTotal())
	assert.NotEmpty(t, next.GetNextPageToken())

	_, err = r.c.Series.ListSeries(ctx, &pb.ListSeriesRequest{OrderBy: pb.SeriesOrder(99)})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	_, err = r.c.Series.ListSeries(ctx, &pb.ListSeriesRequest{SeriesTypes: []pb.SeriesType{pb.SeriesType(99)}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}

// TestASeriesIsAddedChangedAndRemovedThroughItsService (§3A): a create
// makes the Series a person would have added, named as every other adder
// names it; an update changes what its mask names; a season's monitoring
// is the Series' list of seasons with that one set; a search of the Series
// or of one season, a refresh and a removal are the request object or the
// annotation their controllers act on.
func TestASeriesIsAddedChangedAndRemovedThroughItsService(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()

	made, err := r.c.Series.CreateSeries(ctx, &pb.CreateSeriesRequest{
		Series: &pb.Series{
			Metadata: &pb.SeriesMetadata{Title: "The Wire"}, TvdbId: 79126, Monitored: ptr.To(true), SeasonFolder: ptr.To(true),
			QualityProfile: "hd", RootFolder: "tv",
			SeriesType: pb.SeriesType_SERIES_TYPE_STANDARD, SubtitleProfile: ptr.To("english"),
		},
		SearchOnAdd: true,
	})
	require.NoError(t, err)
	id := names.Series("The Wire", 79126)
	assert.Equal(t, id, made.GetId(), "named as the scanner and the import lists name it")
	assert.Equal(t, catalogv1.SeriesSpec{
		TvdbID: 79126, Monitored: ptr.To(true), SeasonFolder: ptr.To(true), SeriesType: catalogv1.SeriesTypeStandard,
		QualityProfileRef: "hd", RootFolderRef: "tv", SubtitleProfileRef: ptr.To("english"),
		AddOptions: catalogv1.SeriesAddOptions{SearchForMissing: ptr.To(true)},
	}, r.show(id).Spec)

	_, err = r.c.Series.CreateSeries(ctx, &pb.CreateSeriesRequest{Series: &pb.Series{Metadata: &pb.SeriesMetadata{Title: "The Wire"}, TvdbId: 79126, QualityProfile: "hd", RootFolder: "tv"}})
	assert.Equal(t, codes.AlreadyExists, status.Code(err), "%v", err)
	// What only a controller writes makes nothing of a new Series; the
	// seasons a person sets are its settings.
	stated, err := r.c.Series.CreateSeries(ctx, &pb.CreateSeriesRequest{Series: &pb.Series{
		Id: "x", TvdbId: 1, Seasons: []*pb.SeasonSpec{{Number: 1, Monitored: ptr.To(false)}}, State: &pb.SeriesState{EpisodeCount: 3},
	}})
	require.NoError(t, err)
	assert.Zero(t, stated.GetState().GetEpisodeCount(), "a state is output only")
	assert.Equal(t, []catalogv1.SeasonSpec{{Number: 1, Monitored: ptr.To(false)}}, r.show("x").Spec.Seasons)
	_, err = r.c.Series.CreateSeries(ctx, &pb.CreateSeriesRequest{Series: &pb.Series{Id: "y", Metadata: &pb.SeriesMetadata{Title: "X"}}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "no TVDB id: %v", err)
	_, err = r.c.Series.CreateSeries(ctx, &pb.CreateSeriesRequest{Series: &pb.Series{TvdbId: 2}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "no id and no title to make one from: %v", err)

	changed, err := r.c.Series.UpdateSeries(ctx, &pb.UpdateSeriesRequest{
		Series:     &pb.Series{Id: id, Monitored: ptr.To(false), SeriesType: pb.SeriesType_SERIES_TYPE_ANIME, RootFolder: "ignored"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"monitored", "series_type", "subtitle_profile"}},
	})
	require.NoError(t, err)
	assert.False(t, changed.GetMonitored())
	assert.Equal(t, pb.SeriesType_SERIES_TYPE_ANIME, changed.GetSeriesType())
	m := r.show(id)
	assert.Equal(t, catalogv1.SeriesTypeAnime, m.Spec.SeriesType)
	assert.Equal(t, "tv", m.Spec.RootFolderRef, "a field outside the mask is left as it was")
	assert.Nil(t, m.Spec.SubtitleProfileRef, "a reference set to nothing is cleared")
	_, err = r.c.Series.UpdateSeries(ctx, &pb.UpdateSeriesRequest{
		Series: &pb.Series{Id: id, Metadata: &pb.SeriesMetadata{Title: "Cold"}}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"metadata"}},
	})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "its metadata is the provider's: %v", err)
	_, err = r.c.Series.UpdateSeries(ctx, &pb.UpdateSeriesRequest{
		Series: &pb.Series{Id: id, Monitored: ptr.To(true), Version: "1"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"monitored"}},
	})
	assert.Equal(t, codes.Aborted, status.Code(err), "an update read at an older version is refused: %v", err)

	// The Series counts two seasons; a person sets one of them, then
	// another: each change keeps what was set before it.
	m.Status.Seasons = []catalogv1.SeasonStatus{{Number: 1, Monitored: true, EpisodeCount: 13}, {Number: 2, Monitored: true, EpisodeCount: 12}}
	require.NoError(t, r.api.Status().Update(ctx, m))
	two, err := r.c.Series.UpdateSeason(ctx, &pb.UpdateSeasonRequest{Season: &pb.Season{Series: id, Number: 2, Monitored: false}})
	require.NoError(t, err)
	assert.False(t, two.GetMonitored())
	assert.Equal(t, int32(12), two.GetEpisodeCount(), "the answer is the season as it then stands")
	_, err = r.c.Series.UpdateSeason(ctx, &pb.UpdateSeasonRequest{Season: &pb.Season{Series: id, Number: 1, Monitored: false}})
	require.NoError(t, err)
	_, err = r.c.Series.UpdateSeason(ctx, &pb.UpdateSeasonRequest{Season: &pb.Season{Series: id, Number: 2, Monitored: true}})
	require.NoError(t, err)
	m = r.show(id)
	assert.Equal(t, []catalogv1.SeasonSpec{{Number: 1, Monitored: ptr.To(false)}, {Number: 2, Monitored: ptr.To(true)}}, m.Spec.Seasons)
	assert.Len(t, m.Status.Seasons, 2, "the Series' own count is not a person's to change")
	_, err = r.c.Series.UpdateSeason(ctx, &pb.UpdateSeasonRequest{Season: &pb.Season{Series: id, Number: 9, Monitored: true}})
	assert.Equal(t, codes.NotFound, status.Code(err), "a season the Series has not: %v", err)
	assert.Len(t, r.show(id).Spec.Seasons, 2)
	_, err = r.c.Series.UpdateSeason(ctx, &pb.UpdateSeasonRequest{Season: &pb.Season{Number: 1}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	// A search of the Series, and of one season of it.
	var search catalogv1.Search
	found, err := r.c.Series.SearchSeries(ctx, &pb.SearchSeriesRequest{Id: id})
	require.NoError(t, err)
	require.NoError(t, r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: found.GetSearch()}, &search))
	assert.Equal(t, &commonv1.MediaRef{Kind: commonv1.MediaKindSeries, Name: id}, search.Spec.MediaRef)
	assert.Nil(t, search.Spec.Season)
	assert.True(t, search.Spec.GrabBest)
	assert.Equal(t, dataserver.OriginAPI, search.Labels[clustarrv1.LabelOrigin])
	found, err = r.c.Series.SearchSeason(ctx, &pb.SearchSeasonRequest{Series: id, Number: 2})
	require.NoError(t, err)
	search = catalogv1.Search{}
	require.NoError(t, r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: found.GetSearch()}, &search))
	assert.Equal(t, &commonv1.MediaRef{Kind: commonv1.MediaKindSeries, Name: id}, search.Spec.MediaRef)
	assert.Equal(t, ptr.To(int32(2)), search.Spec.Season)
	_, err = r.c.Series.SearchSeries(ctx, &pb.SearchSeriesRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	_, err = r.c.Series.RefreshSeriesMetadata(ctx, &pb.RefreshSeriesMetadataRequest{Id: id})
	require.NoError(t, err)
	assert.Equal(t, "1796200000", r.show(id).Annotations[catalogv1.AnnotationRefreshMetadata])

	_, err = r.c.Series.DeleteSeries(ctx, &pb.DeleteSeriesRequest{Id: id})
	require.NoError(t, err)
	assert.Equal(t, catalogv1.DeleteRecords, r.show(id).Annotations[catalogv1.AnnotationDelete])
	got, err := r.c.Series.GetSeries(ctx, &pb.GetSeriesRequest{Id: id})
	require.NoError(t, err)
	assert.True(t, got.GetState().GetDeleteRequested())
}
