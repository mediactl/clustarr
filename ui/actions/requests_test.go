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

package actions_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/mediakind"
)

// library is what the request tests ask things of: a Movie, an unmonitored
// Series with two seasons counted, one of its Episodes, a Comic and a root
// folder, as the manager's client holds them, and the actions over the
// data service that serves them.
func library(t *testing.T, now time.Time) (*actions.Actions, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1alpha1.AddToScheme(scheme))
	at := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "media"} }
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&catalogv1alpha1.Movie{
			ObjectMeta: at("heat"),
			Spec:       catalogv1alpha1.MovieSpec{TmdbID: 949, QualityProfileRef: "hd", RootFolderRef: "movies", Monitored: new(true)},
		},
		&catalogv1alpha1.Series{
			ObjectMeta: at("andor"),
			Spec:       catalogv1alpha1.SeriesSpec{TvdbID: 393189, QualityProfileRef: "hd", RootFolderRef: "tv", Monitored: new(false)},
			Status:     catalogv1alpha1.SeriesStatus{Seasons: []catalogv1alpha1.SeasonStatus{{Number: 1, Monitored: true}, {Number: 2, Monitored: true}}},
		},
		&catalogv1alpha1.Episode{
			ObjectMeta: at("andor-s01e01"),
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "andor", SeasonNumber: 1, EpisodeNumber: 1, Monitored: new(true)},
		},
		&catalogv1alpha1.Comic{ObjectMeta: at("saga")},
		&catalogv1alpha1.RootFolder{
			ObjectMeta: at("movies"),
			Spec:       catalogv1alpha1.RootFolderSpec{Path: "/data/movies", Kind: catalogv1alpha1.RootFolderKindMovie},
		},
	).Build()
	data := datatest.Serve(t, c, datatest.Options{Namespace: "media", Origin: actions.OriginUI, Now: func() time.Time { return now }})
	return (*actions.Actions)(nil).WithData(actions.DataOf(data)), c
}

func get[T any, PT interface {
	*T
	client.Object
}](t *testing.T, c client.Client, name string) PT {
	t.Helper()
	obj := PT(new(T))
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: name}, obj))
	return obj
}

