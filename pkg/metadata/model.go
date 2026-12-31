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

import "time"

// ImageType is the role an Image plays for the entity it is attached to.
type ImageType string

// Recognised image types.
const (
	ImageTypePoster     ImageType = "poster"
	ImageTypeFanart     ImageType = "fanart"
	ImageTypeBanner     ImageType = "banner"
	ImageTypeLogo       ImageType = "logo"
	ImageTypeClearart   ImageType = "clearart"
	ImageTypeThumb      ImageType = "thumb"
	ImageTypeScreenshot ImageType = "screenshot"
	ImageTypeDisc       ImageType = "disc"
	ImageTypeHeadshot   ImageType = "headshot"
	ImageTypeSquareArt  ImageType = "squareart"
)

// Image is a single piece of provider-hosted artwork.
type Image struct {
	Type     ImageType `json:"type"`
	URL      string    `json:"url"`
	Language string    `json:"language,omitempty"`
	Width    int       `json:"width,omitempty"`
	Height   int       `json:"height,omitempty"`
	// Season is set only for a season-specific image (a season poster or
	// banner); nil for an image that belongs to the whole series.
	Season *int32 `json:"season,omitempty"`
	// SeasonOrder is the episode order a season image's season is numbered
	// in (TheTVDB's season type: official, dvd, absolute); empty for a
	// series image.
	SeasonOrder string `json:"seasonOrder,omitempty"`
}

// Rating is a single source's rating of an entity, scaled by 100
// (hundredths) on the scale catalogv1alpha1.Rating stores: out of 10 for
// imdb, tmdb, trakt and letterboxd (ValueCentis 837 means 8.37/10; a source
// reported on another scale is normalized to /10 first -- MusicBrainz and
// Letterboxd (0-5) multiply by 2), and out of 100 for metacritic and the
// Rotten Tomatoes pair (ValueCentis 7400 means 74/100). pkg/overlay's
// FormatScore and ui/plex read it back on exactly those two scales. (Until
// 2026-09-24 this comment said every source was normalized to /10; nothing
// had filled a /100 source to contradict it.) This is int32, not
// float64, so a rating value can be copied into a CRD status field without
// crossing CLAUDE.md's "no float32/float64 under api/" line and so it
// round-trips through JSON and etcd without drift.
type Rating struct {
	Source      string `json:"source"`
	ValueCentis int32  `json:"valueCentis"`
	Votes       int32  `json:"votes,omitempty"`
	Kind        string `json:"kind,omitempty"`
}

// Ratings holds one Rating per source, keyed by Rating.Source.
type Ratings map[string]Rating

// Rating source values. These are plain strings, like every other
// pkg/metadata enum (ImageType, MovieStatus, ...), not
// catalogv1alpha1.RatingSource -- pkg/metadata never imports api/catalog,
// so the mapping onto the CRD's typed enum happens only at the gateway
// boundary (app/catalog/metadata/enrich.go's enrichRatings), the same
// pattern mapImageType uses for ImageType. The values match
// catalogv1alpha1.RatingSource's CRD enum exactly;
// pkg/crdcheck.TestRatingSourceEnumMatchesPkgMetadata holds the two lists
// equal, mirroring TestImageTypeEnumMatchesPkgMetadata.
const (
	RatingSourceIMDb       = "imdb"
	RatingSourceTMDB       = "tmdb"
	RatingSourceRTCritic   = "rottenTomatoesCritic"
	RatingSourceRTAudience = "rottenTomatoesAudience"
	RatingSourceMetacritic = "metacritic"
	RatingSourceTrakt      = "trakt"
	RatingSourceLetterboxd = "letterboxd"
	// The non-video sources (2026-11-10 design D8, §4.1), each out of 10:
	// MusicBrainz's community rating for an artist or release group (0-5,
	// doubled), Audnexus's Audible rating (0-5, doubled), Hardcover's book
	// rating (0-5, doubled), AniList's manga score (0-100, halved) and
	// ComicVine's, which it publishes for nothing today. The musicbrainz
	// client still keys its rating "mb"; the gateway reads that as
	// RatingSourceMusicBrainz.
	RatingSourceMusicBrainz = "musicbrainz"
	RatingSourceAudnexus    = "audnexus"
	RatingSourceHardcover   = "hardcover"
	RatingSourceAniList     = "anilist"
	RatingSourceComicVine   = "comicvine"
	// MyAnimeList's score of an anime, out of 10, as MDBList reports it for
	// a movie or a series (null for anything that is not anime).
	RatingSourceMyAnimeList = "myanimelist"
)

