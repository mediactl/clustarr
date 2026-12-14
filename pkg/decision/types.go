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

package decision

import (
	"time"

	common "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/release"
)

// Current is the quality-model state of the file already imported for a
// Target, when one exists. SourceTitle mirrors the real
// catalogv1alpha1.MediaFileSpec.ImportedFrom.ReleaseTitle field verbatim;
// SourceHash has no MediaFile-side source (a torrent's info hash lives on
// the Download that produced the file, not on MediaFile itself) and is the
// caller's responsibility to resolve from that Download when one still
// exists -- see Disagreement 3.
//
// Transcoded is true when the file is transcoded
// (catalogv1alpha1.(*MediaFile).Transcoded, the one place the rule lives): a
// transcoded file is final, so Evaluate rejects every candidate against it
// (ReasonTranscodedFinal), a user-invoked search's included; only a person's
// own pick of a release (Search spec.grab) may still take one.
type Current struct {
	Quality     common.Quality
	Revision    common.Revision
	FormatScore int
	Formats     []string
	SourceHash  string
	SourceTitle string
	Transcoded  bool
	// AudioLanguages are the file's probed audio languages, canonical
	// BCP-47 (rollup.ProbedAudioLanguages); nil when unknown. A file that
	// lacks the profile's language (LacksLanguage) is replaced by any
	// accepted release, whatever its quality.
	AudioLanguages []string
	// VideoCodec is the file's probed video codec (h264, hevc, av1, ...)
	// and HDR its probed HDR format; both "" when unprobed. They keep a
	// transcode baseline (baselineRejections): an HDR file is never
	// replaced by a release that names no HDR, nor an HEVC or AV1 file by
	// an AVC release of no greater resolution.
	VideoCodec string
	HDR        common.HdrFormat
	// BytesPerSecond is the bitrate the profile's bitrateLimits judge the
	// file by (MediaFile.BytesPerSecond: its source's when recorded); zero
	// when unknown. A file outside the range is replaced by a release
	// inside it of its tier or better, whatever the transcoded, baseline
	// and upgrade rules say.
	BytesPerSecond int64
	// Undecodable is a file whose video is a codec no GPU here decodes --
	// H.264 10-bit, MPEG-4 Part 2 (XviD, DivX); rollup's UndecodableVideo,
	// owner 2026-11-03: it does not meet the cutoff, and a release of any
	// quality the profile takes replaces it, whatever the transcoded,
	// baseline and upgrade rules say, as for a file off the bitrate range.
	// The release itself is neither: the h264-10bit and mpeg4-part2
	// formats refuse them.
	Undecodable bool
	// WrongAspect is an episode's file that is not the shape its series is
	// kept in (Series.WantedAspect; the Episode's cutoffReason
	// WrongAspectRatio, owner 2026-11-17): it does not meet the cutoff, and
	// a release of any quality the profile takes replaces it, whatever the
	// transcoded, baseline and upgrade rules say. A release's own shape is
	// known only once its file is probed, so import holds the file that
	// arrives to it (importplan's aspect rules), and the grab plan stops
	// trying after a few releases that were not it.
	WrongAspect bool
	// Truncated is a file whose download was cut short: it ends before its
	// own chapters do and runs under its item's listed runtime
	// (MediaFile.CutShort, owner 2026-11-25). It does not meet the cutoff,
	// and a release of any quality the profile takes replaces it, whatever
	// the transcoded, baseline and upgrade rules say. A release that is cut
	// short itself is refused when its file is read at import.
	Truncated bool
}

// Queued is a release already downloading for a Target: the
// quality.Candidate queueRejection judges an upgrade against (Disagreement
// 4: spec §7 names Target.Queue []Queued without ever defining Queued), and
// whether the grab is a pack.
type Queued struct {
	quality.Candidate
	// Pack is a grab covering several episodes or issues -- a season pack,
	// an anime batch. It holds every item it covers until it has imported
	// or failed (ReasonPackDownloading), upgrade or not.
	Pack bool
	// Languages are the grab's release languages (DownloadRelease.Languages),
	// which say whether it carries every language the profile's audio
	// policy wants (AudioOutranks).
	Languages []string
}