// TestItemRequestsAreAskedOfTheDataService: what a page asks of an item
// whatever its kind -- monitored or not, its metadata again, its removal
// and that withdrawn, one season of a series -- is asked of the manager's
// data service (ADR-0028) by the kind the page's route names; the actions
// hold no client of the cluster. What each leaves on the item is what its
// controllers read (pkg/data/dataserver's own tests hold every rule of
// it); here, that each action reaches its request with what it was given,
// and that what the service refuses is the handler's to tell apart.
func TestItemRequestsAreAskedOfTheDataService(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_796_000_000, 0)
	a, c := library(t, now)

	require.NoError(t, a.SetMonitored(ctx, "movie", "heat", false))
	assert.Equal(t, new(false), get[catalogv1alpha1.Movie](t, c, "heat").Spec.Monitored)
	require.NoError(t, a.SetMonitored(ctx, "episode", "andor-s01e01", false))
	assert.Equal(t, new(false), get[catalogv1alpha1.Episode](t, c, "andor-s01e01").Spec.Monitored)
	// A series switched on brings its seasons (owner, 2026-10-27).
	require.NoError(t, a.SetMonitored(ctx, "series", "andor", true))
	andor := get[catalogv1alpha1.Series](t, c, "andor")
	assert.Equal(t, new(true), andor.Spec.Monitored)
	assert.Equal(t, []catalogv1alpha1.SeasonSpec{{Number: 1, Monitored: new(true)}, {Number: 2, Monitored: new(true)}}, andor.Spec.Seasons)

	// One season, the other as it was; the season is answered as it stands.
	season, err := a.SetSeasonMonitored(ctx, "andor", 2, false)
	require.NoError(t, err)
	assert.Equal(t, int32(2), season.GetNumber())
	assert.False(t, season.GetMonitored())
	assert.Equal(t, []catalogv1alpha1.SeasonSpec{{Number: 1, Monitored: new(true)}, {Number: 2, Monitored: new(false)}},
		get[catalogv1alpha1.Series](t, c, "andor").Spec.Seasons)
	season, err = a.SetSeasonMonitored(ctx, "andor", 2, true)
	require.NoError(t, err)
	assert.True(t, season.GetMonitored())

	require.NoError(t, a.RefreshMetadata(ctx, "movie", "heat"))
	assert.Equal(t, strconv.FormatInt(now.Unix(), 10), get[catalogv1alpha1.Movie](t, c, "heat").Annotations[catalogv1alpha1.AnnotationRefreshMetadata])

	require.NoError(t, a.RequestDelete(ctx, "movie", "heat", true, true))
	heat := get[catalogv1alpha1.Movie](t, c, "heat")
	assert.Equal(t, catalogv1alpha1.DeleteFiles, heat.Annotations[catalogv1alpha1.AnnotationDelete])
	assert.Equal(t, "true", heat.Annotations[catalogv1alpha1.AnnotationDeleteAddExclusion])
	require.NoError(t, a.RequestDelete(ctx, "movie", "heat", false, true))
	heat = get[catalogv1alpha1.Movie](t, c, "heat")
	assert.Equal(t, catalogv1alpha1.DeleteRecords, heat.Annotations[catalogv1alpha1.AnnotationDelete], "the files are kept")
	assert.Equal(t, "true", heat.Annotations[catalogv1alpha1.AnnotationDeleteAddExclusion])
	require.NoError(t, a.RequestDelete(ctx, "movie", "heat", true, false))
	heat = get[catalogv1alpha1.Movie](t, c, "heat")
	assert.Equal(t, catalogv1alpha1.DeleteFiles, heat.Annotations[catalogv1alpha1.AnnotationDelete])
	assert.NotContains(t, heat.Annotations, catalogv1alpha1.AnnotationDeleteAddExclusion)
	require.NoError(t, a.CancelDelete(ctx, "movie", "heat"))
	assert.NotContains(t, get[catalogv1alpha1.Movie](t, c, "heat").Annotations, catalogv1alpha1.AnnotationDelete)

	// What is refused, as a handler tells it apart.
	for name, do := range map[string]func() error{
		"no kind of item":                 func() error { return a.SetMonitored(ctx, "podcast", "heat", true) },
		"no item":                         func() error { return a.RefreshMetadata(ctx, "movie", "") },
		"an episode's metadata":           func() error { return a.RefreshMetadata(ctx, "episode", "andor-s01e01") },
		"an episode goes with its series": func() error { return a.RequestDelete(ctx, "episode", "andor-s01e01", false, false) },
		"a season below zero": func() error {
			_, err := a.SetSeasonMonitored(ctx, "andor", -1, true)
			return err
		},
	} {
		require.ErrorIs(t, do(), actions.ErrInvalid, name)
	}
	require.ErrorIs(t, a.SetMonitored(ctx, "movie", "nothing", true), actions.ErrNotFound)
	require.ErrorIs(t, a.CancelDelete(ctx, "series", "nothing"), actions.ErrNotFound)
	_, err = a.SetSeasonMonitored(ctx, "andor", 9, true)
	require.ErrorIs(t, err, actions.ErrNotFound, "a season the series does not have")

	// With no data service there is nothing to ask: a cluster writer is
	// not one.
	for name, none := range map[string]*actions.Actions{"nil": nil, "no data service": actions.New(actions.Data{})} {
		require.ErrorIs(t, none.SetMonitored(ctx, "movie", "heat", true), actions.ErrNoWriter, name)
		require.ErrorIs(t, none.RefreshMetadata(ctx, "movie", "heat"), actions.ErrNoWriter, name)
		require.ErrorIs(t, none.RequestDelete(ctx, "movie", "heat", false, false), actions.ErrNoWriter, name)
		require.ErrorIs(t, none.CancelDelete(ctx, "movie", "heat"), actions.ErrNoWriter, name)
		_, err := none.SetSeasonMonitored(ctx, "andor", 1, true)
		require.ErrorIs(t, err, actions.ErrNoWriter, name)
	}
}

// searches are the Search request objects the service made, by the item
// each is for.
func searches(t *testing.T, c client.Client) map[string]catalogv1alpha1.Search {
	t.Helper()
	var list catalogv1alpha1.SearchList
	require.NoError(t, c.List(context.Background(), &list, client.InNamespace("media")))
	out := map[string]catalogv1alpha1.Search{}
	for _, s := range list.Items {
		require.Equal(t, actions.OriginUI, s.Labels[actions.LabelOrigin], "a search the ui asked for says so")
		key := s.Spec.MediaRef.Name
		if s.Spec.GrabBest {
			key += " best"
		}
		require.NotContains(t, out, key)
		out[key] = s
	}
	return out
}

