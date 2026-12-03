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
	"sort"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/mirror"
)

// UnmatchedEntry is one row on the Unmatched page (amendment §A3.4): one file
// from one LibraryScan's status.unmatched list (A1.5's never-guess output),
// plus enough of the scan's own identity for the row to be useful without a
// second lookup: a file's manual-assign form (Task G3-4) needs no more, and
// a folder's Add buttons (the 2026-11-10 non-video libraries design's D20)
// read Folder, Tab and Kind.
type UnmatchedEntry struct {
	// ScanRef names the LibraryScan this file was reported by.
	ScanRef Ref

	// RootFolder is the scan's spec.rootFolderRef: which RootFolder was
	// being walked when this file turned up unattributable.
	RootFolder string

	// Path is the file path relative to the root folder.
	Path string

	// Reason explains why the scanner could not attribute the file.
	Reason string

	// Candidates lists catalog items the scanner considered but could not
	// confidently match to; for a Folder entry, the provider's hits, each
	// "Name (disambiguation) [id]" ([ParseFolderCandidate]).
	Candidates []string

	// Folder marks an entry that is a folder the scan could not identify
	// as an Artist, Author or Audiobook (UnmatchedFile.Folder; the
	// 2026-11-10 non-video libraries design's D16): Path is the folder,
	// relative to the root, and its files are counted among those awaiting
	// their item's children, not listed. The Unmatched page offers its
	// candidates as the item to add, the folder pinned (D20).
	Folder bool

	// Tab and Kind are, for a Folder entry, the library tab whose Add New
	// the folder is added through and the kind it is added as: a music
	// root's folder is an Artist, a book root's an Author, an audiobook
	// root's an Audiobook ([FolderKind]), read off the scan's RootFolder.
	// Both are empty for a file entry, and for a folder whose RootFolder
	// could not be read or holds another kind, which the page then offers
	// nothing to add for.
	Tab  Tab
	Kind mediakind.Kind

	// SeenAt is when the scanner last observed this file.
	SeenAt time.Time
}

// FolderKind is the kind a folder directly under a RootFolder of kind rk
// is added as, and the tab that adds it -- a music root's folder is an
// Artist on the Music tab, a book root's an Author on the Books tab, an
// audiobook root's (its "<author>/<title>") an Audiobook on the Audiobooks
// tab -- the three containers a root scan creates from their folders (the
// 2026-11-10 non-video libraries design's D16). Any other kind is "", "":
// a movie's and a series' folders are identified by their files' ids.
func FolderKind(rk pb.RootFolderKind) (mediakind.Kind, Tab) {
	switch rk {
	case pb.RootFolderKind_ROOT_FOLDER_KIND_MUSIC:
		return mediakind.Artist, TabMusic
	case pb.RootFolderKind_ROOT_FOLDER_KIND_BOOK:
		return mediakind.Author, TabBooks
	case pb.RootFolderKind_ROOT_FOLDER_KIND_AUDIOBOOK:
		return mediakind.Audiobook, TabAudiobooks
	}
	return "", ""
}

// FolderCandidate is one provider hit an unidentified folder lists
// (UnmatchedFile.Candidates): the hit's canonical Name, the provider's
// Disambiguation ("90s US grunge band"; "" when it has none) and its ID --
// a MusicBrainz artist id, an Open Library author key, an ASIN.
type FolderCandidate struct {
	Name, Disambiguation, ID string
}

// Label is the candidate as a person reads it: "Nirvana (90s US grunge
// band)", the name alone when there is no disambiguation.
func (c FolderCandidate) Label() string {
	if c.Disambiguation == "" {
		return c.Name
	}
	return c.Name + " (" + c.Disambiguation + ")"
}

// ParseFolderCandidate reads one candidate of a Folder entry, the shape
// the rescan's folder identification writes (the design's D16): "Name
// (disambiguation) [id]", or "Name [id]" for a hit with no
// disambiguation. The id is the last bracketed token, and the
// disambiguation the parenthesised group that closes the name, matched from
// its closing parenthesis back, so a name that ends in parentheses of its
// own ("Sunn O)))") keeps them. A string with no bracketed id or no name --
// a file entry's candidate, an item name -- is no FolderCandidate.
func ParseFolderCandidate(s string) (FolderCandidate, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasSuffix(s, "]") {
		return FolderCandidate{}, false
	}
	open := strings.LastIndex(s, " [")
	if open <= 0 {
		return FolderCandidate{}, false
	}
	id := s[open+2 : len(s)-1]
	if id == "" || strings.ContainsAny(id, "[] \t") {
		return FolderCandidate{}, false
	}
	name := strings.TrimSpace(s[:open])
	c := FolderCandidate{Name: name, ID: id}
	if strings.HasSuffix(name, ")") {
		depth := 0
		for i := len(name) - 1; i >= 0; i-- {
			switch name[i] {
			case ')':
				depth++
			case '(':
				depth--
			}
			if depth != 0 {
				continue
			}
			// The group closing the name opens at i; it is a
			// disambiguation only when a space parts it from a name.
			if i > 1 && name[i-1] == ' ' && strings.TrimSpace(name[:i-1]) != "" {
				c.Name = strings.TrimSpace(name[:i-1])
				c.Disambiguation = strings.TrimSpace(name[i+1 : len(name)-1])
			}
			break
		}
	}
	if c.Name == "" {
		return FolderCandidate{}, false
	}
	return c, true
}

