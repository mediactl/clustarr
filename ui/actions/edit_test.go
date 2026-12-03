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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/actions"
)

// shelf is one item of every kind the Edit dialog edits, as the manager's
// client holds them, and the actions over the data service that serves
// them.
func shelf(t *testing.T) (*actions.Actions, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1alpha1.AddToScheme(scheme))
	at := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "media"} }
	floor := resource.MustParse("12")
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&catalogv1alpha1.Movie{ObjectMeta: at("nerve"), Spec: catalogv1alpha1.MovieSpec{
			TmdbID: 328387, QualityProfileRef: "hd", RootFolderRef: "movies", Monitored: new(true), ImageSetID: "41471",
		}},
		&catalogv1alpha1.Series{
			ObjectMeta: at("monster"),
			Spec: catalogv1alpha1.SeriesSpec{
				TvdbID: 1, QualityProfileRef: "hd", RootFolderRef: "tv", Monitored: new(false),
				Seasons: []catalogv1alpha1.SeasonSpec{{Number: 0, Monitored: new(false)}, {Number: 1, Monitored: new(false)}},
			},
			Status: catalogv1alpha1.SeriesStatus{Seasons: []catalogv1alpha1.SeasonStatus{{Number: 0}, {Number: 1}, {Number: 2}}},
		},
		&catalogv1alpha1.Artist{ObjectMeta: at("x"), Spec: catalogv1alpha1.ArtistSpec{MusicBrainzID: "mb", QualityProfileRef: "flac", RootFolderRef: "music"}},
		&catalogv1alpha1.Author{ObjectMeta: at("x"), Spec: catalogv1alpha1.AuthorSpec{
			OpenLibraryID: "OL1A", QualityProfileRef: "epub", RootFolderRef: "books",
			MetadataProfile: catalogv1alpha1.BookMetadataProfile{MinPopularity: &floor, AllowedLanguages: []string{"de"}, SkipMissingISBN: true},
		}},
		&catalogv1alpha1.Comic{ObjectMeta: at("x"), Spec: catalogv1alpha1.ComicSpec{QualityProfileRef: "cbz", RootFolderRef: "comics"}},
		&catalogv1alpha1.Audiobook{ObjectMeta: at("x"), Spec: catalogv1alpha1.AudiobookSpec{
			ASIN: "B0", QualityProfileRef: "m4b", RootFolderRef: "audio",
			AuthorRef: new("le-guin"),
		}},
		&catalogv1alpha1.Book{ObjectMeta: at("x"), Spec: catalogv1alpha1.BookSpec{WorkID: "OL1W", QualityProfileRef: new("epub"), RootFolderRef: new("old")}},
		&catalogv1alpha1.Album{ObjectMeta: at("x"), Spec: catalogv1alpha1.AlbumSpec{
			ArtistRef: "x", ReleaseGroupID: "rg", QualityProfileRef: new("mp3"),
			ReleaseID: new("r1"),
		}},
	).Build()
	data := datatest.Serve(t, c, datatest.Options{Namespace: "media", Origin: actions.OriginUI})
	return (*actions.Actions)(nil).WithData(actions.DataOf(data)), c
}

