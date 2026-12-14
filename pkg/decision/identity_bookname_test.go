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

package decision_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	common "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

// judgeBook is evaluateOne for a name that may not be read at all.
func judgeBook(t *testing.T, tg decision.Target, title string) decision.Decision {
	t.Helper()
	rel := common.ReleaseInfo{GUID: "x:" + title, IndexerRef: textIndexer, Title: title, Protocol: common.ProtocolTorrent}
	ds := decision.Evaluate(t.Context(), tg, identityProfile(t), &catalogue.Catalogue{}, []common.ReleaseInfo{rel}, identityOptions())
	require.Len(t, ds, 1)
	return ds[0]
}

// TestABookIsReadAgainstTheBookSearchedFor runs the names nzbgeek and
// nzb-life held on 2026-12-14 for the Full-Cast Editions of Harry Potter
// (owner: "Determine why audiobook searches for \"Harry Potter and the
// Goblet of Fire (Full-Cast Edition)\" return no results"; "The name parser
// for audiobooks/books should be as robust as movies/tv"). Before the second
// reading every one of them was refused: no shape release.Parse knows reads
// a name with no " - " and no " by ", and the one with a " by " ends inside
// its author's name.
func TestABookIsReadAgainstTheBookSearchedFor(t *testing.T) {
	rowling := []string{"J.K. Rowling"}
	fullCast := func(title string) decision.Identity {
		return decision.Identity{Titles: []string{title + " (Full-Cast Edition)"}, Creators: rowling, Year: 2026}
	}
	goblet := fullCast("Harry Potter and the Goblet of Fire")
	azkaban := fullCast("Harry Potter and the Prisoner of Azkaban")
	phoenix := fullCast("Harry Potter and the Order of the Phoenix")
	prince := fullCast("Harry Potter and the Half-Blood Prince")
	hallows := fullCast("Harry Potter and the Deathly Hallows")
	sorcerers := fullCast("Harry Potter and the Sorcerer's Stone")
	philosophers := fullCast("Harry Potter and the Philosopher's Stone")
	plainGoblet := decision.Identity{Titles: []string{"Harry Potter and the Goblet of Fire"}, Creators: rowling, Year: 2000}
	finalEmpire := decision.Identity{Titles: []string{"The Final Empire"}, Creators: []string{"Brandon Sanderson"}, Year: 2006}
	dune := decision.Identity{Titles: []string{"Dune"}, Creators: []string{"Frank Herbert"}, Year: 1965}
	it := decision.Identity{Titles: []string{"It"}, Creators: []string{"Stephen King"}, Year: 1986}
	// The Hobbit as Audible's page of Andy Serkis's reading gives it; the
	// names are what nzbgeek answered for it the same day.
	const tolkien = "J. R. R. Tolkien" //nolint:dupword // the name as Audible writes it
	hobbit := decision.Identity{Titles: []string{"The Hobbit"}, Creators: []string{tolkien}, Narrators: []string{"Andy Serkis"}, Year: 2020}

	const noAuthor = "-"
	for _, tc := range []struct {
		name   string
		id     decision.Identity
		title  string
		author string // the author the name was read to give; noAuthor for none
		refuse string // the reason's code when the name is not the item's
	}{
		// What the indexers held.
		{name: "numbered, no author", id: goblet, title: "Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]", author: noAuthor},
		{
			name: "author, title and tags joined by dots", id: azkaban, author: "J.K. Rowling",
			title: "J.K.Rowling.Harry.Potter.and.the.Prisoner.of.Azkaban.Full.Cast.Edition.2026.WEB.AAC.AUDiOBOOK-SOCiAL-AsRequested",
		},
		{
			name: "author, number and title joined by hyphens", id: phoenix, author: "J.K. Rowling",
			title: "J.K. Rowling-05-Harry Potter and the Order of the Phoenix [Full-Cast Edition] [Unabridged Audiobook] [2026]",
		},
		{name: "the title alone", id: phoenix, title: "Harry.Potter.and.the.Order.of.the.Phoenix.[Full-Cast.Edition]", author: noAuthor},
		{name: "a name cut short inside its author", id: prince, title: "6 Harry Potter and the Half-Blood Prince [Full-Cast Edition] by J.K", author: "J.K. Rowling"},
		{name: "the title alone, dotted", id: hallows, title: "Harry.Potter.and.the.Deathly.Hallows.[Full-Cast.Edition]", author: noAuthor},
		{name: "codec tags after the title", id: sorcerers, title: "Harry Potter and the Sorcerers Stone [Full-Cast Edition] EAC3-Atmos 6ch-J.K", author: noAuthor},
		{name: "an apostrophe, a file extension and a reposter", id: philosophers, title: "Harry.Potter.and.the.Philosopher's.Stone.(Full-Cast.Edition).m4b-WtF-xpost", author: noAuthor},
		{name: "an ASIN and a codec in brackets", id: philosophers, title: "Harry Potter and the Philosophers Stone [Full-Cast Edition] [B0F14RFHS6] [EC-3]", author: noAuthor},
		{
			name: "author-title with hyphenated tags", id: philosophers, author: "J.K. Rowling",
			title: "J.K.Rowling-Harry.Potter.and.the.Philosophers.Stone.Full.Cast.Edition-Audiobook-WEB-EAC3-2025-NoSpaceLeft-AsRequested",
		},
		{
			name: "tags hyphened onto the title", id: plainGoblet, author: "J.K. Rowling",
			title: "J.K. Rowling - Harry Potter And The Goblet Of Fire-17CD-Audiobook-2000-PRAXiS-xpost",
		},
		{
			name: "a collection's part, the author named before it", id: plainGoblet, author: "J.K. Rowling",
			title: "Harry.Potter.by.J.K.Rowling-The.Complete.Story.read.by.Stephen.Fry.[V0].Book.4-Harry.Potter.and.the.Goblet.of.Fire",
		},
		{name: "a number and the title in capitals", id: plainGoblet, title: "4 HARRY POTTER AND THE GOBLET OF FIRE", author: noAuthor},
		{name: "a series and its number before the title", id: finalEmpire, title: "Brandon.Sanderson.Mistborn.01.The.Final.Empire.2006.MP3-GRP", author: "Brandon Sanderson"},
		{name: "an author written as one word", id: hobbit, title: "JRRTolkien.The.Hobbit", author: tolkien},
		{name: "an abridgement cut short, hyphened onto a format", id: hobbit, title: "J.R.R.Tolkien-The.Hobbit.Unabr-FLAC.[2020]", author: tolkien},
		{name: "a lower-case stop word and tags in capitals", id: hobbit, title: "J.R.R.Tolkien.the.Hobbit.UNABR.FLAC.2020", author: tolkien},
		{name: "the item's narrator after the title", id: hobbit, title: "J.R.R.Tolkien-The.Hobbit.Andy.Serkis.2020.M4B-GRP", author: tolkien}, // mine, no indexer's

		// What stays refused.
		{name: "another reader's production", id: hobbit, title: "J.R.R.Tolkien-Lord.of.the.Rings.01-The.Hobbit.Rob.Inglis-PoF", refuse: "UnableToParse"},
		{name: "excerpts from the book", id: hobbit, title: "J.R.RTolkien.Excerpts.From.The.Hobbit", refuse: "UnableToParse"},
		{name: "a misspelt author", id: hobbit, title: "The.Hobbit-J.R.R.Tolkein.Bluefax", refuse: "UnableToParse"}, //nolint:misspell // the post's own spelling
		{name: "a collection of the series", id: hallows, title: "Harry.Potter.Audible.Full.Cast.Edition.M4B", refuse: "UnableToParse"},
		{name: "another production of the book", id: goblet, title: "4 HARRY POTTER AND THE GOBLET OF FIRE", refuse: "UnableToParse"},
		{name: "the next book", id: goblet, title: "Harry.Potter.and.the.Order.of.the.Phoenix.[Full-Cast.Edition]", refuse: "UnableToParse"},
		{name: "another author after by", id: hallows, title: "Harry Potter and the Deathly Hallows [Full-Cast Edition] by Some One", refuse: "WrongItem"},
		{name: "another name before the title", id: hallows, title: "Some.One.Harry.Potter.and.the.Deathly.Hallows.Full.Cast.Edition.2026.MP3", refuse: "UnableToParse"},
		{name: "a title that goes on is another book", id: dune, title: "Frank.Herbert.Dune.Messiah.2007.MP3", refuse: "UnableToParse"},
		{name: "a number after the title is the sequel", id: dune, title: "Frank Herbert - Dune 2 (2007) [MP3]", refuse: "WrongItem"},
		{name: "a short title needs its author", id: dune, title: "Dune.Audiobook.MP3", refuse: "UnableToParse"},
		{name: "a short title with another year needs its author", id: dune, title: "Dune.2021.Audiobook.MP3", refuse: "UnableToParse"},
		{name: "a short title with the item's year", id: dune, title: "Dune.1965.Audiobook.MP3", author: noAuthor},
		{name: "a short title with the item's year in brackets", id: hobbit, title: "The.Hobbit.Unabr.FLAC.[2020]", author: noAuthor},
		{name: "a year before a short title is not its year", id: dune, title: "1965.Dune.Audiobook.MP3", refuse: "UnableToParse"},
		{name: "a short title with its author", id: dune, title: "Frank.Herbert.Dune.2007.Audiobook.MP3", author: "Frank Herbert"},
		{name: "a one-word title inside a longer one", id: it, title: "Stephen King - It Chapter Two (2019) [MP3]", refuse: "WrongItem"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg := decision.Target{Kind: common.MediaKindAudiobook, Available: true, Identity: tc.id}
			d := judgeBook(t, tg, tc.title)
			if tc.refuse != "" {
				require.False(t, d.Approved)
				require.NotEmpty(t, d.Rejections)
				require.True(t, strings.HasPrefix(d.Rejections[0].Reason, tc.refuse+":"), "want %s, got %q", tc.refuse, d.Rejections[0].Reason)
				return
			}
			for _, r := range d.Rejections {
				require.False(t, decision.ReasonWrongItem.Of(r) || decision.ReasonUnknownItem.Of(r) || decision.ReasonUnableToParse.Of(r),
					"refused as not the item's: %s", r.Reason)
			}
			require.NotNil(t, d.Parsed)
			require.NotNil(t, d.Parsed.Book)
			require.Equal(t, tc.id.Titles[0], d.Parsed.Book.Title)
			// What the reading finds, the RSS matcher's lookup finds: the
			// title is filed under one of the leads the name gives.
			require.Positive(t, decision.BookNameTitle(tg, tc.title))
			require.Contains(t, decision.BookNameLeads(tc.title), decision.BookTitleLead(tc.id.Titles[0]))
			if tc.author == noAuthor {
				require.True(t, d.Parsed.Book.NoAuthor)
				require.Empty(t, d.Parsed.Book.Author)
				return
			}
			require.False(t, d.Parsed.Book.NoAuthor)
			require.Equal(t, tc.author, d.Parsed.Book.Author)
		})
	}
}