func kindOf(k pb.MediaKind) mediakind.Kind { return KindOf(k) }

// libraryOf derives one [LibraryItem] per parent item the mirror holds
// (pkg/data/cards' builders), sorted by title, then name. Episodes, albums,
// issues and an author's books are children and have no card of their own.
// A Series stored under one of animeRoots ([AnimeRootOf]) is carded on Anime.
func libraryOf(m *mirror.Mirror, ns string, animeRoots map[string]bool) []LibraryItem {
	var out []LibraryItem
	for _, v := range mirror.All[*pb.Movie](m, mirror.Movies) {
		out = append(out, cards.Movie(ns, v))
	}
	for _, v := range mirror.All[*pb.Series](m, mirror.Series) {
		out = append(out, cards.Series(ns, v, animeRoots))
	}
	for _, v := range mirror.All[*pb.Artist](m, mirror.Artists) {
		out = append(out, cards.Artist(ns, v))
	}
	for _, v := range mirror.All[*pb.Author](m, mirror.Authors) {
		out = append(out, cards.Author(ns, v))
	}
	for _, v := range mirror.All[*pb.Book](m, mirror.Books) {
		if li, ok := cards.Book(ns, v); ok {
			out = append(out, li)
		}
	}
	for _, v := range mirror.All[*pb.Audiobook](m, mirror.Audiobooks) {
		out = append(out, cards.Audiobook(ns, v))
	}
	for _, v := range mirror.All[*pb.Comic](m, mirror.Comics) {
		out = append(out, cards.Comic(ns, v))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].Ref.Name < out[j].Ref.Name
	})
	return out
}

// unmatchedOf flattens every scan's unmatched files into one slice, newest
// first across scans. A Folder entry is given the tab and kind its root
// folder's folders are added as ([FolderKind]); one an item of the round
// already holds ([FolderHolderOf]) is left out: the scan's state stands
// until the root's next scan, and its Add buttons would otherwise offer to
// add a second item to a folder that has one.
func unmatchedOf(m *mirror.Mirror, ns string) []UnmatchedEntry {
	var out []UnmatchedEntry
	var holders []FolderItem
	held := false
	holdersOf := func() []FolderItem {
		if !held {
			held = true
			holders = folderItems(m)
		}
		return holders
	}
	for _, scan := range mirror.All[*pb.LibraryScan](m, mirror.LibraryScans) {
		root := scan.GetRootFolder()
		for _, u := range scan.GetState().GetUnmatched() {
			e := UnmatchedEntry{
				ScanRef:    Ref{Namespace: ns, Name: scan.GetId()},
				RootFolder: root,
				Path:       u.GetPath(),
				Reason:     u.GetReason(),
				Candidates: u.GetCandidates(),
				Folder:     u.GetFolder(),
				SeenAt:     momentOf(u.GetSeenAt()),
			}
			if u.GetFolder() {
				rf, _ := mirror.Get[*pb.RootFolder](m, mirror.RootFolders, root)
				if _, holds := FolderHolderOf(holdersOf(), root, rf.GetPath(), u.GetPath()); holds {
					continue
				}
				e.Kind, e.Tab = FolderKind(rf.GetKind())
			}
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SeenAt.After(out[j].SeenAt) })
	return out
}

// folderItems are the items that may hold a folder of their root: the
// artists, authors and audiobooks.
func folderItems(m *mirror.Mirror) []FolderItem {
	var out []FolderItem
	for _, v := range mirror.All[*pb.Artist](m, mirror.Artists) {
		out = append(out, FolderItem{Name: v.GetId(), Root: v.GetRootFolder(), Pin: v.GetFolder(), Path: v.GetState().GetPath()})
	}
	for _, v := range mirror.All[*pb.Author](m, mirror.Authors) {
		out = append(out, FolderItem{Name: v.GetId(), Root: v.GetRootFolder(), Pin: v.GetFolder(), Path: v.GetState().GetPath()})
	}
	for _, v := range mirror.All[*pb.Audiobook](m, mirror.Audiobooks) {
		out = append(out, FolderItem{Name: v.GetId(), Root: v.GetRootFolder(), Pin: v.GetFolder(), Path: v.GetState().GetPath()})
	}
	return out
}
