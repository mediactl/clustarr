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

package views

import (
	"slices"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The tabs' root folders as the data service answers them (ADR-0028): the
// rules [RootFolderKinds], [RootFolderOnTab] and [FolderHolder] hold of a
// custom resource, held of the message. The library's own build moves to
// these when it reads messages too.

// RootKindsOf lists the root folder kinds whose folders hold a tab's
// items; series folders TV and Anime divide ([OnTab]).
func RootKindsOf(tab cards.Tab) []pb.RootFolderKind {
	switch tab {
	case cards.TabMovies:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_MOVIE}
	case cards.TabTV, cards.TabAnime:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES}
	case cards.TabMusic:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_MUSIC}
	case cards.TabBooks:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_BOOK}
	case cards.TabComics:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_COMIC}
	case cards.TabAudiobooks:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_AUDIOBOOK}
	}
	return nil
}

// OnTab reports whether rf's items are carded on tab: a folder of one of
// the tab's kinds, and for a series folder the anime roots on Anime and
// every other on TV.
func OnTab(rf *pb.RootFolder, tab cards.Tab) bool {
	if !slices.Contains(RootKindsOf(tab), rf.GetKind()) {
		return false
	}
	switch tab {
	case cards.TabAnime:
		return cards.AnimeRootOf(rf)
	case cards.TabTV:
		return !cards.AnimeRootOf(rf)
	}
	return true
}