// Target is everything about one catalog item Evaluate needs that isn't
// carried on a candidate release itself. Blocklist matches on infohash
// (torrent) or title (usenet) -- docs/research/naming.md §A7.
type Target struct {
	Kind            common.MediaKind
	Key             string
	Monitored       bool
	Available       bool
	RuntimeMinutes  int
	EpisodeRuntimes []int
	// OriginalLanguageTag is the item's original language as a BCP-47 tag,
	// verbatim from Movie.status.metadata.originalLanguage or its Series
	// twin -- "en", "ja", "pt-BR". NOT a display name: the conversion into
	// the English-display-name vocabulary release.ParsedRelease.Languages
	// and the TRaSH catalogue speak happens inside Evaluate, exactly once,
	// in originalLanguageName (language.go). A caller that copies the CRD
	// field straight across is correct; that is the only thing a caller
	// should do. Empty, or a tag the table does not carry, means "unknown"
	// and constrains nothing.
	OriginalLanguageTag string
	Current             *Current
	Queue               []Queued
	// Blocklist is a lookup over the index answer's block state (ADR-0019
	// §6.14): the release index marks each release of a search or query
	// answer blocked for the item's scope or globally, and each firehose
	// release with every scope that blocks it; the caller builds this
	// predicate from those marks. pkg/decision decides nothing about a
	// block, it only rejects what the lookup reports (ReasonBlocklisted).
	Blocklist func(infohash, title string) bool
	// Identity is WHICH item this is: what a candidate release has to be for
	// before anything else about it matters (identity.go). The zero value
	// identifies nothing, and every release evaluated against it is rejected
	// as ReasonUnknownItem -- deliberately, so a construction site that
	// forgets to fill it fails loudly (nothing is approved) instead of
	// approving whatever an indexer happened to return.
	Identity Identity
	// Donor makes this a search for an audio donor (anime dual-audio spec
	// §6.1) rather than the item's video: nil for a video search. Queue then
	// holds only the item's donor Downloads.
	Donor *Donor
	// Anime is the series' type being anime (Wave S): Rank's
	// CompareEpisodeCount then prefers more episodes on a tie, any other
	// series fewer.
	Anime bool
	// RuntimeByEpisode maps a season search's episode numbers to their
	// runtimes in minutes (Wave S): the size check sums the runtimes of the
	// episodes a release covers (Identity.SeasonSearch), so a single episode
	// is not measured against a whole season. Nil for every other search.
	RuntimeByEpisode map[int]int
}

// Donor is what an audio donor must carry. A donor is judged on its
// languages, not its quality: the ladder, the cutoff, the upgrade
// comparison and the transcoded check are skipped, the size table and the
// identity check are not.
type Donor struct {
	// Languages are the file's missing languages, BCP-47; Anchor the one
	// the graft aligns on (the original).
	Languages []string
	Anchor    string
	// Rejected are donor releases a graft of this item already failed with
	// (the item's status.audio.rejectedReleases): never taken again.
	Rejected []string
	// Source and Edition are the video's (the current file's quality
	// source and edition): a donor of the same lineage ranks first.
	Source  common.Source
	Edition string
}

