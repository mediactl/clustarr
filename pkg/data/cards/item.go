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

package cards

import (
	"fmt"
	"hash/fnv"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/lang"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// LibraryItem is one card on the Library page (amendment §A3.4): a thin,
// generic view over any parent kind's message the data service answers
// (build.go): its title, whether it is monitored, its phase and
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
	// child-file counts instead -- see build.go).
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
	// digest /art now serves, without waiting for its card to be read again.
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
	// Container is the id of the item this one names as its container,
	// where a tab files it under that item's card: an Audiobook's Author
	// (spec.authorRef), which holds it on the Audiobooks tab when the
	// Author is carded there ([Filed]). "" for every other card.
	Container string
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

// KindOf is a message's media kind as the ui names it ("movie").
func KindOf(k pb.MediaKind) mediakind.Kind { return mediakind.Kind(strings.ToLower(Word(k))) }

// lowerWord is an enum's value as a setting's word: "inCinemas", "anime".
func lowerWord(e Enum) string {
	w := Word(e)
	if w == "" {
		return ""
	}
	return strings.ToLower(w[:1]) + w[1:]
}

// idOf is a provider's numeric id as a card's ProviderID; "" for none.
func idOf(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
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

// ArtInline is the [ArtPath] query parameter ("&inline=1") asking handleArt
// for the image's bytes from this host, never a redirect to the object
// store's public host: an OPDS reader sends its Basic credential with
// every request, and the store refuses any request carrying an
// Authorization header (403 for Basic; talos, 2026-12-15).
const ArtInline = "inline"

// ArtUploadPath is the ui path an uploaded image is served at, by its
// object's name (events.ParseArtworkUpload): "/art/upload/<kind>/<uid>/<digest>".
func ArtUploadPath(key string) string {
	return "/art/upload/" + strings.TrimSuffix(key, "/"+events.ArtworkVariantUpload)
}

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
	ImageSquareArt  = "squareart"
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

// KindEnum is a kind as the data service's messages name it; the
// unspecified kind for a word it does not know.
func KindEnum(k mediakind.Kind) pb.MediaKind {
	return pb.MediaKind(pb.MediaKind_value["MEDIA_KIND_"+strings.ToUpper(string(k))])
}

// SortByTitle orders items by title, then name: a tab's own order, which a
// view's sort is stable over.
func SortByTitle(items []LibraryItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Title != items[j].Title {
			return items[i].Title < items[j].Title
		}
		return items[i].Ref.Name < items[j].Ref.Name
	})
}

// Filed is items, one tab's cards, without those the tab files under
// another's: an audiobook whose Author is carded among them, as an album
// is under its artist and a book under its author (2026-12-13). An
// audiobook naming no author, or one carded on another tab, keeps its own
// card. The answer is items itself when nothing is filed.
func Filed(items []LibraryItem) []LibraryItem {
	authors := map[string]bool{}
	for i := range items {
		if items[i].Kind == mediakind.Author {
			authors[items[i].Ref.Name] = true
		}
	}
	if len(authors) == 0 {
		return items
	}
	kept := make([]LibraryItem, 0, len(items))
	for i := range items {
		if c := items[i].Container; c != "" && authors[c] {
			continue
		}
		kept = append(kept, items[i])
	}
	return kept
}

// Fingerprint is what a card shows, as a short hash: a live page compares
// it to learn which cards changed, and fetches only those again. Every
// field a card shows goes in it.
func Fingerprint(li LibraryItem) string {
	h := fnv.New64a()
	for _, part := range []string{
		li.Ref.String(), string(li.Kind), string(li.Tab), li.Title, strconv.Itoa(int(li.Year)), strconv.FormatBool(li.Monitored),
		li.Phase, strconv.FormatBool(li.HasFile), li.QualityProfileRef, li.Poster, li.ArtKey,
		LibraryStatus(li), fmt.Sprint(Availability(li)),
	} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return strconv.FormatUint(h.Sum64(), 36)
}

// AnimeRootOf reports whether rf is an anime root: a series folder whose
// default series type is anime (catalogv1.RootFolderSpec.AnimeRoot), whose
// series are carded on Anime.
func AnimeRootOf(rf *pb.RootFolder) bool {
	return rf.GetKind() == pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES &&
		rf.GetDefaults().GetSeriesType() == pb.SeriesType_SERIES_TYPE_ANIME
}

// Message is li as the library page's card (clustarr.v1.LibraryCard): what
// the card shows, its status and its availability read here.
func Message(li LibraryItem) *pb.LibraryCard {
	a := Availability(li)
	return &pb.LibraryCard{
		Name: li.Ref.Name, Kind: KindEnum(li.Kind), Tab: string(li.Tab), Title: li.Title, Year: li.Year,
		Monitored: li.Monitored, Phase: li.Phase, HasFile: li.HasFile, QualityProfile: li.QualityProfileRef,
		Poster: li.Poster, ArtKey: li.ArtKey, Status: LibraryStatus(li),
		Availability: &pb.LibraryAvailability{
			Have: a.Have, Flight: a.Flight, Missing: a.Missing, Total: a.Total,
			Wanted: a.Wanted, Cutoff: a.Cutoff, Deleting: a.Deleting,
		},
		Fingerprint: Fingerprint(li),
	}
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
