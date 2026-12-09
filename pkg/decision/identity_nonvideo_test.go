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
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	common "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

// nonVideoCase is one row of a non-video identity table. Only the identity
// verdict is asserted: identityProfile is a video profile, so a non-video
// release is rejected on quality whatever its identity, and assertIdentity
// looks at the identity check's rejections alone.
type nonVideoCase struct {
	name     string
	identity *decision.Identity // nil means the table's default
	title    string
	want     string // "" = no identity rejection, else the Reason code
	detail   string
}

func runNonVideo(t *testing.T, kind common.MediaKind, def decision.Identity, cases []nonVideoCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := def
			if tc.identity != nil {
				id = *tc.identity
			}
			tg := decision.Target{Kind: kind, Available: true, Identity: id}
			assertIdentity(t, evaluateOne(t, tg, tc.title, textIndexer, nil), tc.want, tc.detail)
		})
	}
}

// TestIdentityAlbum is Lidarr's rule: the artist is one of the item's, the
// album title is the item's, and the year is within five years.
func TestIdentityAlbum(t *testing.T) {
	kindOfBlue := decision.Identity{Titles: []string{"Kind of Blue"}, Creators: []string{"Miles Davis"}, Year: 1959}
	chk := decision.Identity{Titles: []string{"Wallop"}, Creators: []string{"!!!", "Chk Chk Chk"}, Year: 2019}
	onlySymbols := decision.Identity{Titles: []string{"Wallop"}, Creators: []string{"!!!"}, Year: 2019}
	noArtist := decision.Identity{Titles: []string{"Kind of Blue"}, Year: 1959}
	// Kind of Blue's release group carries a 1997 Legacy remaster and an
	// undated release; Lidarr's AlbumYearMatcher accepts a release within a
	// year of any edition the album accepts.
	withEditions := kindOfBlue
	withEditions.EditionYears = []int{1959, 0, 1997}

	runNonVideo(t, common.MediaKindAlbum, kindOfBlue, []nonVideoCase{
		{name: "the album", title: "Miles Davis - Kind of Blue (1959) [FLAC]"},
		{name: "a reissue within five years", title: "Miles Davis - Kind of Blue (1964) [FLAC]"},
		{name: "a reissue beyond five years", title: "Miles Davis - Kind of Blue (1997) [FLAC]", want: "WrongItem", detail: "release year 1997 is more than 5 years from the item's 1959"},
		{name: "a dated remaster edition", identity: &withEditions, title: "Miles Davis - Kind of Blue (1997) [FLAC]"},
		{name: "a year either side of a dated edition", identity: &withEditions, title: "Miles Davis - Kind of Blue (1998) [FLAC]"},
		{name: "near no edition and beyond five years", identity: &withEditions, title: "Miles Davis - Kind of Blue (2009) [FLAC]", want: "WrongItem", detail: "release year 2009 is more than 5 years from the item's 1959, and is not within 1 year of any of its 2 dated edition(s)"},
		{name: "another album by the artist", title: "Miles Davis - Sketches of Spain (1960) [FLAC]", want: "WrongItem", detail: `release album title "Sketches of Spain" matches none of the item's 1 known titles (primary "Kind of Blue")`},
		{name: "the same title by another artist", title: "John Coltrane - Kind of Blue (1959) [FLAC]", want: "WrongItem", detail: `release artist "John Coltrane" matches none of the item's 1 known artists (primary "Miles Davis")`},
		{name: "a featured artist credit names the artist", title: "Miles Davis feat. John Coltrane - Kind of Blue (1959) [FLAC]"},
		{name: "an artist known by an alias", identity: &chk, title: "Chk Chk Chk - Wallop (2019) [FLAC]"},
		{name: "an unreadable artist fails closed", identity: &chk, title: "!!! - Wallop (2019) [FLAC]", want: "UnknownItem", detail: `release artist "!!!" has nothing the comparison can read`},
		{name: "an item artist with nothing readable fails closed", identity: &onlySymbols, title: "Chk Chk Chk - Wallop (2019) [FLAC]", want: "UnknownItem", detail: `none of the item's artists (primary "!!!") has anything the comparison can read`},
		{name: "a readable mismatch beats an unreadable half", title: "!!! - Sketches of Spain (1960) [FLAC]", want: "WrongItem", detail: `release album title "Sketches of Spain"`},
		{name: "an item with no artist yet identifies nothing", identity: &noArtist, title: "Miles Davis - Kind of Blue (1959) [FLAC]", want: "UnknownItem", detail: "the item has no artist yet"},
	})
}

