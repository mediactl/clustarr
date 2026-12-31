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
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
)

// TestAdmissionMatchesYieldableKinds holds ImportListSpec's three R-10 CEL
// rules (task X14 applied them, verbatim from x7b-report) to the table the
// controller and the worker enforce, importliststate.YieldableKinds, for every
// provider and every kind the enum admits. The two encode one decision --
// a list may name only kinds its provider can yield -- and nothing else ties
// them together: a provider added to one and not the other would either be
// admitted and then refused by the controller as UnsupportedKind, or refused
// at admission for a kind the worker could sync.
//
// Each create is a server-side dry run against the real apiserver, so the
// CRD's compiled CEL is what answers.
func TestAdmissionMatchesYieldableKinds(t *testing.T) {
	c := requireEnvtest(t)
	ctx := context.Background()

	providers := map[string]func(*catalogv1alpha1.ImportListSpec){
		"trakt": func(s *catalogv1alpha1.ImportListSpec) {
			s.Trakt = &catalogv1alpha1.TraktList{ListType: catalogv1alpha1.TraktListTypeWatchlist, Username: "u"}
		},
		"plex":     func(s *catalogv1alpha1.ImportListSpec) { s.Plex = &catalogv1alpha1.PlexWatchlist{} },
		"tmdb":     func(s *catalogv1alpha1.ImportListSpec) { s.Tmdb = &catalogv1alpha1.TmdbList{ListID: new("1")} },
		"mdblist":  func(s *catalogv1alpha1.ImportListSpec) { s.Mdblist = &catalogv1alpha1.MdbList{URL: "http://m/l.json"} },
		"stevenLu": func(s *catalogv1alpha1.ImportListSpec) { s.StevenLu = &catalogv1alpha1.StevenLu{} },
		"imdbCSV": func(s *catalogv1alpha1.ImportListSpec) {
			s.ImdbCSV = &catalogv1alpha1.CSVList{ConfigMapRef: corev1.LocalObjectReference{Name: "csv"}}
		},
		"custom": func(s *catalogv1alpha1.ImportListSpec) {
			s.Custom = &catalogv1alpha1.CustomList{URL: "http://c/l.json"}
		},
		"llm": func(s *catalogv1alpha1.ImportListSpec) {
			s.LLM = &catalogv1alpha1.LLMList{Prompt: "cozy mysteries"}
		},
		"recommended": func(s *catalogv1alpha1.ImportListSpec) {
			s.Recommended = &catalogv1alpha1.RecommendedList{User: "ann"}
		},
		"letterboxd": func(s *catalogv1alpha1.ImportListSpec) {
			s.Letterboxd = &catalogv1alpha1.LetterboxdList{URL: "https://letterboxd.com/official/list/top-250-animated-films/"}
		},
	}
	for _, kind := range []catalogv1alpha1.ArrKind{
		catalogv1alpha1.ArrKindRadarr, catalogv1alpha1.ArrKindSonarr, catalogv1alpha1.ArrKindLidarr,
		catalogv1alpha1.ArrKindReadarr, catalogv1alpha1.ArrKindClustarr,
	} {
		providers["arr/"+string(kind)] = func(s *catalogv1alpha1.ImportListSpec) {
			s.Arr = &catalogv1alpha1.ArrList{BaseURL: "http://arr", Kind: kind}
		}
	}
	kinds := []commonv1.MediaKind{
		commonv1.MediaKindMovie, commonv1.MediaKindSeries, commonv1.MediaKindAlbum,
		commonv1.MediaKindBook, commonv1.MediaKindAudiobook, commonv1.MediaKindComic,
	}

	var admitted, refused int
	for name, set := range providers {
		for _, kind := range kinds {
			t.Run(fmt.Sprintf("%s/%s", name, kind), func(t *testing.T) {
				spec := catalogv1alpha1.ImportListSpec{
					Kinds:    []string{string(kind)},
					Defaults: catalogv1alpha1.ListDefaults{QualityProfileRef: "q", RootFolderRef: "r"},
				}
				set(&spec)
				il := &catalogv1alpha1.ImportList{
					ObjectMeta: metav1.ObjectMeta{Name: "r10-probe", Namespace: "default"},
					Spec:       spec,
				}
				err := c.Create(ctx, il, client.DryRunAll)
				if importliststate.CanYield(spec, kind) {
					admitted++
					require.NoError(t, err, "admission refused a kind importliststate.YieldableKinds says %s can yield", name)
					return
				}
				refused++
				require.Error(t, err, "admission accepted a kind importliststate.YieldableKinds says %s cannot yield", name)
				require.Contains(t, err.Error(), "yield", "refused for another reason than R-10: %v", err)
			})
		}
	}
	require.Positive(t, admitted, "no provider/kind pair was admitted; the fixture specs are invalid")
	require.Positive(t, refused, "no provider/kind pair was refused; the R-10 rules are not installed")
}

