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
	"testing"

	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/ui/views"
)

// The tab in a URL is untrusted input: the seven tabs parse (2026-11-10
// design D1; Anime since the 2026-11-25 anime library design), in the order
// the page lists them, and anything else is refused rather than treated as
// an empty tab.
func TestParseTabAcceptsTheSevenTabsOnly(t *testing.T) {
	require.Equal(t, []cards.Tab{
		cards.TabMovies, cards.TabTV, cards.TabAnime, cards.TabMusic,
		cards.TabBooks, cards.TabComics, cards.TabAudiobooks,
	}, cards.Tabs())
	for _, tab := range cards.Tabs() {
		got, ok := cards.ParseTab(string(tab))
		require.True(t, ok, tab)
		require.Equal(t, tab, got)
	}
	for _, bad := range []string{"", "series", "TV", "movies/", "comic", "audiobook"} {
		_, ok := cards.ParseTab(bad)
		require.False(t, ok, bad)
	}
}

// TestEveryRootFolderIsOnOneTab: every RootFolder belongs to exactly one
// tab, so the page's Rescan reaches every folder and no folder twice, and
// Add New offers each folder once. A kind's folders are its tab's (2026-11-10
// design D1), but a series folder is TV's or Anime's by whether it is an
// anime root (2026-11-25 anime library design §1, §5).
func TestEveryRootFolderIsOnOneTab(t *testing.T) {
	folder := func(kind catalogv1.RootFolderKind, typ catalogv1.SeriesType) *catalogv1.RootFolder {
		rf := &catalogv1.RootFolder{Spec: catalogv1.RootFolderSpec{Kind: kind}}
		rf.Spec.Defaults.SeriesType = typ
		return rf
	}
	for name, tc := range map[string]struct {
		rf   *catalogv1.RootFolder
		want cards.Tab
	}{
		"movies":            {folder(catalogv1.RootFolderKindMovie, ""), cards.TabMovies},
		"a TV root":         {folder(catalogv1.RootFolderKindSeries, catalogv1.SeriesTypeStandard), cards.TabTV},
		"a root unset":      {folder(catalogv1.RootFolderKindSeries, ""), cards.TabTV},
		"a daily root":      {folder(catalogv1.RootFolderKindSeries, catalogv1.SeriesTypeDaily), cards.TabTV},
		"an anime root":     {folder(catalogv1.RootFolderKindSeries, catalogv1.SeriesTypeAnime), cards.TabAnime},
		"music":             {folder(catalogv1.RootFolderKindMusic, ""), cards.TabMusic},
		"books":             {folder(catalogv1.RootFolderKindBook, ""), cards.TabBooks},
		"audiobooks":        {folder(catalogv1.RootFolderKindAudiobook, ""), cards.TabAudiobooks},
		"comics":            {folder(catalogv1.RootFolderKindComic, ""), cards.TabComics},
		"a film root typed": {folder(catalogv1.RootFolderKindMovie, catalogv1.SeriesTypeAnime), cards.TabMovies},
	} {
		var on []cards.Tab
		for _, tab := range cards.Tabs() {
			if views.OnTab(mapping.RootFolders.Message(tc.rf), tab) {
				on = append(on, tab)
			}
		}
		require.Equal(t, []cards.Tab{tc.want}, on, name)
	}
}
