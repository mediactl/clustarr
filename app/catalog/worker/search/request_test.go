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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

func i32(v int32) *int32 { return &v }

func TestBuildSearchRequest(t *testing.T) {
	tests := []struct {
		name        string
		kind        commonv1.MediaKind
		ids         TargetIDs
		limit       int32
		userInvoked bool
		indexerRefs []schema.Ref
		categories  []int32
		assert      func(t *testing.T, got schema.SearchRequest)
	}{
		{
			name:        "movie searches by tmdb and imdb in the movie category",
			kind:        commonv1.MediaKindMovie,
			ids:         TargetIDs{TmdbID: 603, ImdbID: "tt0133093", Year: 1999},
			limit:       100,
			userInvoked: true,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, commonv1.MediaKindMovie, got.Kind)
				require.Equal(t, "603", got.IDs[commonv1.IDKeyTMDB])
				require.Equal(t, "tt0133093", got.IDs[commonv1.IDKeyIMDB])
				require.Equal(t, int32(1999), got.Year)
				require.Equal(t, SearchDeadline.Milliseconds(), got.DeadlineMillis)
				require.True(t, got.UserInvoked)
				require.Equal(t, []int32{2000}, got.Categories)
				require.Nil(t, got.Season)
				require.Nil(t, got.Episode)
				require.Empty(t, got.Text, "no title in TargetIDs -> no text fallback, even with a known year")
			},
		},
		{
			name:  "standard episode carries season and episode",
			kind:  commonv1.MediaKindEpisode,
			ids:   TargetIDs{TvdbID: 279121, Season: i32(1), Episode: i32(1)},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "279121", got.IDs[commonv1.IDKeyTVDB])
				require.Equal(t, i32(1), got.Season)
				require.Equal(t, i32(1), got.Episode)
				require.Equal(t, []int32{5000}, got.Categories)
				require.False(t, got.UserInvoked)
				require.Empty(t, got.Text)
			},
		},
		{
			name:  "anime episode folds the absolute number into episode and drops the season",
			kind:  commonv1.MediaKindEpisode,
			ids:   TargetIDs{TvdbID: 279121, Season: i32(1), Episode: i32(37), Anime: true},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Nil(t, got.Season, "absolute numbering has no season token")
				require.Equal(t, i32(37), got.Episode)
				require.Empty(t, got.Text)
			},
		},
		{
			name:        "explicit indexers and categories override the defaults",
			kind:        commonv1.MediaKindMovie,
			ids:         TargetIDs{TmdbID: 603},
			limit:       50,
			userInvoked: true,
			indexerRefs: []schema.Ref{{Name: "indexer-a", Namespace: "media"}},
			categories:  []int32{2040},
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Len(t, got.IndexerRefs, 1)
				require.Equal(t, "indexer-a", got.IndexerRefs[0].Name)
				require.Equal(t, []int32{2040}, got.Categories)
				require.Equal(t, int32(50), got.Limit)
			},
		},
		{
			name:  "an item with no external id sends no id map at all",
			kind:  commonv1.MediaKindMovie,
			ids:   TargetIDs{},
			limit: 10,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Nil(t, got.IDs, "an empty map would read as 'search by id' with no id")
			},
		},
		{
			// G1-6: a resolved title lets an indexer that supports NO id
			// parameter still be searched, via index's t=search&q=
			// fallback. Radarr's own convention for this query is
			// "<title> <year>".
			name:  "a movie with resolved metadata carries a title-and-year text fallback",
			kind:  commonv1.MediaKindMovie,
			ids:   TargetIDs{TmdbID: 603, ImdbID: "tt0133093", Year: 1999, Title: "The Matrix"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "The Matrix 1999", got.Text)
				// Ids are still sent too -- index's buildQuery is what
				// prefers them, not this function.
				require.Equal(t, "603", got.IDs[commonv1.IDKeyTMDB])
			},
		},
		{
			// No metadata yet means no title -- not a guess from the id or
			// from a release name.
			name:  "a movie with an id but no resolved title yet has no text fallback",
			kind:  commonv1.MediaKindMovie,
			ids:   TargetIDs{TmdbID: 603},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Empty(t, got.Text)
			},
		},
		{
			// Sonarr's own convention for a single-episode text query:
			// "<series> SxxEyy", zero-padded.
			name:  "a standard episode's text fallback is the series title and SxxEyy",
			kind:  commonv1.MediaKindEpisode,
			ids:   TargetIDs{TvdbID: 279121, Season: i32(1), Episode: i32(2), Title: "Breaking Bad"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "Breaking Bad S01E02", got.Text)
			},
		},
		{
			// Anime carries no season token on the wire at all (see
			// BuildSearchRequest's own doc comment on Anime), so its
			// fallback text follows the same shape as the id path: the
			// series title plus the bare absolute number.
			name:  "an anime episode's text fallback uses the absolute number, not SxxEyy",
			kind:  commonv1.MediaKindEpisode,
			ids:   TargetIDs{TvdbID: 279121, Season: i32(1), Episode: i32(37), Anime: true, Title: "One Piece"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "One Piece 37", got.Text)
			},
		},
		{
			// Lidarr's basic query, in Lidarr's default audio categories
			// minus audiobooks, which are their own kind here.
			name:  "an album searches by artist and title in the music categories",
			kind:  commonv1.MediaKindAlbum,
			ids:   TargetIDs{Title: "Kid A", Creator: "Radiohead"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "Radiohead Kid A", got.Text)
				require.Equal(t, []int32{3000, 3010, 3040}, got.Categories)
				require.Nil(t, got.IDs)
				require.Nil(t, got.Season)
				require.Nil(t, got.Episode)
			},
		},
		{
			name:  "a book searches by author and title in Readarr's ebook categories",
			kind:  commonv1.MediaKindBook,
			ids:   TargetIDs{Title: "Dune", Creator: "Frank Herbert"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "Frank Herbert Dune", got.Text)
				require.Equal(t, []int32{7020, 8010}, got.Categories)
			},
		},
		{
			name:  "an audiobook searches in the audiobook category",
			kind:  commonv1.MediaKindAudiobook,
			ids:   TargetIDs{Title: "Dune", Creator: "Frank Herbert"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "Frank Herbert Dune", got.Text)
				require.Equal(t, []int32{3030}, got.Categories)
			},
		},
		{
			// Mylar's "<series> <issue>".
			name:  "an issue searches by its comic's title and its number in the comics category",
			kind:  commonv1.MediaKindIssue,
			ids:   TargetIDs{Title: "Saga", Issue: "50"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "Saga 050", got.Text, "the number as releases print it")
				require.Equal(t, []int32{7030}, got.Categories)
			},
		},
		{
			// Lidarr's GetQueryTitle: the words an indexer matches.
			name:  "a non-video query folds accents, drops apostrophes and splits on marks",
			kind:  commonv1.MediaKindAlbum,
			ids:   TargetIDs{Title: "Hitchhiker’s Guide: Live & Loud", Creator: "AC/DC & Björk"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				t.Helper()
				require.Equal(t, "AC DC Bjork Hitchhikers Guide Live Loud", got.Text)
			},
		},
		{
			name:  "a non-video query leaves a leading The off each name",
			kind:  commonv1.MediaKindBook,
			ids:   TargetIDs{Title: "The Hobbit", Creator: "The Tolkien Estate"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				t.Helper()
				require.Equal(t, "Tolkien Estate Hobbit", got.Text)
			},
		},
		{
			name:  "a comic's series title is cleaned and a decimal issue padded before the point",
			kind:  commonv1.MediaKindIssue,
			ids:   TargetIDs{Title: "Batman: The Dark Knight", Issue: "1.5"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				t.Helper()
				require.Equal(t, "Batman The Dark Knight 001.5", got.Text)
			},
		},
		{
			name:  "a non-video item with no creator yet searches by title alone rather than guess one",
			kind:  commonv1.MediaKindBook,
			ids:   TargetIDs{Title: "Dune"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Equal(t, "Dune", got.Text)
			},
		},
		{
			name:  "a non-video item with no metadata yet sends no text at all",
			kind:  commonv1.MediaKindAlbum,
			ids:   TargetIDs{Creator: "Radiohead"},
			limit: 100,
			assert: func(t *testing.T, got schema.SearchRequest) {
				require.Empty(t, got.Text)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildSearchRequest("search-ns", tc.kind, tc.ids, tc.limit, tc.userInvoked, tc.indexerRefs, tc.categories)
			// index has no other source for the namespace on an automatic
			// search, where IndexerRefs is empty; without it, it must list
			// Indexers cluster-wide.
			require.Equal(t, "search-ns", got.Namespace, "the namespace was dropped from the request")
			tc.assert(t, got)
		})
	}
}

