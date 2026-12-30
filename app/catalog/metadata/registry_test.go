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

package metadata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/mediux/recorded"
)

func enabled() *bool { b := true; return &b }

func TestBuildRegistryWiresOnlyTheImplementedTypesInPriorityOrder(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "tmdb-key", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyAPIKey: []byte("test-key")},
	}
	providers := []catalogv1alpha1.MetadataProvider{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "tmdb-backup", Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: catalogv1alpha1.MetadataProviderTMDB, Enabled: enabled(), Priority: 90,
				SecretRef: &corev1.LocalObjectReference{Name: "tmdb-key"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "tmdb-primary", Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: catalogv1alpha1.MetadataProviderTMDB, Enabled: enabled(), Priority: 10,
				SecretRef: &corev1.LocalObjectReference{Name: "tmdb-key"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "off", Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: catalogv1alpha1.MetadataProviderTVDB, Enabled: func() *bool { b := false; return &b }(),
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "fanart", Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: catalogv1alpha1.MetadataProviderFanart, Enabled: enabled(),
				SecretRef: &corev1.LocalObjectReference{Name: "tmdb-key"},
			},
		},
	}

	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()
	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)
	require.NoError(t, err)

	require.Len(t, reg.Movies, 2, "both tmdb providers wire a MovieProvider; the disabled tvdb and the artwork-only fanart do not")
	require.Equal(t, "tmdb", reg.Movies[0].Name())
	require.Empty(t, reg.Series, "tvdb was disabled; tmdb implements MovieProvider only (see Judgment call 3)")
	require.Len(t, reg.Artwork, 1, "fanart is an ArtworkProvider")
}

// TestBuildRegistryWiresEveryProviderType is the X6b guard: every
// MetadataProviderType value lands in the Registry slots its client fills,
// so none is silently skipped the way the eight client-less types were.
func TestBuildRegistryWiresEveryProviderType(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "clustarr"},
		Data: map[string][]byte{
			catalogv1alpha1.MetadataSecretKeyAPIKey: []byte("k"),
			catalogv1alpha1.MetadataSecretKeyBearer: []byte("t"),
		},
	}
	types := []catalogv1alpha1.MetadataProviderType{
		catalogv1alpha1.MetadataProviderTMDB, catalogv1alpha1.MetadataProviderTVDB,
		catalogv1alpha1.MetadataProviderMusicBrainz, catalogv1alpha1.MetadataProviderCoverArt,
		catalogv1alpha1.MetadataProviderFanart, catalogv1alpha1.MetadataProviderOpenLibrary,
		catalogv1alpha1.MetadataProviderHardcover, catalogv1alpha1.MetadataProviderAudnexus,
		catalogv1alpha1.MetadataProviderComicVine, catalogv1alpha1.MetadataProviderMetron,
		catalogv1alpha1.MetadataProviderMangaDex, catalogv1alpha1.MetadataProviderAniList,
		catalogv1alpha1.MetadataProviderKitsu, catalogv1alpha1.MetadataProviderAnimeLists,
	}
	providers := make([]catalogv1alpha1.MetadataProvider, 0, len(types))
	for _, typ := range types {
		providers = append(providers, catalogv1alpha1.MetadataProvider{
			ObjectMeta: metav1.ObjectMeta{Name: string(typ), Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: typ, Enabled: enabled(), Priority: 50, ContactUserAgent: "clustarr-test (test@example.com)",
				SecretRef: &corev1.LocalObjectReference{Name: "creds"},
			},
		})
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()

	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)
	require.NoError(t, err)

	var got struct{ movies, series, artists, books, audiobooks, comics, artwork, resolvers, pages []string }
	for _, p := range reg.Movies {
		got.movies = append(got.movies, p.Name())
	}
	for _, p := range reg.Series {
		got.series = append(got.series, p.Name())
	}
	for _, p := range reg.Artists {
		got.artists = append(got.artists, p.Name())
	}
	for _, p := range reg.Books {
		got.books = append(got.books, p.Name())
	}
	for _, p := range reg.Audiobooks {
		got.audiobooks = append(got.audiobooks, p.Name())
	}
	for _, p := range reg.Comics {
		got.comics = append(got.comics, p.Name())
	}
	for _, p := range reg.Artwork {
		got.artwork = append(got.artwork, p.Name())
	}
	for _, p := range reg.Resolvers {
		got.resolvers = append(got.resolvers, p.Name())
	}
	for _, p := range reg.Pages {
		got.pages = append(got.pages, p.Name())
	}
	require.Equal(t, []string{"tmdb"}, got.movies)
	require.Equal(t, []string{"tvdb"}, got.series)
	require.Equal(t, []string{"musicbrainz"}, got.artists)
	require.Equal(t, []string{"openlibrary", "hardcover"}, got.books, "at equal priority the provider a Book is keyed by answers first")
	require.Equal(t, []string{"audnexus"}, got.audiobooks)
	require.Equal(t, []string{"comicvine", "mangadex", "metron"}, got.comics, "AniList is never a comic source")
	require.Equal(t, []string{"coverart", "fanart"}, got.artwork)
	require.ElementsMatch(t, []string{"metron", "mangadex", "anilist", "kitsu", "animelists", "tvdb", "tmdb"}, got.resolvers)
	require.Equal(t, []string{"hardcover", "metron"}, got.pages, "the two supplementary providers with pages (2026-11-10 design §9.3, §9.4), each the client itself, and no primary")
	// TheTVDB looks a series' TVDB id up by its IMDb id, last: it fills a gap
	// the crosswalks leave and never replaces an id they resolve, which an
	// import list keys its Series by (the owner's MAL list, 2026-10-21).
	require.Equal(t, "tvdb", got.resolvers[len(got.resolvers)-2])
	require.Equal(t, reg.Series[0], reg.Resolvers[len(reg.Resolvers)-2], "the series provider's own client")
	// TMDB looks a movie's TMDB id up by its IMDb id, after them: a Movie is
	// keyed by its TMDB id, and an imdbCSV list names films by IMDb id alone
	// (talos, 2026-12-16).
	require.Equal(t, "tmdb", got.resolvers[len(got.resolvers)-1])
	require.Equal(t, reg.Movies[0], reg.Resolvers[len(reg.Resolvers)-1], "the movie provider's own client")
}