// AltTitle is a title an entity is also known by, optionally scoped to a
// language, country or scene-release context.
type AltTitle struct {
	Title       string `json:"title"`
	Language    string `json:"language,omitempty"`
	Country     string `json:"country,omitempty"`
	Type        string `json:"type,omitempty"`
	SceneSeason *int32 `json:"sceneSeason,omitempty"`
}

// Translation is a single language's title and overview for an entity.
type Translation struct {
	Language string `json:"language"`
	Title    string `json:"title,omitempty"`
	Overview string `json:"overview,omitempty"`
}

// PersonKind says which Plex people array a credit belongs in.
type PersonKind string

// Person kinds.
const (
	PersonCast     PersonKind = "cast"
	PersonDirector PersonKind = "director"
	PersonWriter   PersonKind = "writer"
	PersonProducer PersonKind = "producer"
	// PersonMember is a member of a group (Artist.Members): Job carries the
	// instrument or role MusicBrainz's "member of band" relation names, Order
	// the listing order (2026-11-10 design §5.4).
	PersonMember PersonKind = "member"
)

// Person is a cast or crew credit.
type Person struct {
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	Character string `json:"character,omitempty"`
	ImageURL  string `json:"imageUrl,omitempty"`
	// Kind files the credit under cast, director, writer or producer.
	Kind PersonKind `json:"kind,omitempty"`
	// Order is the billing order within its kind, 0 first.
	Order int32 `json:"order,omitempty"`
	// Job is the crew job as the provider names it ("Screenplay").
	Job string `json:"job,omitempty"`
	// IDs are the person's own ids where the provider has them: a group
	// member's MusicBrainz artist id under KeyMBArtist (2026-11-10 design
	// §5.4; task C4a). Empty for a credit that carries none.
	IDs ExternalIDs `json:"ids,omitempty"`
	// Begin and End bound a membership (PersonMember): the earliest begin
	// and, once every relation of the member has ended, the latest end
	// MusicBrainz records across the member's "member of band" relations.
	// Nil when the provider dates none, or the member is current.
	Begin *time.Time `json:"begin,omitempty"`
	End   *time.Time `json:"end,omitempty"`
}

// SimilarRef is a title the provider recommends alongside an item.
type SimilarRef struct {
	Title string      `json:"title"`
	Year  int32       `json:"year,omitempty"`
	IDs   ExternalIDs `json:"ids,omitempty"`
	// Poster is the provider's poster URL for it, or "".
	Poster string `json:"poster,omitempty"`
}

// SeasonTypeRef names one of a series' episode orderings.
type SeasonTypeRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Link is a typed external URL (homepage, wiki, social profile, ...). A
// provider's own page for the item carries the provider's id key as its
// type ("hardcover": https://hardcover.app/books/<slug>; "metron":
// https://metron.cloud/series/<slug>/), the way IMDb's and TMDB's pages
// are linked, since those sites address an item by a slug the external
// ids do not carry; the ui's logos read a link by that type.
type Link struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// Provenance records which provider supplied a fetched record and when, so
// a caller merging several providers' output can attribute and expire each
// field's source independently.
type Provenance struct {
	Provider  string    `json:"provider"`
	FetchedAt time.Time `json:"fetchedAt"`
	ETag      string    `json:"etag,omitempty"`
}

// NamedRef is a lightweight reference to an entity by name, optionally with
// its own ASIN (used for audiobook authors, which Audnexus returns inline
// rather than as a full Author record).
type NamedRef struct {
	Name string `json:"name"`
	ASIN string `json:"asin,omitempty"`
}

// SeriesLink places a Book or Audiobook within a named series at an
// optional position ("1", "2.5", ...).
type SeriesLink struct {
	Series   string `json:"series"`
	Position string `json:"position,omitempty"`
	Primary  bool   `json:"primary,omitempty"`
}

// ReleaseType distinguishes the kind of release a ReleaseDate records, using
// TMDB's own release_dates.type enumeration.
type ReleaseType int32

