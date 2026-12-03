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

package views_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

func movie(title string, year int32, monitored bool, providerID string) cards.LibraryItem {
	return cards.LibraryItem{
		Ref:  cards.Ref{Namespace: "media", Name: fmt.Sprintf("%s-%d", title, year)},
		Kind: mediakind.Movie, Tab: cards.TabMovies,
		Title: title, Year: year, Monitored: monitored, ProviderID: providerID,
	}
}

func titles(items []cards.LibraryItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Title)
	}
	return out
}

func TestFindRanksExactThenPrefixThenWordThenAnywhere(t *testing.T) {
	items := []cards.LibraryItem{
		movie("The Last Blade", 2001, true, "1"),
		movie("Bladerunner Remix", 2010, true, "2"),
		movie("Blade Runner 2049", 2017, true, "3"),
		movie("Blade", 1998, true, "4"),
		movie("Switchblade Romance", 2003, true, "5"),
		movie("Blade Runner", 1982, true, "6"),
	}
	assert.Equal(t, []string{
		"Blade",               // exact
		"Blade Runner",        // title prefix, shorter first
		"Blade Runner 2049",   // title prefix
		"Bladerunner Remix",   // title prefix
		"The Last Blade",      // a later word starts with it ("the" is dropped, "last blade")
		"Switchblade Romance", // anywhere
	}, titles(cards.Find(items, "blade", 10)))
}

func TestFindFoldsCaseAccentsPunctuationAndArticles(t *testing.T) {
	items := []cards.LibraryItem{
		movie("Amélie", 2001, true, "194"),
		movie("Spider-Man: No Way Home", 2021, true, "634649"),
		movie("The Matrix", 1999, true, "603"),
		movie("Матрица", 1999, true, "999"),
	}
	assert.Equal(t, []string{"Amélie"}, titles(cards.Find(items, "AMELIE", 10)))
	assert.Equal(t, []string{"Spider-Man: No Way Home"}, titles(cards.Find(items, "spiderman", 10)))
	assert.Equal(t, []string{"Spider-Man: No Way Home"}, titles(cards.Find(items, "spider-man no", 10)))
	assert.Equal(t, []string{"The Matrix"}, titles(cards.Find(items, "the matrix", 10)), "the article is dropped on both sides")
	assert.Equal(t, []string{"Матрица"}, titles(cards.Find(items, "матр", 10)), "a non-Latin title is found in its own script")
}

func TestFindMatchesAProviderID(t *testing.T) {
	items := []cards.LibraryItem{
		movie("The Matrix", 1999, true, "603"),
		movie("Matrix Revolutions 603", 2003, true, "605"),
	}
	assert.Equal(t, []string{"The Matrix"}, titles(cards.Find(items, "tmdb:603", 10)), "a prefixed id finds only that item")
	assert.Equal(t, []string{"The Matrix", "Matrix Revolutions 603"}, titles(cards.Find(items, "603", 10)),
		"a bare id ranks its item first, then titles that contain the text")
}

// TestFindMatchesAPrefixedProviderID: a ProviderID that carries its
// provider (a comic's "comicvine:<id>", an audiobook's "asin:<id>", a
// book's "olid:<id>"; 2026-11-10 design §9.1) is found by its bare id and
// by a query naming its own provider or an alias of it, and never by a
// query naming another's.
func TestFindMatchesAPrefixedProviderID(t *testing.T) {
	item := func(kind mediakind.Kind, tab cards.Tab, title, providerID string) cards.LibraryItem {
		return cards.LibraryItem{
			Ref: cards.Ref{Namespace: "media", Name: title}, Kind: kind, Tab: tab,
			Title: title, Monitored: true, ProviderID: providerID,
		}
	}
	items := []cards.LibraryItem{
		item(mediakind.Comic, cards.TabComics, "Saga", "comicvine:4050-18166"),
		item(mediakind.Comic, cards.TabComics, "Berserk", "mangadex:801513ba-a712-498c-8f57-cae55b38cc92"),
		item(mediakind.Audiobook, cards.TabAudiobooks, "Dune", "asin:B0036I54I6"),
		item(mediakind.Book, cards.TabBooks, "Lone Book", "olid:OL45883W"),
		movie("Heat", 1995, true, "949"),
	}
	for q, want := range map[string][]string{
		"comicvine:4050-18166": {"Saga"},
		"4050-18166":           {"Saga"},
		"mangadex:4050-18166":  {},
		"tmdb:4050-18166":      {},
		"mangadex:801513ba-a712-498c-8f57-cae55b38cc92": {"Berserk"},
		"asin:B0036I54I6":      {"Dune"},
		"audible: b0036i54i6":  {"Dune"},
		"B0036I54I6":           {"Dune"},
		"olid:OL45883W":        {"Lone Book"},
		"openlibrary:OL45883W": {"Lone Book"},
		"tmdb:949":             {"Heat"},
		"comicvine:949":        {"Heat"},
	} {
		assert.Equal(t, want, titles(cards.Find(items, q, 10)), q)
	}
}

func TestFindKeepsOnlyMonitoredItems(t *testing.T) {
	items := []cards.LibraryItem{
		movie("Heat", 1995, false, "949"),
		movie("Heathers", 1988, true, "2640"),
	}
	assert.Equal(t, []string{"Heathers"}, titles(cards.Find(items, "heat", 10)))
	assert.Empty(t, cards.Find(items, "tmdb:949", 10), "an unmonitored item is not found by its id either")
}

func TestFindCapsTheResults(t *testing.T) {
	var items []cards.LibraryItem
	for i := range 25 {
		items = append(items, movie(fmt.Sprintf("Friday %02d", i), 2000, true, fmt.Sprint(i)))
	}
	got := cards.Find(items, "friday", 10)
	assert.Len(t, got, 10)
	assert.Equal(t, "Friday 00", got[0].Title, "ties go to the shorter, then alphabetical, title")
}

func TestFindAnEmptyOrBlankQueryFindsNothing(t *testing.T) {
	items := []cards.LibraryItem{movie("Up", 2009, true, "14160")}
	assert.Empty(t, cards.Find(items, "", 10))
	assert.Empty(t, cards.Find(items, "   ", 10))
	assert.Empty(t, cards.Find(items, ":-", 10))
}