// TestBuildRegistryWiresTMDBAsARatingsProviderToo proves the same *tmdb.Client
// lands in both reg.Movies and reg.Ratings (spec §C.2's table: tmdb
// declares its own source "from the fetch it already performs").
func TestBuildRegistryWiresTMDBAsARatingsProviderToo(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "tmdb-key", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyAPIKey: []byte("test-key")},
	}
	providers := []catalogv1alpha1.MetadataProvider{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "tmdb", Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: catalogv1alpha1.MetadataProviderTMDB, Enabled: enabled(),
				SecretRef: &corev1.LocalObjectReference{Name: "tmdb-key"},
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()
	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)
	require.NoError(t, err)

	require.Len(t, reg.Ratings, 1)
	require.Equal(t, "tmdb", reg.Ratings[0].Name())
	require.Equal(t, reg.Movies[0], reg.Ratings[0], "the same client instance fills both slots")
	require.Len(t, reg.Extras, 1, "tmdb's tv record is where a series' tagline and keywords come from (full-metadata spec §3.4)")
	require.Equal(t, reg.Movies[0], reg.Extras[0])
}

// TestBuildRegistryWiresMDBListWithBothKeys proves an mdblist
// MetadataProvider lands in reg.Ratings after tmdb and reads the Secret's
// optional apiKeySecondary: the stand-in server refuses the first key with
// a 429, and the ratings still arrive, through the second.
func TestBuildRegistryWiresMDBListWithBothKeys(t *testing.T) {
	var used []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("apikey")
		used = append(used, key)
		if key == "first" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"ratings":[{"source":"metacritic","value":74,"score":74,"votes":42,"url":"/inception"}]}`))
	}))
	defer srv.Close()

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "keys", Namespace: "clustarr"},
		Data: map[string][]byte{
			catalogv1alpha1.MetadataSecretKeyAPIKey:          []byte("first"),
			catalogv1alpha1.MetadataSecretKeyAPIKeySecondary: []byte("second"),
		},
	}
	mp := func(typ catalogv1alpha1.MetadataProviderType, priority int32, base *string) catalogv1alpha1.MetadataProvider {
		return catalogv1alpha1.MetadataProvider{
			ObjectMeta: metav1.ObjectMeta{Name: string(typ), Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: typ, Enabled: enabled(), Priority: priority, BaseURL: base,
				SecretRef: &corev1.LocalObjectReference{Name: "keys"},
			},
		}
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()
	reg, err := BuildRegistry(context.Background(), c, []catalogv1alpha1.MetadataProvider{
		mp(catalogv1alpha1.MetadataProviderMDBList, 60, &srv.URL),
		mp(catalogv1alpha1.MetadataProviderTMDB, 50, nil),
	}, srv.Client())
	require.NoError(t, err)
	require.Len(t, reg.Ratings, 2)
	require.Equal(t, "tmdb", reg.Ratings[0].Name())
	require.Equal(t, "mdblist", reg.Ratings[1].Name())

	got, err := reg.Ratings[1].Ratings(context.Background(), commonv1.MediaKindMovie, pkgmetadata.ExternalIDs{pkgmetadata.KeyTMDB: "27205"})
	require.NoError(t, err)
	require.EqualValues(t, 7400, got[pkgmetadata.RatingSourceMetacritic].ValueCentis)
	require.Equal(t, []string{"first", "second"}, used)
}

func TestBuildRegistryAnExplicitPriorityBeatsTheTieBreak(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyBearer: []byte("t")},
	}
	providers := []catalogv1alpha1.MetadataProvider{
		{ObjectMeta: metav1.ObjectMeta{Name: "openlibrary", Namespace: "clustarr"}, Spec: catalogv1alpha1.MetadataProviderSpec{
			Type: catalogv1alpha1.MetadataProviderOpenLibrary, Enabled: enabled(), Priority: 50, ContactUserAgent: "x (y@z)",
		}},
		{ObjectMeta: metav1.ObjectMeta{Name: "hardcover", Namespace: "clustarr"}, Spec: catalogv1alpha1.MetadataProviderSpec{
			Type: catalogv1alpha1.MetadataProviderHardcover, Enabled: enabled(), Priority: 10,
			SecretRef: &corev1.LocalObjectReference{Name: "creds"},
		}},
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()

	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)

	require.NoError(t, err)
	require.Equal(t, "hardcover", reg.Books[0].Name(), "the operator ranked it first")
}

// Until 2026-09-24 this and the next test expected the registry to fail;
// a missing credential now skips the one provider (see
// TestBuildRegistrySkipsAProviderWhoseCredentialsAreMissing) and the
// key's name still reaches the log through ErrProviderCredentials.
func TestBuildRegistrySkipsASupplementaryProviderWithoutItsCredential(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyAPIKey: []byte("k")},
	}
	providers := []catalogv1alpha1.MetadataProvider{{
		ObjectMeta: metav1.ObjectMeta{Name: "metron", Namespace: "clustarr"},
		Spec: catalogv1alpha1.MetadataProviderSpec{
			Type: catalogv1alpha1.MetadataProviderMetron, Enabled: enabled(),
			SecretRef: &corev1.LocalObjectReference{Name: "creds"},
		},
	}}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()

	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)
	require.NoError(t, err, "the misconfigured provider is skipped, not fatal")
	require.Empty(t, reg.Comics)
	_, err = secretValue(context.Background(), c, providers[0], catalogv1alpha1.MetadataSecretKeyBearer)
	require.ErrorContains(t, err, `"bearer"`, "metron authenticates with a Bearer token, not an api key")
	require.ErrorIs(t, err, ErrProviderCredentials)
}

func TestBuildRegistrySkipsAProviderWhoseSecretIsMissing(t *testing.T) {
	providers := []catalogv1alpha1.MetadataProvider{{
		ObjectMeta: metav1.ObjectMeta{Name: "tmdb", Namespace: "clustarr"},
		Spec: catalogv1alpha1.MetadataProviderSpec{
			Type: catalogv1alpha1.MetadataProviderTMDB, Enabled: enabled(),
			SecretRef: &corev1.LocalObjectReference{Name: "does-not-exist"},
		},
	}}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()
	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)
	require.NoError(t, err)
	require.Empty(t, reg.Movies, "tmdb without its Secret is skipped")
}

// A provider whose credentials cannot be read -- no secretRef, a Secret
// that is not there, or one without the key its type reads -- is skipped,
// not fatal: the controller already reports it Ready=False InvalidSpec, and
// one misconfigured provider must not take every other one down with the
// gateway. On kind-cluster-plex (2026-09-24) a hardcover provider made from
// the Settings page against a hand-made Secret holding apiKey, where
// hardcover reads bearer, crash-looped catalog-metadata until the key
// was added.
func TestBuildRegistrySkipsAProviderWhoseCredentialsAreMissing(t *testing.T) {
	good := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "tmdb-key", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyAPIKey: []byte("test-key")},
	}
	wrongKey := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "hardcover", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyAPIKey: []byte("a token under the wrong key")},
	}
	providers := []catalogv1alpha1.MetadataProvider{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "tmdb", Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: catalogv1alpha1.MetadataProviderTMDB, Enabled: enabled(),
				SecretRef: &corev1.LocalObjectReference{Name: "tmdb-key"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "hardcover", Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: catalogv1alpha1.MetadataProviderHardcover, Enabled: enabled(),
				SecretRef: &corev1.LocalObjectReference{Name: "hardcover"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "metron", Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: catalogv1alpha1.MetadataProviderMetron, Enabled: enabled(),
				SecretRef: &corev1.LocalObjectReference{Name: "not-there"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "comicvine", Namespace: "clustarr"},
			Spec:       catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderComicVine, Enabled: enabled()},
		},
	}

	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(good, wrongKey).Build()
	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)
	require.NoError(t, err, "three providers with unusable credentials must not fail the registry")
	require.Len(t, reg.Movies, 1, "tmdb, whose key is there, is wired")
	require.Empty(t, reg.Comics, "comicvine without a secretRef is skipped")
	require.Empty(t, reg.Books, "hardcover with the wrong key is skipped")

	// The error class is named, so the skip is deliberate and a build
	// failure of any other kind still fails the registry.
	_, err = secretValue(context.Background(), c, providers[1], catalogv1alpha1.MetadataSecretKeyBearer)
	require.ErrorIs(t, err, ErrProviderCredentials)
	_, err = secretValue(context.Background(), c, providers[2], catalogv1alpha1.MetadataSecretKeyBearer)
	require.ErrorIs(t, err, ErrProviderCredentials)
	_, err = secretValue(context.Background(), c, providers[3], catalogv1alpha1.MetadataSecretKeyAPIKey)
	require.ErrorIs(t, err, ErrProviderCredentials)
}

// TheIntroDB needs no key: a provider without a secretRef still builds and
// fills the Markers slot, and one with a key builds too.
func TestBuildRegistryWiresTheIntroDBWithOrWithoutAKey(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "introdb-key", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyAPIKey: []byte("k")},
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()
	for name, ref := range map[string]*corev1.LocalObjectReference{"anonymous": nil, "keyed": {Name: "introdb-key"}} {
		t.Run(name, func(t *testing.T) {
			reg, err := BuildRegistry(context.Background(), c, []catalogv1alpha1.MetadataProvider{{
				ObjectMeta: metav1.ObjectMeta{Name: "theintrodb", Namespace: "clustarr"},
				Spec: catalogv1alpha1.MetadataProviderSpec{
					Type: catalogv1alpha1.MetadataProviderTheIntroDB, Enabled: enabled(), SecretRef: ref,
				},
			}}, http.DefaultClient)
			require.NoError(t, err)
			require.Len(t, reg.Markers, 1)
			require.Equal(t, "theintrodb", reg.Markers[0].Name())
		})
	}
}

// A plex MetadataProvider reads secretRef key "token" and is both a
// resolver (a Movie's or Series' plex id) and a PlexProvider (a show's
// seasons and episodes).
func TestBuildRegistryWiresPlexAsAResolverAndAPlexProvider(t *testing.T) {
	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("X-Plex-Token")
		b, err := os.ReadFile("../../../test/data/metadata/plex/matches_movie_tmdb_329865.json")
		require.NoError(t, err)
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "plex-token", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyToken: []byte("tok")},
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()
	reg, err := BuildRegistry(context.Background(), c, []catalogv1alpha1.MetadataProvider{{
		ObjectMeta: metav1.ObjectMeta{Name: "plex", Namespace: "clustarr"},
		Spec: catalogv1alpha1.MetadataProviderSpec{
			Type: catalogv1alpha1.MetadataProviderPlex, Enabled: enabled(), BaseURL: &srv.URL,
			SecretRef: &corev1.LocalObjectReference{Name: "plex-token"},
		},
	}}, srv.Client())
	require.NoError(t, err)
	require.Len(t, reg.Resolvers, 1)
	require.Len(t, reg.Plex, 1)
	got, err := reg.Resolvers[0].Resolve(context.Background(), commonv1.MediaKindMovie, pkgmetadata.ExternalIDs{pkgmetadata.KeyTMDB: "329865"})
	require.NoError(t, err)
	require.Equal(t, "5d776b83fb0d55001f56a04b", got[pkgmetadata.KeyPlex])
	require.Equal(t, "tok", gotToken)
}

// TestBuildRegistrySupplementaryProvidersLoseAPriorityTieToPrimaryOnes is the
// tie-break guard, ported from app/catalog/controller/metadataprovider when
// that package's unused BuildRegistry was deleted (design 2026-10-06 §4.3 C4):
// at equal priority a provider a catalog CR is keyed by answers before a
// supplementary one, whatever the list order.
func TestBuildRegistrySupplementaryProvidersLoseAPriorityTieToPrimaryOnes(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "clustarr"},
		Data: map[string][]byte{
			catalogv1alpha1.MetadataSecretKeyAPIKey: []byte("k"),
			catalogv1alpha1.MetadataSecretKeyBearer: []byte("t"),
		},
	}
	mp := func(name string, typ catalogv1alpha1.MetadataProviderType, priority int32) catalogv1alpha1.MetadataProvider {
		return catalogv1alpha1.MetadataProvider{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "clustarr"},
			Spec: catalogv1alpha1.MetadataProviderSpec{
				Type: typ, Enabled: enabled(), Priority: priority, ContactUserAgent: "clustarr-test (test@example.com)",
				SecretRef: &corev1.LocalObjectReference{Name: "creds"},
			},
		}
	}
	providers := []catalogv1alpha1.MetadataProvider{
		mp("a-hardcover", catalogv1alpha1.MetadataProviderHardcover, 50),
		mp("b-openlibrary", catalogv1alpha1.MetadataProviderOpenLibrary, 50),
		mp("a-metron", catalogv1alpha1.MetadataProviderMetron, 50),
		mp("b-comicvine", catalogv1alpha1.MetadataProviderComicVine, 50),
		mp("c-mangadex", catalogv1alpha1.MetadataProviderMangaDex, 40),
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()

	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)
	require.NoError(t, err)

	names := func(n int, name func(int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = name(i)
		}
		return out
	}
	require.Equal(t, []string{"openlibrary", "hardcover"}, names(len(reg.Books), func(i int) string { return reg.Books[i].Name() }))
	require.Equal(t, []string{"mangadex", "comicvine", "metron"}, names(len(reg.Comics), func(i int) string { return reg.Comics[i].Name() }),
		"priority first; at a tie the provider a Comic can be keyed by answers before Metron")
}

// Languages is each enabled provider type's spec.language, the highest
// priority of its type first, and For picks a kind's primary provider's --
// a Comic's by its source -- defaulting to "en" (2026-11-10 design §5.4).
func TestLanguagesReadTheProvidersInRegistryOrder(t *testing.T) {
	off := false
	providers := []catalogv1alpha1.MetadataProvider{
		{ObjectMeta: metav1.ObjectMeta{Name: "mb-backup"}, Spec: catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderMusicBrainz, Enabled: enabled(), Priority: 90, Language: "fr"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "mb"}, Spec: catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderMusicBrainz, Enabled: enabled(), Priority: 10, Language: " de "}},
		{ObjectMeta: metav1.ObjectMeta{Name: "ol-off"}, Spec: catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderOpenLibrary, Enabled: &off, Priority: 1, Language: "it"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "ol"}, Spec: catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderOpenLibrary, Enabled: enabled(), Language: "pt-BR"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "mangadex"}, Spec: catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderMangaDex, Enabled: enabled(), Language: "ja"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "comicvine"}, Spec: catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderComicVine, Enabled: enabled()}},
	}
	langs := Languages(providers)

	require.Equal(t, "de", langs.For(&catalogv1alpha1.Artist{}), "the higher-priority provider's language, trimmed")
	require.Equal(t, "de", langs.For(&catalogv1alpha1.Album{}))
	require.Equal(t, "pt-BR", langs.For(&catalogv1alpha1.Author{}), "a disabled provider's language is not read")
	require.Equal(t, "pt-BR", langs.For(&catalogv1alpha1.Book{}))
	require.Equal(t, DefaultFetchLanguage, langs.For(&catalogv1alpha1.Audiobook{}), "no audnexus provider: en")
	require.Equal(t, DefaultFetchLanguage, langs.For(&catalogv1alpha1.Comic{Spec: catalogv1alpha1.ComicSpec{Source: catalogv1alpha1.ComicSourceComicVine}}), "comicvine names no language: en")
	require.Equal(t, "ja", langs.For(&catalogv1alpha1.Comic{Spec: catalogv1alpha1.ComicSpec{Source: catalogv1alpha1.ComicSourceMangaDex}}), "a manga's language is MangaDex's")
	require.Equal(t, DefaultFetchLanguage, FetchLanguages(nil).For(&catalogv1alpha1.Artist{}), "a nil table answers the default")
}

// Hardcover is wired as a RatingsProvider beside a BookProvider, and
// MangaDex is built with the provider's language (2026-11-10 design §5.4).
func TestBuildRegistryWiresHardcoverAsARatingsProvider(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "hc", Namespace: "clustarr"},
		Data:       map[string][]byte{catalogv1alpha1.MetadataSecretKeyBearer: []byte("tok")},
	}
	providers := []catalogv1alpha1.MetadataProvider{{
		ObjectMeta: metav1.ObjectMeta{Name: "hardcover", Namespace: "clustarr"},
		Spec: catalogv1alpha1.MetadataProviderSpec{
			Type: catalogv1alpha1.MetadataProviderHardcover, Enabled: enabled(),
			SecretRef: &corev1.LocalObjectReference{Name: "hc"},
		},
	}}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(secret).Build()
	reg, err := BuildRegistry(context.Background(), c, providers, http.DefaultClient)
	require.NoError(t, err)
	require.Len(t, reg.Books, 1)
	require.Len(t, reg.Ratings, 1, "a Book's Hardcover rating comes through enrichRatings")
	require.Equal(t, "hardcover", reg.Ratings[0].Name())
	require.Equal(t, []string{pkgmetadata.RatingSourceHardcover}, reg.Ratings[0].RatingSources(commonv1.MediaKindBook))
	require.Empty(t, reg.Ratings[0].RatingSources(commonv1.MediaKindMovie))
}

// A mediux provider is wired as the image-set source with no credentials:
// MediUX's API has taken none since it moved to api.mediux.io (2026-12-30).
// The provider below is talos's, whose secretRef names the token the retired
// API took; there is no such Secret here, and the source is built and
// answers all the same, preferring images in the provider's language.
func TestBuildRegistryWiresMediuxWithNoCredentials(t *testing.T) {
	srv := recorded.New(t, "../../../test/data/metadata/mediux")
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()
	reg, err := BuildRegistry(context.Background(), c, []catalogv1alpha1.MetadataProvider{{
		ObjectMeta: metav1.ObjectMeta{Name: "mediux", Namespace: "clustarr"},
		Spec: catalogv1alpha1.MetadataProviderSpec{
			Type: catalogv1alpha1.MetadataProviderMediux, Enabled: enabled(), BaseURL: &srv.URL,
			Language: "en", Region: "US", SecretRef: &corev1.LocalObjectReference{Name: "mediux"},
		},
	}}, srv.Client())
	require.NoError(t, err)
	require.Len(t, reg.ImageSets, 1)
	set, err := reg.ImageSets[0].ImageSet(context.Background(), pkgmetadata.ImageSetQuery{Kind: commonv1.MediaKindSeries, TVDBID: "384541"})
	require.NoError(t, err)
	require.Equal(t, "41471", set.SetID)
	require.Contains(t, set.Reason, "poster in en")
	require.Len(t, set.Images, 24)
}