// TMDB release types (see docs/research/metadata.md §2.1).
const (
	ReleaseTypePremiere          ReleaseType = 1
	ReleaseTypeTheatricalLimited ReleaseType = 2
	ReleaseTypeTheatrical        ReleaseType = 3
	ReleaseTypeDigital           ReleaseType = 4
	ReleaseTypePhysical          ReleaseType = 5
	ReleaseTypeTV                ReleaseType = 6
)

// ReleaseDate is one country's release of a Movie at a given ReleaseType.
type ReleaseDate struct {
	Country       string      `json:"country"`
	Type          ReleaseType `json:"type"`
	Date          time.Time   `json:"date"`
	Certification string      `json:"certification,omitempty"`
	Note          string      `json:"note,omitempty"`
}

// MovieStatus is the release-cycle status Radarr derives for a movie.
type MovieStatus string

// Movie statuses.
const (
	MovieStatusTBA       MovieStatus = "tba"
	MovieStatusAnnounced MovieStatus = "announced"
	MovieStatusInCinemas MovieStatus = "inCinemas"
	MovieStatusReleased  MovieStatus = "released"
)

// Collection is the movie collection (franchise) a Movie belongs to.
type Collection struct {
	IDs      ExternalIDs `json:"ids,omitempty"`
	Title    string      `json:"title"`
	Overview string      `json:"overview,omitempty"`
	Images   []Image     `json:"images,omitempty"`
}

// MovieHit is a single result from MovieProvider.SearchMovies.
type MovieHit struct {
	IDs    ExternalIDs `json:"ids"`
	Title  string      `json:"title"`
	Year   int32       `json:"year,omitempty"`
	Poster string      `json:"poster,omitempty"`
}

// Movie is the normalized model for a single film.
type Movie struct {
	IDs ExternalIDs `json:"ids"`

	Title            string `json:"title"`
	OriginalTitle    string `json:"originalTitle,omitempty"`
	SortTitle        string `json:"sortTitle,omitempty"`
	OriginalLanguage string `json:"originalLanguage,omitempty"`
	Overview         string `json:"overview,omitempty"`

	Year int32 `json:"year,omitempty"`
	// SecondaryYear is a second year the film is known by (Radarr's
	// MovieMetadata.SecondaryYear), 0 when there is none. See
	// DeriveSecondaryYear for how a provider derives it.
	SecondaryYear int32 `json:"secondaryYear,omitempty"`
	Runtime       int32 `json:"runtime,omitempty"`

	Genres  []string `json:"genres,omitempty"`
	Ratings Ratings  `json:"ratings,omitempty"`

	Certification        string        `json:"certification,omitempty"`
	Language             string        `json:"language,omitempty"`             // BCP-47, the language Title and Overview were fetched in
	CertificationCountry string        `json:"certificationCountry,omitempty"` // the country Certification was chosen from
	ReleaseDates         []ReleaseDate `json:"releaseDates,omitempty"`

	InCinemas       *time.Time  `json:"inCinemas,omitempty"`
	DigitalRelease  *time.Time  `json:"digitalRelease,omitempty"`
	PhysicalRelease *time.Time  `json:"physicalRelease,omitempty"`
	Status          MovieStatus `json:"status,omitempty"`

	Collection *Collection `json:"collection,omitempty"`
	Images     []Image     `json:"images,omitempty"`
	People     []Person    `json:"people,omitempty"`

	AlternateTitles []AltTitle    `json:"alternateTitles,omitempty"`
	Translations    []Translation `json:"translations,omitempty"`

	// The full Plex Metadata Response (spec 2026-09-30).
	Tagline        string          `json:"tagline,omitempty"`
	Studios        []string        `json:"studios,omitempty"`
	Countries      []string        `json:"countries,omitempty"`
	Adult          bool            `json:"adult,omitempty"`
	Certifications []Certification `json:"certifications,omitempty"`
	OriginalGenres []string        `json:"originalGenres,omitempty"`
	Similar        []SimilarRef    `json:"similar,omitempty"`
	// Keywords are TMDB's keywords for the film ("time travel", "heist"),
	// which cluster-plex writes into Plex as the item's Labels.
	Keywords []string `json:"keywords,omitempty"`

	Provenance []Provenance `json:"provenance,omitempty"`
}

