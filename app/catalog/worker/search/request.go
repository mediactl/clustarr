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

package search

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/identity"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/naming"
	"github.com/mediactl/clustarr/pkg/newznab"
	"github.com/mediactl/clustarr/pkg/release"
)

// SearchDeadline is the RPC deadline every federated search carries. Spec §5's
// clustarr.rpc.index.search row: "single reply at min(deadline, 45s)".
const SearchDeadline = 45 * time.Second

// TargetIDs is the identity BuildSearchRequest needs for one catalog item. It
// is a flat value rather than the catalog object itself so the request
// builder stays a pure function testable without a cluster; Worker.snapshot
// is what fills it from a Movie or an Episode.
type TargetIDs struct {
	TmdbID  int64
	ImdbID  string
	TvdbID  int64
	Season  *int32
	Episode *int32
	// TVDBSeason and TVDBEpisode are the episode's own TVDB numbering when
	// Season and Episode carry the scene's and the two differ: releases of
	// such an episode exist under either, and a person's search asks for
	// both (tvdbNumbered). Nil when the numbering sent is TVDB's own.
	TVDBSeason, TVDBEpisode *int32
	// OtherSeasons are the further scene seasons a season search asks for:
	// those, beside Season, that hold a wanted episode of the stored season
	// (SceneSeasons). Nil for every other search.
	OtherSeasons []int32
	// SeasonTexts are the further texts an anime season search asks a text
	// indexer for: the season's own names and "<title> Snn" (seasonTexts,
	// seasonNamed). Nil for every other search.
	SeasonTexts []string
	// Anime marks a series whose episodes are numbered absolutely: Episode
	// then carries the absolute number and there is no season token. For a
	// movie it is the movie's own classification (an anime film), and
	// changes only which indexers and categories are asked.
	Anime bool
	Year  int32
	// OriginalLanguageTag is not part of the request; it rides along
	// because every caller that builds a TargetIDs also needs it for the
	// decision Target, and threading one value is cheaper than two parallel
	// structs. It is the BCP-47 tag exactly as
	// Movie/Series.status.metadata.originalLanguage stores it, NOT a Radarr
	// English display name -- decision.Target.OriginalLanguageTag is where
	// it lands and pkg/decision owns the one conversion into the
	// display-name vocabulary the catalogue speaks.
	OriginalLanguageTag string
	// Title is the item's resolved title: Movie.status.metadata.title for a
	// movie, the owning Series' status.metadata.title for an episode, the
	// album, book or audiobook title for those, and the owning Comic's
	// (volume's) title for an issue. Empty when metadata has not landed yet
	// -- BuildSearchRequest then sends no text fallback at all rather than
	// guess one from an unresolved name.
	Title string
	// Creator is who made a non-video item, as a release names them: an
	// album's artist, a book's or audiobook's first author. Empty for video.
	Creator string
	// Issue is an issue's number exactly as Issue.spec.number carries it.
	// Empty for every other kind.
	Issue string
}