// Identity is what the identity check (identity.go, identity_nonvideo.go)
// compares a candidate release against. Every field comes from the catalog
// item's own spec and status; nothing here is derived from a release.
type Identity struct {
	// Titles is every title the item is known by, primary first: for a movie
	// status.metadata.title, originalTitle and alternateTitles; for an
	// episode or a pack, the owning SERIES' title and alternate titles (an
	// Episode has no title a release would carry); for an album its title;
	// for a book or audiobook its title, and its "Title: Subtitle" form when
	// it has a subtitle; for an issue the owning COMIC's (volume's) title --
	// an issue's own title is not what a release names. Empty until
	// metadata lands.
	Titles []string
	// Year is the one year the item is known by, 0 when unknown: a movie's
	// status.metadata.year, a series' first-aired year, an album's release
	// year (status.metadata.releaseDate), an issue's cover-date year
	// (status.date). For a movie, an album and an issue it bounds the
	// release's parsed year (movieYearRejection, albumYearTolerance,
	// issueYearTolerance); for a series it is used only to recognise the
	// "Doctor Who 2005" disambiguated-title form. A book or audiobook
	// ignores it, editions spanning decades (Readarr matches no year
	// either), but for a name that gives no author and a short title: that
	// one is the item's only with this year in it (bookNamed).
	Year int
	// SecondaryYear is a movie's second provider-sourced year,
	// status.metadata.secondaryYear: the year a festival premiere and a
	// general release, or two regions, disagree on. 0 means there is none. A
	// release named by it is the same film however far it sits from Year
	// (movieYearRejection). Unused for every other kind.
	SecondaryYear int
	// EditionYears is an album's per-edition release years: the UTC year of
	// each MusicBrainz release in the album's release group that the album
	// accepts (every release when anyReleaseOk, else only the pinned one),
	// 0 or absent where MusicBrainz has no date. A release named within
	// albumEditionYearTolerance of one of them is that edition -- a
	// remaster dated decades after the original -- however far it sits
	// from Year (albumYearRejection). Unused for every other kind.
	EditionYears []int
	// IDs are the item's external ids, keyed by commonv1.IDKeyTMDB /
	// IDKeyIMDB / IDKeyTVDB exactly as ReleaseInfo.IDs is: tmdb (spec) and
	// imdb (status.metadata.externalIDs) for a movie; the SERIES' tvdb id for
	// an episode or a pack. A key the item does not have is simply absent.
	IDs map[string]string
	// Season and Episodes are the in-season numbering the target covers: one
	// episode for a single-episode search, every episode of a pack for an RSS
	// pack target. Season is meaningful only when Episodes is non-empty
	// (season 0 is a real season -- specials).
	Season   int
	Episodes []int
	// Absolute is the anime absolute numbering of the same episodes, empty
	// when the catalog has none.
	Absolute []int
	// AirDate is a single episode's air date, the only numbering a daily
	// series' releases carry. Nil for a pack or when not yet known.
	AirDate *time.Time
	// SceneMappings is the SERIES' scene-numbering table (TheXEM's, for an
	// anime series whose scene seasons or absolute numbers differ from
	// TVDB's). The numbering half reads a release's numbers through it first
	// and literally only where it has no row, so a scene-numbered release is
	// compared as the TVDB episode it names (releaseCoverage). Nil means no
	// mapping: every number is read literally.
	//
	// It must be the whole series' table, not only the target's rows. A
	// release numbered by a scene number that maps to a DIFFERENT episode is
	// that other episode, and only its row says so: with the row missing,
	// the number would fall back to its literal reading and could match the
	// target by coincidence.
	SceneMappings []SceneMapping
	// SceneSeasonNames are the titles scene releases use for single seasons
	// of the series (TheXEM's names table): a release under one numbers its
	// seasons from the season it names (sceneIndex.sceneSeason). Nil reads
	// every season number as written. A name with Season 0 is one the scene
	// uses for every season: one of the series' own titles, and no season's.
	SceneSeasonNames []SceneSeasonName
	// Numbering is the SERIES' own numbering of its episodes: every episode
	// of its regular seasons, each with its absolute number where the
	// catalog has one. Set for an anime series only; nil reads every season
	// 1 number as written.
	//
	// It is what tells a release that counts through the series under
	// season 1 ("One.Piece.S01E1157", a streaming service's one season for
	// the whole run) from a release of season 1: a season 1 number no
	// episode of season 1 has is the absolute number, when one episode
	// holds it (sceneIndex.countedThrough). Like SceneMappings it is the
	// whole series' and not only the target's, so a number that is another
	// episode's is read as that episode.
	Numbering []EpisodeNumbering
	// IDQueryIndexers names (by ReleaseInfo.IndexerRef) the indexers whose
	// query for THIS search was keyed by one of the item's ids
	// (schema.SearchQueryModeID), i.e. the indexer matched the id server-side.
	// A release from one of them that carries no ids of its own is treated as
	// id-identified -- see identityRejection for why, and for the one check
	// such a release still has to pass. Nil for an RSS decision: a firehose
	// release was not found by any query at all.
	//
	// It is per indexer, not one flag for the Target, because a federated
	// search mixes modes: each indexer falls back to a text query
	// independently (SearchOutcome.QueryMode), so one search's releases can be
	// part id-found and part text-found.
	IDQueryIndexers map[string]bool
	// SingleEpisodeSearch is true when the candidates answer a search for
	// exactly one episode -- the search worker's episode search, automatic or
	// interactive. A full-season pack of the right season is then rejected
	// as ReasonFullSeason (ruling R-3, Sonarr's
	// SingleEpisodeSearchMatchSpecification), because a whole season is not
	// what was asked for. False for everything else: an RSS decision was not
	// asked for anything, and keeps accepting a pack that covers the
	// episodes it was matched to, as Sonarr's RSS path does.
	//
	// It is a property of the search, like IDQueryIndexers, so the caller
	// that runs the search sets it; EpisodeIdentity cannot infer it from
	// "one episode", because an RSS pack target can resolve to one episode
	// too.
	SingleEpisodeSearch bool
	// SeasonSearch is true when the candidates answer a search for a whole
	// season (Wave S): the numbering half then accepts a release covering
	// at least one of Episodes (or Absolute) -- a single, a multi-episode
	// release, a full-season pack or a multi-season pack naming the season
	// -- instead of every one of them. Set by the season search's caller
	// only, like SingleEpisodeSearch; the two are never both true.
	SeasonSearch bool
	// OnlySeason is true when Season is the series' one regular season
	// (specials aside), set by the season search's caller as SeasonSearch
	// is. A release that names the series and nothing else is then read as
	// the pack of that season (release.SeriesBatchTitle): with more seasons
	// than one, such a title cannot say which it holds.
	OnlySeason bool
	// Namesakes are the item's titles another library item of its kind (in
	// its namespace) also carries, keyed by the same clean form (Wave S). A
	// release matched to the item only through one of them, naming no year,
	// cannot say which item it is: UnknownItem. Ids and an id query still
	// identify it.
	Namesakes []string

	// Creators names who made a non-video item, primary first: an album's
	// artist (the owning Artist's name and aliases), a book's or
	// audiobook's authors. A release must name one of them
	// (identity_nonvideo.go). Unused for video and for an issue.
	Creators []string
	// Narrators names who reads an audiobook (status.metadata.narrators).
	// A narrator is not a creator and identifies no book: the name is only
	// what may stand after a title the release already carries ("Author -
	// Title - Narrator", bookNamed), where any other name is taken for the
	// title going on.
	Narrators []string
	// Issue is an issue target's number exactly as Issue.spec.number carries
	// it ("12", "12.5", "Annual 1"); for a manga Comic, the chapter number.
	// Compared numerically where both sides are numbers ("050" is 50), and
	// as text otherwise. Unused for every other kind.
	Issue string
}

