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
	"cmp"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/lang"
	"github.com/mediactl/clustarr/ui/mediakind"
	"github.com/mediactl/clustarr/ui/mirror"
)

// LibraryItem is one card on the Library page (amendment §A3.4): a thin,
// generic view over any parent kind's message the projection's mirror
// holds ([cardOf]): its title, whether it is monitored, its phase and
// whether it has a file (or their closest equivalent for a container kind
// that has neither), and what the page's filters and sorts read.
type LibraryItem struct {
	// Ref names the item: the data service's namespace and its id.
	Ref Ref

	// Kind is the item's media kind.
	Kind mediakind.Kind

	// Title is the item's display title.
	Title string

	// Monitored is spec.monitored, defaulting to true for a nil pointer --
	// every catalog kind's CRD defaults spec.monitored=true, so a hand-built
	// object with the field left nil (a test fixture, or an object read
	// before a defaulting webhook/apiserver default has applied) renders the
	// same as the CRD default rather than as unmonitored.
	Monitored bool

	// Phase is status.phase, or "" for a kind with no phase concept: Artist,
	// Author and Comic are collection parents (they own Albums, Books and
	// Issues respectively) and report counts instead; Issue has no phase
	// field at all.
	Phase string

	// HasFile is true once at least one file is imported for this item, or
	// the closest available proxy for a collection kind with no hasFile
	// field of its own (Artist, Author and Comic report it via their
	// child-file counts instead -- see [describeLibraryItem]).
	HasFile bool

	// MissingEpisodes and DownloadingEpisodes are a Series' counts of
	// episodes missing (monitored, aired, no file) and with a grab in
	// flight, specials left out; zero for every other kind. A Series'
	// status is read from them (see [LibraryStatus]).
	MissingEpisodes, DownloadingEpisodes int32

	// MissingChildren, DownloadingChildren and CutoffUnmetChildren are a
	// container's rollup (2026-11-10 design §4.1, §9.1): an Artist's
	// albums, an Author's books, a Comic's issues that are missing
	// (monitored, released, no file), with a grab in flight, or on disk
	// below the cutoff; zero for every other kind. A container's status is
	// read from them as a Series' is from its episodes ([containerStatus]).
	MissingChildren, DownloadingChildren, CutoffUnmetChildren int32
	// ChildFileCount is a container's children with a file (an Artist's
	// albums, an Author's books, a Comic's issues), the availability mark's
	// on-disk units ([Availability]).
	ChildFileCount int32

	// DeleteMode is the item's catalog.clustarr.io/delete ("files" or
	// "records"), "" when no delete is pending; DeleteExclude its
	// delete-add-exclusion and DeleteError import's delete-error.
	DeleteMode    string
	DeleteExclude bool
	DeleteError   string

	// Tab is the library tab the item's kind belongs to; see [Tab].
	Tab Tab
	// Year is status.metadata.year where the kind has one, else 0.
	Year int32
	// Poster is the [ArtURL] of the item's poster: status.overlay's when the
	// renderer has written one (Movie and Series only), else the poster
	// entry in status.artwork, else "" when neither has arrived yet. It
	// always points at this ui's own /art route -- never a provider's URL
	// directly -- so the browser never hotlinks a metadata provider's CDN
	// (ADR-0011, superseding spec 2026-09-23-library-page-design decision 1;
	// see that spec's dated note).
	Poster string
	// ArtKey is the poster's image key, "<kind>/<uid>/poster" ([ArtKey]):
	// the key of the SSE art event (artwork design §B.8 as amended
	// 2026-10-07), which swaps every img carrying it as data-art to the
	// digest /art now serves, without waiting for the next projection tick.
	ArtKey string
	// QualityProfileRef is spec.qualityProfileRef, or "" for a kind that
	// inherits one (a Book with no profile of its own).
	QualityProfileRef string

	// ProviderID is the item's id at its metadata provider -- TMDB for a
	// Movie, TVDB for a Series, MusicBrainz for an Artist, Open Library
	// for an Author -- and "" for every other kind. Add New marks a search
	// hit already in the library by it (2026-09-29).
	ProviderID string

	// What the library's custom filters and sorts read (owner,
	// 2026-11-10, Radarr's and Sonarr's): zero where the kind has no such
	// field. Slices are the object's own, never copied or modified.
	//
	// Added is metadata.creationTimestamp; RootFolder spec.rootFolderRef;
	// Path status.path; Tags spec.tags.
	Added      time.Time
	RootFolder string
	Path       string
	Tags       []string
	// From status.metadata: Genres (a series' sub-genres apart),
	// Keywords, Studios, Networks (a series'), Countries, the original
	// language as a pkg/lang tag, Certification, RuntimeMinutes, Ratings
	// and Collection (a movie's TMDB collection).
	Genres, SubGenres, Keywords []string
	Studios, Networks           []string
	Countries                   []string
	OriginalLanguage            string
	Certification               string
	RuntimeMinutes              int32
	Ratings                     []*pb.Rating
	Collection                  string
	// ReleaseStatus is a movie's status.metadata.status (tba, announced,
	// inCinemas, released) or a series' (continuing, ended, upcoming).
	ReleaseStatus string
	// A movie's spec.minimumAvailability and release dates.
	MinimumAvailability                        string
	InCinemas, DigitalRelease, PhysicalRelease time.Time
	// Released is a book's or an audiobook's publication date (2026-11-10
	// design §9.1); zero for a kind whose release is one of the movie's
	// three dates above, or a comic's, which has only its start Year.
	Released time.Time
	// A series' spec.seriesType, first, next and previous airing, and
	// counts: seasons (specials left out), episodes and episodes on disk.
	SeriesType                             string
	FirstAired, NextAiring, PreviousAiring time.Time
	SeasonCount                            int32
	EpisodeCount, EpisodeFileCount         int32
	// SizeBytes is the item's files on disk: a movie's file, every
	// distinct file of a series' episodes.
	SizeBytes int64
	// A movie's file: its quality's name, the probe's video codec and
	// HDR format, and its audio tracks' languages as pkg/lang tags.
	Quality        string
	VideoCodec     string
	HDR            string
	AudioLanguages []string
}