// TestIdentityBook is Readarr's rule for a book and an audiobook: the author
// is one of the item's and the title is the item's; no year.
func TestIdentityBook(t *testing.T) {
	dune := decision.Identity{Titles: []string{"Dune"}, Creators: []string{"Frank Herbert"}, Year: 1965}
	goodOmens := decision.Identity{Titles: []string{"Good Omens"}, Creators: []string{"Terry Pratchett", "Neil Gaiman"}}
	noTitle := decision.Identity{Creators: []string{"Frank Herbert"}}

	cases := []nonVideoCase{
		{name: "the book", title: "Frank Herbert - Dune (1965) [EPUB]"},
		{name: "a later edition's year is not checked", title: "Frank Herbert - Dune (2005) [EPUB]"},
		{name: "the author filed Last, First", title: "Herbert, Frank - Dune (1965) [EPUB]"},
		{name: "another book by the author", title: "Frank Herbert - Dune Messiah (1969) [EPUB]", want: "WrongItem", detail: `release title "Dune Messiah" matches none of the item's 1 known titles (primary "Dune")`},
		{name: "the same title by another author", title: "Brian Herbert - Dune (1965) [EPUB]", want: "WrongItem", detail: `release author "Brian Herbert" matches none of the item's 1 known authors (primary "Frank Herbert")`},
		{name: "a co-written book names one of its authors", identity: &goodOmens, title: "Neil Gaiman & Terry Pratchett - Good Omens (1990) [EPUB]"},
		{name: "an item with no title yet identifies nothing", identity: &noTitle, title: "Frank Herbert - Dune (1965) [EPUB]", want: "UnknownItem", detail: "the item has no title yet"},
	}
	t.Run("book", func(t *testing.T) { runNonVideo(t, common.MediaKindBook, dune, cases) })
	t.Run("audiobook", func(t *testing.T) {
		runNonVideo(t, common.MediaKindAudiobook, dune, append(cases,
			nonVideoCase{name: "the narrator form", title: "Dune - Frank Herbert {Scott Brick} [ASIN B002V8KZ1A] [M4B]"},
			nonVideoCase{name: "the narrator form, another book", title: "Children of Dune - Frank Herbert {Scott Brick} [ASIN B002V8KZ1B] [M4B]", want: "WrongItem", detail: `release title "Children of Dune"`},
		))
	})
}

// TestIdentityBookAsIndexersNameIt: the titles nzb-life and nzbgeek answered
// a search for Camus's The Stranger and The Fall with (talos, 2026-12-01),
// against each book's identity as search.BookIdentity builds it (its
// title, its editions' titles, the author's name and sort name). Every one
// was refused as unparsable. A release naming the book first is read the
// other way round, and is the book only when both halves agree.
func TestIdentityBookAsIndexersNameIt(t *testing.T) {
	stranger := decision.Identity{Titles: []string{"Stranger", "The Stranger", "The Outsider"}, Creators: []string{"Albert Camus", "Camus, Albert"}}
	fall := decision.Identity{Titles: []string{"The Fall", "The fall, & Exile and the kingdom."}, Creators: []string{"Albert Camus", "Camus, Albert"}}

	cases := []nonVideoCase{
		{name: "a scene name", title: "Albert.Camus.-.The.Stranger.2012.Retail.EPUB.eBook-BitBook"},
		{name: "a reposted scene name", title: "Albert.Camus.-.The.Stranger.2012.Retail.EPUB.eBook-BitBook-xpost"},
		{name: "Last, First and no tags", title: "Camus, Albert - The Stranger"},
		{name: "the book named first", title: "The stranger - Albert Camus"},
		{name: "an alternate title and tags in groups", title: "Albert Camus - The Stranger (The Outsider) (retail) (epub)"},
		{name: "the other book, named first", title: "The Fall - Albert Camus", want: "WrongItem", detail: `release author "The Fall" matches none of the item's 2 known authors`},
		{name: "the author's other book", title: "Albert Camus - The Plague (retail) (epub)", want: "WrongItem", detail: `release title "The Plague" matches none of the item's 3 known titles`},
		{name: "the book named first by another author", title: "The Stranger - Harlan Coben", want: "WrongItem", detail: `release author "The Stranger"`},
		{name: "the fall's scene name", identity: &fall, title: "Albert.Camus.-.The.Fall.2012.RETAIL.EPUB.eBook-CTO-xpost"},
		{name: "the fall's tags in groups", identity: &fall, title: "Albert Camus - The Fall (retail) (epub)"},
	}
	t.Run("book", func(t *testing.T) { runNonVideo(t, common.MediaKindBook, stranger, cases) })
	t.Run("audiobook", func(t *testing.T) { runNonVideo(t, common.MediaKindAudiobook, stranger, cases) })
}