// The Edit dialog's save is one update asked of the data service, of the
// settings it names: the profile always, the rest only when given, so a
// setting left out keeps its value -- and false is what the person chose,
// not nothing.
func TestEditItemUpdatesTheSettingsGiven(t *testing.T) {
	a, c := shelf(t)
	ctx := t.Context()
	off := false
	require.NoError(t, a.EditItem(ctx, mediakind.Movie, "nerve",
		actions.EditRequest{QualityProfileRef: "uhd-bluray-web", Monitored: &off, MinimumAvailability: "inCinemas"}))
	m := get[catalogv1alpha1.Movie](t, c, "nerve")
	assert.Equal(t, "uhd-bluray-web", m.Spec.QualityProfileRef)
	assert.Equal(t, new(false), m.Spec.Monitored, "false is sent, not omitted")
	assert.Equal(t, catalogv1alpha1.MinimumAvailabilityInCinemas, m.Spec.MinimumAvailability)
	assert.Equal(t, "movies", m.Spec.RootFolderRef, "a setting not given is kept")
	assert.Equal(t, "41471", m.Spec.ImageSetID)

	// A series: its type, the shape it is kept in (owner, 2026-11-17: 4:3
	// is the CRD's "fullscreen"), what is done about a file of another
	// shape, and its root folder. Switched on, its seasons are switched on
	// with it, the specials left as they were set.
	on := true
	require.NoError(t, a.EditItem(ctx, mediakind.Series, "monster", actions.EditRequest{
		QualityProfileRef: "anime-web-1080p", SeriesType: "anime", AspectRatio: "fullscreen", AspectRatioFix: "crop",
		RootFolderRef: "anime", Monitored: &on,
	}))
	sr := get[catalogv1alpha1.Series](t, c, "monster")
	assert.Equal(t, "anime-web-1080p", sr.Spec.QualityProfileRef)
	assert.Equal(t, catalogv1alpha1.SeriesTypeAnime, sr.Spec.SeriesType)
	assert.Equal(t, catalogv1alpha1.AspectRatioFullscreen, sr.Spec.AspectRatio)
	assert.Equal(t, catalogv1alpha1.AspectRatioFix("crop"), sr.Spec.AspectRatioFix)
	assert.Equal(t, "anime", sr.Spec.RootFolderRef)
	assert.Equal(t, new(true), sr.Spec.Monitored)
	assert.Equal(t, []catalogv1alpha1.SeasonSpec{{Number: 0, Monitored: new(false)}, {Number: 1, Monitored: new(true)}, {Number: 2, Monitored: new(true)}},
		sr.Spec.Seasons)

	// Not found is not found.
	require.ErrorIs(t, a.EditItem(ctx, mediakind.Movie, "gone", actions.EditRequest{QualityProfileRef: "hd"}), actions.ErrNotFound)
}