// Tab is one of the library page's tabs. Every parent kind belongs to
// exactly one; a child kind (Episode, Album, an Author's Book, Issue)
// belongs to none and produces no card.
type Tab string

// The seven tabs (2026-11-10 design D1: Movies, TV, Music, Books, Comics,
// Audiobooks; Anime since the 2026-11-25 anime library design §5). A Comic
// is carded on Comics and an Audiobook on Audiobooks, where until then both
// sat on Books (2026-09-23 library page design, superseded there).
//
// Anime is the one tab that is not a kind's own: a Series is carded on it
// when its root folder is an anime root (catalogv1.RootFolderSpec.AnimeRoot)
// and on TV otherwise, the same line Plex draws between its two show
// libraries, which are folders.
const (
	TabMovies     Tab = "movies"
	TabTV         Tab = "tv"
	TabAnime      Tab = "anime"
	TabMusic      Tab = "music"
	TabBooks      Tab = "books"
	TabComics     Tab = "comics"
	TabAudiobooks Tab = "audiobooks"
)

// Tabs lists the tabs in the order the page shows them: the sidebar's
// Library sub-menu and the Add New menu both iterate it.
func Tabs() []Tab {
	return []Tab{TabMovies, TabTV, TabAnime, TabMusic, TabBooks, TabComics, TabAudiobooks}
}

// ParseTab turns a URL path segment into a Tab, refusing anything that is
// not exactly one of [Tabs].
func ParseTab(s string) (Tab, bool) {
	for _, tab := range Tabs() {
		if s == string(tab) {
			return tab, true
		}
	}
	return "", false
}

// ForTab keeps the items whose Tab is tab, in their existing order.
func ForTab(items []LibraryItem, tab Tab) []LibraryItem {
	out := make([]LibraryItem, 0, len(items))
	for _, item := range items {
		if item.Tab == tab {
			out = append(out, item)
		}
	}
	return out
}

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

// files indexes a round's files: by id, and under each item their media
// reference names (its name and every key), so a file of several episodes
// is each one's.
type files struct {
	byID   map[string]*pb.MediaFile
	byItem map[string][]*pb.MediaFile
}