// TestSearchesAreAskedOfTheDataService: a search is the Search request
// object the search controller acts on, made by the data service: with
// grabBest for the searches that grab (search now, a season's, a volume's)
// and without for the interactive ones, whose answer is where the results
// are read; one season of a series, and a comic's one volume. A grab adds
// a result to the search, once, past a rejection when asked.
func TestSearchesAreAskedOfTheDataService(t *testing.T) {
	ctx := context.Background()
	a, c := library(t, time.Now())
	assert.Equal(t, catalogv1alpha1.VolumeSearchSeason, actions.VolumeNumber, "the volume is the one season a comic has")

	require.NoError(t, a.SearchNow(ctx, "movie", "heat"))
	interactive, err := a.InteractiveSearch(ctx, "episode", "andor-s01e01")
	require.NoError(t, err)
	require.NoError(t, a.SearchSeason(ctx, "andor", 0))
	season, err := a.InteractiveSeasonSearch(ctx, "andor", 2)
	require.NoError(t, err)
	require.NoError(t, a.SearchVolume(ctx, "saga"))
	volume, err := a.InteractiveVolumeSearch(ctx, "saga")
	require.NoError(t, err)

	made := searches(t, c)
	require.Len(t, made, 6)
	assert.Equal(t, catalogv1alpha1.SearchSpec{MediaRef: &commonv1.MediaRef{Kind: mediakind.Movie, Name: "heat"}, GrabBest: true}, made["heat best"].Spec)
	assert.Contains(t, made["heat best"].Name, "heat-", "named for its item")
	episode := made["andor-s01e01"]
	assert.Equal(t, catalogv1alpha1.SearchSpec{MediaRef: &commonv1.MediaRef{Kind: mediakind.Episode, Name: "andor-s01e01"}}, episode.Spec)
	assert.Equal(t, episode.Name, interactive.GetId(), "the answer is the search made")
	assert.Equal(t, new(int32(0)), made["andor best"].Spec.Season, "the specials are season 0")
	assert.Equal(t, new(int32(2)), made["andor"].Spec.Season)
	assert.Equal(t, made["andor"].Name, season.GetId())
	assert.Equal(t, int32(2), season.GetSeason())
	assert.Equal(t, mediakind.Comic, made["saga best"].Spec.MediaRef.Kind)
	assert.Equal(t, new(actions.VolumeNumber), made["saga best"].Spec.Season)
	assert.Equal(t, new(actions.VolumeNumber), made["saga"].Spec.Season)
	assert.False(t, made["saga"].Spec.GrabBest)
	assert.Equal(t, made["saga"].Name, volume.GetId())

	// A grab, and the same grab again, and one past a rejection.
	got, err := a.GrabRelease(ctx, interactive.GetId(), "guid-a", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"guid-a"}, got.GetGrab())
	again, err := a.GrabRelease(ctx, interactive.GetId(), "guid-a", false)
	require.NoError(t, err)
	assert.Equal(t, got.GetVersion(), again.GetVersion(), "asked again, nothing is written")
	got, err = a.GrabRelease(ctx, interactive.GetId(), "guid-b", true)
	require.NoError(t, err)
	assert.Equal(t, []string{"guid-a", "guid-b"}, got.GetGrab())
	stored := get[catalogv1alpha1.Search](t, c, interactive.GetId())
	assert.Equal(t, []string{"guid-a", "guid-b"}, stored.Spec.Grab)
	assert.True(t, stored.Spec.Override)

	for name, do := range map[string]func() error{
		"no kind of item": func() error { return a.SearchNow(ctx, "podcast", "x") },
		"no item":         func() error { return a.SearchNow(ctx, "movie", "") },
		"a season below zero": func() error {
			_, err := a.InteractiveSeasonSearch(ctx, "andor", -1)
			return err
		},
		"a grab of nothing": func() error {
			_, err := a.GrabRelease(ctx, interactive.GetId(), "", false)
			return err
		},
	} {
		require.ErrorIs(t, do(), actions.ErrInvalid, name)
	}
	_, err = a.GrabRelease(ctx, "gone", "guid-a", false)
	require.ErrorIs(t, err, actions.ErrNotFound, "a search whose time ran out")
	assert.Len(t, searches(t, c), 6, "refused, so no search is made")

	var none *actions.Actions
	require.ErrorIs(t, none.SearchNow(ctx, "movie", "heat"), actions.ErrNoWriter)
	require.ErrorIs(t, actions.New(actions.Data{}).SearchVolume(ctx, "saga"), actions.ErrNoWriter)
	_, err = none.GrabRelease(ctx, interactive.GetId(), "guid-a", false)
	require.ErrorIs(t, err, actions.ErrNoWriter)
}