func TestQueryTitle(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Radiohead", "Radiohead"},
		{"Sigur Rós", "Sigur Ros"},
		{"Guns N' Roses", "Guns N Roses"},
		{"R.E.M.", "R E M"},
		{"Jay-Z", "Jay Z"},
		{strings.Repeat("The ", 2), "The"}, // a band named so keeps one
		{"The", "The"},
		{"!!!", "!!!"},
		{"東京事変", "東京事変"},
	} {
		require.Equal(t, tc.want, queryTitle(tc.in), tc.in)
	}
}

func TestPaddedIssue(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"1", "001"},
		{"50", "050"},
		{"100", "100"},
		{"1000", "1000"},
		{"0", "000"},
		{"1.5", "001.5"},
		{"1.MU", "001.MU"},
		{"12AU", "012AU"},
		{"Annual 1", "Annual 1"},
		{"-1", "-1"},
		{"½", "½"},
	} {
		require.Equal(t, tc.want, paddedIssue(tc.in), tc.in)
	}
}

func TestAPersonsIssueSearchAsksForEveryFormOfTheNumber(t *testing.T) {
	ids := TargetIDs{Title: "Saga", Issue: "1"}
	req := BuildSearchRequest("ns", commonv1.MediaKindIssue, ids, 100, true, nil, nil)
	require.Equal(t, "Saga 001", req.Text)
	texts := func(rs []schema.SearchRequest) []string {
		out := make([]string, 0, len(rs))
		for _, r := range rs {
			require.Equal(t, req.Categories, r.Categories)
			out = append(out, r.Text)
		}
		return out
	}

	person := schema.SearchTask{UserInvoked: true}
	require.Equal(t, []string{"Saga 01", "Saga 1"}, texts(issueAsStored(req, ids, person)),
		"for a release named \"Saga 01 (2012)\" and one named \"Saga #1\"")
	require.Equal(t, []string{"Saga 14"}, texts(issueAsStored(req, TargetIDs{Title: "Saga", Issue: "14"}, person)),
		"two digits are the number as stored")
	require.Equal(t, []string{"Saga 01.5", "Saga 1.5"}, texts(issueAsStored(req, TargetIDs{Title: "Saga", Issue: "1.5"}, person)))

	require.Empty(t, issueAsStored(req, ids, schema.SearchTask{}), "an automatic search asks once, then in turn (issueFallback)")
	require.Equal(t, []string{"Saga 01", "Saga 1"}, texts(issueOtherForms(req, ids, schema.SearchTask{})))
	require.Empty(t, issueOtherForms(req, ids, schema.SearchTask{UserInvoked: true, IndexOnly: true}), "the index is asked once")
	require.Empty(t, issueOtherForms(req, TargetIDs{Title: "Saga", Issue: "100"}, person), "a number that does not pad")
	require.Empty(t, issueOtherForms(req, TargetIDs{Title: "Saga"}, person), "a volume's search names no issue")
}