// Options carries the parts of a decision that come from something other
// than the release or the quality profile: whether this is a user-invoked
// (interactive) search, which protocols are currently enabled, indexer
// priority, and the protocol Evaluate/Rank should prefer when the profile
// itself doesn't say (Profile.PreferredProtocol is the fallback -- see
// buildRankKey).
type Options struct {
	UserInvoked       bool
	ProtocolsEnabled  map[string]bool // missing key = disabled (fail closed); the caller populates "torrent", "usenet" and "direct" (ADR-0031: direct has no delay-profile switch)
	IndexerPriority   map[string]int  // missing key defaults to 25, docs/research/indexers.md's documented default
	PreferredProtocol string
}

// RankKey is the part of a Decision's rank Evaluate can compute (it alone
// has Profile and Target); Rank combines it with the parts that only need
// Options and the Decision's own Release/Parsed at sort time. Populated for
// every decision whose title parsed, approved or rejected (Wave S), so the
// rejected band sorts by the same comparator.
type RankKey struct {
	QualityIndex           int
	Tiers                  int  // the profile's tier count; QualityIndex is Tiers for a quality it does not hold
	PreferRevision         bool // false when Profile.ProperPolicy == "doNotPrefer"
	Revision               common.Revision
	FormatScore            int
	PreferredProtocolMatch bool
	EpisodeCount           int   // 1 for a single release; len(Parsed.Episodes) for a partial multi-episode release; a season-pack sentinel for FullSeason
	PreferLargestSize      bool  // true when the quality's preferred size is TRaSH's "biggest" sentinel (Step 13)
	SizeDeltaBucket        int64 // |release.SizeBytes - preferredBytes|, rounded to 200 MiB; meaningful only when !PreferLargestSize
	SizeBytes              int64 // meaningful only when PreferLargestSize or PreferSmallestSize
	PreferSmallestSize     bool  // the profile ranks the smallest first, after the format score (QualityProfileSpec.PreferSmallest)
	// LanguagesComplete is whether the release carries every audio
	// language the profile wants (always true without an audio policy): at
	// a tie in tier and format score, a complete release beats one a graft
	// would complete (anime dual-audio spec §5.2). False for a release of
	// a last-resort tier (quality.Profile.LastResort), whose audio earns it
	// nothing.
	LanguagesComplete bool
	// CompleteFirst ranks LanguagesComplete ahead of every other key
	// (QualityProfileSpec.Audio.CompleteFirst).
	CompleteFirst bool
	// Donor ranks an audio donor: by DonorLineage (higher first), then by
	// SizeBytes (smaller first), instead of by quality and format score.
	Donor        bool
	DonorLineage int
	// Anime is Target.Anime: CompareEpisodeCount prefers more episodes for
	// an anime series and fewer for any other.
	Anime bool
}

