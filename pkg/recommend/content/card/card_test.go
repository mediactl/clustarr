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

package card_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
)

// Invented titles.
func TestText(t *testing.T) {
	for _, tc := range []struct {
		name  string
		title recommend.Title
		want  string
	}{
		{
			"a film",
			recommend.Title{
				Kind: recommend.KindMovie, TmdbID: 4711, ImdbID: "tt0000001", Title: "The Glass Harbour", Year: 2014,
				Genres: []string{"Drama", "Mystery"}, Countries: []string{"IE", "NO", "FR"}, Language: "en",
				Directors: []string{"Ada Quill", "Bo Marsh", "Cy Third"},
				Cast:      []string{"One", "Two", "Three", "Four", "Five", "Six"},
				Franchise: "Harbour Collection",
				Keywords: []string{
					"lighthouse", "DuringCreditsStinger", "3d", "imax", "aftercreditsstinger", "based on novel or book",
					"woman director", "fog", "k3", "k4", "k5", "k6", "k7", "k8", "k9", "k10", "k11", "k12", "k13",
				},
				Tagline: "The tide keeps\nwhat it takes.", Summary: "A keeper  vanishes.\n\nHis daughter returns.",
				Rating: 7.5, Votes: 1234, Runtime: 101, Certification: "PG-13",
			},
			"Title: The Glass Harbour (2014)\n" +
				"Type: Movie (Drama, Mystery)\n" +
				"Origin: IE, NO, en\n" +
				"Director: Ada Quill, Bo Marsh | Cast: One, Two, Three, Four, Five\n" +
				"Collection: Harbour Collection\n" +
				"Themes: lighthouse, fog, k3, k4, k5, k6, k7, k8, k9, k10, k11, k12\n" +
				"Tagline: The tide keeps what it takes.\n" +
				"Overview: A keeper vanishes. His daughter returns.",
		},
		{
			"a series",
			recommend.Title{
				Kind: recommend.KindSeries, TmdbID: 12, Title: "Night Ledger", Year: 2020, Genres: []string{"Crime"},
				Directors: []string{"Ines Vale"}, Cast: []string{"Rook"}, Language: "ko", Status: "ended", Seasons: 2,
			},
			"Title: Night Ledger (2020)\n" +
				"Type: TV Series (Crime)\n" +
				"Origin: ko\n" +
				"Creators: Ines Vale | Cast: Rook",
		},
		{"a title with nothing but its name", recommend.Title{Kind: recommend.KindMovie, Title: "Bare"}, "Title: Bare\nType: Movie"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, card.Text(tc.title, nil))
			assert.Equal(t, tc.want, card.Text(tc.title, card.First))
		})
	}
}

func TestTheOverviewIsCutAndHalved(t *testing.T) {
	title := recommend.Title{Kind: recommend.KindMovie, Title: "Long", Summary: strings.Repeat("é", 700)}
	text := card.Text(title, nil)
	require.True(t, strings.HasSuffix(text, "\nOverview: "+strings.Repeat("é", 600)))

	head := "Title: Long\nType: Movie"
	for _, want := range []int{300, 150, 75, 37, 18, 9, 4, 2, 1} {
		half, ok := card.Halve(text)
		require.True(t, ok)
		require.Equal(t, head+"\nOverview: "+strings.Repeat("é", want), half)
		text = half
	}
	text, ok := card.Halve(text)
	require.True(t, ok)
	assert.Equal(t, head, text)
	_, ok = card.Halve(text)
	assert.False(t, ok, "nothing is left to cut")
}

func TestRarestTakesWhatFewTitlesCarry(t *testing.T) {
	var common []string
	for i := range 14 {
		common = append(common, fmt.Sprintf("common%02d", i))
	}
	mine := recommend.Title{Keywords: append(append([]string{}, common...), "Time-Travel", "time travels", "imax", "zeppelins", "zeppelin")}
	other := recommend.Title{Keywords: common}
	got := card.Rarest([]recommend.Title{mine, other})(mine.Keywords)
	want := append([]string{"Time-Travel", "zeppelin"}, common[:10]...)
	assert.Equal(t, want, got)
}

func TestDigestFollowsTheEncoderAndTheText(t *testing.T) {
	a := card.Digest("m/card1", "Title: A")
	assert.Equal(t, a, card.Digest("m/card1", "Title: A"))
	assert.NotEqual(t, a, card.Digest("n/card1", "Title: A"))
	assert.NotEqual(t, a, card.Digest("m/card1", "Title: B"))
	assert.NotEqual(t, card.Digest("ab", "c"), card.Digest("a", "bc"))
}

func TestAPlotIsWhatHappensAndNoName(t *testing.T) {
	title := recommend.Title{
		Kind: recommend.KindMovie, Title: "The Glass Harbour", Year: 2014, Genres: []string{"Drama"}, Cast: []string{"One"},
		Keywords: []string{"fog", "imax"}, Tagline: "The tide keeps.", Summary: "A keeper vanishes.",
	}
	assert.Equal(t, "Themes: fog\nTagline: The tide keeps.\nOverview: A keeper vanishes.", card.Plot(title))
	assert.Empty(t, card.Plot(recommend.Title{Title: "Bare", Genres: []string{"Drama"}}))
}