func TestIssueAlternatesAskUnderEachOfTheComicsOtherTitles(t *testing.T) {
	comic := &catalogv1alpha1.Comic{Status: catalogv1alpha1.ComicStatus{Metadata: &catalogv1alpha1.ComicMetadata{
		Title:           "Attack on Titan",
		AlternateTitles: []string{"Shingeki no Kyojin", "attack on titan", "Shingeki no Kyojin!", "進撃の巨人", "AoT"},
	}}}
	iss := &catalogv1alpha1.Issue{Spec: catalogv1alpha1.IssueSpec{Number: "1"}}
	titles := IssueIdentity(iss, comic).Titles
	ids := TargetIDs{Title: comic.Status.Metadata.Title, Issue: iss.Spec.Number}
	req := BuildSearchRequest("ns", commonv1.MediaKindIssue, ids, 100, true, nil, nil)

	more := issueAlternates(req, ids, titles, schema.SearchTask{})
	var texts []string
	for _, r := range more {
		texts = append(texts, r.Text)
		require.Equal(t, req.Categories, r.Categories)
	}
	// The title in another case, a title whose query is the same and one
	// in another script are not asked; two at most.
	require.Equal(t, []string{"Shingeki no Kyojin 001", "AoT 001"}, texts)

	require.Empty(t, issueAlternates(req, ids, titles, schema.SearchTask{IndexOnly: true}), "the index is asked once")
	require.Empty(t, issueAlternates(req, TargetIDs{Title: "Attack on Titan"}, titles, schema.SearchTask{}), "a volume's search names no issue")
	require.Empty(t, issueAlternates(req, ids, []string{"Attack on Titan"}, schema.SearchTask{}), "a comic with no other title asks once")
}