// Decision is one release's verdict against one Target. Its shape matches
// spec §7's literal Decision struct field-for-field.
type Decision struct {
	Release             common.ReleaseInfo
	Parsed              *release.ParsedRelease // nil only when Release.Title failed to parse (ReasonUnableToParse)
	Approved            bool                   // len(Rejections) == 0
	TemporarilyRejected bool                   // len(Rejections) > 0 && every Rejection is common.RejectionTemporary
	Rejections          []common.Rejection
	Score               int
	Matched             []string
	Rank                RankKey
	// Coverage is what the release covers in the series' stored numbering,
	// read through its scene table (CoverageOf): set for an Episode or
	// Series target whose title parsed, nil otherwise.
	Coverage *Coverage
}

// SeasonEpisode is one episode by season and number.
type SeasonEpisode struct{ Season, Episode int }

// Coverage is what a release covers in the series' stored (TVDB)
// numbering, after its scene mapping (Wave S): the seasons it is a whole
// pack of (read literally, no scene row naming them), the season and
// episode pairs it names, and the absolute numbers it names. Each list is
// sorted.
type Coverage struct {
	FullSeasons []int
	Episodes    []SeasonEpisode
	Absolute    []int
	// Unplaced is set when the release carries bare numbers its title
	// places nowhere in the series: a title that is neither the series'
	// own nor one of its seasons' scene names (sceneIndex.places). They
	// are in none of the lists.
	Unplaced bool
}

// Reason is a typed, non-string rejection reason: a stable Code ported from
// Radarr/Sonarr's verified DownloadRejectionReason enum
// (docs/research/naming.md §A6) plus the RejectionType every use of it
// carries, so a call site cannot forget to mark whether Search.spec.override
// is required. See reasons.go for the full list; every one of this
// package's Reason values is common.RejectionPermanent (Disagreement 6).
type Reason struct {
	Code string
	Type common.RejectionType
}