// SeriesStatus is a TV series' airing status.
type SeriesStatus string

// Series statuses.
const (
	SeriesStatusContinuing SeriesStatus = "continuing"
	SeriesStatusEnded      SeriesStatus = "ended"
	SeriesStatusUpcoming   SeriesStatus = "upcoming"
)

// SeasonOrder names one of a series' alternate episode orderings (TheTVDB
// exposes several for the same series: broadcast/"official" order, DVD
// order, absolute order, and per-region alternates).
type SeasonOrder string

// Season orders.
const (
	SeasonOrderDefault   SeasonOrder = "default"
	SeasonOrderOfficial  SeasonOrder = "official"
	SeasonOrderDVD       SeasonOrder = "dvd"
	SeasonOrderAbsolute  SeasonOrder = "absolute"
	SeasonOrderAlternate SeasonOrder = "alternate"
	SeasonOrderRegional  SeasonOrder = "regional"
)

// Season is a single season of a Series under one SeasonOrder.
type Season struct {
	Number int32       `json:"number"`
	Images []Image     `json:"images,omitempty"`
	Order  SeasonOrder `json:"order,omitempty"`
	// Title is the season's own name in the titles' language, "" when the
	// provider has none; OriginalTitle its original-language name when
	// that differs.
	Title         string `json:"title,omitempty"`
	OriginalTitle string `json:"originalTitle,omitempty"`
}

// Episode is a single episode of a Series.
type Episode struct {
	IDs ExternalIDs `json:"ids,omitempty"`

	SeasonNumber   int32  `json:"seasonNumber"`
	EpisodeNumber  int32  `json:"episodeNumber"`
	AbsoluteNumber *int32 `json:"absoluteNumber,omitempty"`

	Title    string `json:"title"`
	Overview string `json:"overview,omitempty"`

	AirDate *time.Time `json:"airDate,omitempty"`
	Runtime int32      `json:"runtime,omitempty"`

	FinaleType string  `json:"finaleType,omitempty"`
	Image      *Image  `json:"image,omitempty"`
	Ratings    Ratings `json:"ratings,omitempty"`

	// PlexID is the episode's id in Plex's own metadata service, set by
	// the gateway from a PlexProvider; "" when none answered.
	PlexID string `json:"plexID,omitempty"`
	// PlexConsulted is true when a PlexProvider answered for this
	// episode's series, so an empty PlexID means Plex has no id for it,
	// not that Plex could not be asked.
	PlexConsulted bool `json:"plexConsulted,omitempty"`
}

// Series is the normalized model for a single TV series.
type Series struct {
	IDs ExternalIDs `json:"ids"`

	Title     string `json:"title"`
	SortTitle string `json:"sortTitle,omitempty"`
	Overview  string `json:"overview,omitempty"`

	Status SeriesStatus `json:"status,omitempty"`

	Network          string `json:"network,omitempty"`
	OriginalLanguage string `json:"originalLanguage,omitempty"`
	AirTime          string `json:"airTime,omitempty"`

	Runtime int32 `json:"runtime,omitempty"`
	Year    int32 `json:"year,omitempty"`

	FirstAired *time.Time `json:"firstAired,omitempty"`
	LastAired  *time.Time `json:"lastAired,omitempty"`
	NextAired  *time.Time `json:"nextAired,omitempty"`

	Genres               []string `json:"genres,omitempty"`
	Certification        string   `json:"certification,omitempty"`
	Language             string   `json:"language,omitempty"`             // BCP-47, the language Title and Overview were fetched in
	CertificationCountry string   `json:"certificationCountry,omitempty"` // the country Certification was chosen from
	Ratings              Ratings  `json:"ratings,omitempty"`

	Images []Image  `json:"images,omitempty"`
	People []Person `json:"people,omitempty"`
	// Similar are the shows a provider recommends beside it (TMDB's, by
	// SeriesExtras), which its extended document carries.
	Similar []SimilarRef `json:"similar,omitempty"`

	AlternateTitles []AltTitle `json:"alternateTitles,omitempty"`

	Seasons      []Season    `json:"seasons,omitempty"`
	DefaultOrder SeasonOrder `json:"defaultOrder,omitempty"`
	Episodes     []Episode   `json:"episodes,omitempty"`

	// The full Plex Metadata Response (spec 2026-09-30).
	Tagline        string          `json:"tagline,omitempty"`
	Networks       []string        `json:"networks,omitempty"`
	Studios        []string        `json:"studios,omitempty"`
	Countries      []string        `json:"countries,omitempty"`
	Certifications []Certification `json:"certifications,omitempty"`
	OriginalGenres []string        `json:"originalGenres,omitempty"`
	SeasonTypes    []SeasonTypeRef `json:"seasonTypes,omitempty"`
	// SubGenres are TheTVDB's "Sub-Genre" tags (Dark Comedy, Psychological
	// Thriller, Adaptation), kept apart from Genres: the Plex provider
	// shows them as further genres, so they fill Plex's categories, while
	// classification and the original-language pairing read Genres alone.
	SubGenres []string `json:"subGenres,omitempty"`
	// Keywords are TMDB's keywords for the series, through the TMDB id
	// TheTVDB's record carries (SeriesExtrasProvider), which cluster-plex
	// writes into Plex as the show's Labels.
	Keywords []string `json:"keywords,omitempty"`

	Provenance []Provenance `json:"provenance,omitempty"`
}

