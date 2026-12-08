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
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	k8sscheme "sigs.k8s.io/controller-runtime/pkg/scheme"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	subtitlev1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	transcodev1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/pb"
	libstore "github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/names"
	"github.com/mediactl/clustarr/test/librarytest"
)

const ns = "media"

var asked = time.Unix(1796200000, 0)

// statusKinds are the custom resources whose status is its own
// subresource, as every kind's is in a cluster: a write of the main
// resource leaves it alone.
var statusKinds = []client.Object{
	&catalogv1.Movie{}, &catalogv1.Series{}, &catalogv1.RootFolder{}, &catalogv1.PlexCollection{}, &catalogv1.PlexHubLayout{},
	&catalogv1.QualityProfile{}, &catalogv1.DelayProfile{}, &transcodev1.TranscodeProfile{}, &subtitlev1.SubtitleProfile{},
	&catalogv1.OverlayProfile{}, &catalogv1.MetadataProvider{}, &subtitlev1.SubtitleProvider{}, &catalogv1.ImportList{},
	&catalogv1.ImportExclusion{}, &catalogv1.BacklogSearch{}, &catalogv1.LibraryScan{},
	&indexv1.Indexer{}, &indexv1.IndexerDefinition{}, &indexv1.IndexerProxy{}, &downloadv1.DownloadClient{},
	&catalogv1.Search{}, &catalogv1.Comic{}, &catalogv1.Artist{}, &catalogv1.Author{},
	&clustarrv1.IPTVProvider{}, &clustarrv1.IPTVChannel{},
}

// rig is the data service as the manager serves it, in one process: the
// manager's client (the apiserver stood for by a fake, and the library
// store when asked for), the layer, the typed services on an in-memory
// listener, and a client of them.
type rig struct {
	t *testing.T
	// api is the manager's client: what the test builds the library with
	// and reads back what a call wrote.
	api client.Client
	// kube is the apiserver alone, under api's routing to the store.
	kube client.Client
	c    *dataclient.Client
	// informers stand for the manager's cache: a test hands them the
	// changes of a custom resource a watch is to see.
	informers *informertest.FakeInformers
}

// newRig builds the rig. withStore runs it over a real Postgres, where a
// Movie's files are (the test is skipped without one).
func newRig(t *testing.T, withStore bool, token, clientToken string) *rig {
	t.Helper()
	return newRigOf(t, withStore, nil, nil, token, clientToken)
}

// newRigOf is newRig with the store's kinds given -- nil is the build's
// (library.Embedded) -- and, when wrap is set, the manager's client as wrap
// makes it of the store's (a test that counts the store's reads).
func newRigOf(t *testing.T, withStore bool, schemas libstore.Schemas, wrap func(*readwrite.Client) client.Client, token, clientToken string) *rig {
	t.Helper()
	scheme := runtime.NewScheme()
	var groups []string
	for _, b := range []*k8sscheme.Builder{
		catalogv1.SchemeBuilder, transcodev1.SchemeBuilder, subtitlev1.SchemeBuilder, indexv1.SchemeBuilder, downloadv1.SchemeBuilder,
		clustarrv1.SchemeBuilder,
	} {
		require.NoError(t, b.AddToScheme(scheme))
		groups = append(groups, b.GroupVersion.Group)
	}
	var api client.Client = fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(statusKinds...).Build()
	kube := api
	informers := &informertest.FakeInformers{Scheme: scheme}
	o := data.Options{Client: api, Groups: groups, Informers: informers}
	if withStore {
		st := librarytest.Start(t).Store(t, schemas)
		rw := readwrite.NewClient(api, st, false, "clustarr")
		api = rw
		if wrap != nil {
			api = wrap(rw)
		}
		o.Client, o.Store = api, st
	}
	layer, err := data.New(o)
	require.NoError(t, err)
	go func() { _ = layer.Start(t.Context()) }()
	lis := bufconn.Listen(1 << 20)
	served := make(chan error, 1)
	go func() {
		served <- dataserver.Serve(t.Context(), lis, layer, dataserver.Options{Token: token, Namespace: ns, Now: func() time.Time { return asked }})
	}()
	t.Cleanup(func() { <-served })
	c, err := dataclient.Dial("passthrough:///data", dataclient.Options{
		Token:       clientToken,
		DialOptions: []grpc.DialOption{grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) })},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return &rig{t: t, api: api, kube: kube, c: c, informers: informers}
}

