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

package plexfilter_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/plexfilter"
)

// msg is a collection's spec as the data service answers it: what the ui
// holds and checks.
func msg(spec catalogv1.PlexCollectionSpec) *pb.PlexCollection {
	return mapping.PlexCollections.Message(&catalogv1.PlexCollection{Spec: spec})
}

// itemType is an item type as the data service names it.
func itemType(t catalogv1.PlexItemType) pb.PlexItemType {
	return msg(catalogv1.PlexCollectionSpec{ItemType: t}).GetItemType()
}

// recordedFields reads a fixture's Meta -- talos's PMS 1.43.5, 2026-11-10
// -- into fields by Plex type ("movie", "show", "episode").
func recordedFields(t *testing.T, path string) map[string][]plexfilter.Field {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc struct {
		MediaContainer struct {
			Meta struct {
				Type []struct {
					Type  string `json:"type"`
					Field []struct {
						Key   string `json:"key"`
						Title string `json:"title"`
						Type  string `json:"type"`
					} `json:"Field"`
				} `json:"Type"`
			} `json:"Meta"`
		} `json:"MediaContainer"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	out := map[string][]plexfilter.Field{}
	for _, ty := range doc.MediaContainer.Meta.Type {
		for _, f := range ty.Field {
			out[ty.Type] = append(out[ty.Type], plexfilter.Field{Key: f.Key, Title: f.Title, Type: plexfilter.FieldType(f.Type)})
		}
	}
	return out
}

func TestCatalogueMatchesRecordedMeta(t *testing.T) {
	movie := recordedFields(t, "../../test/data/plexfilter/meta-movie.json")
	tv := recordedFields(t, "../../test/data/plexfilter/meta-tv.json")
	require.Len(t, movie["movie"], 39)
	require.Len(t, tv["show"], 20)
	require.Len(t, tv["episode"], 26)

	assert.Equal(t, movie["movie"], plexfilter.Fields(itemType(catalogv1.PlexItemMovie)))
	tvFields := append(append([]plexfilter.Field{}, tv["show"]...), tv["episode"]...)
	for _, it := range []catalogv1.PlexItemType{catalogv1.PlexItemShow, catalogv1.PlexItemSeason, catalogv1.PlexItemEpisode} {
		assert.Equal(t, tvFields, plexfilter.Fields(itemType(it)), "item type %s", it)
	}
}

func TestSortsMatchRecordedMeta(t *testing.T) {
	read := func(path string) map[string][]plexfilter.Sort {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		var doc struct {
			MediaContainer struct {
				Meta struct {
					Type []struct {
						Type string `json:"type"`
						Sort []struct {
							Key   string `json:"key"`
							Title string `json:"title"`
						} `json:"Sort"`
					} `json:"Type"`
				} `json:"Meta"`
			} `json:"MediaContainer"`
		}
		require.NoError(t, json.Unmarshal(raw, &doc))
		out := map[string][]plexfilter.Sort{}
		for _, ty := range doc.MediaContainer.Meta.Type {
			for _, s := range ty.Sort {
				out[ty.Type] = append(out[ty.Type], plexfilter.Sort{Key: s.Key, Title: s.Title})
			}
		}
		return out
	}
	movie := read("../../test/data/plexfilter/meta-movie.json")
	tv := read("../../test/data/plexfilter/meta-tv.json")
	assert.Equal(t, movie["movie"], plexfilter.Sorts(itemType(catalogv1.PlexItemMovie)))
	assert.Equal(t, tv["show"], plexfilter.Sorts(itemType(catalogv1.PlexItemShow)))
	assert.Equal(t, tv["season"], plexfilter.Sorts(itemType(catalogv1.PlexItemSeason)))
	assert.Equal(t, tv["episode"], plexfilter.Sorts(itemType(catalogv1.PlexItemEpisode)))
}

func animeDubbed() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "TV Shows", Title: "Anime Dubbed", ItemType: catalogv1.PlexItemShow,
		Filter: &catalogv1.PlexFilter{Match: catalogv1.PlexMatchAll, Rules: []catalogv1.PlexFilterRule{
			{Field: "episode.audioLanguage", Operator: catalogv1.PlexOpIs, Value: "en"},
			{Field: "show.genre", Operator: catalogv1.PlexOpIs, Value: "Anime"},
		}},
		Sort: &catalogv1.PlexSort{Field: "titleSort"},
	}
}

func netflix() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "TV Shows", Title: "Netflix", ItemType: catalogv1.PlexItemShow,
		Filter: &catalogv1.PlexFilter{Match: catalogv1.PlexMatchAll, Rules: []catalogv1.PlexFilterRule{
			{Field: "show.network", Operator: catalogv1.PlexOpIs, Value: "Netflix"},
		}},
	}
}

func up() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Movies", Title: "UP", ItemType: catalogv1.PlexItemMovie,
		Filter: &catalogv1.PlexFilter{Match: catalogv1.PlexMatchAny, Rules: []catalogv1.PlexFilterRule{
			{Field: "title", Operator: catalogv1.PlexOpIs, Value: "Seven Up!"},
			{Match: catalogv1.PlexMatchAll, Rules: []catalogv1.PlexCondition{
				{Field: "genre", Operator: catalogv1.PlexOpIs, Value: "Documentary"},
				{Field: "title", Operator: catalogv1.PlexOpContains, Value: "Up"},
			}},
		}},
	}
}

func ghibli() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Movies", Title: "Studio Ghibli Essentials", ItemType: catalogv1.PlexItemMovie,
		Members: &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{
			{Kind: "Movie", Name: "spirited-away-2001"},
			{Kind: "Movie", Name: "my-neighbor-totoro-1988"},
		}},
		Summary:  ptr.To("Every Ghibli film worth a rewatch."),
		Settings: &catalogv1.PlexCollectionSettings{Order: catalogv1.PlexOrderReleaseDate},
	}
}

// upCollection is TMDB's "The Up Collection", its title left to TMDB.
func upCollection() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Movies", ItemType: catalogv1.PlexItemMovie,
		TMDBCollection: &catalogv1.PlexTMDBCollection{ID: 95051},
		Settings:       &catalogv1.PlexCollectionSettings{Mode: catalogv1.PlexModeHideItems, Order: catalogv1.PlexOrderReleaseDate},
	}
}

func TestValidateAcceptsTheReferenceCollections(t *testing.T) {
	for name, spec := range map[string]catalogv1.PlexCollectionSpec{
		"Anime Dubbed": animeDubbed(), "Netflix": netflix(), "UP": up(), "Ghibli": ghibli(), "The Up Collection": upCollection(),
	} {
		assert.NoError(t, plexfilter.Validate(msg(spec)), name)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*catalogv1.PlexCollectionSpec)
		base   func() catalogv1.PlexCollectionSpec
		path   string
	}{
		{"a tag cannot contain", func(s *catalogv1.PlexCollectionSpec) {
			s.Filter.Rules[0] = catalogv1.PlexFilterRule{Field: "genre", Operator: catalogv1.PlexOpContains, Value: "Doc"}
		}, up, "filter.rules[0]"},
		{"a TV field in a movie collection", func(s *catalogv1.PlexCollectionSpec) {
			s.Filter.Rules[0] = catalogv1.PlexFilterRule{Field: "show.network", Operator: catalogv1.PlexOpIs, Value: "Netflix"}
		}, up, "filter.rules[0]"},
		{"a condition with no value", func(s *catalogv1.PlexCollectionSpec) {
			s.Filter.Rules[0].Value = ""
		}, up, "filter.rules[0]"},
		{"a condition in a group with an unknown field", func(s *catalogv1.PlexCollectionSpec) {
			s.Filter.Rules[1].Rules[1].Field = "nonsense"
		}, up, "filter.rules[1].rules[1]"},
		{"a rule both condition and group", func(s *catalogv1.PlexCollectionSpec) {
			s.Filter.Rules[0].Match = catalogv1.PlexMatchAll
		}, up, "filter.rules[0]"},
		{"33 rules", func(s *catalogv1.PlexCollectionSpec) {
			for len(s.Filter.Rules) < 33 {
				s.Filter.Rules = append(s.Filter.Rules, s.Filter.Rules[0])
			}
		}, netflix, "filter.rules"},
		{"both filter and members", func(s *catalogv1.PlexCollectionSpec) {
			s.Members = ghibli().Members
		}, up, "members"},
		{"a Series in a movie collection", func(s *catalogv1.PlexCollectionSpec) {
			s.Members.Items[0].Kind = "Series"
		}, ghibli, "members.items[0]"},
		{"a duplicate member", func(s *catalogv1.PlexCollectionSpec) {
			s.Members.Items[1] = s.Members.Items[0]
		}, ghibli, "members.items[1]"},
		{"an order on a smart collection", func(s *catalogv1.PlexCollectionSpec) {
			s.Settings = &catalogv1.PlexCollectionSettings{Order: catalogv1.PlexOrderAlphabetical}
		}, up, "settings.order"},
		{"a sort the item type lacks", func(s *catalogv1.PlexCollectionSpec) {
			s.Sort = &catalogv1.PlexSort{Field: "unviewedLeafCount"}
		}, up, "sort.field"},
		{"a TMDB collection with a filter", func(s *catalogv1.PlexCollectionSpec) {
			s.Filter = up().Filter
		}, upCollection, "tmdbCollection"},
		{"a TMDB collection with members", func(s *catalogv1.PlexCollectionSpec) {
			s.Members = ghibli().Members
		}, upCollection, "tmdbCollection"},
		{"a TMDB collection without an id", func(s *catalogv1.PlexCollectionSpec) {
			s.TMDBCollection.ID = 0
		}, upCollection, "tmdbCollection.id"},
		{"a TMDB collection of shows", func(s *catalogv1.PlexCollectionSpec) {
			s.ItemType = catalogv1.PlexItemShow
		}, upCollection, "tmdbCollection"},
		{"a TMDB collection with a sort", func(s *catalogv1.PlexCollectionSpec) {
			s.Sort = &catalogv1.PlexSort{Field: "titleSort"}
		}, upCollection, "sort"},
		{"a smart collection without a title", func(s *catalogv1.PlexCollectionSpec) {
			s.Title = ""
		}, up, "title"},
		{"neither filter, members nor a TMDB collection", func(s *catalogv1.PlexCollectionSpec) {
			s.Filter = nil
		}, up, "filter, members, tmdbCollection or recommended"},
		{"everyone with users", func(s *catalogv1.PlexCollectionSpec) {
			s.Filter = nil
			s.Recommended = &catalogv1.PlexRecommended{Everyone: true, Users: []string{"nick"}}
		}, up, "recommended.everyone"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := tc.base()
			tc.mutate(&spec)
			err := plexfilter.Validate(msg(spec))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.path)
		})
	}
}

// A sort belongs to a smart filter and, as the CRD says, to a collection of
// members written as a smart one (members.smart, recommended.smart): those
// take a sort the item type has and no order of a normal collection, and a
// collection that is not smart still takes no sort.
func TestASmartCollectionOfMembersTakesASort(t *testing.T) {
	members := func() *pb.PlexCollection {
		return &pb.PlexCollection{
			Library: "Movies", Title: "Ghibli", ItemType: pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE,
			Members: &pb.PlexMembers{Items: []*pb.PlexMember{{Kind: "Movie", Name: "up-2009"}}, Smart: &pb.PlexSmart{}},
			Sort:    &pb.PlexSort{Field: "random"},
		}
	}
	recommended := func() *pb.PlexCollection {
		return &pb.PlexCollection{
			Library: "Movies", Title: "Recommended Movies", ItemType: pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE,
			Recommended: &pb.PlexRecommended{Everyone: true, Smart: &pb.PlexSmart{Unwatched: true}},
			Sort:        &pb.PlexSort{Field: "random"},
		}
	}
	for name, spec := range map[string]func() *pb.PlexCollection{"members": members, "recommended": recommended} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, plexfilter.Validate(spec()))

			c := spec()
			c.Sort.Field = "nonesuch"
			require.ErrorContains(t, plexfilter.Validate(c), "sorts by none of")

			c = spec()
			c.Settings = &pb.PlexCollectionSettings{Order: pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_ALPHABETICAL}
			require.ErrorContains(t, plexfilter.Validate(c), "settings.order: belongs to a normal or TMDB collection")

			c = spec()
			if c.GetMembers() != nil {
				c.Members.Smart = nil
			} else {
				c.Recommended.Smart = nil
				c.Title = "Recommended Movies for {name}"
			}
			require.ErrorContains(t, plexfilter.Validate(c), "sort: belongs to a smart collection")
			c.Settings = &pb.PlexCollectionSettings{Order: pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_ALPHABETICAL}
			c.Sort = nil
			require.NoError(t, plexfilter.Validate(c), "a normal collection keeps its order")
		})
	}
}

func TestDescribe(t *testing.T) {
	assert.Equal(t, `Audio Language is en and Genre is Anime`, plexfilter.Describe(msg(animeDubbed())))
	assert.Equal(t, `Network is Netflix`, plexfilter.Describe(msg(netflix())))
	assert.Equal(t, `Title is "Seven Up!" or (Genre is Documentary and Title contains "Up")`, plexfilter.Describe(msg(up())))
	assert.Equal(t, `2 items`, plexfilter.Describe(msg(ghibli())))
	assert.Equal(t, `TMDB collection 95051: the library's movies in it`, plexfilter.Describe(msg(upCollection())))
}

func TestImageURLAllowed(t *testing.T) {
	const base = "https://clustarr.k8s.appkins.io/art/"
	for _, ok := range []string{
		"https://image.tmdb.org/t/p/original/a.jpg",
		"https://clustarr.k8s.appkins.io/art/x",
		"https://93.184.216.34/a.jpg",
		"https://[64:ff9b::5db8:d822]/a.jpg",
	} {
		assert.NoError(t, plexfilter.ImageURLAllowed(ok, base), ok)
	}
	for _, bad := range []string{
		"http://example.com/a.jpg",
		"https://10.0.0.5/a.jpg",
		"https://[fe80::1]/a.jpg",
		"https://127.0.0.1/a.jpg",
		"https://grafana.observability.svc.cluster.local/x",
		"https://clustarr.k8s.appkins.io/settings",
		"ftp://example.com/a.jpg",
		"https://0.1.2.3/a.jpg",
		"https://198.18.0.1/a.jpg",
		"https://203.0.113.9/a.jpg",
		"https://240.0.0.1/a.jpg",
		"https://100.64.0.1/a.jpg",
		"https://[2001:db8::1]/a.jpg",
		"https://[64:ff9b::a00:1]/a.jpg",
		"https://[2002:a00:1::1]/a.jpg",
	} {
		assert.Error(t, plexfilter.ImageURLAllowed(bad, base), bad)
	}
}

// A collection enum's word is the custom resource's, and parses back.
func TestAnEnumsWordIsTheCustomResources(t *testing.T) {
	for _, op := range []catalogv1.PlexOperator{
		catalogv1.PlexOpIs, catalogv1.PlexOpIsNot, catalogv1.PlexOpContains, catalogv1.PlexOpDoesNotContain,
		catalogv1.PlexOpBeginsWith, catalogv1.PlexOpEndsWith, catalogv1.PlexOpGreaterThan, catalogv1.PlexOpLessThan,
		catalogv1.PlexOpBefore, catalogv1.PlexOpAfter, catalogv1.PlexOpIsTrue, catalogv1.PlexOpIsFalse,
	} {
		got := msg(catalogv1.PlexCollectionSpec{Filter: &catalogv1.PlexFilter{Rules: []catalogv1.PlexFilterRule{{Operator: op}}}}).GetFilter().GetRules()[0].GetOperator()
		assert.Equal(t, string(op), plexfilter.Word(got))
		back, ok := plexfilter.Parse[pb.PlexOperator](got.Descriptor(), string(op))
		assert.True(t, ok, op)
		assert.Equal(t, got, back)
	}
	for _, mode := range []catalogv1.PlexCollectionMode{catalogv1.PlexModeDefault, catalogv1.PlexModeHideCollection, catalogv1.PlexModeHideItems, catalogv1.PlexModeShowCollectionAndItems} {
		got := msg(catalogv1.PlexCollectionSpec{Settings: &catalogv1.PlexCollectionSettings{Mode: mode}}).GetSettings().GetMode()
		assert.Equal(t, string(mode), plexfilter.Word(got))
	}
	assert.Equal(t, "movie", plexfilter.Word(itemType(catalogv1.PlexItemMovie)))
	assert.Empty(t, plexfilter.Word(pb.PlexOperator_PLEX_OPERATOR_UNSPECIFIED))
	_, ok := plexfilter.Parse[pb.PlexOperator](pb.PlexOperator(0).Descriptor(), "nearly")
	assert.False(t, ok)
	unset, ok := plexfilter.Parse[pb.PlexOperator](pb.PlexOperator(0).Descriptor(), "")
	assert.True(t, ok)
	assert.Equal(t, pb.PlexOperator_PLEX_OPERATOR_UNSPECIFIED, unset)
}