// Artist is the normalized model for a musical artist or group.
type Artist struct {
	IDs ExternalIDs `json:"ids"`

	Name           string `json:"name"`
	SortName       string `json:"sortName,omitempty"`
	Disambiguation string `json:"disambiguation,omitempty"`
	Overview       string `json:"overview,omitempty"`

	Type    string `json:"type,omitempty"`
	Status  string `json:"status,omitempty"`
	Country string `json:"country,omitempty"`

	Begin *time.Time `json:"begin,omitempty"`
	End   *time.Time `json:"end,omitempty"`
	// BeginDate and EndDate are the life-span as the provider spells it,
	// "YYYY[-MM[-DD]]": a group MusicBrainz dates to its year alone formed
	// in "1991", where Begin reads January the 1st. A document cached
	// before they were kept (2026-12-07) has neither, and is read by Begin
	// and End until its refresh.
	BeginDate string `json:"beginDate,omitempty"`
	EndDate   string `json:"endDate,omitempty"`

	Genres  []string `json:"genres,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Aliases []string `json:"aliases,omitempty"`

	Links   []Link  `json:"links,omitempty"`
	Images  []Image `json:"images,omitempty"`
	Ratings Ratings `json:"ratings,omitempty"`

	// BiographySource names where Overview came from: "musicbrainz" (the
	// annotation) or "wikipedia" (through the Wikidata url-rel; 2026-11-10
	// design §5.4). Empty when Overview is.
	BiographySource string `json:"biographySource,omitempty"`

	// Members are a group's members (MusicBrainz's "member of band"
	// artist-rels), each PersonMember; Similar the artists MusicBrainz
	// relates to this one. Both reach the Artist's extended document
	// (pkg/metadata/extended.FromArtist) and no CRD; a provider that
	// carries neither leaves them empty (2026-11-10 design §5.4).
	Members []Person     `json:"members,omitempty"`
	Similar []SimilarRef `json:"similar,omitempty"`

	Provenance []Provenance `json:"provenance,omitempty"`
}

// Track is a single recording on a Medium.
type Track struct {
	IDs ExternalIDs `json:"ids,omitempty"`

	Title        string        `json:"title"`
	Position     int32         `json:"position"`
	MediumNumber int32         `json:"mediumNumber"`
	Duration     time.Duration `json:"duration,omitempty"`
	ArtistCredit string        `json:"artistCredit,omitempty"`
}

// Medium is a single disc/side within an AlbumRelease.
type Medium struct {
	Position   int32   `json:"position"`
	Format     string  `json:"format,omitempty"`
	Name       string  `json:"name,omitempty"`
	TrackCount int32   `json:"trackCount,omitempty"`
	Tracks     []Track `json:"tracks,omitempty"`
}

// AlbumRelease is one physical/digital release of an Album (MusicBrainz
// release-group -> release).
type AlbumRelease struct {
	IDs ExternalIDs `json:"ids"`

	Title          string `json:"title"`
	Disambiguation string `json:"disambiguation,omitempty"`
	Status         string `json:"status,omitempty"`

	Date *time.Time `json:"date,omitempty"`

	Country []string `json:"country,omitempty"`
	Labels  []string `json:"labels,omitempty"`

	CatalogNo string `json:"catalogNo,omitempty"`

	Media      []Medium `json:"media,omitempty"`
	TrackCount int32    `json:"trackCount,omitempty"`
}

// Album is the normalized model for a MusicBrainz release group.
type Album struct {
	IDs       ExternalIDs `json:"ids"`
	ArtistIDs []string    `json:"artistIds,omitempty"`

	Title          string `json:"title"`
	Disambiguation string `json:"disambiguation,omitempty"`
	Overview       string `json:"overview,omitempty"`

	PrimaryType    string   `json:"primaryType,omitempty"`
	SecondaryTypes []string `json:"secondaryTypes,omitempty"`

	// ArtistCredit is the release group's artist credit as MusicBrainz
	// phrases it ("Simon & Garfunkel", "Various Artists"), which album.nfo
	// and the Plex album carry when it differs from the Artist's name.
	ArtistCredit string `json:"artistCredit,omitempty"`

	ReleaseDate *time.Time `json:"releaseDate,omitempty"`

	Genres  []string `json:"genres,omitempty"`
	Images  []Image  `json:"images,omitempty"`
	Ratings Ratings  `json:"ratings,omitempty"`
	Links   []Link   `json:"links,omitempty"`

	Releases []AlbumRelease `json:"releases,omitempty"`

	Provenance []Provenance `json:"provenance,omitempty"`
}

// Author is the normalized model for a book's author.
type Author struct {
	IDs ExternalIDs `json:"ids"`

	Name           string `json:"name"`
	SortName       string `json:"sortName,omitempty"`
	Disambiguation string `json:"disambiguation,omitempty"`
	Overview       string `json:"overview,omitempty"`

	Born *time.Time `json:"born,omitempty"`
	Died *time.Time `json:"died,omitempty"`

	Links  []Link  `json:"links,omitempty"`
	Images []Image `json:"images,omitempty"`

	Genres  []string `json:"genres,omitempty"`
	Ratings Ratings  `json:"ratings,omitempty"`

	// Similar are the authors Audible lists as similar (Audnexus), each by
	// its ASIN; the author's extended document carries them.
	Similar []SimilarRef `json:"similar,omitempty"`

	Provenance []Provenance `json:"provenance,omitempty"`
}

// Edition is a single published edition of a Book (a specific ISBN).
type Edition struct {
	IDs ExternalIDs `json:"ids"`

	Title     string `json:"title"`
	Subtitle  string `json:"subtitle,omitempty"`
	Language  string `json:"language,omitempty"`
	Publisher string `json:"publisher,omitempty"`

	Format    string `json:"format,omitempty"`
	PageCount int32  `json:"pageCount,omitempty"`

	ReleaseDate *time.Time `json:"releaseDate,omitempty"`

	Images  []Image `json:"images,omitempty"`
	Ratings Ratings `json:"ratings,omitempty"`
}

// Book is the normalized model for a work (the Open Library "work", which
// may span several Editions).
type Book struct {
	IDs       ExternalIDs `json:"ids"`
	AuthorIDs []string    `json:"authorIds,omitempty"`

	Title     string `json:"title"`
	SortTitle string `json:"sortTitle,omitempty"`
	Overview  string `json:"overview,omitempty"`

	FirstPublished *time.Time `json:"firstPublished,omitempty"`

	Genres   []string `json:"genres,omitempty"`
	Subjects []string `json:"subjects,omitempty"`

	Series []SeriesLink `json:"series,omitempty"`

	Ratings Ratings `json:"ratings,omitempty"`
	Links   []Link  `json:"links,omitempty"`

	Editions []Edition `json:"editions,omitempty"`

	Images []Image `json:"images,omitempty"`

	// Languages are the BCP-47 languages the work has editions in, when a
	// listing knows them without carrying the editions themselves (Open
	// Library's author works listing). A metadata profile's
	// allowedLanguages reads them when Editions is empty.
	Languages []string `json:"languages,omitempty"`

	Provenance []Provenance `json:"provenance,omitempty"`
}

// Chapter is a single chapter's position within an Audiobook's runtime.
type Chapter struct {
	Title         string `json:"title"`
	StartOffsetMs int64  `json:"startOffsetMs"`
	LengthMs      int64  `json:"lengthMs"`
}

// Audiobook is the normalized model for a single audiobook edition (keyed
// by ASIN, region-scoped -- the same title can have a different ASIN per
// Audible marketplace).
type Audiobook struct {
	IDs    ExternalIDs `json:"ids"`
	Region string      `json:"region,omitempty"`

	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`

	Authors   []NamedRef `json:"authors,omitempty"`
	Narrators []string   `json:"narrators,omitempty"`

	Publisher   string     `json:"publisher,omitempty"`
	ReleaseDate *time.Time `json:"releaseDate,omitempty"`

	Runtime time.Duration `json:"runtime,omitempty"`

	Summary     string `json:"summary,omitempty"`
	Description string `json:"description,omitempty"`

	Language string `json:"language,omitempty"`
	Format   string `json:"format,omitempty"`
	// Abridged is true for an abridged recording (Audnexus's formatType
	// "abridged"; 2026-11-10 design §4.6).
	Abridged bool `json:"abridged,omitempty"`

	Genres []string `json:"genres,omitempty"`
	Tags   []string `json:"tags,omitempty"`

	Series []SeriesLink `json:"series,omitempty"`

	Rating *Rating `json:"rating,omitempty"`
	Image  *Image  `json:"image,omitempty"`

	IsAdult bool `json:"isAdult,omitempty"`

	Chapters []Chapter `json:"chapters,omitempty"`

	Provenance []Provenance `json:"provenance,omitempty"`
}