// The non-video kinds' own settings (2026-11-10 design §9.2-§9.5): an
// artist's monitor-new mode and metadata profile, an author's -- the
// popularity floor the dialog has no control for kept --, a comic's kind,
// special version and monitor-new flag, an audiobook's region and links
// (an empty link clears it), a standalone book's profile and root folder,
// and an album's profile override (or its removal) and release choice.
func TestEditItemUpdatesEachKindsOwnSettings(t *testing.T) {
	a, c := shelf(t)
	ctx := t.Context()
	on, off := true, false
	none, dune := "", "dune"

	require.NoError(t, a.EditItem(ctx, mediakind.Artist, "x", actions.EditRequest{
		QualityProfileRef: "lossless", MonitorNewItems: "new",
		MusicProfile: &actions.MusicProfile{PrimaryTypes: []string{"album", "ep", "", "album"}, SecondaryTypes: []string{"studio", "djMix"}, ReleaseStatuses: []string{"pseudoRelease"}},
	}))
	ar := get[catalogv1alpha1.Artist](t, c, "x")
	assert.Equal(t, "lossless", ar.Spec.QualityProfileRef)
	assert.Equal(t, catalogv1alpha1.MonitorNewItemsMode("new"), ar.Spec.MonitorNewItems)
	assert.Equal(t, catalogv1alpha1.MusicMetadataProfile{
		PrimaryTypes: []string{"album", "ep"}, SecondaryTypes: []string{"studio", "djMix"},
		ReleaseStatuses: []string{"pseudoRelease"},
	}, ar.Spec.MetadataProfile)

	require.NoError(t, a.EditItem(ctx, mediakind.Author, "x", actions.EditRequest{
		QualityProfileRef: "ebook", MonitorNewItems: "none",
		BookProfile: &actions.BookProfile{AllowedLanguages: []string{"en", " fr "}, SkipMissingDate: true, MinPages: 50},
	}))
	au := get[catalogv1alpha1.Author](t, c, "x")
	assert.Equal(t, "ebook", au.Spec.QualityProfileRef)
	assert.Equal(t, catalogv1alpha1.MonitorNewChildrenMode("none"), au.Spec.MonitorNewItems)
	mp := au.Spec.MetadataProfile
	assert.Equal(t, []string{"en", "fr"}, mp.AllowedLanguages)
	assert.True(t, mp.SkipMissingDate)
	assert.False(t, mp.SkipMissingISBN, "unticked is false")
	assert.Equal(t, int32(50), mp.MinPages)
	require.NotNil(t, mp.MinPopularity, "the floor the dialog has no control for is kept")
	assert.Equal(t, "12", mp.MinPopularity.String())
	require.NoError(t, a.EditItem(ctx, mediakind.Author, "x", actions.EditRequest{QualityProfileRef: "ebook", BookProfile: &actions.BookProfile{}}))
	assert.Empty(t, get[catalogv1alpha1.Author](t, c, "x").Spec.MetadataProfile.AllowedLanguages, "no language is every language")

	require.NoError(t, a.EditItem(ctx, mediakind.Comic, "x", actions.EditRequest{
		QualityProfileRef: "cbz", Monitored: &on, ComicKind: "manga", SpecialVersion: "volumeAsIssue", MonitorNewIssues: &off,
	}))
	co := get[catalogv1alpha1.Comic](t, c, "x")
	assert.Equal(t, catalogv1alpha1.ComicKind("manga"), co.Spec.Kind)
	assert.Equal(t, catalogv1alpha1.ComicSpecialVersion("volumeAsIssue"), co.Spec.SpecialVersion)
	assert.Equal(t, new(false), co.Spec.MonitorNewIssues)
	assert.Equal(t, new(true), co.Spec.Monitored)

	require.NoError(t, a.EditItem(ctx, mediakind.Audiobook, "x", actions.EditRequest{QualityProfileRef: "m4b", Region: "uk", AuthorRef: &none, BookRef: &dune}))
	ab := get[catalogv1alpha1.Audiobook](t, c, "x")
	assert.Equal(t, catalogv1alpha1.AudiobookRegion("uk"), ab.Spec.Region)
	assert.Nil(t, ab.Spec.AuthorRef, "an empty link clears it")
	assert.Equal(t, new("dune"), ab.Spec.BookRef)

	require.NoError(t, a.EditItem(ctx, mediakind.Book, "x", actions.EditRequest{QualityProfileRef: "ebook", RootFolderRef: "books", Monitored: &off}))
	bk := get[catalogv1alpha1.Book](t, c, "x")
	assert.Equal(t, new("ebook"), bk.Spec.QualityProfileRef)
	assert.Equal(t, new("books"), bk.Spec.RootFolderRef)
	assert.Equal(t, new(false), bk.Spec.Monitored)
	require.NoError(t, a.EditItem(ctx, mediakind.Book, "x", actions.EditRequest{Monitored: &on}))
	bk = get[catalogv1alpha1.Book](t, c, "x")
	assert.Equal(t, new(true), bk.Spec.Monitored, "an author's book, monitored alone")
	assert.Equal(t, new("ebook"), bk.Spec.QualityProfileRef)

	require.NoError(t, a.EditItem(ctx, mediakind.Album, "x", actions.EditRequest{QualityProfileRef: "lossless", AnyReleaseOk: &off, ReleaseID: &dune}))
	al := get[catalogv1alpha1.Album](t, c, "x")
	assert.Equal(t, new("lossless"), al.Spec.QualityProfileRef)
	assert.Equal(t, new(false), al.Spec.AnyReleaseOk)
	assert.Equal(t, new("dune"), al.Spec.ReleaseID)
	require.NoError(t, a.EditItem(ctx, mediakind.Album, "x", actions.EditRequest{InheritProfile: true, AnyReleaseOk: &on, ReleaseID: &none}))
	al = get[catalogv1alpha1.Album](t, c, "x")
	assert.Nil(t, al.Spec.QualityProfileRef, "the artist's profile again")
	assert.Nil(t, al.Spec.ReleaseID, "no pin")
	assert.Equal(t, new(true), al.Spec.AnyReleaseOk)
}