// TestABookReadAgainstItsSearchKeepsWhatItsNameSays: the second reading
// takes the title and the author from the item and everything else from the
// name, as release.Parse reads them.
func TestABookReadAgainstItsSearchKeepsWhatItsNameSays(t *testing.T) {
	tg := decision.Target{Kind: common.MediaKindAudiobook, Available: true, Identity: decision.Identity{
		Titles: []string{"Harry Potter and the Order of the Phoenix (Full-Cast Edition)"}, Creators: []string{"J.K. Rowling"},
	}}
	d := evaluateOne(t, tg, "J.K. Rowling-05-Harry Potter and the Order of the Phoenix [Full-Cast Edition] [Unabridged Audiobook] [2026]", textIndexer, nil)
	require.NotNil(t, d.Parsed)
	require.Equal(t, 2026, d.Parsed.Year)
	require.True(t, d.Parsed.Book.Unabridged)
	require.Equal(t, "Unknown Audio", d.Parsed.Quality.Name)
	require.Equal(t, common.ReleaseTypeBook, d.Parsed.ReleaseType)

	d = evaluateOne(t, tg, "Harry.Potter.and.the.Order.of.the.Phoenix.(Full-Cast.Edition).m4b-WtF-xpost", textIndexer, nil)
	require.NotNil(t, d.Parsed)
	require.Equal(t, "M4B", d.Parsed.Quality.Name)
	require.Equal(t, "M4B", d.Parsed.Book.Format)

	hobbit := decision.Target{Kind: common.MediaKindAudiobook, Available: true, Identity: decision.Identity{
		Titles: []string{"The Hobbit"}, Creators: []string{"J.R.R. Tolkien"},
	}}
	d = evaluateOne(t, hobbit, "J.R.R.Tolkien-The.Hobbit.Unabr-FLAC.[2020]", textIndexer, nil)
	require.NotNil(t, d.Parsed)
	require.Equal(t, "FLAC", d.Parsed.Quality.Name)
	require.True(t, d.Parsed.Book.Unabridged)
	require.Equal(t, 2020, d.Parsed.Year)

	// An ebook search reads the same way, with its own unknown quality.
	book := tg
	book.Kind = common.MediaKindBook
	d = evaluateOne(t, book, "Harry.Potter.and.the.Order.of.the.Phoenix.[Full-Cast.Edition]", textIndexer, nil)
	require.NotNil(t, d.Parsed)
	require.Equal(t, "Unknown Text", d.Parsed.Quality.Name)
}