// TestScansAreAskedOfTheDataService: a scan is the LibraryScan request
// object the import worker carries out, made by the data service of a root
// folder that is there: all of it, one folder of it, a rename on paper or
// for real, and the Unmatched page's assignment, whose target the worker
// reads with the parser used here.
func TestScansAreAskedOfTheDataService(t *testing.T) {
	ctx := context.Background()
	a, c := library(t, time.Now())
	scan := func(id string, err error) catalogv1alpha1.LibraryScan {
		t.Helper()
		require.NoError(t, err)
		s := get[catalogv1alpha1.LibraryScan](t, c, id)
		require.Equal(t, actions.OriginUI, s.Labels[actions.LabelOrigin], "a scan the ui asked for says so")
		return *s
	}
	whole := scan(a.Rescan(ctx, "movies"))
	assert.Equal(t, catalogv1alpha1.LibraryScanSpec{RootFolderRef: "movies"}, whole.Spec)
	assert.Contains(t, whole.Name, "movies-", "named for its root folder")
	assert.Equal(t, catalogv1alpha1.LibraryScanSpec{RootFolderRef: "movies", Subpath: "Heat (1995)"},
		scan(a.RescanPath(ctx, "movies", "Heat (1995)/")).Spec)
	assert.Equal(t, catalogv1alpha1.LibraryScanSpec{RootFolderRef: "movies", Subpath: "Heat (1995)", Rename: catalogv1alpha1.ScanRenameDryRun},
		scan(a.RenameFiles(ctx, "movies", "Heat (1995)", true)).Spec)
	assert.Equal(t, catalogv1alpha1.LibraryScanSpec{RootFolderRef: "movies", Rename: catalogv1alpha1.ScanRenameApply},
		scan(a.RenameFiles(ctx, "movies", "", false)).Spec)

	assigned := scan(a.ManualAssign(ctx, "movies", "Heat.1995.mkv", actions.ManualAssignTarget{Kind: "movie", Name: "heat"}))
	assert.Equal(t, catalogv1alpha1.LibraryScanSpec{RootFolderRef: "movies", Subpath: "Heat.1995.mkv", Mode: catalogv1alpha1.ScanModeFull}, assigned.Spec)
	d, err := importtarget.ReadDirectives(assigned.Annotations)
	require.NoError(t, err, "the import worker must parse what the service writes")
	assert.Equal(t, &importtarget.ImportTarget{Kind: mediakind.Movie, Name: "heat"}, d.Target)
	keyed := scan(a.ManualAssign(ctx, "movies", "x", actions.ManualAssignTarget{Kind: "comic", Name: "saga", Key: "saga-00001.0"}))
	d, err = importtarget.ReadDirectives(keyed.Annotations)
	require.NoError(t, err)
	assert.Equal(t, &importtarget.ImportTarget{Kind: mediakind.Comic, Name: "saga", Key: "saga-00001.0"}, d.Target)

	var before catalogv1alpha1.LibraryScanList
	require.NoError(t, c.List(ctx, &before))
	for name, do := range map[string]func() (string, error){
		"a folder outside the root": func() (string, error) { return a.RescanPath(ctx, "movies", "../tv") },
		"an absolute folder":        func() (string, error) { return a.RenameFiles(ctx, "movies", "/etc", true) },
		"a target of no kind": func() (string, error) {
			return a.ManualAssign(ctx, "movies", "x", actions.ManualAssignTarget{Kind: "podcast", Name: "heat"})
		},
		"a target with no name": func() (string, error) {
			return a.ManualAssign(ctx, "movies", "x", actions.ManualAssignTarget{Kind: "movie"})
		},
		"a key of a movie": func() (string, error) {
			return a.ManualAssign(ctx, "movies", "x", actions.ManualAssignTarget{Kind: "movie", Name: "heat", Key: "k"})
		},
		"an assignment of the whole root": func() (string, error) {
			return a.ManualAssign(ctx, "movies", "", actions.ManualAssignTarget{Kind: "movie", Name: "heat"})
		},
	} {
		_, err := do()
		require.ErrorIs(t, err, actions.ErrInvalid, name)
	}
	_, err = a.Rescan(ctx, "nothing")
	require.ErrorIs(t, err, actions.ErrNotFound, "a root folder that is not there")
	var after catalogv1alpha1.LibraryScanList
	require.NoError(t, c.List(ctx, &after))
	assert.Len(t, after.Items, len(before.Items), "refused, so no scan is made")

	var none *actions.Actions
	_, err = none.Rescan(ctx, "movies")
	require.ErrorIs(t, err, actions.ErrNoWriter)
	_, err = actions.New(actions.Data{}).ManualAssign(ctx, "movies", "x", actions.ManualAssignTarget{Kind: "movie", Name: "heat"})
	require.ErrorIs(t, err, actions.ErrNoWriter)
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_COMIC, actions.MediaKind("comic"))
}
