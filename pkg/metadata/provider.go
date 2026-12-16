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

package metadata

import (
	"context"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// FetchOptions narrows a fetch to a language/region and controls which
// expensive-to-fetch satellites (images, credits) a provider bothers
// gathering. Not every provider method takes FetchOptions -- MovieProvider
// and SeriesProvider are pinned to the flat, positional signatures the
// design spec locks (line 714), which predate this struct; it is for the
// five interfaces the spec left to this task's judgment.
type FetchOptions struct {
	Language       string
	Region         string
	IncludeImages  bool
	IncludeCredits bool
}

// Capabilities describes what a provider can do, so a Registry or gateway
// can route a lookup to a provider that actually supports it instead of
// calling every provider and discarding ErrUnsupported responses.
type Capabilities struct {
	// LookupBy lists the ExternalIDs keys this provider can look an entity
	// up by (e.g. KeyTMDB, KeyIMDb).
	LookupBy []string
	Search   bool
	Changes  bool
	Artwork  bool
}

// SearchHit is a single result from a provider's search-by-text method,
// shared by every kind that does not have its own hit type (MovieProvider
// has the richer MovieHit instead). The keys are MovieHit's lower-case
// ones; the ui decodes a hit case-insensitively, as encoding/json does, so
// the untagged shape this once marshalled ("IDs", "Title") reads the same.
//
// The kind-specific fields (2026-11-10 design §9.4, §9.5; task C4a) carry
// what Add New shows beside the title and the cover: a comic volume's
// publisher, issue count and start year (ComicVine; MangaDex gives the
// creators and the year), an audiobook's authors -- each with the Audible
// author's ASIN, which the author link looks up (D11) -- narrators and
// release date (Audible's catalog). Every one is empty for a kind that has
// none.
type SearchHit struct {
	IDs    ExternalIDs `json:"ids"`
	Title  string      `json:"title"`
	Year   int32       `json:"year,omitempty"`
	Poster string      `json:"poster,omitempty"`

	// Score is the provider's own relevance score for the hit, 0 to 100
	// (MusicBrainz's search score), and Disambiguation the provider's
	// comment telling two items of one name apart ("90s US grunge band").
	// The root scan's identification of an unmapped folder reads both (the
	// 2026-11-10 non-video libraries design's D16: exactly one hit whose
	// name equals the folder's at the search's top score is the artist;
	// several are listed as candidates, "Name (disambiguation) [id]").
	// A searcher that scores nothing leaves them zero.
	Score          int32  `json:"score,omitempty"`
	Disambiguation string `json:"disambiguation,omitempty"`

	// Comics.
	Publisher  string `json:"publisher,omitempty"`
	IssueCount int32  `json:"issueCount,omitempty"`
	StartYear  *int32 `json:"startYear,omitempty"`

	// Audiobooks (and a manga's creators under Authors).
	Authors     []NamedRef `json:"authors,omitempty"`
	Narrators   []string   `json:"narrators,omitempty"`
	ReleaseDate *time.Time `json:"releaseDate,omitempty"`
}

// Provider is the common surface every per-kind provider interface embeds:
// a stable name for logging/metrics and a static description of what it
// supports.
type Provider interface {
	Name() string
	Capabilities() Capabilities
}

// CollectionProvider fetches a movie collection (franchise) by its id, for
// the summary a movie's own record does not carry. The Plex provider shows
// it on the collection.
type CollectionProvider interface {
	Provider
	Collection(ctx context.Context, id string) (*Collection, error)
}

// MovieProvider fetches and searches movies. Method signatures are pinned
// verbatim to the design spec (line 714) -- no FetchOptions parameter, no
// extra method.
type MovieProvider interface {
	Provider
	Movie(ctx context.Context, tmdbID string, region string) (*Movie, error)
	FindMovie(ctx context.Context, ids ExternalIDs) (*Movie, error)
	SearchMovies(ctx context.Context, q string, year int) ([]MovieHit, error)
}

// SeriesProvider fetches series, episodes and change feeds. Method
// signatures are pinned verbatim to the design spec (line 714); the spec
// gives SeriesProvider no search method and none is added here.
type SeriesProvider interface {
	Provider
	Series(ctx context.Context, tvdbID string) (*Series, error)
	Episodes(ctx context.Context, tvdbID string, order string) ([]Episode, error)
	Updates(ctx context.Context, since time.Time) ([]string, error)
}

// SeriesSearcher is a SeriesProvider that can also search by title. It is
// separate because SeriesProvider's methods are pinned to the design spec,
// which gives it no search; the metadata search RPC asks each configured
// series provider whether it is one (Add New, 2026-09-29).
type SeriesSearcher interface {
	SearchSeries(ctx context.Context, q string) ([]SearchHit, error)
}

// AuthorSearcher is a BookProvider that can also search authors by name,
// which Add New's author add needs: SearchBooks finds works, not authors.
type AuthorSearcher interface {
	SearchAuthors(ctx context.Context, q string) ([]SearchHit, error)
}

// ArtistProvider fetches artists and their albums.
type ArtistProvider interface {
	Provider
	SearchArtists(ctx context.Context, q string) ([]SearchHit, error)
	Artist(ctx context.Context, mbArtistID string) (*Artist, error)
	Albums(ctx context.Context, mbArtistID string) ([]Album, error)
	Album(ctx context.Context, mbReleaseGroupID string) (*Album, error)
}

// ArtistReleaser is an ArtistProvider that can also list every release an
// artist is credited on, each under its release group, with its media and
// tracks: one browse fills the track listing of every Album of the artist,
// where Album asks for one release group at a time (the gateway's artist
// batch, 2026-12-03). The MusicBrainz client implements it.
type ArtistReleaser interface {
	ArtistReleases(ctx context.Context, mbArtistID string, maxPages int) (ArtistReleases, error)
}

// ArtistReleases is an artist's releases by release group (ArtistReleaser).
type ArtistReleases struct {
	// Groups maps a release group's MBID to the artist's releases of it,
	// each as Album.Releases holds one.
	Groups map[string][]AlbumRelease
	// Complete says every release the artist is credited on was read. A
	// browse cut short at its page bound is not, and any group in it may
	// lack releases.
	Complete bool
	// Total is how many releases the provider says the artist has.
	Total int
}

// BookProvider fetches authors, works and editions.
type BookProvider interface {
	Provider
	SearchBooks(ctx context.Context, q string) ([]SearchHit, error)
	Author(ctx context.Context, ids ExternalIDs) (*Author, error)
	Books(ctx context.Context, authorID string) ([]Book, error)
	Book(ctx context.Context, ids ExternalIDs) (*Book, error)
	Edition(ctx context.Context, ids ExternalIDs) (*Edition, error)
}

// AudiobookProvider fetches audiobooks and their chapter listings.
type AudiobookProvider interface {
	Provider
	Audiobook(ctx context.Context, asin string, region string) (*Audiobook, error)
	Chapters(ctx context.Context, asin string, region string) ([]Chapter, error)
}

// AudiobookSearcher searches a marketplace's catalogue by title and author
// for Add New (2026-11-10 design §5.6): Audible's catalog API serves it,
// Audnexus (keyed by ASIN) does not, so it is an interface of its own, as
// SeriesSearcher is.
type AudiobookSearcher interface {
	Provider
	SearchAudiobooks(ctx context.Context, q string, region string) ([]SearchHit, error)
}

// AudiobookAuthorProvider answers an Audible author by ASIN, scoped to a
// marketplace region as Audiobook is -- Audnexus's /authors/{asin} -- as an
// Author: name, description, image and genres (2026-11-10 design D11,
// §5.4). It serves Add New's author link: an Audiobook whose bookRef
// resolves no Book takes its authorRef from the Author the library holds
// under the Audible author's name. It is an interface of its own, as
// AudiobookSearcher is, so every AudiobookProvider implementer and fake
// stands as it is.
type AudiobookAuthorProvider interface {
	Provider
	AudiobookAuthor(ctx context.Context, asin string, region string) (*Author, error)
}

// AudiobookAuthorFinder finds an Audible author's ASIN by name, scoped to a
// marketplace region (Audnexus's /authors?name=): the exact name only,
// case- and space-insensitively, "" when no author has it. The gateway uses
// it to reach the similar authors Audible lists for an author another
// provider (Open Library) keyed. A separate interface, as
// AudiobookAuthorProvider is, so every implementer and fake stands as it is.
type AudiobookAuthorFinder interface {
	Provider
	FindAuthor(ctx context.Context, name string, region string) (asin string, err error)
}

// SimilarArtistsProvider lists the artists similar to one, by its
// MusicBrainz id, best first (ListenBrainz): each ref carries the title and
// KeyMBArtist. MusicBrainz has no such list. ErrNotFound when the provider
// has nothing for the id.
type SimilarArtistsProvider interface {
	Provider
	SimilarArtists(ctx context.Context, mbid string) ([]SimilarRef, error)
}

// BiographyProvider answers an artist's or author's biography from the
// links its primary provider carries (a Wikidata or Wikipedia url-rel):
// the text and the source name recorded in BiographySource. ErrNotFound
// when the links lead nowhere.
type BiographyProvider interface {
	Provider
	Biography(ctx context.Context, links []Link) (text string, source string, err error)
}

// PortraitProvider answers an artist's photo from its links when no
// ArtworkProvider gave the artist a poster: the Wikidata entity's image
// (P18) at Wikimedia Commons' rendition of about 1000 pixels, through the
// wikipedia provider (owner, 2026-11-16: 157 of 387 artists had no
// fanart.tv portrait, 111 of them a Wikidata image). The Image is a poster;
// ErrNotFound when the links name no entity or it has no image.
type PortraitProvider interface {
	Provider
	Portrait(ctx context.Context, links []Link) (Image, error)
}

// PageProvider answers an item's page on a supplementary provider's own
// site, for an item another provider answered: Hardcover's author and book
// pages for an Open Library-keyed Author or Book (2026-11-10 design §9.3),
// Metron's series page for a ComicVine-keyed Comic (§9.4), which the
// primary's document never carries since the gateway's Lookup is
// first-success. The gateway asks every registered PageProvider after the
// primary lookup, with the ids the document settled on (the crosswalk's
// additions among them), and appends the Link when the document's Links
// carry no page of its type. A provider's page Link is of type Name() --
// the extid key its site is known by (hardcover, metron) -- which is how
// the gateway tells a page the document already holds, and asks nothing
// for, from one it asks for. An item the provider cannot address (no id of
// its own among ids, or one it does not know) answers an empty Link and no
// error; a kind it has no pages for is ErrUnsupported.
type PageProvider interface {
	Provider
	Page(ctx context.Context, kind commonv1.MediaKind, ids ExternalIDs) (Link, error)
}

// ComicProvider fetches comic volumes and their issues.
type ComicProvider interface {
	Provider
	SearchVolumes(ctx context.Context, q string) ([]SearchHit, error)
	Volume(ctx context.Context, ids ExternalIDs) (*ComicVolume, error)
	Issues(ctx context.Context, volumeID string) ([]ComicIssue, error)
}

// IssueNumbering says what an IssueNumberer lists as one issue where its
// source numbers a series two ways: MangaDex holds chapters collected into
// volumes, and a manga Comic numbers its Issues by chapter unless its
// specialVersion is volumeAsIssue (2026-11-10 design D10). The empty value
// is the provider's own default; ComicVine and Metron, which number by
// issue alone, know no other.
type IssueNumbering string

// Issue numberings.
const (
	IssueNumberingDefault  IssueNumbering = ""
	IssueNumberingVolumes  IssueNumbering = "volumes"
	IssueNumberingChapters IssueNumbering = "chapters"
)

// IssueNumberer is a ComicProvider whose issues can be listed under a
// chosen IssueNumbering. The gateway's lookupIssues asks it when the
// request names one (schema.MetadataRequest.Numbering); a ComicProvider
// that is not one lists under its own numbering whatever the request says,
// so the signature every other implementer and fake carries is unchanged.
// A numbering the provider does not know is ErrUnsupported.
type IssueNumberer interface {
	ComicProvider
	IssuesNumbered(ctx context.Context, volumeID string, numbering IssueNumbering) ([]ComicIssue, error)
}

// ArtworkProvider fetches artwork for any media kind, independent of that
// kind's primary metadata provider (Cover Art Archive and Fanart.tv are
// artwork-only).
type ArtworkProvider interface {
	Provider
	Artwork(ctx context.Context, kind commonv1.MediaKind, ids ExternalIDs) ([]Image, error)
}

// IDResolver crosswalks ids for any media kind, independent of that kind's
// primary metadata provider.
type IDResolver interface {
	Provider
	Resolve(ctx context.Context, kind commonv1.MediaKind, ids ExternalIDs) (ExternalIDs, error)
}

// RatingsProvider supplies ratings for any media kind, independent of that
// kind's primary metadata provider -- mdblist and omdb rate a Movie or
// Series without being a MovieProvider or SeriesProvider at all, and tmdb
// implements this alongside MovieProvider, from the same fetch (spec
// §C.2). RatingSources declares, for kind, which Rating.Source values (the
// RatingSource* constants in model.go) this provider can ever fill; the
// gateway's enrichRatings (app/catalog/metadata/enrich.go) uses it to
// compute what a provider still needs to be asked for, so a provider is
// never called for a source it does not declare and never overwrites a
// source a higher-priority provider already filled. Ratings performs one
// call and returns every source this provider has for ids, keyed exactly
// as RatingSources names them; enrichRatings copies out only the sources
// it still needs.
type RatingsProvider interface {
	Provider
	RatingSources(kind commonv1.MediaKind) []string
	Ratings(ctx context.Context, kind commonv1.MediaKind, ids ExternalIDs) (Ratings, error)
}

// SeriesExtras is what a SeriesExtrasProvider adds to a series whose
// provider (TheTVDB) lacks it: its tagline (spec 2026-09-30 §3.4) and its
// keywords (TMDB's, 2026-10-27, the show's Plex Labels through cluster-plex).
type SeriesExtras struct {
	Tagline  string
	Keywords []string
	// Images are the tv record's logos, posters and backdrops, each with
	// the language TMDB tags it with ("" for one without text), best first
	// within a type. They follow the series provider's own.
	Images []Image
	// Certifications are the tv record's age ratings, one per country
	// (TMDB's content_ratings), for the countries the series provider has
	// none for (owner, 2026-11-27: TheTVDB lists Germany's alone for Maria
	// the Virgin Witch, TMDB the US's TV-MA and seven more). Region is the
	// region the provider is configured for and OriginCountry the tv
	// record's first origin country, both ISO 3166-1 alpha-2: what the
	// series' rating is chosen again with once the two lists are one.
	Certifications []Certification
	Region         string
	OriginCountry  string
	// Similar are the shows TMDB recommends beside it (the recommendations
	// design, 2026-12-16), by TMDB id: TheTVDB lists none.
	Similar []SimilarRef
}

// SeriesExtrasProvider supplies a series' extras from TMDB's tv record,
// found by the TMDB id ids carries. It returns an empty SeriesExtras with
// no error when ids name nothing it can look up.
type SeriesExtrasProvider interface {
	SeriesExtras(ctx context.Context, ids ExternalIDs) (SeriesExtras, error)
}