// BuildSearchRequest renders one catalog item's identity into the federated
// search RPC request. indexerRefs and categories, when non-empty, override the
// searchCategories(kind) default -- that is Search.spec.indexerRefs and
// Search.spec.categories on an interactive search.
//
// schema.SearchRequest (pkg/events/schema/index.go) has Season and Episode but
// no Absolute field, unlike spec §8.2's "tvdb plus season/episode/absolute".
// For an anime episode this function puts the absolute number in Episode and
// leaves Season nil, which is how *arr indexers key anime releases (absolute
// numbering, no season token). The generated payload type wins over the spec's
// literal wording; the design doc's own §5 table already shows this shape.
// ns scopes the search to one namespace's Indexers. It is always set here --
// the worker already recovered it from the envelope key -- because index
// has no other source for it on an automatic search, where IndexerRefs is
// empty. Without it index must list Indexers cluster-wide and can serve
// one namespace's media from another's indexer.
func BuildSearchRequest(ns string, kind commonv1.MediaKind, ids TargetIDs, limit int32, userInvoked bool, indexerRefs []schema.Ref, categories []int32) schema.SearchRequest {
	req := schema.SearchRequest{
		Namespace:      ns,
		Kind:           kind,
		Text:           resolvedText(kind, ids),
		Limit:          limit,
		DeadlineMillis: SearchDeadline.Milliseconds(),
		UserInvoked:    userInvoked,
		Year:           ids.Year,
		IndexerRefs:    indexerRefs,
	}
	if len(categories) > 0 {
		req.Categories = categories
	} else {
		req.Categories = expandCategoryIDs(searchCategories(kind))
	}

	idmap := map[string]string{}
	switch kind {
	case commonv1.MediaKindMovie:
		if ids.TmdbID != 0 {
			idmap[commonv1.IDKeyTMDB] = strconv.FormatInt(ids.TmdbID, 10)
		}
		if ids.ImdbID != "" {
			idmap[commonv1.IDKeyIMDB] = ids.ImdbID
		}
		// An anime film is an anime request: the indexers kept to anime
		// (Indexer.spec.animeOnly) are asked for it, and each indexer's
		// anime categories are searched too.
		req.Anime = ids.Anime
	case commonv1.MediaKindEpisode:
		if ids.TvdbID != 0 {
			idmap[commonv1.IDKeyTVDB] = strconv.FormatInt(ids.TvdbID, 10)
		}
		req.Episode = ids.Episode
		req.Anime = ids.Anime
		// An anime episode request carries its absolute number in Episode
		// and no season; an anime season request (Episode nil) keeps its
		// season, which index sends an id indexer and leaves off a text
		// query (series search design §5.3).
		if !ids.Anime || ids.Episode == nil {
			req.Season = ids.Season
		}
	}
	if len(idmap) > 0 {
		req.IDs = idmap
	}
	return req
}

// resolvedText renders ids' resolved title into schema.SearchRequest.Text,
// the free-text fallback index's buildQuery uses ONLY when an indexer
// advertises none of the request's id parameters (ids stay preferred
// wherever they work; see that function). It mirrors what Radarr/Sonarr
// send: "<title> <year>" for a movie, "<series> SxxEyy" for a standard
// episode.
//
// An anime episode carries no season token anywhere on the wire --
// BuildSearchRequest already drops Season for one, folding the absolute
// number into Episode instead (see its own doc comment) -- so its fallback
// text follows the same shape: "<series> <absolute>", which is how *arr
// indexers and their trackers key anime releases.
//
// A season search (Season set, Episode nil, series search design §5.2) is
// the title alone: no SxxEyy and no number, for a standard series and an
// anime one alike. The season goes on the wire as a parameter, never in the
// text.
//
// ids.Title empty means no metadata has landed yet. This returns "" rather
// than guess a title from a release name or an id: an empty Text leaves
// index's fallback unavailable for this item, exactly as it is today,
// instead of searching on a placeholder that could match the wrong thing.
func resolvedText(kind commonv1.MediaKind, ids TargetIDs) string {
	if ids.Title == "" {
		return ""
	}
	switch kind {
	case commonv1.MediaKindMovie:
		if ids.Year > 0 {
			return fmt.Sprintf("%s %d", ids.Title, ids.Year)
		}
		return ids.Title
	case commonv1.MediaKindEpisode:
		if ids.Anime {
			if ids.Episode == nil {
				return ids.Title
			}
			return fmt.Sprintf("%s %d", ids.Title, *ids.Episode)
		}
		if ids.Season == nil || ids.Episode == nil {
			return ids.Title
		}
		return fmt.Sprintf("%s S%02dE%02d", ids.Title, *ids.Season, *ids.Episode)
	case commonv1.MediaKindAlbum, commonv1.MediaKindBook, commonv1.MediaKindAudiobook:
		// "<artist> <album>" and "<author> <title>": the basic query Lidarr
		// and Readarr send an indexer with no music or book search mode, and
		// what index's text fallback sends every non-video search (a
		// non-video item has no id an indexer takes). The creator is left
		// out rather than guessed when it is unknown; the identity check
		// then fails such a release closed on its creator anyway.
		title := queryTitle(bookQueryTitle(kind, ids.Title))
		if ids.Creator == "" {
			return title
		}
		return joinQuery(queryTitle(ids.Creator), title)
	case commonv1.MediaKindIssue:
		// "<series> <issue>": Mylar's query (mylar3 mylar/search.py builds
		// comsearch as the comic name followed by the issue number), the
		// number as releases print it (paddedIssue).
		if ids.Issue == "" {
			return queryTitle(ids.Title)
		}
		return joinQuery(queryTitle(ids.Title), paddedIssue(ids.Issue))
	default:
		return ""
	}
}