// An Anime library names a quality profile only with its root folder:
// without one the anime is added as TV Shows' and its root folder's anime
// defaults replace the profile, so the list's would never hold.
func TestAdmissionRefusesAnAnimeProfileWithoutItsRootFolder(t *testing.T) {
	c := requireEnvtest(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		anime catalogv1alpha1.ListLibrary
		ok    bool
	}{
		"profile alone":         {catalogv1alpha1.ListLibrary{QualityProfileRef: "anime-dual"}, false},
		"profile and root":      {catalogv1alpha1.ListLibrary{QualityProfileRef: "anime-dual", RootFolderRef: "anime"}, true},
		"root alone":            {catalogv1alpha1.ListLibrary{RootFolderRef: "anime"}, true},
		"switched off, no refs": {catalogv1alpha1.ListLibrary{Enabled: new(false)}, true},
	} {
		t.Run(name, func(t *testing.T) {
			il := &catalogv1alpha1.ImportList{
				ObjectMeta: metav1.ObjectMeta{Name: "libraries-probe", Namespace: "default"},
				Spec: catalogv1alpha1.ImportListSpec{
					Kinds: []string{"series"}, Plex: &catalogv1alpha1.PlexWatchlist{},
					Defaults:  catalogv1alpha1.ListDefaults{QualityProfileRef: "q", RootFolderRef: "r"},
					Libraries: &catalogv1alpha1.ListLibraries{Anime: &tc.anime},
				},
			}
			err := c.Create(ctx, il, client.DryRunAll)
			if tc.ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), "libraries.anime names a quality profile only with its root folder")
		})
	}
}

// A Letterboxd list's url is a list's or a watchlist's page on
// letterboxd.com: a film's page, another site or a list's own page 2 is
// refused at admission.
func TestAdmissionTakesOnlyALetterboxdListsAddress(t *testing.T) {
	c := requireEnvtest(t)
	ctx := context.Background()
	for url, ok := range map[string]bool{
		"https://letterboxd.com/official/list/top-250-animated-films/":        true,
		"https://letterboxd.com/official/list/top-250-animated-films":         true,
		"https://letterboxd.com/dave/watchlist/":                              true,
		"https://letterboxd.com/film/spirited-away/":                          false,
		"https://letterboxd.com/official/list/top-250-animated-films/page/2/": false,
		"http://letterboxd.com/dave/watchlist/":                               false,
		"https://letterboxdXcom/dave/watchlist/":                              false,
		"https://mdblist.com/lists/appkins-so3yo0/criterion-collection/json":  false,
	} {
		t.Run(url, func(t *testing.T) {
			il := &catalogv1alpha1.ImportList{
				Name: "letterboxd-probe", Namespace: "default",
				Spec: catalogv1alpha1.ImportListSpec{
					Kinds: []string{"movie"}, Letterboxd: &catalogv1alpha1.LetterboxdList{URL: url},
					Defaults: catalogv1alpha1.ListDefaults{QualityProfileRef: "q", RootFolderRef: "r"},
				},
			}
			err := c.Create(ctx, il, client.DryRunAll)
			if ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), "url is a letterboxd.com list or watchlist")
		})
	}
}

