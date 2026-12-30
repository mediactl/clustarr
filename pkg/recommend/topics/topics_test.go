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

package topics

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSlugAndLabel(t *testing.T) {
	for _, c := range []struct{ in, slug, label string }{
		{"LGBTQ+", "lgbtq", "Clustarr-topic-lgbtq"},
		{"Sci-Fi & Fantasy", "scififantasy", "Clustarr-topic-scififantasy"},
		{" Westerns ", "westerns", "Clustarr-topic-westerns"},
		{"Film Noir", "filmnoir", "Clustarr-topic-filmnoir"},
		{"Pokémon", "pokémon", "Clustarr-topic-pokémon"},
		{"アニメ", "アニメ", "Clustarr-topic-アニメ"},
		{"+-!", "", ""},
		{"Se7en 2", "se7en2", "Clustarr-topic-se7en2"},
	} {
		t.Run(c.in, func(t *testing.T) {
			assert.Equal(t, c.slug, Slug(c.in))
			assert.Equal(t, c.label, Label(c.in))
		})
	}
}

func TestIsLabel(t *testing.T) {
	assert.True(t, IsLabel("Clustarr-topic-horror"))
	assert.True(t, IsLabel("clustarr-TOPIC-horror"))
	assert.False(t, IsLabel("Clustarr-topic-"))
	assert.False(t, IsLabel("Clustarr-row-1"))
	assert.False(t, IsLabel(""))
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		name     string
		topic    string
		genres   []string
		keywords []string
		want     bool
	}{
		{"a genre", "Horror", []string{"Horror"}, nil, true},
		{"a keyword", "film noir", nil, []string{"Film-Noir"}, true},
		{"a miss", "Horror", []string{"Comedy"}, []string{"slasher"}, false},
		{"b plural", "Westerns", []string{"Western"}, nil, true},
		{"b short slug is not cut", "Bus", nil, []string{"Bu"}, false},
		{"c every word of one keyword", "time travel", nil, []string{"time travel paradox"}, true},
		{"c one word is not enough", "time", nil, []string{"time travel paradox"}, false},
		{"c words of two keywords", "time travel", nil, []string{"time loop", "space travel"}, false},
		{"d table", "Sci-Fi", []string{"Science Fiction"}, nil, true},
		{"d table miss", "Sci-Fi", []string{"Drama"}, nil, false},
		{"lgbtq table", "LGBTQ+", nil, []string{"gay theme"}, true},
		{"empty slug", "+-!", []string{"Horror"}, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, Match(c.topic, c.genres, c.keywords))
		})
	}
}

func TestMatching(t *testing.T) {
	got := Matching([]string{"Westerns", "Horror", "Heist"}, []string{"Western", "Crime"}, []string{"heist"})
	assert.Equal(t, []string{"Westerns", "Heist"}, got)
	assert.Empty(t, Matching(nil, []string{"Western"}, nil))
}

func TestTableSize(t *testing.T) {
	assert.LessOrEqual(t, len(table), 40)
	for k := range table {
		assert.Equal(t, Slug(k), k, "a key is a slug")
	}
}