// TestABookIsFiledUnderALeadItsNameGives: BookTitleLead is what an item is
// indexed under and BookNameLeads what a release's name is looked up by
// (the RSS matcher's matchBookNamed), so a title written out in a name must
// be filed under one of that name's leads however either is spaced.
func TestABookIsFiledUnderALeadItsNameGives(t *testing.T) {
	for title, lead := range map[string]string{
		"The Hobbit": "hobbit",
		"Dune":       "dune",
		"It":         "it",
		"Harry Potter and the Goblet of Fire (Full-Cast Edition)": "harryp",
		"Full-Cast": "fullca",
		"Catch-22":  "catch2",
		"The":       "", // stop words alone: no name's words spell it
		"!!!":       "",
	} {
		require.Equal(t, lead, decision.BookTitleLead(title), title)
	}
	for _, tc := range []struct{ name, title string }{
		{"JRRTolkien.The.Hobbit", "The Hobbit"},
		{"Dune.1965.Audiobook.MP3", "Dune"},
		{"Stephen King - It (1986) [MP3]", "It"},
		{"Some.Full.Cast.2026.MP3", "Full-Cast"}, // one word in the title, two in the name
		{"Joseph Heller - Catch 22 [M4B]", "Catch-22"},
		{"Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]", "Harry Potter and the Goblet of Fire (Full-Cast Edition)"},
	} {
		require.Contains(t, decision.BookNameLeads(tc.name), decision.BookTitleLead(tc.title), tc.name)
	}
	// A name gives few leads: one or two for each of its words.
	leads := decision.BookNameLeads("J.K.Rowling.Harry.Potter.and.the.Prisoner.of.Azkaban.Full.Cast.Edition.2026.WEB.AAC.AUDiOBOOK-SOCiAL-AsRequested")
	require.LessOrEqual(t, len(leads), 30, "%v", leads)
	require.Empty(t, decision.BookNameLeads(""))
}