// ComicIssue is a single issue within a ComicVolume.
type ComicIssue struct {
	IDs ExternalIDs `json:"ids"`

	Number string `json:"number,omitempty"`
	Title  string `json:"title,omitempty"`

	CoverDate *time.Time `json:"coverDate,omitempty"`
	StoreDate *time.Time `json:"storeDate,omitempty"`

	Image *Image `json:"image,omitempty"`

	// Description is the issue's own synopsis (ComicVine's description,
	// Metron's desc); Credits the people credited on it (ComicVine's
	// person_credits, Metron's credits). Both reach Issue status through
	// the Comic's fan-out (2026-11-10 design §5.4).
	Description string   `json:"description,omitempty"`
	Credits     []Credit `json:"credits,omitempty"`

	// Volume is the volume a chapter is collected in, when the issue is a
	// chapter of a source that collects them (a MangaDex manga numbered by
	// chapter, design D10): the volume's number, or "none" for a chapter
	// not yet collected. Empty for an issue that is itself the unit
	// (ComicVine, Metron, a manga numbered by volume). It reaches Issue
	// status through the Comic's fan-out (IssueStatus.Volume, written under
	// catalog-fanout on every apply, 1deae283).
	Volume string `json:"volume,omitempty"`
}

// Credit is one person credited on a comic issue.
type Credit struct {
	Name string `json:"name"`
	Role string `json:"role,omitempty"`
}