func indexFiles(all []*pb.MediaFile) files {
	f := files{byID: make(map[string]*pb.MediaFile, len(all)), byItem: map[string][]*pb.MediaFile{}}
	for _, mf := range all {
		f.byID[mf.GetId()] = mf
		ref := mf.GetMedia()
		if ref.GetName() == "" {
			continue
		}
		kind := kindOf(ref.GetKind())
		f.byItem[fileKey(kind, ref.GetName())] = append(f.byItem[fileKey(kind, ref.GetName())], mf)
		for _, k := range ref.GetKeys() {
			if k != "" && k != ref.GetName() {
				f.byItem[fileKey(kind, k)] = append(f.byItem[fileKey(kind, k)], mf)
			}
		}
	}
	return f
}

func fileKey(kind mediakind.Kind, name string) string { return string(kind) + "/" + name }

// of is the file an item of kind named name names as its own (named, its
// state's file), else the newest file naming the item.
func (f files) of(kind mediakind.Kind, name, named string) *pb.MediaFile {
	if mf := f.byID[named]; named != "" && mf != nil {
		return mf
	}
	var newest *pb.MediaFile
	for _, mf := range f.byItem[fileKey(kind, name)] {
		if newest == nil || mf.GetCreatedAt().AsTime().After(newest.GetCreatedAt().AsTime()) {
			newest = mf
		}
	}
	return newest
}

// KindOf is a message's media kind as the ui names it ("movie").
func KindOf(k pb.MediaKind) mediakind.Kind { return mediakind.Kind(strings.ToLower(Word(k))) }

func kindOf(k pb.MediaKind) mediakind.Kind { return KindOf(k) }

// lowerWord is an enum's value as a setting's word: "inCinemas", "anime".
func lowerWord(e Enum) string {
	w := Word(e)
	if w == "" {
		return ""
	}
	return strings.ToLower(w[:1]) + w[1:]
}