// film is a Movie as the library holds one: what a person set, and what
// the provider and the controllers wrote.
type film struct {
	name, title string
	year        int32
	tmdb        int64
	monitored   bool
	phase       catalogv1.MoviePhase
	file        string
}

// add puts a Movie in the library as a controller would have left it.
func (r *rig) add(f film) {
	r.t.Helper()
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: f.name, Namespace: ns, CreationTimestamp: metav1.NewTime(time.Date(2026, 1, int(f.year%28)+1, 0, 0, 0, 0, time.UTC))},
		Spec:       catalogv1.MovieSpec{TmdbID: f.tmdb, Monitored: ptr.To(f.monitored), QualityProfileRef: "hd", RootFolderRef: "movies"},
	}
	require.NoError(r.t, r.api.Create(r.t.Context(), m))
	m.Status = catalogv1.MovieStatus{
		Phase: f.phase, HasFile: f.file != "",
		Metadata: &catalogv1.MovieMetadata{Title: f.title, SortTitle: f.title, Year: f.year, ExternalIDs: map[string]string{"imdb": "tt" + f.name}},
	}
	if f.file != "" {
		m.Status.FileRef = &f.file
	}
	require.NoError(r.t, r.api.Status().Update(r.t.Context(), m))
}

func (r *rig) stored(name string) *catalogv1.Movie {
	r.t.Helper()
	var m catalogv1.Movie
	require.NoError(r.t, r.api.Get(r.t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &m))
	return &m
}

func ids(movies []*pb.Movie) []string {
	out := []string{}
	for _, m := range movies {
		out = append(out, m.GetId())
	}
	return out
}

var library = []film{
	{name: "heat", title: "Heat", year: 1995, tmdb: 949, monitored: true, phase: catalogv1.MoviePhaseImported, file: "heat-file"},
	{name: "ronin", title: "Ronin", year: 1998, tmdb: 8195, monitored: true, phase: catalogv1.MoviePhaseWanted},
	{name: "thief", title: "Thief", year: 1981, tmdb: 11524, monitored: false, phase: catalogv1.MoviePhaseUnmonitored},
	{name: "collateral", title: "Collateral", year: 2004, tmdb: 1538, monitored: true, phase: catalogv1.MoviePhaseDownloading},
	{name: "the-insider", title: "The Insider", year: 1999, tmdb: 9008, monitored: true, phase: catalogv1.MoviePhaseImported, file: "insider-file"},
}

