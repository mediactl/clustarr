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

package importlist_test

import (
	"context"
	"encoding/json"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	worker "github.com/mediactl/clustarr/app/import/worker/importlist"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// librariesCSV lists two series by IMDb id alone: a drama and an anime.
const librariesCSV = `Const,Your Rating,Date Rated,Title,URL,Title Type,IMDb Rating,Runtime (mins),Year,Genres,Num Votes,Release Date,Directors
tt0903747,,,Breaking Bad,https://www.imdb.com/title/tt0903747/,tvSeries,9.5,49,2008,"Crime, Drama",2000000,2008-01-20,
tt22248376,,,Frieren,https://www.imdb.com/title/tt22248376/,tvSeries,8.9,24,2023,"Animation, Adventure",60000,2023-09-29,
`

const (
	breakingBadTVDB = 81189
	frierenTVDB     = 424536
)

// gateway answers the metadata gateway's resolve verb (each IMDb id to its
// TVDB id) and its lookup verb with the series document the gateway
// serves, genres as TheTVDB gives them, built from pkg/metadata's Series
// so the worker reads the document's own shape. lookups counts the
// lookups; failing makes every lookup answer an error.
type gateway struct {
	lookups atomic.Int32
	failing atomic.Bool
}

func serveGateway(t *testing.T, bus events.Bus) *gateway {
	t.Helper()
	g := &gateway{}
	tvdb := map[string]int64{"tt0903747": breakingBadTVDB, "tt22248376": frierenTVDB}
	genres := map[int64][]string{breakingBadTVDB: {"Crime", "Drama"}, frierenTVDB: {"Anime", "Fantasy"}}
	stopResolve, err := bus.Serve(events.RPCMetadataResolve, "test", func(_ context.Context, data []byte) ([]byte, error) {
		var req schema.MetadataRequest
		require.NoError(t, schema.Decode("", data, &req))
		resp := schema.MetadataResponse{Kind: req.Kind, IDs: map[string]string{"tvdb": strconv.FormatInt(tvdb[req.IDs["imdb"]], 10)}}
		_, out, err := schema.Encode(resp)
		return out, err
	})
	require.NoError(t, err)
	t.Cleanup(stopResolve)
	stopLookup, err := bus.Serve(events.RPCMetadataLookup, "test", func(_ context.Context, data []byte) ([]byte, error) {
		g.lookups.Add(1)
		var req schema.MetadataRequest
		require.NoError(t, schema.Decode("", data, &req))
		resp := schema.MetadataResponse{Kind: req.Kind}
		if g.failing.Load() {
			resp.Error = "provider down"
		} else {
			id, err := strconv.ParseInt(req.IDs["tvdb"], 10, 64)
			require.NoError(t, err)
			doc, err := json.Marshal(metadata.Series{Title: "series", Genres: genres[id]})
			require.NoError(t, err)
			resp.Result = doc
		}
		_, out, err := schema.Encode(resp)
		return out, err
	})
	require.NoError(t, err)
	t.Cleanup(stopLookup)
	return g
}

// newRoot creates a RootFolder of kind with defaults, at a fresh path.
func newRoot(t *testing.T, ctx context.Context, c client.Client, ns, name string, kind catalogv1alpha1.RootFolderKind, d catalogv1alpha1.RootDefaults) {
	t.Helper()
	rf := &catalogv1alpha1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: catalogv1alpha1.RootFolderSpec{
			Path: mediaDir(t), Kind: kind, Defaults: d, RecycleBin: catalogv1alpha1.RecycleBin{Path: mediaDir(t)},
		},
	}
	require.NoError(t, c.Create(ctx, rf))
}