// A list's collection holds its movies and series: a list that yields
// neither is refused one; an llm list's limit is 1 to 50, and only a
// freeform one may ignore the history.
func TestAdmissionHoldsACollectionToMoviesAndSeries(t *testing.T) {
	c := requireEnvtest(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		spec catalogv1alpha1.ImportListSpec
		want string
	}{
		"films": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, LLM: &catalogv1alpha1.LLMList{Prompt: "cozy mysteries", Limit: 50},
			Collection: &catalogv1alpha1.ListCollection{Title: "Picks"},
		}},
		"albums": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"album"}, Custom: &catalogv1alpha1.CustomList{URL: "https://example.com/list.json"},
			Collection: &catalogv1alpha1.ListCollection{},
		}, want: "a collection holds the list's movies and series"},
		"too many titles": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"series"}, LLM: &catalogv1alpha1.LLMList{Prompt: "cozy mysteries", Limit: 51},
		}, want: "spec.llm.limit"},
		"grounded without history": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, LLM: &catalogv1alpha1.LLMList{Prompt: "nineties thrillers", IgnoreHistory: true},
		}, want: "ignoreHistory needs freeform"},
		"recommended at the owner's bar": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie", "series"}, Recommended: &catalogv1alpha1.RecommendedList{User: "ann", MinScore: 80},
		}},
		"recommended under the lowest bar": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Recommended: &catalogv1alpha1.RecommendedList{User: "ann", MinScore: 59},
		}, want: "spec.recommended.minScore"},
		"recommended past the scale": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Recommended: &catalogv1alpha1.RecommendedList{User: "ann", MinScore: 101},
		}, want: "spec.recommended.minScore"},
		"recommended names no one": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Recommended: &catalogv1alpha1.RecommendedList{},
		}, want: "spec.recommended.user"},
		"recommended with an album": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"album"}, Recommended: &catalogv1alpha1.RecommendedList{User: "ann"},
		}, want: "a recommended list yields only movie and series"},
		"recommended names a blank": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Recommended: &catalogv1alpha1.RecommendedList{User: "  "},
		}, want: "spec.recommended.user"},
		// A title leaves such a list by being downloaded: a level that
		// removes what left would delete what the list had fetched.
		"recommended that deletes what left it": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Recommended: &catalogv1alpha1.RecommendedList{User: "ann"},
			SyncLevel: catalogv1alpha1.SyncLevelRemoveAndDelete,
		}, want: "syncLevel is disabled or logOnly"},
		"recommended that unmonitors what left it": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Recommended: &catalogv1alpha1.RecommendedList{User: "ann"},
			SyncLevel: catalogv1alpha1.SyncLevelKeepAndUnmonitor,
		}, want: "syncLevel is disabled or logOnly"},
		"llm that removes what left it": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, LLM: &catalogv1alpha1.LLMList{Prompt: "cozy mysteries"},
			SyncLevel: catalogv1alpha1.SyncLevelRemoveAndKeep,
		}, want: "syncLevel is disabled or logOnly"},
		"recommended that logs": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Recommended: &catalogv1alpha1.RecommendedList{User: "ann"},
			SyncLevel: catalogv1alpha1.SyncLevelLogOnly,
		}},
		"recommended with the sync off": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Recommended: &catalogv1alpha1.RecommendedList{User: "ann"},
			SyncLevel: catalogv1alpha1.SyncLevelDisabled,
		}},
		"a custom list may remove": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Custom: &catalogv1alpha1.CustomList{URL: "https://example.com/list.json"},
			SyncLevel: catalogv1alpha1.SyncLevelRemoveAndDelete,
		}},
		"freeform without history": {spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, LLM: &catalogv1alpha1.LLMList{Prompt: "nineties thrillers", Freeform: true, IgnoreHistory: true},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.spec.Defaults = catalogv1alpha1.ListDefaults{QualityProfileRef: "q", RootFolderRef: "r"}
			il := &catalogv1alpha1.ImportList{Name: "collection-probe", Namespace: "default", Spec: tc.spec}
			err := c.Create(ctx, il, client.DryRunAll)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// A poll is 15 s at the least; the zero a Go client writes for an unset
// interval is no interval.
func TestAdmissionRefusesAPollUnderFifteenSeconds(t *testing.T) {
	c := requireEnvtest(t)
	ctx := context.Background()
	ns := createNamespace(t, ctx, c, "il-interval")
	for i, tc := range []struct {
		every time.Duration
		ok    bool
	}{{0, true}, {15 * time.Second, true}, {45 * time.Minute, true}, {14 * time.Second, false}, {-time.Minute, false}} {
		il := &catalogv1alpha1.ImportList{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: fmt.Sprintf("every-%d", i)},
			Spec: catalogv1alpha1.ImportListSpec{
				Kinds: []string{"movie"}, Plex: &catalogv1alpha1.PlexWatchlist{},
				SecretRef:       &corev1.LocalObjectReference{Name: "plex-token"},
				RefreshInterval: metav1.Duration{Duration: tc.every},
				Defaults:        catalogv1alpha1.ListDefaults{QualityProfileRef: "hd-1080p", RootFolderRef: "movies"},
			},
		}
		err := c.Create(ctx, il)
		if tc.ok {
			assert.NoError(t, err, "%s", tc.every)
			continue
		}
		assert.ErrorContains(t, err, "refreshInterval is 15s at the least", "%s", tc.every)
	}
}