// TestIdentityAudiobookTitleByAuthor: a release that names the book
// "Title by Author" (talos, 2026-12-08: the search for the Full-Cast Edition
// of Harry Potter and the Chamber of Secrets refused this release as
// unparsable, twice), against the audiobook's identity as
// identity.Audiobook builds it from talos's metadata: its title, with the
// edition in it, and its author. The edition in brackets is part of the
// title, so a release without it is another production of the book.
func TestIdentityAudiobookTitleByAuthor(t *testing.T) {
	fullCast := decision.Identity{
		Titles:   []string{"Harry Potter and the Chamber of Secrets (Full-Cast Edition)"},
		Creators: []string{"J.K. Rowling"},
	}
	runNonVideo(t, common.MediaKindAudiobook, fullCast, []nonVideoCase{
		{name: "the release talos refused", title: "Harry.Potter.and.the.Chamber.of.Secrets.(Full-Cast.Edition).by.J.K..Rowling.2025.Audiobook.[M4b]-xpost"},
		{name: "spaced, read by its cast", title: "Harry Potter and the Chamber of Secrets (Full-Cast Edition) by J.K. Rowling, narrated by Hugh Laurie [M4B]"},
		{
			name: "the single-narrator production", title: "Harry.Potter.and.the.Chamber.of.Secrets.by.J.K..Rowling.2015.Audiobook.[M4b]-xpost",
			want: "WrongItem", detail: `release title "Harry Potter and the Chamber of Secrets" matches none of the item's 1 known titles`,
		},
		{
			name: "the next book", title: "Harry.Potter.and.the.Prisoner.of.Azkaban.(Full-Cast.Edition).by.J.K..Rowling.2025.Audiobook.[M4b]-xpost",
			want: "WrongItem", detail: `release title "Harry Potter and the Prisoner of Azkaban" matches none`,
		},
		{
			name: "another author", title: "Harry.Potter.and.the.Chamber.of.Secrets.(Full-Cast.Edition).by.Some.One.2025.Audiobook.[M4b]",
			want: "WrongItem", detail: `release author "Some One" matches none of the item's 1 known authors`,
		},
	})

	// The whole decision, as the automatic search made it on talos: the
	// built-in audiobook profile, the release as nzb-life listed it.
	cat := catalogue.LoadedCatalogue()
	profiles, errs := quality.BuiltinProfiles(cat)
	require.Empty(t, errs)
	profile, ok := profiles["audiobook"]
	require.True(t, ok)
	rel := common.ReleaseInfo{
		GUID: "nzb-life:chamber", IndexerRef: "nzb-life", Protocol: common.ProtocolUsenet, SizeBytes: 568189937,
		Title: "Harry.Potter.and.the.Chamber.of.Secrets.(Full-Cast.Edition).by.J.K..Rowling.2025.Audiobook.[M4b]-xpost",
	}
	tg := decision.Target{Kind: common.MediaKindAudiobook, Available: true, Identity: fullCast}
	ds := decision.Evaluate(context.Background(), tg, profile, cat, []common.ReleaseInfo{rel},
		decision.Options{ProtocolsEnabled: map[string]bool{"usenet": true}})
	require.Len(t, ds, 1)
	require.True(t, ds[0].Approved, "rejected: %v", ds[0].Rejections)
	require.Equal(t, "M4B", ds[0].Parsed.Quality.Name)
}

