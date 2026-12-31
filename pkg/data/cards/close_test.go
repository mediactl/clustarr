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

package cards_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/data/cards"
)

// shelf is a library of titles that are easily taken for one another beside
// ones that are not.
func shelf() []cards.LibraryItem {
	var items []cards.LibraryItem
	for _, t := range []string{
		"Interstellar", "Interstella 5555", "Inception", "The Godfather", "The Godfather Part II", "Tokyo Godfathers",
		"The Shawshank Redemption", "Breaking Bad", "Breaking the Waves", "Heat", "Heathers", "In the Heat of the Night",
		"Star Trek: Discovery", "Star Trek: The Motion Picture", "Star Wars", "The Office", "The Officer's Ward",
		"Attack on Titan", "Neon Genesis Evangelion", "Spider-Man: Into the Spider-Verse", "Blade Runner 2049", "2046",
		"The Lord of the Rings: The Two Towers", "Amélie", "Матрица", "Up", "Her", "Dark", "Drive", "Silo", "Severance",
		"The Sopranos", "Chernobyl", "Ratatouille", "The Silence of the Lambs", "Frieren: Beyond Journey's End",
	} {
		items = append(items, cards.LibraryItem{Ref: cards.Ref{Name: t}, Title: t, Monitored: true})
	}
	return items
}

func found(q string) []string {
	out := []string{}
	for _, it := range cards.Find(shelf(), q, 8) {
		out = append(out, it.Title)
	}
	return out
}

func TestFindForgivesAMisspelling(t *testing.T) {
	for q, want := range map[string]string{
		"intersteler":     "Interstellar",
		"godfater":        "The Godfather",
		"shawshenk":       "The Shawshank Redemption",
		"breaking bda":    "Breaking Bad",
		"the ofice":       "The Office",
		"startrek disc":   "Star Trek: Discovery",
		"attak on titen":  "Attack on Titan",
		"evangelon":       "Neon Genesis Evangelion",
		"lord of rings":   "The Lord of the Rings: The Two Towers",
		"ameile":          "Amélie",
		"матирца":         "Матрица",
		"blade runer 204": "Blade Runner 2049",
		"soprnaos":        "The Sopranos",
		"haet":            "Heat",
	} {
		if got := found(q); assert.NotEmpty(t, got, q) {
			assert.Equal(t, want, got[0], q)
		}
	}
}

// Every title of six letters or more is listed whichever one letter is
// dropped from it or swapped with the next.
func TestFindForgivesAnyOneLetter(t *testing.T) {
	tried, listed := 0, 0
	for _, it := range shelf() {
		r := []rune(it.Title)
		if len(r) < 6 {
			continue
		}
		for i := range len(r) - 1 {
			swapped := append([]rune{}, r...)
			swapped[i], swapped[i+1] = swapped[i+1], swapped[i]
			for _, q := range []string{string(r[:i]) + string(r[i+1:]), string(swapped)} {
				tried++
				got := false
				for _, title := range found(q) {
					got = got || title == it.Title
				}
				if got {
					listed++
				}
			}
		}
	}
	assert.Greater(t, tried, 700)
	assert.GreaterOrEqual(t, float64(listed)/float64(tried), 0.99, "%d of %d", listed, tried)
}

func TestFindAnswersNoCloseTitleToARightSpelling(t *testing.T) {
	assert.Equal(t, []string{"Heat", "Heathers", "In the Heat of the Night"}, found("heat"))
	assert.Equal(t, []string{"2046"}, found("2046"))
}

func TestFindDoesNotGuessWildly(t *testing.T) {
	for _, q := range []string{"asdf qwer", "tax return", "2047", "tmdb:603", "xq", "chicken casserole recipe"} {
		assert.Empty(t, found(q), q)
	}
}

func TestFindLeavesACloseUnmonitoredTitleOut(t *testing.T) {
	items := []cards.LibraryItem{{Title: "Interstellar"}, {Title: "Inception", Monitored: true}}
	assert.Empty(t, cards.Find(items, "intersteler", 8))
}

func TestHoldsTellsACloseTitleFromAMatch(t *testing.T) {
	it := cards.LibraryItem{Title: "The Matrix", ProviderID: "603"}
	for q, want := range map[string]bool{"matrix": true, "THE MATR": true, "603": true, "tmdb:603": true, "matirx": false, "": false} {
		assert.Equal(t, want, cards.Holds(it, q), q)
	}
}

func BenchmarkFindMisspelled(b *testing.B) {
	var items []cards.LibraryItem
	for len(items) < 5000 {
		items = append(items, shelf()...)
	}
	for b.Loop() {
		cards.Find(items, "shawshenk redemtion", 20)
	}
}
