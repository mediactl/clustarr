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

package rss

import (
	"maps"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/newznab"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
	"github.com/mediactl/clustarr/pkg/release"
	"github.com/mediactl/clustarr/pkg/torznab"
)

// ProjectRelease turns one wire release into the firehose payload.
//
// indexerName is the Indexer object's metadata.name (NOT a display name):
// the matcher looks up indexer priority by Info.IndexerRef, and the envelope
// key's second segment must match it. Info.IndexerName is set to the same
// value because the CRD carries no display-name field; if one is ever wanted
// the CALLER overwrites Info.IndexerName after projection, and never
// Info.IndexerRef.
//
// pkg/release fills six fields plus ids through ApplyTo; every other field on
// ReleaseInfo is indexer-sourced and hand-filled here. FormatScore and
// MatchedFormats are deliberately NOT set: pkg/decision.Evaluate writes both
// on the consumer side before scoring, and a value invented here would be
// overwritten or, worse, believed.
//
// FetchedAt is left zero. The publisher stamps it, so exactly one place owns
// it -- and schema.Release.FetchedAt has no omitempty, so a value forgotten
// here would ship as "0001-01-01T00:00:00Z" rather than simply be absent.
func ProjectRelease(r torznab.Release, indexerName, protocol string) schema.Release {
	if protocol == string(commonv1.ProtocolUsenet) {
		// A usenet release is its NZB. An indexer that mirrors torrents to
		// Usenet sends the torrent's magnet, info hash and swarm on the
		// same item, and a release carrying a magnet is fetched by it
		// whatever its protocol (grabsource.ResolveSource).
		r.MagnetURL, r.InfoHash, r.Seeders, r.Leechers = "", "", nil, nil
	}
	info := commonv1.ReleaseInfo{
		GUID:        r.GUID,
		IndexerRef:  indexerName,
		IndexerName: indexerName,
		Title:       r.Title,
		Protocol:    commonv1.Protocol(protocol),
		SizeBytes:   r.Size,
		DownloadURL: downloadURL(r, protocol),
		MagnetURL:   r.MagnetURL,
		InfoHash:    r.InfoHash,
		InfoURL:     r.CommentURL,
		Seeders:     r.Seeders,
		Leechers:    r.Leechers,
		Categories:  categoryIDs(r.Categories),
		// Cloned, not aliased: ApplyTo WRITES the parsed ids into this map,
		// and the caller is the poll loop, which holds every fetched row
		// alive for the index write that follows the projection.
		IDs:              maps.Clone(r.IDs),
		IndexerFlags:     indexerFlags(r),
		IndexerLanguages: indexerLanguages(r.Attrs),
	}

	// PublishedAt is a *metav1.Time on purpose: nil means the indexer
	// reported no date, which is genuinely different from a date. Ranking
	// uses publish age as the usenet tiebreaker, so backfilling now() makes
	// a dateless release sort as brand new and backfilling the zero time
	// makes it sort as ancient. Both are lies. Pass absence through.
	//
	// Both candidates are indexer-reported, so preferring one over the other
	// is a choice between two truths, not a backfill: Newznab-native feeds
	// carry <newznab:attr name="usenetdate"> and often a later <pubDate> for
	// when the row was indexed.
	switch {
	case !r.PubDate.IsZero():
		info.PublishedAt = new(metav1.NewTime(r.PubDate))
	case r.UsenetDate != nil && !r.UsenetDate.IsZero():
		info.PublishedAt = new(metav1.NewTime(*r.UsenetDate))
	}

	// Classify once and pin it. Parse would classify internally, but it does
	// so on the id-stripped title and does not return the kind it chose, so
	// calling ClassifyKind separately afterwards can disagree with the parse
	// that actually ran. rel.Kind is the matcher's first dispatch and a wrong
	// kind matches nothing, silently -- so the classification that steers the
	// parse and the one on the wire are the same value by construction.
	//
	// Pinning the kind is never WORSE than letting Parse classify, and is
	// sometimes better. Measured, not assumed:
	//
	//	"[tmdbid-603] Show - 12 [1080p].mkv"  pinned: parses as an episode
	//	                                      auto:   fails outright
	//	"Some Show S01E01 {tvdbid-121361}"    pinned and auto: identical
	//
	// because Parse strips ids and then classifies, and this pins the kind
	// its own ClassifyKind would have chosen on the raw title.
	//
	// KNOWN LIMITATION, and it lives in pkg/release, not here. A
	// brace-delimited id is mishandled twice over: ClassifyKind's audiobook
	// marker is `\{[^}]+\}`, so "{tvdbid-121361}" reads as a narrator token
	// and the title classifies as an audiobook; and extractIDs does not
	// recognise the brace form, so even when it strips the value it leaves
	// "{imdbid-}" behind and the audiobook classification sticks. Parse then
	// refuses the title against the book patterns and the release ships with
	// no parsed fields at all -- failing closed rather than shipping a
	// confident wrong kind.
	//
	// A Kind field on release.ParsedRelease -- the carry-forward the brief
	// names -- would NOT fix this: both classifications already agree, and
	// they agree on the wrong answer. The fix is in ClassifyKind's marker and
	// extractIDs' id patterns. Neither is a Phase D1 path.
	//
	// A title the classifier cannot place falls to its movie default, so a
	// comic ("Batman 050 (2018)") or a scene-named album with no bracketed
	// codec parsed as a film and shipped with none of the names the matcher
	// finds a non-video item by. The indexer's Newznab category says what it
	// is where the title does not: kindFromCategories refines a VIDEO
	// guess, and only when every category the release carries names one
	// and the same non-video kind (each *arr owns its categories the same
	// way -- Lidarr audio, Readarr books, Mylar comics). The refined kind
	// is pinned exactly as the classifier's would be, so the Kind on the
	// wire is still the one that steered the parse.
	kind := release.ClassifyKind(r.Title)
	if kind == commonv1.MediaKindMovie || kind == commonv1.MediaKindEpisode {
		if k, ok := kindFromCategories(r.Categories); ok {
			kind = k
		}
	}
	parsed, err := release.Parse(r.Title, release.Options{Kind: kind})
	if err != nil {
		// An unparsable title is still a real release: it can match on
		// tmdb/tvdb ids, and dropping it here would hide it from the matcher
		// entirely. Publish the wire half with no parsed fields. A book's
		// and an audiobook's keeps its kind: the matcher reads such a name
		// against the library's own titles (rssmatcher's matchBookNamed),
		// and without a kind it is nothing it looks for.
		rel := schema.Release{Info: info}
		if kind == commonv1.MediaKindBook || kind == commonv1.MediaKindAudiobook {
			rel.Kind = kind
		}
		return rel
	}
	parsed.ApplyTo(&info)

	artist, album, author, issue := nonVideoNames(r, parsed)
	return schema.Release{
		Info: info,
		// The RAW parser title. rssmatcher.TitleYearKey applies CleanTitle
		// itself; pre-cleaning here is only harmless because CleanTitle is
		// idempotent, and relying on that is how the next change breaks it.
		ParsedTitle: parsed.Title,
		Year:        int32(parsed.Year),
		Seasons:     widen(parsed.Seasons),
		Episodes:    widen(parsed.Episodes),
		Absolute:    widen(parsed.Absolute),
		AirDate:     parsed.AirDate,
		FullSeason:  parsed.FullSeason,
		MultiSeason: parsed.MultiSeason,
		Special:     parsed.Special,
		Kind:        kind,
		Hints:       hints(parsed.Hints),
		Artist:      artist,
		Album:       album,
		Author:      author,
		Issue:       issue,
	}
}

