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

package picks_test

import (
	"encoding/json"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/picks"
	"github.com/mediactl/clustarr/pkg/recommend"
)

func store(t *testing.T, people ...recommend.Picks) *recommend.Store {
	t.Helper()
	bus := membus.New(clockwork.NewFakeClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	s := &recommend.Store{Picks: bus.KV(events.BucketRecommend), Dismissed: bus.KV(events.BucketRecommendDismissed)}
	for _, p := range people {
		b, err := json.Marshal(p)
		require.NoError(t, err)
		_, err = s.Picks.Put(t.Context(), recommend.AccountKey(p.Account), b)
		require.NoError(t, err)
	}
	return s
}

func movie(title string, tmdb int64, rank int) recommend.Pick {
	return recommend.Pick{Kind: recommend.KindMovie, Title: title, TmdbID: tmdb, Rank: rank}
}

func titles(items []importlist.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Title)
	}
	return out
}

func TestAListAddsEachPersonsBestPicksTheLibraryLacks(t *testing.T) {
	s := store(t,
		recommend.Picks{Account: 1, Username: "Appkins", Picks: []recommend.Pick{
			movie("Dune", 438631, 1), movie("Contact", 686, 2), movie("Sicario", 273481, 3), movie("Heat", 949, 4),
			{Kind: recommend.KindMovie, Title: "Arrival", TmdbID: 329865, InLibrary: true, Rank: 1},
			{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523, TvdbID: 334824, Rank: 1},
		}},
		recommend.Picks{Account: 2, Username: "bea", Picks: []recommend.Pick{movie("Dune", 438631, 1), movie("Her", 152601, 2)}},
	)
	require.NoError(t, s.Dismiss(t.Context(), 1, recommend.Key(recommend.KindMovie, 686)))

	l, err := picks.New("recs", commonv1.MediaKindMovie, importlist.RecommendationsConfig{Top: 2}, s)
	require.NoError(t, err)
	got, err := l.Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"Dune", "Sicario", "Her"}, titles(got),
		"each person's best two, never one dismissed or one the library holds, a shared title once")
	assert.Equal(t, "438631", got[0].ExternalIDs.TMDB)

	l, err = picks.New("recs", commonv1.MediaKindMovie, importlist.RecommendationsConfig{Users: []string{"appkins"}}, s)
	require.NoError(t, err)
	got, err = l.Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"Dune", "Sicario", "Heat"}, titles(got), "only the named user's, matched without case, three by default")

	l, err = picks.New("recs", commonv1.MediaKindSeries, importlist.RecommendationsConfig{}, s)
	require.NoError(t, err)
	got, err = l.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, importlist.ExternalIDs{TMDB: "70523", TVDB: "334824"}, got[0].ExternalIDs)

	_, err = picks.New("recs", commonv1.MediaKindAlbum, importlist.RecommendationsConfig{}, s)
	require.ErrorIs(t, err, picks.ErrUnsupportedKind)
}