// librariesWorld is a namespace with a TV root, an anime root and the two
// series' CSV, and a series list over it whose libraries are libs.
func librariesWorld(t *testing.T, name string, libs *catalogv1alpha1.ListLibraries) (context.Context, client.Client, events.Bus, *gateway, *catalogv1alpha1.ImportList) {
	t.Helper()
	c := requireEnvtest(t)
	ctx := context.Background()
	ns := createNamespace(t, ctx, c, name)
	bus := newBus(t, ctx)
	g := serveGateway(t, bus)
	newRoot(t, ctx, c, ns, "tv", catalogv1alpha1.RootFolderKindSeries, catalogv1alpha1.RootDefaults{QualityProfileRef: "tv-default"})
	newRoot(t, ctx, c, ns, "anime", catalogv1alpha1.RootFolderKindSeries,
		catalogv1alpha1.RootDefaults{QualityProfileRef: "anime-default", SeriesType: catalogv1alpha1.SeriesTypeAnime})
	newConfigMap(t, ctx, c, ns, "csv", librariesCSV)
	il := &catalogv1alpha1.ImportList{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "friends"},
		Spec: catalogv1alpha1.ImportListSpec{
			Kinds:     []string{"series"},
			ImdbCSV:   &catalogv1alpha1.CSVList{ConfigMapRef: corev1.LocalObjectReference{Name: "csv"}},
			Defaults:  catalogv1alpha1.ListDefaults{QualityProfileRef: "list-default", RootFolderRef: "tv"},
			Libraries: libs,
			SyncLevel: catalogv1alpha1.SyncLevelLogOnly,
		},
	}
	require.NoError(t, c.Create(ctx, il))
	return ctx, c, bus, g, il
}

// seriesByTVDB is the namespace's Series of tvdbID, nil for none.
func seriesByTVDB(t *testing.T, ctx context.Context, c client.Client, ns string, tvdbID int64) *catalogv1alpha1.Series {
	t.Helper()
	var all catalogv1alpha1.SeriesList
	require.NoError(t, c.List(ctx, &all, client.InNamespace(ns)))
	for i := range all.Items {
		if all.Items[i].Spec.TvdbID == tvdbID {
			return &all.Items[i]
		}
	}
	return nil
}

// A list whose Anime library names its root folder sorts each series by
// its genres before adding it: the anime is created under the anime root
// with the Anime library's profile and the anime series type, the drama
// under TV's root folder with TV's profile.
func TestALibrariesListSortsEachSeriesIntoItsLibrary(t *testing.T) {
	ctx, c, bus, g, il := librariesWorld(t, "il-libraries-sort", &catalogv1alpha1.ListLibraries{
		TV:    &catalogv1alpha1.ListLibrary{RootFolderRef: "tv", QualityProfileRef: "tv-1080p"},
		Anime: &catalogv1alpha1.ListLibrary{RootFolderRef: "anime", QualityProfileRef: "anime-dual"},
	})
	syncList(t, ctx, c, bus, worker.NewWorker(c, bus), il)

	drama := seriesByTVDB(t, ctx, c, il.Namespace, breakingBadTVDB)
	require.NotNil(t, drama)
	require.Equal(t, "tv", drama.Spec.RootFolderRef)
	require.Equal(t, "tv-1080p", drama.Spec.QualityProfileRef)
	require.NotEqual(t, catalogv1alpha1.SeriesTypeAnime, drama.Spec.SeriesType)

	anime := seriesByTVDB(t, ctx, c, il.Namespace, frierenTVDB)
	require.NotNil(t, anime)
	require.Equal(t, "anime", anime.Spec.RootFolderRef)
	require.Equal(t, "anime-dual", anime.Spec.QualityProfileRef)
	require.Equal(t, catalogv1alpha1.SeriesTypeAnime, anime.Spec.SeriesType)

	require.Equal(t, int32(2), g.lookups.Load(), "one lookup per series")
	require.Empty(t, lastResult(t, ctx, c, il).LastError)
}

// An Anime library naming no profile gives an anime the anime root
// folder's own default profile, never the list's (a TV profile).
func TestAnAnimeLibraryWithoutAProfileTakesItsRootFoldersProfile(t *testing.T) {
	ctx, c, bus, _, il := librariesWorld(t, "il-libraries-anime-root", &catalogv1alpha1.ListLibraries{
		Anime: &catalogv1alpha1.ListLibrary{RootFolderRef: "anime"},
	})
	syncList(t, ctx, c, bus, worker.NewWorker(c, bus), il)

	anime := seriesByTVDB(t, ctx, c, il.Namespace, frierenTVDB)
	require.NotNil(t, anime)
	require.Equal(t, "anime", anime.Spec.RootFolderRef)
	require.Equal(t, "anime-default", anime.Spec.QualityProfileRef)

	drama := seriesByTVDB(t, ctx, c, il.Namespace, breakingBadTVDB)
	require.NotNil(t, drama)
	require.Equal(t, "tv", drama.Spec.RootFolderRef)
	require.Equal(t, "list-default", drama.Spec.QualityProfileRef)
}