// downloadURL is where r's payload for protocol is fetched: its enclosure
// of that protocol's media type, and with no typed enclosure its <link>
// (torznab.Release.PayloadLink). A release with enclosures of another type
// only is dropped before it is projected (NoPayload); projected anyway, it
// keeps its <link>, as before.
func downloadURL(r torznab.Release, protocol string) string {
	if u, ok := r.PayloadLink(payloadType(protocol)); ok {
		return u
	}
	return r.Link
}

// nonVideoNames is the artist, album, author and issue number a release
// names: the indexer's own Newznab attr where it sent one -- structured data
// the indexer holds, not a guess at a title's shape (docs/research/
// indexers.md §4.3; pkg/torznab keeps each attr's first value) -- else what
// the parser read off the title for the kind it was parsed as. A name is
// only ever filled for its own kind: an artist attr on a release parsed as
// a film is the indexer's noise, not something to match an album by.
// Torznab defines no issue attr, so the issue is the title's alone.
func nonVideoNames(r torznab.Release, p *release.ParsedRelease) (artist, album, author, issue string) {
	pick := func(attr, parsed string) string {
		if a := strings.TrimSpace(attr); a != "" {
			return a
		}
		return parsed
	}
	switch {
	case p.Music != nil:
		artist, album = pick(r.Artist, p.Music.Artist), pick(r.Album, p.Music.Album)
	case p.Book != nil:
		author = pick(r.Author, p.Book.Author)
	case p.Comic != nil:
		issue = p.Comic.Issue
	}
	return artist, album, author, issue
}