// queryTitle is one name of a non-video search's text as Lidarr and
// Readarr put it on the wire (SearchCriteriaBase.GetQueryTitle): accents
// folded, apostrophes dropped, "&" and every other mark a space, a leading
// "The" left off. A non-video search has no id to fall back on, so its text
// is all an indexer matches, and an indexer matches words: "Björk" found no
// "Bjork-Homogenic-...", "AC/DC" (one token to most) no "AC_DC-Back_in_Black",
// and "Simon & Garfunkel" no "Simon_and_Garfunkel" on an indexer that wants
// every word (2026-12-03 parity audit). Case is kept; a name that is all
// marks or all "The" is kept as it was.
func queryTitle(s string) string {
	n := strings.Map(func(r rune) rune {
		switch {
		case r == '\'' || r == '\u2019' || r == '\u2018' || r == '`':
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return r
		default:
			return ' '
		}
	}, release.Normalize(s))
	words := strings.Fields(n)
	if len(words) > 1 && strings.EqualFold(words[0], "the") {
		words = words[1:]
	}
	if len(words) == 0 {
		return s
	}
	return strings.Join(words, " ")
}

// bookQueryTitle is the title a book's or an audiobook's search asks for:
// without the place in its series Audible appends to it
// (identity.WithoutBookNumber), which no release's name carries. An album's
// title is asked as it is.
func bookQueryTitle(kind commonv1.MediaKind, title string) string {
	if kind == commonv1.MediaKindBook || kind == commonv1.MediaKindAudiobook {
		if short := identity.WithoutBookNumber(title); short != "" {
			return short
		}
	}
	return title
}

// bookTitleAlone is the second request of a book's or an audiobook's
// search: its title without its author. An indexer returns the names that
// hold every word asked, and many a book is posted under its title alone
// ("Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]"),
// so "<author> <title>" finds none of them: on 2026-12-14 nzbgeek held the
// Full-Cast Edition of five wanted Harry Potter audiobooks and answered
// nothing to each one's search, and two posts to its title. Asked by every
// search, as issueAlternates: the release this finds is found no other way.
// What it brings of other authors' books the identity check refuses.
func bookTitleAlone(req schema.SearchRequest, ids TargetIDs) []schema.SearchRequest {
	if (req.Kind != commonv1.MediaKindBook && req.Kind != commonv1.MediaKindAudiobook) || ids.Creator == "" {
		return nil
	}
	text := queryTitle(bookQueryTitle(req.Kind, ids.Title))
	if text == "" || strings.EqualFold(text, req.Text) {
		return nil
	}
	req.Text = text
	return []schema.SearchRequest{req}
}

// longQueryChars is the length of a text query from which nzbgeek stops
// returning its recent posts with dot-separated names (2026-12-14, cat
// 3030): "J.K.Rowling.Harry.Potter.and.the.Prisoner.of.Azkaban.Full.Cast.
// Edition.2026.WEB.AAC.AUDiOBOOK-..." of 18 November came back to every
// query of 39 characters or fewer made of its words and to none of 40 or
// more, whichever words they were, and three other such posts of 12 and 13
// December behaved the same; posts of September and before, and a recent
// one named with spaces, came back to queries of 53 to 60 characters. Why
// is not visible from outside the indexer.
const longQueryChars = 40