// TestAMovieIsOneMessageWithItsFile (ADR-0028, the design's §3A): a Movie
// is a custom resource and its file a row of the library store; GetMovie
// answers both as one message that is the film, with what the probe read of
// its file, and a list carries the files only when asked. A Movie that is
// not there is NOT_FOUND.
func TestAMovieIsOneMessageWithItsFile(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	r.add(library[0])
	r.add(library[1])
	require.NoError(t, r.api.Create(ctx, &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "heat-file", Namespace: ns},
		Spec: catalogv1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"},
			Path:     "/data/media/movies/Heat (1995)/Heat (1995).mp4", SizeBytes: 9 << 30,
			Quality: commonv1.Quality{Name: "Bluray-1080p", Source: commonv1.SourceBluray, Resolution: 1080},
		},
	}))
	var mf catalogv1.MediaFile
	require.NoError(t, r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: "heat-file"}, &mf))
	mf.Status.MediaInfo = &commonv1.MediaInfo{
		Container: "mp4", VideoCodec: "hevc", Width: 1920, Height: 800,
		Audio: []commonv1.AudioStream{{Codec: "eac3", Language: "en", Channels: 6}},
	}
	require.NoError(t, r.api.Status().Update(ctx, &mf))

	got, err := r.c.Movies.GetMovie(ctx, &pb.GetMovieRequest{Id: "heat"})
	require.NoError(t, err)
	assert.Equal(t, "Heat", got.GetMetadata().GetTitle())
	assert.Equal(t, int32(1995), got.GetMetadata().GetYear())
	assert.Equal(t, pb.MoviePhase_MOVIE_PHASE_IMPORTED, got.GetState().GetPhase())
	require.Len(t, got.GetFiles(), 1, "the Movie carries its file")
	f := got.GetFiles()[0]
	assert.Equal(t, "/data/media/movies/Heat (1995)/Heat (1995).mp4", f.GetPath())
	assert.Equal(t, int32(1080), f.GetQuality().GetResolution())
	assert.Equal(t, "hevc", f.GetMediaInfo().GetVideoCodec())
	assert.Equal(t, int32(6), f.GetMediaInfo().GetAudio()[0].GetChannels())

	none, err := r.c.Movies.GetMovie(ctx, &pb.GetMovieRequest{Id: "ronin"})
	require.NoError(t, err)
	assert.Empty(t, none.GetFiles(), "a Movie with no file has none")

	list, err := r.c.Movies.ListMovies(ctx, &pb.ListMoviesRequest{})
	require.NoError(t, err)
	require.Equal(t, []string{"heat", "ronin"}, ids(list.GetMovies()))
	assert.Empty(t, list.GetMovies()[0].GetFiles(), "a list carries no files unless asked")
	list, err = r.c.Movies.ListMovies(ctx, &pb.ListMoviesRequest{IncludeFiles: true})
	require.NoError(t, err)
	require.Len(t, list.GetMovies()[0].GetFiles(), 1)

	_, err = r.c.Movies.GetMovie(ctx, &pb.GetMovieRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = r.c.Movies.GetMovie(ctx, &pb.GetMovieRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}

// TestMoviesAreListedByFilterInOrderAPageAtATime (§3A): a list is filtered
// by what a person asks of a library -- a title, monitored, has a file, a
// phase -- ordered by title, year or when added, and read a page at a time
// with nothing twice or missing; its total counts every Movie the filter
// picks.
func TestMoviesAreListedByFilterInOrderAPageAtATime(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	for _, f := range library {
		r.add(f)
	}
	list := func(req *pb.ListMoviesRequest) *pb.ListMoviesResponse {
		t.Helper()
		resp, err := r.c.Movies.ListMovies(ctx, req)
		require.NoError(t, err)
		return resp
	}

	assert.Equal(t, []string{"collateral", "heat", "ronin", "the-insider", "thief"}, ids(list(&pb.ListMoviesRequest{}).GetMovies()), "by title")
	assert.Equal(t, []string{"collateral", "the-insider", "ronin", "heat", "thief"},
		ids(list(&pb.ListMoviesRequest{OrderBy: pb.MovieOrder_MOVIE_ORDER_YEAR, Descending: true}).GetMovies()), "by year, newest first")

	assert.Equal(t, []string{"the-insider"}, ids(list(&pb.ListMoviesRequest{Query: "INSIDER"}).GetMovies()))
	assert.Equal(t, []string{"thief"}, ids(list(&pb.ListMoviesRequest{Monitored: ptr.To(false)}).GetMovies()))
	assert.Equal(t, []string{"heat", "the-insider"}, ids(list(&pb.ListMoviesRequest{HasFile: ptr.To(true)}).GetMovies()))
	assert.Equal(t, []string{"collateral", "ronin", "thief"}, ids(list(&pb.ListMoviesRequest{HasFile: ptr.To(false)}).GetMovies()),
		"a Movie with no file is one whose status says nothing of one")
	assert.Equal(t, []string{"collateral", "ronin"}, ids(list(&pb.ListMoviesRequest{
		Phases: []pb.MoviePhase{pb.MoviePhase_MOVIE_PHASE_WANTED, pb.MoviePhase_MOVIE_PHASE_DOWNLOADING},
	}).GetMovies()))
	assert.Equal(t, []string{"ronin"}, ids(list(&pb.ListMoviesRequest{HasFile: ptr.To(false), Monitored: ptr.To(true), Query: "ro"}).GetMovies()),
		"every filter must hold")
	assert.Empty(t, list(&pb.ListMoviesRequest{RootFolder: "elsewhere"}).GetMovies())

	// Pages of two by year, to the end, with the filter's total.
	var paged []string
	req := &pb.ListMoviesRequest{PageSize: 2, OrderBy: pb.MovieOrder_MOVIE_ORDER_YEAR, Monitored: ptr.To(true), IncludeTotal: true}
	for pages := 0; ; pages++ {
		require.Less(t, pages, 4)
		resp := list(req)
		assert.Equal(t, int64(4), resp.GetTotal(), "the total is the filter's, not the page's")
		paged = append(paged, ids(resp.GetMovies())...)
		if resp.GetNextPageToken() == "" {
			break
		}
		assert.Len(t, resp.GetMovies(), 2)
		req.PageToken = resp.GetNextPageToken()
	}
	assert.Equal(t, []string{"heat", "ronin", "the-insider", "collateral"}, paged)

	_, err := r.c.Movies.ListMovies(ctx, &pb.ListMoviesRequest{PageToken: "not-a-token"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}

// TestAMovieIsAddedChangedAndRemovedThroughItsService (§3A): the service
// maps a message's fields to the spec leaves they are and writes nothing
// else. A new Movie is named from its title and TMDB id as every other
// adder names it; an update changes what its mask names; a removal, a
// metadata refresh and a search are the annotation or the request object
// their controllers act on. What a person cannot set is refused.
func TestAMovieIsAddedChangedAndRemovedThroughItsService(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()

	made, err := r.c.Movies.CreateMovie(ctx, &pb.CreateMovieRequest{
		Movie: &pb.Movie{
			Metadata: &pb.MovieMetadata{Title: "Heat"}, TmdbId: 949, Monitored: ptr.To(true), QualityProfile: "hd", RootFolder: "movies",
			MinimumAvailability: pb.MinimumAvailability_MINIMUM_AVAILABILITY_RELEASED, Tags: []string{"crime"},
		},
		SearchOnAdd: true,
	})
	require.NoError(t, err)
	id := names.Movie("Heat", 949)
	assert.Equal(t, id, made.GetId(), "named as the scanner and the import lists name it")
	m := r.stored(id)
	assert.Equal(t, catalogv1.MovieSpec{
		TmdbID: 949, Monitored: ptr.To(true), MinimumAvailability: catalogv1.MinimumAvailabilityReleased,
		QualityProfileRef: "hd", RootFolderRef: "movies", Tags: []string{"crime"},
		AddOptions: catalogv1.MovieAddOptions{SearchForMovie: ptr.To(true)},
	}, m.Spec)

	_, err = r.c.Movies.CreateMovie(ctx, &pb.CreateMovieRequest{Movie: &pb.Movie{Metadata: &pb.MovieMetadata{Title: "Heat"}, TmdbId: 949, QualityProfile: "hd", RootFolder: "movies"}})
	assert.Equal(t, codes.AlreadyExists, status.Code(err), "%v", err)
	// What only a controller writes makes nothing of a new Movie.
	stated, err := r.c.Movies.CreateMovie(ctx, &pb.CreateMovieRequest{Movie: &pb.Movie{Id: "x", TmdbId: 1, State: &pb.MovieState{HasFile: true}}})
	require.NoError(t, err)
	assert.False(t, stated.GetState().GetHasFile(), "a state is output only")
	assert.False(t, r.stored("x").Status.HasFile)
	_, err = r.c.Movies.CreateMovie(ctx, &pb.CreateMovieRequest{Movie: &pb.Movie{Id: "y", Metadata: &pb.MovieMetadata{Title: "No id"}}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "a movie is added by its TMDB id: %v", err)
	_, err = r.c.Movies.CreateMovie(ctx, &pb.CreateMovieRequest{Movie: &pb.Movie{TmdbId: 2}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "no id and no title to make one from: %v", err)

	// An update changes what its mask names, and nothing else.
	changed, err := r.c.Movies.UpdateMovie(ctx, &pb.UpdateMovieRequest{
		Movie:      &pb.Movie{Id: id, Monitored: ptr.To(false), QualityProfile: "uhd", RootFolder: "ignored", Tags: nil},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"monitored", "quality_profile", "tags"}},
	})
	require.NoError(t, err)
	assert.False(t, changed.GetMonitored())
	assert.Equal(t, "uhd", changed.GetQualityProfile())
	m = r.stored(id)
	assert.False(t, ptr.Deref(m.Spec.Monitored, true))
	assert.Equal(t, "uhd", m.Spec.QualityProfileRef)
	assert.Equal(t, "movies", m.Spec.RootFolderRef, "a field outside the mask is left as it was")
	assert.Empty(t, m.Spec.Tags, "a list set to nothing is cleared")

	_, err = r.c.Movies.UpdateMovie(ctx, &pb.UpdateMovieRequest{Movie: &pb.Movie{Id: id, Metadata: &pb.MovieMetadata{Title: "Cold"}}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"metadata"}}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "its metadata is the provider's: %v", err)
	_, err = r.c.Movies.UpdateMovie(ctx, &pb.UpdateMovieRequest{Movie: &pb.Movie{Id: "nothing", Monitored: ptr.To(true)}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"monitored"}}})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = r.c.Movies.UpdateMovie(ctx, &pb.UpdateMovieRequest{
		Movie: &pb.Movie{Id: id, Monitored: ptr.To(true), Version: "1"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"monitored"}},
	})
	assert.Equal(t, codes.Aborted, status.Code(err), "an update read at an older version is refused: %v", err)

	// A refresh is the annotation the metadata stage acts on.
	_, err = r.c.Movies.RefreshMetadata(ctx, &pb.RefreshMovieMetadataRequest{Id: id})
	require.NoError(t, err)
	assert.Equal(t, "1796200000", r.stored(id).Annotations[catalogv1.AnnotationRefreshMetadata])

	// A search is a Search request object for the Movie.
	found, err := r.c.Movies.Search(ctx, &pb.SearchMovieRequest{Id: id})
	require.NoError(t, err)
	var search catalogv1.Search
	require.NoError(t, r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: found.GetSearch()}, &search))
	assert.Equal(t, &commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: id}, search.Spec.MediaRef)
	assert.True(t, search.Spec.GrabBest)
	assert.Equal(t, dataserver.OriginAPI, search.Labels[clustarrv1.LabelOrigin])
	_, err = r.c.Movies.Search(ctx, &pb.SearchMovieRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// A removal is asked of the library-delete controller, and shows in
	// the Movie's state until it is carried out.
	_, err = r.c.Movies.DeleteMovie(ctx, &pb.DeleteMovieRequest{Id: id, DeleteFiles: true, AddExclusion: true})
	require.NoError(t, err)
	m = r.stored(id)
	assert.Equal(t, catalogv1.DeleteFiles, m.Annotations[catalogv1.AnnotationDelete])
	assert.Equal(t, "true", m.Annotations[catalogv1.AnnotationDeleteAddExclusion])
	got, err := r.c.Movies.GetMovie(ctx, &pb.GetMovieRequest{Id: id})
	require.NoError(t, err)
	assert.True(t, got.GetState().GetDeleteRequested())
}