// ComicVolume is the normalized model for a comic series (ComicVine
// "volume").
type ComicVolume struct {
	IDs ExternalIDs `json:"ids"`

	Kind string `json:"kind,omitempty"`

	Title       string `json:"title"`
	SortTitle   string `json:"sortTitle,omitempty"`
	Description string `json:"description,omitempty"`

	AltTitles []AltTitle `json:"altTitles,omitempty"`

	Publisher string `json:"publisher,omitempty"`

	StartYear *int32 `json:"startYear,omitempty"`
	EndYear   *int32 `json:"endYear,omitempty"`

	IssueCount int32 `json:"issueCount,omitempty"`

	Status    string `json:"status,omitempty"`
	AgeRating string `json:"ageRating,omitempty"`

	OriginalLanguage string `json:"originalLanguage,omitempty"`

	Genres []string `json:"genres,omitempty"`
	Tags   []string `json:"tags,omitempty"`

	Images  []Image `json:"images,omitempty"`
	Ratings Ratings `json:"ratings,omitempty"`

	// Links are the volume's external pages: Metron's series page by its
	// slug ("metron"), which no id carries (2026-11-10 design §9.4).
	Links []Link `json:"links,omitempty"`

	Issues []ComicIssue `json:"issues,omitempty"`

	Provenance []Provenance `json:"provenance,omitempty"`
}