// bookTitleShort is a further request of a book's or an audiobook's search
// whose title alone is longQueryChars or more: the title's words in order,
// without the ones a title's comparison ignores (decision.TitleStopWord),
// as many as stay under that length. "Harry Potter and the Prisoner of
// Azkaban Full Cast Edition" (58) is asked as "Harry Potter Prisoner
// Azkaban Full Cast" (39), which returned the post above when neither
// "<author> <title>" (70) nor the title alone did. Every word asked is one
// of the title's, so it returns what the title alone does and more, and
// what it brings of other books the identity check refuses. A shorter title
// needs none: bookTitleAlone already asks it under the length.
//
// The length is counted in bytes, the cautious side for a title outside
// Latin script: which of the two the indexer counts is not known.
func bookTitleShort(req schema.SearchRequest, ids TargetIDs) []schema.SearchRequest {
	if req.Kind != commonv1.MediaKindBook && req.Kind != commonv1.MediaKindAudiobook {
		return nil
	}
	title := queryTitle(bookQueryTitle(req.Kind, ids.Title))
	if len(title) < longQueryChars {
		return nil
	}
	var short []string
	n := 0
	for word := range strings.FieldsSeq(title) {
		if decision.TitleStopWord(word) {
			continue
		}
		next := n + len(word)
		if len(short) > 0 {
			next++
		}
		if next >= longQueryChars {
			break
		}
		short, n = append(short, word), next
	}
	text := strings.Join(short, " ")
	if text == "" || strings.EqualFold(text, req.Text) {
		return nil
	}
	req.Text = text
	return []schema.SearchRequest{req}
}

// joinQuery joins a creator and a title, either of which may be empty.
func joinQuery(a, b string) string {
	return strings.TrimSpace(a + " " + b)
}

// paddedIssue is an issue number as comic releases print it: three digits
// before any point or suffix ("Saga 001 (2012) (Digital) (Zone-Empire)",
// "Amazing Spider-Man 001.1"), which every scene and DCP release follows.
// A word-matching indexer reads "1", "01" and "001" as different words, so
// "Saga 1" found none of them; Mylar asks for "001", "01" and "1" in turn
// (search.py's cmloopit), as issueOtherForms does. Anything that does not
// start with a digit is left as it is.
func paddedIssue(issue string) string { return naming.PadIssue(issue, 3) }

// issueOtherForms are the further requests of a search for a comic issue
// whose number pads (paddedIssue): the same search with the number in two
// digits and as stored, each form once ("Transmetropolitan 04", then
// "Transmetropolitan 4"; for issue 14, "Transmetropolitan 14" alone), for
// the releases that print it so -- "Transmetropolitan 14 (1998) (c2c)",
// "Saga #1". The index is asked once, and a volume's search names no issue.
//
// A person's search asks them all (Worker.handle's more). An automatic one
// asks them in turn, and only while nothing it has been given is approved
// (Worker.issueFallback): asked for by three digits alone, the automatic
// search of nine issues of "Transmetropolitan" found no release night
// after night where a person's found five for the first one tried (talos,
// 2026-12-14), and asking every form of every wanted issue each time would
// spend three of an indexer's queries where one answers.
func issueOtherForms(req schema.SearchRequest, ids TargetIDs, task schema.SearchTask) []schema.SearchRequest {
	if task.IndexOnly || req.Kind != commonv1.MediaKindIssue || ids.Issue == "" {
		return nil
	}
	seen := map[string]bool{paddedIssue(ids.Issue): true}
	var out []schema.SearchRequest
	for _, form := range []string{naming.PadIssue(ids.Issue, 2), ids.Issue} {
		if seen[form] {
			continue
		}
		seen[form] = true
		r := req
		r.Text = joinQuery(queryTitle(ids.Title), form)
		out = append(out, r)
	}
	return out
}