// TestACallWithoutTheTokenIsRefused (ADR-0028): with a token set, a call
// that carries none, or another, is refused before it reads anything.
func TestACallWithoutTheTokenIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, client string
		code         codes.Code
	}{
		{"no token", "", codes.Unauthenticated},
		{"another token", "guess", codes.Unauthenticated},
		{"the token", "s3cret", codes.OK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, false, "s3cret", tc.client)
			_, err := r.c.Movies.ListMovies(t.Context(), &pb.ListMoviesRequest{})
			assert.Equal(t, tc.code, status.Code(err), "%v", err)
			// A watch is a call as any other: refused when it is read.
			watchCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			stream, err := r.c.Events.Watch(watchCtx, &pb.WatchRequest{
				Selectors: []*pb.WatchSelector{{Kind: pb.ResourceKind_RESOURCE_KIND_MOVIE}},
			})
			require.NoError(t, err)
			if tc.code == codes.OK {
				_, err = stream.Header()
				require.NoError(t, err)
			} else {
				_, err = stream.Recv()
				assert.Equal(t, tc.code, status.Code(err), "%v", err)
			}
			// Whether the service is up is a probe's to ask, with no token:
			// every service is served, or none.
			up, err := healthpb.NewHealthClient(r.c.Conn()).Check(t.Context(), &healthpb.HealthCheckRequest{Service: "clustarr.v1.EventService"})
			require.NoError(t, err)
			assert.Equal(t, healthpb.HealthCheckResponse_SERVING, up.GetStatus())
		})
	}
}