// What the dialog cannot mean is ErrInvalid before anything is asked: a
// kind without a profile of its own, a missing profile, a kind field on
// another kind or with a value its CRD refuses, an empty metadata-profile
// list (which would admit nothing), a book or album edit naming nothing,
// an inherited profile anywhere but alone on an album.
func TestEditItemRefusesWhatTheDialogCannotMean(t *testing.T) {
	off := false
	ref := "x"
	music := func(primary, secondary string) *actions.MusicProfile {
		return &actions.MusicProfile{PrimaryTypes: []string{primary}, SecondaryTypes: []string{secondary}, ReleaseStatuses: []string{"official"}}
	}
	cases := map[string]struct {
		kind mediakind.Kind
		req  actions.EditRequest
	}{
		"an episode ranks under its series":  {mediakind.Episode, actions.EditRequest{QualityProfileRef: "any"}},
		"an issue ranks under its comic":     {mediakind.Issue, actions.EditRequest{QualityProfileRef: "any"}},
		"no profile":                         {mediakind.Movie, actions.EditRequest{}},
		"a series type on a movie":           {mediakind.Movie, actions.EditRequest{QualityProfileRef: "any", SeriesType: "anime"}},
		"an unknown series type":             {mediakind.Series, actions.EditRequest{QualityProfileRef: "any", SeriesType: "cartoon"}},
		"an aspect ratio on a movie":         {mediakind.Movie, actions.EditRequest{QualityProfileRef: "any", AspectRatio: "fullscreen"}},
		"an unknown aspect ratio":            {mediakind.Series, actions.EditRequest{QualityProfileRef: "any", AspectRatio: "4:3"}},
		"an unknown aspect ratio fix":        {mediakind.Series, actions.EditRequest{QualityProfileRef: "any", AspectRatioFix: "stretch"}},
		"a minimum availability on a series": {mediakind.Series, actions.EditRequest{QualityProfileRef: "any", MinimumAvailability: "released"}},
		"an unknown minimum availability":    {mediakind.Movie, actions.EditRequest{QualityProfileRef: "any", MinimumAvailability: "soon"}},
		"a comic kind on an artist":          {mediakind.Artist, actions.EditRequest{QualityProfileRef: "p", ComicKind: "manga"}},
		"an unknown comic kind":              {mediakind.Comic, actions.EditRequest{QualityProfileRef: "p", ComicKind: "webtoon"}},
		"an unknown special version":         {mediakind.Comic, actions.EditRequest{QualityProfileRef: "p", SpecialVersion: "annual"}},
		"monitor new issues on an author":    {mediakind.Author, actions.EditRequest{QualityProfileRef: "p", MonitorNewIssues: &off}},
		"an unknown region":                  {mediakind.Audiobook, actions.EditRequest{QualityProfileRef: "p", Region: "nz"}},
		"a region on a comic":                {mediakind.Comic, actions.EditRequest{QualityProfileRef: "p", Region: "us"}},
		"an author link on a book":           {mediakind.Book, actions.EditRequest{QualityProfileRef: "p", AuthorRef: &ref}},
		"an author's monitor-new on movie":   {mediakind.Movie, actions.EditRequest{QualityProfileRef: "p", MonitorNewItems: "all"}},
		"new on an author":                   {mediakind.Author, actions.EditRequest{QualityProfileRef: "p", MonitorNewItems: "new"}},
		"a music profile on an author":       {mediakind.Author, actions.EditRequest{QualityProfileRef: "p", MusicProfile: music("album", "studio")}},
		"no primary type at all":             {mediakind.Artist, actions.EditRequest{QualityProfileRef: "p", MusicProfile: music("", "studio")}},
		"an unknown secondary type":          {mediakind.Artist, actions.EditRequest{QualityProfileRef: "p", MusicProfile: music("album", "karaoke")}},
		"a book profile on an artist":        {mediakind.Artist, actions.EditRequest{QualityProfileRef: "p", BookProfile: &actions.BookProfile{}}},
		"negative pages":                     {mediakind.Author, actions.EditRequest{QualityProfileRef: "p", BookProfile: &actions.BookProfile{MinPages: -1}}},
		"a root folder on a comic":           {mediakind.Comic, actions.EditRequest{QualityProfileRef: "p", RootFolderRef: "r"}},
		"a book edit naming nothing":         {mediakind.Book, actions.EditRequest{}},
		"an album edit naming nothing":       {mediakind.Album, actions.EditRequest{}},
		"anyReleaseOk on a movie":            {mediakind.Movie, actions.EditRequest{QualityProfileRef: "p", AnyReleaseOk: &off}},
		"a release pin on a book":            {mediakind.Book, actions.EditRequest{QualityProfileRef: "p", ReleaseID: &ref}},
		"an inherited profile on a movie":    {mediakind.Movie, actions.EditRequest{InheritProfile: true}},
		"inherited beside a profile":         {mediakind.Album, actions.EditRequest{InheritProfile: true, QualityProfileRef: "p"}},
	}
	// No data service: what is refused is refused before it is asked.
	var none *actions.Actions
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, none.EditItem(t.Context(), c.kind, "x", c.req), actions.ErrInvalid)
		})
	}
	require.ErrorIs(t, none.EditItem(t.Context(), mediakind.Movie, "", actions.EditRequest{QualityProfileRef: "any"}), actions.ErrInvalid)
	require.ErrorIs(t, none.EditItem(t.Context(), mediakind.Movie, "x", actions.EditRequest{QualityProfileRef: "any"}), actions.ErrNoWriter)
}