// issueAsStored are issueOtherForms for a person's search, which asks every
// form at once; an automatic search asks none of them up front.
func issueAsStored(req schema.SearchRequest, ids TargetIDs, task schema.SearchTask) []schema.SearchRequest {
	if !task.UserInvoked {
		return nil
	}
	return issueOtherForms(req, ids, task)
}

// maxIssueAlternates bounds issueAlternates: each further request is one
// more query of every indexer searched.
const maxIssueAlternates = 2

// issueAlternates are further requests of a search for a comic issue, one
// for each of its comic's alternate titles (titles, the issue's identity:
// the comic's title then its alternates) whose query differs from the
// title's, two at most: a manga is released under its romanized title as
// often as its English one ("Shingeki no Kyojin 001" for Attack on Titan),
// which the identity accepts and a query of the title alone never finds.
// A title in another script ("進撃の巨人") is no release's name on these
// indexers and is not asked.
// An anime series' season search asks under each of its season names the
// same way (seasonNamed), automatic or not.
func issueAlternates(req schema.SearchRequest, ids TargetIDs, titles []string, task schema.SearchTask) []schema.SearchRequest {
	if task.IndexOnly || req.Kind != commonv1.MediaKindIssue || ids.Issue == "" {
		return nil
	}
	seen := map[string]bool{strings.ToLower(queryTitle(ids.Title)): true}
	var out []schema.SearchRequest
	for _, t := range titles {
		q := queryTitle(t)
		if !strings.ContainsFunc(q, isASCIILetter) || seen[strings.ToLower(q)] {
			continue
		}
		seen[strings.ToLower(q)] = true
		r := req
		r.Text = joinQuery(q, paddedIssue(ids.Issue))
		out = append(out, r)
		if len(out) == maxIssueAlternates {
			break
		}
	}
	return out
}

func isASCIILetter(r rune) bool { return r < 0x80 && unicode.IsLetter(r) }

// searchCategories is the Newznab categories an automatic search of kind
// asks for when the caller named none (an interactive Search's
// spec.categories overrides it). Video keeps newznab.ByKind's parent
// category. The non-video kinds follow the *arr that owns each:
//
//   - album: Lidarr's default indexer categories, 3000/3010/3040 (Audio, MP3,
//     Lossless). Lidarr also defaults 3030 (Audiobook), which is left out
//     because Clustarr searches audiobooks as their own kind (Lidarr
//     src/NzbDrone.Core/Indexers/Newznab/NewznabSettings.cs, develop).
//   - book: Readarr's ebook defaults, 7020 (EBook) and 8010 (Other/Misc);
//     Readarr also defaults 3030, which is the audiobook kind's here
//     (Readarr src/NzbDrone.Core/Indexers/Newznab/NewznabSettings.cs,
//     develop).
//   - audiobook: 3030 (Audio/Audiobook).
//   - issue: 7030 (Books/Comics), Mylar's comic category.
func searchCategories(kind commonv1.MediaKind) []newznab.CategoryID {
	switch kind {
	case commonv1.MediaKindAlbum:
		return []newznab.CategoryID{newznab.CatAudio, newznab.CatAudioMP3, newznab.CatAudioLossless}
	case commonv1.MediaKindBook:
		return []newznab.CategoryID{newznab.CatBooksEBook, newznab.CatOtherMisc}
	case commonv1.MediaKindAudiobook:
		return []newznab.CategoryID{newznab.CatAudioAudiobook}
	case commonv1.MediaKindIssue:
		return []newznab.CategoryID{newznab.CatBooksComics}
	default:
		return newznab.ByKind(kind)
	}
}

func expandCategoryIDs(cats []newznab.CategoryID) []int32 {
	out := make([]int32, len(cats))
	for i, c := range cats {
		out[i] = int32(c)
	}
	return out
}