// kindFromCategories is the one non-video kind every standard Newznab
// category of a release agrees on, and false when they name none, name a
// video or other family, or disagree.
//
// A family root (3000 Audio, 7000 Books) is compatible with any kind of its
// family and names its default alone -- an album, a book -- because Prowlarr
// emits the root beside the subcategory. Audio/Audiobook (3030) is an
// audiobook and Books/Comics (7030) a comic, as newznab.CategoryMapper has
// them; Audio/Video (3020) is a music video, which Clustarr has no kind for,
// so it refuses. An indexer's own custom categories (100000 and up) say
// nothing about the standard tree and are skipped.
func kindFromCategories(cats []newznab.CategoryID) (commonv1.MediaKind, bool) {
	var kind, family commonv1.MediaKind // family: the root's default kind
	for _, c := range cats {
		if c >= newznab.CustomCategoryOffset {
			continue
		}
		var k, root commonv1.MediaKind
		switch c.Parent() {
		case newznab.CatAudio:
			root = commonv1.MediaKindAlbum
			switch c {
			case newznab.CatAudio:
			case newznab.CatAudioAudiobook:
				k = commonv1.MediaKindAudiobook
			case newznab.CatAudioVideo:
				return "", false
			default:
				k = commonv1.MediaKindAlbum
			}
		case newznab.CatBooks:
			root = commonv1.MediaKindBook
			switch c {
			case newznab.CatBooks:
			case newznab.CatBooksComics:
				k = commonv1.MediaKindComic
			default:
				k = commonv1.MediaKindBook
			}
		default:
			return "", false
		}
		if family != "" && family != root {
			return "", false
		}
		family = root
		if k == "" {
			continue
		}
		if kind != "" && kind != k {
			return "", false
		}
		kind = k
	}
	switch {
	case kind != "":
		return kind, true
	case family != "":
		return family, true
	}
	return "", false
}

// categoryIDs widens newznab ids to the []int32 the CRD carries. A nil slice
// stays nil so the omitempty tag drops the field rather than encoding [].
// maxReleaseCategories is ReleaseInfo.Categories' +kubebuilder:validation:MaxItems.
// The list is indexer-supplied, so it is truncated here, where it enters the
// system: a Search.status or Download.spec carrying a longer one is rejected
// whole by the apiserver.
const maxReleaseCategories = 50

func categoryIDs(cats []newznab.CategoryID) []int32 {
	if len(cats) == 0 {
		return nil
	}
	if len(cats) > maxReleaseCategories {
		cats = cats[:maxReleaseCategories]
	}
	out := make([]int32, len(cats))
	for i, c := range cats {
		out[i] = int32(c)
	}
	return out
}