// libraryOf derives one [LibraryItem] per parent item the mirror holds,
// sorted by title, then name. Episodes, albums, issues and an author's
// books are children and have no card of their own. A Series stored under
// one of animeRoots ([AnimeRootOf]) is carded on Anime.
func libraryOf(m *mirror.Mirror, ns string, f files, animeRoots map[string]bool) []LibraryItem {
	var out []LibraryItem
	add := func(li LibraryItem, c card) {
		li.Ref = Ref{Namespace: ns, Name: c.id}
		li.Kind, li.Title = c.kind, cmp.Or(c.title, c.id)
		li.ArtKey = ArtKeyOf(string(c.kind), c.uid, artPoster)
		li.Added = c.created.AsTime()
		if c.created == nil {
			li.Added = time.Time{}
		}
		li.Poster = posterArt(c.kind, c.uid, c.artwork, c.overlay)
		if c.deleteRequested {
			li.DeleteMode = "records"
			if c.deleteFiles {
				li.DeleteMode = "files"
			}
		}
		li.DeleteExclude, li.DeleteError = c.deleteExclude, c.deleteError
		if li.Tab == TabTV && animeRoots[li.RootFolder] {
			li.Tab = TabAnime
		}
		out = append(out, li)
	}
	for _, v := range mirror.All[*pb.Movie](m, mirror.Movies) {
		st, md := v.GetState(), v.GetMetadata()
		li := LibraryItem{
			Tab: TabMovies, Monitored: monitoredOrDefault(v.Monitored),
			Phase: Word(st.GetPhase()), HasFile: st.GetHasFile(), QualityProfileRef: v.GetQualityProfile(),
			ProviderID: idOf(v.GetTmdbId()),
			RootFolder: v.GetRootFolder(), Path: st.GetPath(), Tags: v.GetTags(),
			MinimumAvailability: lowerWord(v.GetMinimumAvailability()),
			Year:                md.GetYear(),
			Genres:              md.GetGenres(), Keywords: md.GetKeywords(), Studios: md.GetStudios(), Countries: md.GetCountries(),
			OriginalLanguage: langTag(md.GetOriginalLanguage()),
			Certification:    md.GetCertification(), RuntimeMinutes: md.GetRuntimeMinutes(), Ratings: md.GetRatings(),
			ReleaseStatus: md.GetStatus(), Collection: md.GetCollection().GetName(),
			InCinemas: momentOf(md.GetInCinemas()), DigitalRelease: momentOf(md.GetDigitalRelease()), PhysicalRelease: momentOf(md.GetPhysicalRelease()),
		}
		if st.GetHasFile() {
			li.Quality = st.GetFileQuality().GetName()
		}
		withFile(&li, f.of(mediakind.Movie, v.GetId(), st.GetFile()))
		add(li, card{
			id: v.GetId(), kind: mediakind.Movie, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(),
			artwork: st.GetArtwork(), overlay: st.GetOverlay(),
			deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
		})
	}
	for _, v := range mirror.All[*pb.Series](m, mirror.Series) {
		st, md := v.GetState(), v.GetMetadata()
		li := LibraryItem{
			Tab: TabTV, Monitored: monitoredOrDefault(v.Monitored),
			Phase: Word(st.GetPhase()), QualityProfileRef: v.GetQualityProfile(),
			HasFile:         st.GetEpisodeFileCount() > 0,
			MissingEpisodes: st.GetMissingEpisodeCount(), DownloadingEpisodes: st.GetDownloadingEpisodeCount(),
			ProviderID: idOf(v.GetTvdbId()),
			RootFolder: v.GetRootFolder(), Path: st.GetPath(), Tags: v.GetTags(),
			SeriesType:   lowerWord(v.GetSeriesType()),
			EpisodeCount: st.GetEpisodeCount(), EpisodeFileCount: st.GetEpisodeFileCount(),
			NextAiring: momentOf(st.GetNextAiring()), PreviousAiring: momentOf(st.GetPreviousAiring()),
			Year:   md.GetYear(),
			Genres: md.GetGenres(), SubGenres: md.GetSubGenres(), Keywords: md.GetKeywords(),
			Studios: md.GetStudios(), Countries: md.GetCountries(), Networks: md.GetNetworks(),
			OriginalLanguage: langTag(md.GetOriginalLanguage()),
			Certification:    md.GetCertification(), RuntimeMinutes: md.GetRuntimeMinutes(), Ratings: md.GetRatings(),
			ReleaseStatus: md.GetStatus(), FirstAired: momentOf(md.GetFirstAired()),
		}
		if len(li.Networks) == 0 && md.GetNetwork() != "" {
			li.Networks = []string{md.GetNetwork()}
		}
		for _, s := range st.GetSeasons() {
			li.SizeBytes += s.GetSizeBytes()
			if s.GetNumber() > 0 {
				li.SeasonCount++
			}
		}
		add(li, card{
			id: v.GetId(), kind: mediakind.Series, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(),
			artwork: st.GetArtwork(), overlay: st.GetOverlay(),
			deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
		})
	}
	for _, v := range mirror.All[*pb.Artist](m, mirror.Artists) {
		st, md := v.GetState(), v.GetMetadata()
		li := LibraryItem{
			Tab: TabMusic, Monitored: monitoredOrDefault(v.Monitored),
			Phase: Word(st.GetPhase()), HasFile: st.GetAlbumFileCount() > 0, QualityProfileRef: v.GetQualityProfile(),
			ChildFileCount: st.GetAlbumFileCount(),
			ProviderID:     v.GetMusicBrainzId(), Tags: v.GetTags(), RootFolder: v.GetRootFolder(), Path: st.GetPath(),
			Genres: md.GetGenres(), Ratings: md.GetRatings(), ReleaseStatus: md.GetStatus(),
		}
		withRollup(&li, st)
		if md.GetCountry() != "" {
			li.Countries = []string{md.GetCountry()}
		}
		add(li, card{
			id: v.GetId(), kind: mediakind.Artist, title: md.GetName(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
			deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
		})
	}
	for _, v := range mirror.All[*pb.Author](m, mirror.Authors) {
		st, md := v.GetState(), v.GetMetadata()
		li := LibraryItem{
			Tab: TabBooks, Monitored: monitoredOrDefault(v.Monitored),
			Phase: Word(st.GetPhase()), HasFile: st.GetBookFileCount() > 0, QualityProfileRef: v.GetQualityProfile(),
			ChildFileCount: st.GetBookFileCount(),
			ProviderID:     v.GetOpenLibraryId(), Tags: v.GetTags(), RootFolder: v.GetRootFolder(), Path: st.GetPath(),
			Genres: md.GetGenres(), Ratings: md.GetRatings(),
		}
		withRollup(&li, st)
		add(li, card{
			id: v.GetId(), kind: mediakind.Author, title: md.GetName(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
			deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
		})
	}
	for _, v := range mirror.All[*pb.Book](m, mirror.Books) {
		if v.GetAuthor() != "" {
			continue // an author's book is carded under its author
		}
		st, md := v.GetState(), v.GetMetadata()
		li := LibraryItem{
			Tab: TabBooks, Monitored: monitoredOrDefault(v.Monitored),
			Phase: Word(st.GetPhase()), HasFile: st.GetHasFile(),
			ProviderID: prefixedID(ProviderIDOpenLibrary, v.GetWorkId()), Path: st.GetPath(),
			QualityProfileRef: v.GetQualityProfile(), RootFolder: v.GetRootFolder(),
			Released: momentOf(md.GetReleaseDate()), Year: yearOf(md.GetReleaseDate()),
			Genres: md.GetGenres(), Keywords: md.GetSubjects(), Ratings: md.GetRatings(),
		}
		if st.GetHasFile() {
			li.Quality = st.GetFileQuality().GetName()
		}
		if md.GetPublisher() != "" {
			li.Studios = []string{md.GetPublisher()}
		}
		add(li, card{
			id: v.GetId(), kind: mediakind.Book, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
			deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
		})
	}
	for _, v := range mirror.All[*pb.Audiobook](m, mirror.Audiobooks) {
		st, md := v.GetState(), v.GetMetadata()
		li := LibraryItem{
			Tab: TabAudiobooks, Monitored: monitoredOrDefault(v.Monitored),
			Phase: Word(st.GetPhase()), HasFile: st.GetHasFile(), QualityProfileRef: v.GetQualityProfile(),
			ProviderID: prefixedID(ProviderIDASIN, v.GetAsin()), Tags: v.GetTags(), RootFolder: v.GetRootFolder(), Path: st.GetPath(),
			Released: momentOf(md.GetReleaseDate()), Year: yearOf(md.GetReleaseDate()),
			Genres: md.GetGenres(), Ratings: md.GetRatings(), RuntimeMinutes: md.GetRuntimeMinutes(),
			OriginalLanguage: langTag(md.GetLanguage()),
		}
		if st.GetHasFile() {
			li.Quality = st.GetFileQuality().GetName()
		}
		if md.GetPublisher() != "" {
			li.Studios = []string{md.GetPublisher()}
		}
		add(li, card{
			id: v.GetId(), kind: mediakind.Audiobook, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
			deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
		})
	}
	for _, v := range mirror.All[*pb.Comic](m, mirror.Comics) {
		st, md := v.GetState(), v.GetMetadata()
		li := LibraryItem{
			Tab: TabComics, Monitored: monitoredOrDefault(v.Monitored),
			Phase: Word(st.GetPhase()), HasFile: st.GetIssueFileCount() > 0, QualityProfileRef: v.GetQualityProfile(),
			ChildFileCount: st.GetIssueFileCount(),
			ProviderID:     prefixedID(v.GetSource(), v.GetSourceId()), Tags: v.GetTags(), RootFolder: v.GetRootFolder(), Path: st.GetPath(),
			Year: md.GetYear(), Genres: md.GetGenres(), Ratings: md.GetRatings(), Certification: md.GetAgeRating(),
			ReleaseStatus: md.GetStatus(),
		}
		withRollup(&li, st)
		if md.GetPublisher() != "" {
			li.Studios = []string{md.GetPublisher()}
		}
		add(li, card{
			id: v.GetId(), kind: mediakind.Comic, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
			deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].Ref.Name < out[j].Ref.Name
	})
	return out
}

// card is what every kind's card takes of its message beside the kind's
// own fields: its id, kind and title (the provider's, else the id), its
// lasting id and when it was made, its artwork, and a removal asked of it.
type card struct {
	id, uid, title                              string
	kind                                        mediakind.Kind
	created                                     *timestamppb.Timestamp
	artwork                                     []*pb.Artwork
	overlay                                     *pb.OverlayEntry
	deleteRequested, deleteFiles, deleteExclude bool
	deleteError                                 string
}

// idOf is a provider's numeric id as a card's ProviderID; "" for none.
func idOf(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

// withFile fills what a movie's card reads from its file: the size and,
// from the probe, the video codec, HDR format and audio languages.
func withFile(li *LibraryItem, mf *pb.MediaFile) {
	if mf == nil {
		return
	}
	li.SizeBytes = mf.GetSizeBytes()
	mi := mf.GetMediaInfo()
	if mi == nil {
		return
	}
	li.VideoCodec = mi.GetVideoCodec()
	li.HDR = mi.GetHdr()
	for _, a := range mi.GetAudio() {
		if tag, ok := lang.Normalize(a.GetLanguage()); ok && !contains(li.AudioLanguages, string(tag)) {
			li.AudioLanguages = append(li.AudioLanguages, string(tag))
		}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The prefixes a Book's and an Audiobook's ProviderID carry, so an id of
// one provider is never read as another's (a Comic's is its source,
// "comicvine" or "mangadex").
const (
	ProviderIDOpenLibrary = "olid"
	ProviderIDASIN        = "asin"
)

// prefixedID is "<prefix>:<id>", or "" for an item with no id yet.
func prefixedID(prefix, id string) string {
	if id == "" {
		return ""
	}
	return prefix + ":" + id
}

// rollup is a container's children counts and release dates.
type rollup interface {
	GetMissingChildCount() int32
	GetDownloadingChildCount() int32
	GetCutoffUnmetChildCount() int32
	GetNextReleaseDate() *timestamppb.Timestamp
	GetPreviousReleaseDate() *timestamppb.Timestamp
}

// withRollup reads a container's children counts and release dates into
// its card: the next and previous release dates stand where a series'
// next and previous airing do, so the same sorts and filters read them.
func withRollup(li *LibraryItem, r rollup) {
	li.MissingChildren, li.DownloadingChildren, li.CutoffUnmetChildren = r.GetMissingChildCount(), r.GetDownloadingChildCount(), r.GetCutoffUnmetChildCount()
	li.NextAiring, li.PreviousAiring = momentOf(r.GetNextReleaseDate()), momentOf(r.GetPreviousReleaseDate())
}

// momentOf is t's time, zero for none.
func momentOf(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime()
}

// yearOf is t's calendar year in UTC, 0 for none.
func yearOf(t *timestamppb.Timestamp) int32 {
	if t == nil {
		return 0
	}
	return int32(t.AsTime().UTC().Year()) //nolint:gosec // a year
}

// langTag is a provider's language code as a pkg/lang tag, the vocabulary
// the probe's audio languages are read into, so the two filter alike; a
// code pkg/lang cannot read is kept as it is.
func langTag(code string) string {
	if tag, ok := lang.Normalize(code); ok {
		return string(tag)
	}
	return code
}

// ArtPath is the URL ui/art.go's handleArt serves an item's image from:
// /art/<kind>/<uid>/<type>?v=<digest>, the item named in plain words (its
// kind, its lasting id and the image's type: "poster", "fanart", ...). It
// is the only way a page links to an item's artwork -- never a provider's
// own URL -- so the browser's request always lands on this ui (ADR-0011).
//
// digest is the digest of the object handleArt is expected to serve now:
// handleArt answers "immutable" only on a match, so a stale digest costs a
// cache miss, never a wrong image.
func ArtPath(kind, uid, imageType, digest string) string {
	return fmt.Sprintf("/art/%s/%s/%s?v=%s", kind, uid, imageType, digest)
}

// ArtKeyOf is an image's key, "<kind>/<uid>/<type>": the path [ArtPath]
// serves it at under /art/ and the key of the SSE art event.
func ArtKeyOf(kind, uid, imageType string) string { return kind + "/" + uid + "/" + imageType }

// Ref names an item: its namespace and its name.
type Ref struct{ Namespace, Name string }

// String is "<namespace>/<name>".
func (r Ref) String() string { return r.Namespace + "/" + r.Name }

// ArtNoWebP is the [ArtPath] query parameter ("&nowebp=1") asking handleArt
// for a WebP object in a format every Plex component decodes: JPEG, or PNG
// when it has transparency. Any other object is served as it is. PMS keeps
// the bytes it downloads, and its UltraBlur processor decodes no WebP: on
// talos 1,151 movies and shows whose stored background was a WebP had no
// UltraBlur colours, and one night's maintenance failed to decode 704 of
// them (2026-11-03).
const ArtNoWebP = "nowebp"

// The types of an item's images, as the data service's messages say them
// (catalogv1.ImageType's values).
const (
	ImagePoster     = "poster"
	ImageFanart     = "fanart"
	ImageBanner     = "banner"
	ImageLogo       = "logo"
	ImageClearart   = "clearart"
	ImageThumb      = "thumb"
	ImageScreenshot = "screenshot"
	ImageDisc       = "disc"
	ImageHeadshot   = "headshot"
)

// artPoster is the poster's image type.
const artPoster = ImagePoster

// The widths a page asks an image at (ADR-0029 as amended 2026-12-02): it
// gets the narrowest stored size at least that wide.
const (
	// ArtWidthRow is a cover in a list row.
	ArtWidthRow = 185
	// ArtWidthCard is a library card's poster.
	ArtWidthCard = 342
	// ArtWidthFull is the stored image itself: a detail page's backdrop,
	// and what Plex is handed.
	ArtWidthFull = 0
)

// Rendition is the URL of the narrowest of rs of variant base or its widths
// at least width pixels wide -- the widest when none is, the stored image
// itself for ArtWidthFull -- and "" when rs has none of them.
func Rendition(rs []*pb.ArtworkRendition, base string, width int) string {
	var best, widest *pb.ArtworkRendition
	for _, r := range rs {
		if b, _, ok := events.ParseArtworkWidthVariant(r.GetVariant()); r.GetVariant() != base && (!ok || b != base) {
			continue
		}
		if width == ArtWidthFull {
			if r.GetVariant() == base {
				return r.GetUrl()
			}
			continue
		}
		if widest == nil || r.GetWidth() > widest.GetWidth() {
			widest = r
		}
		if int(r.GetWidth()) >= width && (best == nil || r.GetWidth() < best.GetWidth()) {
			best = r
		}
	}
	switch {
	case best != nil:
		return best.GetUrl()
	case widest != nil:
		return widest.GetUrl()
	}
	return ""
}

// ArtSrc is an image's URL at width: its stored rendition in the object
// store when status names one (Rendition), else the ui's own /art
// ([ArtPath]), which serves the stored image.
func ArtSrc(kind, uid, imageType, digest string, rs []*pb.ArtworkRendition, base string, width int) string {
	if u := Rendition(rs, base, width); u != "" {
		return u
	}
	return ArtPath(kind, uid, imageType, digest)
}

// PosterSrc is an item's poster at width: the rating-badge overlay when one
// has been rendered (a movie's and a series', spec §B.3), else the poster
// among its artwork, else "" -- which the templates render as a
// placeholder rather than an empty <img>.
func PosterSrc(kind mediakind.Kind, uid string, artwork []*pb.Artwork, overlay *pb.OverlayEntry, width int) string {
	if overlay.GetDigest() != "" {
		return ArtSrc(string(kind), uid, artPoster, overlay.GetDigest(), overlay.GetRenditions(), events.ArtworkVariantOverlay, width)
	}
	for _, a := range artwork {
		if a.GetType() == artPoster {
			return ArtSrc(string(kind), uid, artPoster, a.GetDigest(), a.GetRenditions(), events.ArtworkVariantOriginal, width)
		}
	}
	return ""
}

// posterArt is a card's poster (PosterSrc at ArtWidthCard).
func posterArt(kind mediakind.Kind, uid string, artwork []*pb.Artwork, overlay *pb.OverlayEntry) string {
	return PosterSrc(kind, uid, artwork, overlay, ArtWidthCard)
}

// monitoredOrDefault reads an optional monitored setting, an unset one as
// its default, true.
func monitoredOrDefault(m *bool) bool {
	return m == nil || *m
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