// TestABookIsAskedForByItsTitleAloneToo: nzbgeek held the Full-Cast Edition
// of Harry Potter and the Goblet of Fire on 2026-12-14 as
// "Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]"
// and answered nothing to "<author> <title>", every word of which a name
// must hold; the title alone found both posts.
func TestABookIsAskedForByItsTitleAloneToo(t *testing.T) {
	audiobook := func(title string) *catalogv1alpha1.Audiobook {
		return &catalogv1alpha1.Audiobook{Status: catalogv1alpha1.AudiobookStatus{Metadata: &catalogv1alpha1.AudiobookMetadata{
			Title: title, Authors: []catalogv1alpha1.NamedRef{{Name: "J.K. Rowling", ASIN: "B000AP9A6K"}},
		}}}
	}
	ids := nonVideoIDs(AudiobookIdentity(audiobook("Harry Potter and the Goblet of Fire (Full-Cast Edition)")))
	req := BuildSearchRequest("ns", commonv1.MediaKindAudiobook, ids, 100, false, nil, nil)
	require.Equal(t, "J K Rowling Harry Potter and the Goblet of Fire Full Cast Edition", req.Text)

	more := bookTitleAlone(req, ids)
	require.Len(t, more, 1, "an automatic search asks both ways too")
	require.Equal(t, "Harry Potter and the Goblet of Fire Full Cast Edition", more[0].Text)
	require.Equal(t, req.Categories, more[0].Categories)
	require.Equal(t, req.Kind, more[0].Kind)

	// The place in its series Audible appends to a title is in no release's
	// name: neither request asks for it.
	ids = nonVideoIDs(AudiobookIdentity(audiobook("Harry Potter and the Sorcerer's Stone, Book 1")))
	req = BuildSearchRequest("ns", commonv1.MediaKindAudiobook, ids, 100, true, nil, nil)
	require.Equal(t, "J K Rowling Harry Potter and the Sorcerers Stone", req.Text)
	more = bookTitleAlone(req, ids)
	require.Len(t, more, 1)
	require.Equal(t, "Harry Potter and the Sorcerers Stone", more[0].Text)

	// An ebook is asked the same way; an album is not, and a book whose
	// author is unknown is already asked by its title alone.
	book := BuildSearchRequest("ns", commonv1.MediaKindBook, TargetIDs{Title: "The Stranger", Creator: "Albert Camus"}, 100, false, nil, nil)
	more = bookTitleAlone(book, TargetIDs{Title: "The Stranger", Creator: "Albert Camus"})
	require.Len(t, more, 1)
	require.Equal(t, "Stranger", more[0].Text)
	album := BuildSearchRequest("ns", commonv1.MediaKindAlbum, TargetIDs{Title: "Kind of Blue, Part 2", Creator: "Miles Davis"}, 100, false, nil, nil)
	require.Equal(t, "Miles Davis Kind of Blue Part 2", album.Text)
	require.Empty(t, bookTitleAlone(album, TargetIDs{Title: "Kind of Blue, Part 2", Creator: "Miles Davis"}))
	noAuthor := BuildSearchRequest("ns", commonv1.MediaKindAudiobook, TargetIDs{Title: "Beowulf"}, 100, false, nil, nil)
	require.Empty(t, bookTitleAlone(noAuthor, TargetIDs{Title: "Beowulf"}))
}