// Every editable kind is one with a profile of its own, and every value
// the dialog offers is one the service takes: each kind's every choice is
// saved and read back as the custom resource spells it.
func TestEditChoicesAreTheCRDsEnumerations(t *testing.T) {
	require.Equal(t, []mediakind.Kind{
		mediakind.Album, mediakind.Artist, mediakind.Audiobook, mediakind.Author,
		mediakind.Book, mediakind.Comic, mediakind.Movie, mediakind.Series,
	}, actions.EditableKinds())
	a, c := shelf(t)
	ctx := t.Context()
	for kind, name := range map[mediakind.Kind]string{
		mediakind.Movie: "nerve", mediakind.Series: "monster", mediakind.Artist: "x", mediakind.Author: "x",
		mediakind.Comic: "x", mediakind.Audiobook: "x", mediakind.Book: "x", mediakind.Album: "x",
	} {
		require.NoError(t, a.EditItem(ctx, kind, name, actions.EditRequest{QualityProfileRef: "p"}), kind)
	}
	ch := actions.Choices()
	require.Equal(t, []string{"all", "none", "new"}, ch.ArtistMonitorNew)
	require.Equal(t, []string{"all", "none"}, ch.AuthorMonitorNew)
	require.Equal(t, []string{"comic", "manga"}, ch.ComicKinds)
	require.Equal(t, []string{"normal", "tpb", "oneShot", "hardCover", "omnibus", "volumeAsIssue"}, ch.ComicSpecialVersions)
	require.Len(t, ch.AudiobookRegions, 10)
	require.Equal(t, []string{"album", "ep", "single", "broadcast", "other"}, ch.MusicPrimaryTypes)
	require.Contains(t, ch.MusicSecondaryTypes, "studio")
	require.Equal(t, []string{"official", "promotion", "bootleg", "pseudoRelease"}, ch.MusicReleaseStatuses)
	for _, v := range ch.ComicKinds {
		require.NoError(t, a.EditItem(ctx, mediakind.Comic, "x", actions.EditRequest{QualityProfileRef: "p", ComicKind: v}), v)
		assert.Equal(t, v, string(get[catalogv1alpha1.Comic](t, c, "x").Spec.Kind))
	}
	for _, v := range ch.ComicSpecialVersions {
		require.NoError(t, a.EditItem(ctx, mediakind.Comic, "x", actions.EditRequest{QualityProfileRef: "p", SpecialVersion: v}), v)
		assert.Equal(t, v, string(get[catalogv1alpha1.Comic](t, c, "x").Spec.SpecialVersion))
	}
	for _, v := range ch.AudiobookRegions {
		require.NoError(t, a.EditItem(ctx, mediakind.Audiobook, "x", actions.EditRequest{QualityProfileRef: "p", Region: v}), v)
		assert.Equal(t, v, string(get[catalogv1alpha1.Audiobook](t, c, "x").Spec.Region))
	}
	for _, v := range ch.ArtistMonitorNew {
		require.NoError(t, a.EditItem(ctx, mediakind.Artist, "x", actions.EditRequest{QualityProfileRef: "p", MonitorNewItems: v}), v)
		assert.Equal(t, v, string(get[catalogv1alpha1.Artist](t, c, "x").Spec.MonitorNewItems))
	}
	for _, v := range ch.AuthorMonitorNew {
		require.NoError(t, a.EditItem(ctx, mediakind.Author, "x", actions.EditRequest{QualityProfileRef: "p", MonitorNewItems: v}), v)
		assert.Equal(t, v, string(get[catalogv1alpha1.Author](t, c, "x").Spec.MonitorNewItems))
	}
	for _, v := range []string{"tba", "announced", "inCinemas", "released"} {
		require.NoError(t, a.EditItem(ctx, mediakind.Movie, "nerve", actions.EditRequest{QualityProfileRef: "p", MinimumAvailability: v}), v)
		assert.Equal(t, v, string(get[catalogv1alpha1.Movie](t, c, "nerve").Spec.MinimumAvailability))
	}
	for _, v := range []string{"standard", "daily", "anime"} {
		require.NoError(t, a.EditItem(ctx, mediakind.Series, "monster", actions.EditRequest{QualityProfileRef: "p", SeriesType: v}), v)
		assert.Equal(t, v, string(get[catalogv1alpha1.Series](t, c, "monster").Spec.SeriesType))
	}
}