// A library switched off adds nothing that belongs in it: with Anime off
// the anime is not created, the drama is.
func TestALibrarySwitchedOffAddsNothingOfIt(t *testing.T) {
	ctx, c, bus, _, il := librariesWorld(t, "il-libraries-off", &catalogv1alpha1.ListLibraries{
		TV:    &catalogv1alpha1.ListLibrary{QualityProfileRef: "tv-1080p"},
		Anime: &catalogv1alpha1.ListLibrary{Enabled: new(false)},
	})
	syncList(t, ctx, c, bus, worker.NewWorker(c, bus), il)

	require.Nil(t, seriesByTVDB(t, ctx, c, il.Namespace, frierenTVDB), "Anime is off")
	drama := seriesByTVDB(t, ctx, c, il.Namespace, breakingBadTVDB)
	require.NotNil(t, drama)
	require.Equal(t, "tv-1080p", drama.Spec.QualityProfileRef)
	require.Equal(t, int32(1), lastResult(t, ctx, c, il).AddedCount)
}

// A series the gateway cannot sort is not added until it can: added as
// TV's it would be searched under the wrong library, or under a library
// switched off.
func TestASeriesTheGatewayCannotSortWaitsForTheNextSync(t *testing.T) {
	ctx, c, bus, g, il := librariesWorld(t, "il-libraries-unsorted", &catalogv1alpha1.ListLibraries{
		Anime: &catalogv1alpha1.ListLibrary{RootFolderRef: "anime"},
	})
	w := worker.NewWorker(c, bus)
	g.failing.Store(true)
	syncList(t, ctx, c, bus, w, il)
	require.Nil(t, seriesByTVDB(t, ctx, c, il.Namespace, frierenTVDB))
	require.Nil(t, seriesByTVDB(t, ctx, c, il.Namespace, breakingBadTVDB))

	g.failing.Store(false)
	syncList(t, ctx, c, bus, w, il)
	anime := seriesByTVDB(t, ctx, c, il.Namespace, frierenTVDB)
	require.NotNil(t, anime)
	require.Equal(t, "anime", anime.Spec.RootFolderRef)
	require.NotNil(t, seriesByTVDB(t, ctx, c, il.Namespace, breakingBadTVDB))
}

// A library whose root folder is not its library's adds nothing, and says
// so: an anime root is no TV root, since a series under it is anime.
func TestALibraryWhoseRootFolderIsAnothersAddsNothing(t *testing.T) {
	ctx, c, bus, _, il := librariesWorld(t, "il-libraries-wrong-root", &catalogv1alpha1.ListLibraries{
		TV:    &catalogv1alpha1.ListLibrary{RootFolderRef: "anime"},
		Anime: &catalogv1alpha1.ListLibrary{Enabled: new(false)},
	})
	syncList(t, ctx, c, bus, worker.NewWorker(c, bus), il)

	require.Nil(t, seriesByTVDB(t, ctx, c, il.Namespace, breakingBadTVDB))
	require.Contains(t, lastResult(t, ctx, c, il).LastError, "libraries.tv.rootFolderRef")
}

// A list whose libraries decide nothing by anime -- both on, Anime naming
// no root folder -- spends no lookup: an anime is added as TV's, for its
// root folder's anime defaults to move.
func TestALibrariesListThatNeedNotSortLooksNothingUp(t *testing.T) {
	ctx, c, bus, g, il := librariesWorld(t, "il-libraries-nosort", &catalogv1alpha1.ListLibraries{
		TV:    &catalogv1alpha1.ListLibrary{QualityProfileRef: "tv-1080p"},
		Anime: &catalogv1alpha1.ListLibrary{},
	})
	syncList(t, ctx, c, bus, worker.NewWorker(c, bus), il)

	require.Zero(t, g.lookups.Load())
	for _, id := range []int64{breakingBadTVDB, frierenTVDB} {
		s := seriesByTVDB(t, ctx, c, il.Namespace, id)
		require.NotNil(t, s)
		require.Equal(t, "tv", s.Spec.RootFolderRef)
		require.Equal(t, "tv-1080p", s.Spec.QualityProfileRef)
	}
}