// widen converts the parser's []int to the []int32 the wire schema carries,
// preserving nil so omitempty drops the key.
func widen(in []int) []int32 {
	if len(in) == 0 {
		return nil
	}
	out := make([]int32, len(in))
	for i, v := range in {
		out[i] = int32(v)
	}
	return out
}

// hints renders the parser's custom-format tag detail as the wire's
// map[string][]string, omitting every empty entry so an all-empty Hints
// encodes as an absent key rather than a map of empty lists.
func hints(h release.Hints) map[string][]string {
	out := make(map[string][]string, 6)
	put := func(k string, v []string) {
		if len(v) > 0 {
			out[k] = v
		}
	}
	put("codec", h.Codec)
	put("hdr", h.HDR)
	put("audio", h.Audio)
	put("streaming", h.Streaming)
	if h.Channels != "" {
		out["channels"] = []string{h.Channels}
	}
	if h.Container != "" {
		out["container"] = []string{h.Container}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// knownFlags is the enum ReleaseInfo.IndexerFlags declares. A tag outside it
// is dropped: the apiserver rejects the whole object otherwise, and it would
// do so at grab time, in grab, not here.
var knownFlags = map[string]string{
	"freeleech":    commonv1.IndexerFlagFreeleech,
	"halfleech":    commonv1.IndexerFlagHalfleech,
	"neutralleech": commonv1.IndexerFlagNeutralleech,
	"doubleupload": commonv1.IndexerFlagDoubleUpload,
	"internal":     commonv1.IndexerFlagInternal,
	"exclusive":    commonv1.IndexerFlagExclusive,
	"scene":        commonv1.IndexerFlagScene,
}

// indexerFlags maps the indexer's flags onto the CRD's closed enum. It is an
// allow-list, never a passthrough: indexer-supplied strings are untrusted
// input and this field's enum is enforced by the apiserver, far downstream.
//
// The volume factors follow Sonarr's TorznabRssParser.GetFlags exactly
// (src/NzbDrone.Core/Indexers/Torznab/TorznabRssParser.cs, develop): an
// absent factor reads as 1, downloadvolumefactor 0 is Freeleech and 0.5 is
// Halfleech, and uploadvolumefactor 2 is DoubleUpload. These are what TRaSH's
// IndexerFlag custom formats (freeleech.json, value 1 = Freeleech) and
// pkg/decision's flag tiebreak read. Sonarr's two other factor flags,
// Freeleech25 (0.75) and Freeleech75 (0.25), have no member in the CRD's enum
// and are dropped rather than rounded onto halfleech, which they are not:
// halfleech ranks above a plain release in pkg/decision.Rank.
func indexerFlags(r torznab.Release) []string {
	var out []string
	add := func(f string) {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	if f := r.DownloadVolumeFactor; f != nil {
		switch *f {
		case 0:
			add(commonv1.IndexerFlagFreeleech)
		case 0.5:
			add(commonv1.IndexerFlagHalfleech)
		}
	}
	if f := r.UploadVolumeFactor; f != nil && *f == 2 {
		add(commonv1.IndexerFlagDoubleUpload)
	}
	for _, tag := range r.Attrs["tag"] {
		if v, ok := knownFlags[strings.ToLower(strings.TrimSpace(tag))]; ok && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// maxIndexerLanguages is ReleaseInfo.IndexerLanguages' MaxItems.
const maxIndexerLanguages = 16

// indexerLanguages are the audio languages a release's attributes report,
// as display names in the indexer's order, each once: nzbgeek sends one
// "language" attribute per audio track ("English", "Japanese"), nzb-life
// one "audio" and one "language" listing codes and names together ("ja,
// Japanese, English"). A value the catalogue does not name is dropped.
func indexerLanguages(attrs map[string][]string) []string {
	var out []string
	for _, name := range []string{"audio", "language"} {
		for _, v := range attrs[name] {
			for _, tok := range strings.Split(v, ",") {
				if n, ok := catalogue.ResolveLanguageName(tok); ok && !slices.Contains(out, n) && len(out) < maxIndexerLanguages {
					out = append(out, n)
				}
			}
		}
	}
	return out
}