// TestALongBookTitleIsAskedForInShortToo: on 2026-12-14 nzbgeek returned
// "J.K.Rowling.Harry.Potter.and.the.Prisoner.of.Azkaban.Full.Cast.Edition.
// 2026.WEB.AAC.AUDiOBOOK-SOCiAL-AsRequested" to every query of its words
// under 40 characters and to none of 40 or more (owner: "Determine why we
// still get no results for Prisoner of Azkaban despite the following
// nzbgeek release existing"). The search's two requests were 70 and 58
// characters long.
func TestALongBookTitleIsAskedForInShortToo(t *testing.T) {
	audiobook := func(title string) TargetIDs {
		return nonVideoIDs(AudiobookIdentity(&catalogv1alpha1.Audiobook{Status: catalogv1alpha1.AudiobookStatus{
			Metadata: &catalogv1alpha1.AudiobookMetadata{
				Title: title, Authors: []catalogv1alpha1.NamedRef{{Name: "J.K. Rowling", ASIN: "B000AP9A6K"}},
			},
		}}))
	}
	short := func(kind commonv1.MediaKind, ids TargetIDs) []string {
		var texts []string
		for _, r := range bookTitleShort(BuildSearchRequest("ns", kind, ids, 100, false, nil, nil), ids) {
			texts = append(texts, r.Text)
		}
		return texts
	}

	ids := audiobook("Harry Potter and the Prisoner of Azkaban (Full-Cast Edition)")
	req := BuildSearchRequest("ns", commonv1.MediaKindAudiobook, ids, 100, false, nil, nil)
	require.Len(t, req.Text, 70)
	alone := bookTitleAlone(req, ids)
	require.Len(t, alone, 1)
	require.Len(t, alone[0].Text, 58)
	more := bookTitleShort(req, ids)
	require.Len(t, more, 1, "an automatic search asks in short too")
	require.Equal(t, "Harry Potter Prisoner Azkaban Full Cast", more[0].Text, "the 39 characters nzbgeek answered with the post")
	require.Equal(t, req.Categories, more[0].Categories)
	require.Equal(t, req.Kind, more[0].Kind)

	tests := []struct {
		name  string
		kind  commonv1.MediaKind
		ids   TargetIDs
		texts []string
	}{
		{
			"a title of exactly 40 characters is long",
			commonv1.MediaKindAudiobook, audiobook("Harry Potter and the Prisoner of Azkaban"),
			[]string{"Harry Potter Prisoner Azkaban"},
		},
		{
			"one of 39 is asked whole by the title-alone request",
			commonv1.MediaKindAudiobook, audiobook("Harry Potter and the Chamber of Secrets"), nil,
		},
		{
			"Audible's place in the series counts for nothing",
			commonv1.MediaKindAudiobook, audiobook("Harry Potter and the Sorcerer's Stone, Book 1"), nil,
		},
		{
			"the short text ends before the word that would reach 40",
			commonv1.MediaKindAudiobook, audiobook("Harry Potter and the Order of the Phoenix (Full-Cast Edition)"),
			[]string{"Harry Potter Order Phoenix Full Cast"},
		},
		{
			"and before the word that would make exactly 40",
			commonv1.MediaKindBook,
			TargetIDs{Title: "Extremely Loud Incredibly Close Stranger Things", Creator: "Nobody"},
			[]string{"Extremely Loud Incredibly Close"},
		},
		{
			"a book with no author is asked in short as well",
			commonv1.MediaKindBook,
			TargetIDs{Title: "The Rise and Fall of the Third Reich: A History of Nazi Germany"},
			[]string{"Rise Fall Third Reich History Nazi"},
		},
		{
			"an album is asked as it is",
			commonv1.MediaKindAlbum,
			TargetIDs{Title: "The Rise and Fall of Ziggy Stardust and the Spiders from Mars", Creator: "David Bowie"},
			nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := short(tc.kind, tc.ids)
			require.Equal(t, tc.texts, got)
			for _, text := range got {
				require.Less(t, len(text), 40)
			}
		})
	}
}

// TestAnAudiobookIsKnownWithoutItsSeriesNumber: Audible's "..., Book 1" is
// the same book, so the title without it identifies the item too.
func TestAnAudiobookIsKnownWithoutItsSeriesNumber(t *testing.T) {
	titles := func(title, subtitle string) []string {
		return AudiobookIdentity(&catalogv1alpha1.Audiobook{Status: catalogv1alpha1.AudiobookStatus{
			Metadata: &catalogv1alpha1.AudiobookMetadata{Title: title, Subtitle: subtitle},
		}}).Titles
	}
	require.Equal(t, []string{"Harry Potter and the Sorcerer's Stone, Book 1", "Harry Potter and the Sorcerer's Stone"},
		titles("Harry Potter and the Sorcerer's Stone, Book 1", ""))
	require.Equal(t, []string{"The Way of Kings, Volume 2", "The Way of Kings, Volume 2: The Stormlight Archive", "The Way of Kings"},
		titles("The Way of Kings, Volume 2", "The Stormlight Archive"))
	// An edition is another production and stays in the title; a title
	// that only ends on a number keeps it.
	require.Equal(t, []string{"Harry Potter and the Goblet of Fire (Full-Cast Edition)"}, titles("Harry Potter and the Goblet of Fire (Full-Cast Edition)", ""))
	require.Equal(t, []string{"Catch-22"}, titles("Catch-22", ""))
	require.Equal(t, []string{"Book 1"}, titles("Book 1", ""))

	// Its readers are known beside its authors, never as them: a name may
	// carry the reader after the title, and a reader identifies no book.
	id := AudiobookIdentity(&catalogv1alpha1.Audiobook{Status: catalogv1alpha1.AudiobookStatus{
		Metadata: &catalogv1alpha1.AudiobookMetadata{
			Title:     "The Hobbit",
			Authors:   []catalogv1alpha1.NamedRef{{Name: "J.R.R. Tolkien"}},
			Narrators: []string{"Andy Serkis"},
		},
	}})
	require.Equal(t, []string{"J.R.R. Tolkien"}, id.Creators)
	require.Equal(t, []string{"Andy Serkis"}, id.Narrators)
}
