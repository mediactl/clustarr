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

package projection

import (
	"path"
	"slices"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The tabs' root folders as the data service answers them (ADR-0028): the
// rules [RootFolderKinds], [RootFolderOnTab] and [FolderHolder] hold of a
// custom resource, held of the message. The library's own build moves to
// these when it reads messages too.

// RootKindsOf lists the root folder kinds whose folders hold a tab's
// items; series folders TV and Anime divide ([OnTab]).
func RootKindsOf(tab Tab) []pb.RootFolderKind {
	switch tab {
	case TabMovies:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_MOVIE}
	case TabTV, TabAnime:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES}
	case TabMusic:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_MUSIC}
	case TabBooks:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_BOOK}
	case TabComics:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_COMIC}
	case TabAudiobooks:
		return []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_AUDIOBOOK}
	}
	return nil
}

// AnimeRootOf reports whether rf is an anime root: a series folder whose
// default series type is anime.
func AnimeRootOf(rf *pb.RootFolder) bool {
	return rf.GetKind() == pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES &&
		rf.GetDefaults().GetSeriesType() == pb.SeriesType_SERIES_TYPE_ANIME
}

// OnTab reports whether rf's items are carded on tab: a folder of one of
// the tab's kinds, and for a series folder the anime roots on Anime and
// every other on TV.
func OnTab(rf *pb.RootFolder, tab Tab) bool {
	if !slices.Contains(RootKindsOf(tab), rf.GetKind()) {
		return false
	}
	switch tab {
	case TabAnime:
		return AnimeRootOf(rf)
	case TabTV:
		return !AnimeRootOf(rf)
	}
	return true
}

// FolderItem is an item that may hold a folder of its root: its name, the
// root folder it is under, the folder its settings pin, and the path it
// stands at.
type FolderItem struct {
	Name, Root, Pin, Path string
}

// FolderHolderOf is the item among items that holds folder, a path
// relative to the root folder named root whose path is rootPath: one of
// that root whose pin is the folder, or whose path is it -- never compared
// when rootPath is "". False for none. One folder holds one item (the
// 2026-11-10 non-video libraries design's D20).
func FolderHolderOf(items []FolderItem, root, rootPath, folder string) (FolderItem, bool) {
	if folder == "" {
		return FolderItem{}, false
	}
	want := path.Clean(folder)
	abs := ""
	if rootPath != "" {
		abs = path.Join(rootPath, want)
	}
	for _, it := range items {
		if it.Root != root {
			continue
		}
		if it.Pin != "" && path.Clean(it.Pin) == want {
			return it, true
		}
		if abs != "" && it.Path != "" && path.Clean(it.Path) == abs {
			return it, true
		}
	}
	return FolderItem{}, false
}