// TestIdentityIssue is Mylar's rule: the series is the issue's comic, the
// issue number is the issue's, and the year is within one of its cover year.
func TestIdentityIssue(t *testing.T) {
	batman50 := decision.Identity{Titles: []string{"Batman"}, Issue: "50", Year: 2018}
	onePiece := decision.Identity{Titles: []string{"One Piece"}, Issue: "1088", Year: 2023}
	noNumber := decision.Identity{Titles: []string{"Batman"}, Year: 2018}
	decimal := decision.Identity{Titles: []string{"Batman"}, Issue: "50.50", Year: 2018}

	runNonVideo(t, common.MediaKindIssue, batman50, []nonVideoCase{
		{name: "the issue, zero-padded", title: "Batman 050 (2018) (Digital) (Zone-Empire).cbr"},
		{name: "a year either side of the cover year", title: "Batman 050 (2019).cbz"},
		{name: "two years off the cover year", title: "Batman 050 (2016).cbz", want: "WrongItem", detail: "release year 2016 is more than 1 year from the item's 2018"},
		{name: "the next issue", title: "Batman 051 (2018).cbz", want: "WrongItem", detail: "release is issue 051, the item is issue 50"},
		{name: "a fractional item number is not the whole one", identity: &decimal, title: "Batman 050 (2018).cbz", want: "WrongItem", detail: "release is issue 050, the item is issue 50.50"},
		{name: "the same number of another series", title: "Superman 050 (2018).cbz", want: "WrongItem", detail: `release series "Superman" matches none of the item's 1 known titles (primary "Batman")`},
		{name: "a manga chapter", identity: &onePiece, title: "One Piece v107 c1088 (2023).cbz"},
		{name: "another manga chapter", identity: &onePiece, title: "One Piece v107 c1089 (2023).cbz", want: "WrongItem", detail: "release is issue 1089, the item is issue 1088"},
		{name: "an item with no number identifies nothing", identity: &noNumber, title: "Batman 050 (2018).cbz", want: "UnknownItem", detail: "the item has no issue number"},
		{name: "a wrong series beats a missing number", identity: &noNumber, title: "Superman 050 (2018).cbz", want: "WrongItem", detail: `release series "Superman"`},
	})
}

// TestIdentityComicVolume is the Comic key's volume search (2026-11-10
// design D10): any issue of the comic's series is approved, whatever its
// number or year, another series is wrong, and a Comic target that is not a
// volume search still identifies nothing.
func TestIdentityComicVolume(t *testing.T) {
	batman := decision.Identity{Titles: []string{"Batman"}, Year: 2016, SeasonSearch: true}
	notAVolume := decision.Identity{Titles: []string{"Batman"}, Year: 2016}

	runNonVideo(t, common.MediaKindComic, batman, []nonVideoCase{
		{name: "an issue of the series", title: "Batman 050 (2018) (Digital) (Zone-Empire).cbr"},
		{name: "another issue, years on", title: "Batman 101 (2021).cbz"},
		{name: "a manga chapter of the series", title: "Batman v03 c012 (2017).cbz"},
		{name: "another series", title: "Superman 050 (2018).cbz", want: "WrongItem", detail: `release series "Superman" matches none of the item's 1 known titles (primary "Batman")`},
		{name: "a comic target outside its volume search", identity: &notAVolume, title: "Batman 050 (2018).cbz", want: "UnknownItem", detail: "no identity rule"},
	})
}

// TestExportedKeysAreTheIdentityChecksOwn pins the two helpers the RSS
// matcher keys its lookups by to what the identity check compares.
func TestExportedKeysAreTheIdentityChecksOwn(t *testing.T) {
	for in, want := range map[string]string{"050": "50", "50.0": "50", "12.50": "12.5", "0": "0", "Annual 1": "annual1", "12.HU": "12hu"} {
		if got := decision.IssueNumberKey(in); got != want {
			t.Errorf("IssueNumberKey(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string][]string{
		"Stephen King & Peter Straub": {"Stephen King", "Peter Straub"},
		"Artist feat. Guest":          {"Artist", "Guest"},
		"Gaiman, Pratchett":           {"Gaiman", "Pratchett"},
		"Simon and Garfunkel":         {"Simon", "Garfunkel"},
		"Radiohead":                   {"Radiohead"},
		"":                            {},
	} {
		got := decision.CoCredits(in)
		if len(got) != len(want) {
			t.Errorf("CoCredits(%q) = %q, want %q", in, got, want)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("CoCredits(%q) = %q, want %q", in, got, want)
			}
		}
	}
}
