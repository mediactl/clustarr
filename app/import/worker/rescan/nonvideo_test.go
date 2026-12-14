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

package rescan_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/worker/rescan"
)

const root = "/data/media/lib"

// verdict is the part of an ItemMatch a table row asserts on.
type verdict struct {
	name string // matched item; "" when unmatched
	code string // reason code when unmatched
}

func check(t *testing.T, got rescan.ItemMatch, want verdict) {
	t.Helper()
	if want.name != "" {
		assert.False(t, got.Unmatched, "want a match, got %s: %s", got.Code, got.Reason)
		assert.Equal(t, want.name, got.Ref.Name)
		return
	}
	assert.True(t, got.Unmatched, "the scanner never guesses: want unmatched, got %s/%s", got.Ref.Kind, got.Ref.Name)
	assert.Equal(t, want.code, got.Code)
	assert.NotEmpty(t, got.Reason, "an unmatched file must carry a reason")
}

func TestMatchAlbum(t *testing.T) {
	okc := rescan.AlbumCandidate{Name: "ok-computer", Title: "OK Computer", Year: 1997, ArtistNames: []string{"Radiohead"}}
	kida := rescan.AlbumCandidate{Name: "kid-a", Title: "Kid A", Year: 2000, ArtistNames: []string{"Radiohead"}}
	cands := []rescan.AlbumCandidate{okc, kida}

	for _, tc := range []struct {
		desc  string
		rel   string
		cands []rescan.AlbumCandidate
		want  verdict
	}{
		{"pkg/naming layout", "Radiohead/OK Computer (1997)/01 - Airbag.flac", cands, verdict{name: "ok-computer"}},
		{"disc subfolder", "Radiohead/OK Computer (1997)/CD1/01 - Airbag.flac", cands, verdict{name: "ok-computer"}},
		{"folder without a year", "Radiohead/Kid A/01.flac", cands, verdict{name: "kid-a"}},
		{"release-shaped album folder", "Radiohead/Radiohead - OK Computer (1997) [FLAC]/01.flac", cands, verdict{name: "ok-computer"}},
		{"cleaned punctuation and case", "radiohead/ok computer! (1997)/01.flac", cands, verdict{name: "ok-computer"}},
		{"an artist folder's mbid token is set aside", "Radiohead [mbid-a74b1b7f-71a5-4011-9441-d0b5e4122711]/Kid A/01.flac", cands, verdict{name: "kid-a"}},

		// Every "must not match" case.
		{"wrong year", "Radiohead/OK Computer (1998)/01.flac", cands, verdict{code: rescan.CodeNoMatch}},
		{"right album, wrong artist", "Radiohed/OK Computer (1997)/01.flac", cands, verdict{code: rescan.CodeNoMatch}},
		{"unknown album", "Radiohead/Amnesiac (2001)/01.flac", cands, verdict{code: rescan.CodeNoMatch}},
		// D17: a flat artist folder is attributed by its tags; with none
		// and no album folder it keeps the layout reason.
		{"a flat file with no tags", "Radiohead/01 - Airbag.flac", cands, verdict{code: rescan.CodeUnrecognisedLayout}},
		{"a file at the root names no artist", "01 - Airbag.flac", cands, verdict{code: rescan.CodeUnrecognisedLayout}},
		{
			"two albums share the names", "Radiohead/OK Computer/01.flac",
			[]rescan.AlbumCandidate{okc, {Name: "ok-computer-oknotok", Title: "OK Computer", ArtistNames: []string{"Radiohead"}}},
			verdict{code: rescan.CodeAmbiguousTitle},
		},
		{
			"artist has no metadata yet", "Radiohead/OK Computer (1997)/01.flac",
			[]rescan.AlbumCandidate{{Name: "ok-computer", Title: "OK Computer"}},
			verdict{code: rescan.CodeNoMatch},
		},
		{"no albums at all", "Radiohead/OK Computer (1997)/01.flac", nil, verdict{code: rescan.CodeNoMatch}},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			check(t, rescan.MatchAlbum(filepath.Join(root, tc.rel), tc.rel, nil, tc.cands), tc.want)
		})
	}

	t.Run("declared folder decides without names", func(t *testing.T) {
		declared := rescan.AlbumCandidate{Name: "renamed", Path: filepath.Join(root, "Whatever", "Folder")}
		got := rescan.MatchAlbum(filepath.Join(root, "Whatever/Folder/01.flac"), "Whatever/Folder/01.flac", nil,
			[]rescan.AlbumCandidate{okc, declared})
		check(t, got, verdict{name: "renamed"})
		assert.Equal(t, commonv1.MediaKindAlbum, got.Ref.Kind)
	})
}

// A track is attributed by its tags whatever the folder depth (2026-11-10
// design D17): the release-group id, then a release id of the group, then
// the album folder, then the ALBUM tag, each against the albums of the
// artist the first segment names.
func TestMatchAlbumByTags(t *testing.T) {
	const (
		okcGroup  = "b1392450-e666-3926-a536-22c65f834433"
		kidaGroup = "a9b4dbb3-4ea8-3a4a-9a5e-48e5c0a0dc3f"
		kidaUK    = "0ccbfe86-7d4c-4c1b-8b1c-97ec3d7d5e6b" // a release of Kid A's group
	)
	okc := rescan.AlbumCandidate{
		Name: "ok-computer", Title: "OK Computer", Year: 1997, ArtistNames: []string{"Radiohead"},
		ReleaseGroupID: okcGroup, ReleaseIDs: []string{"0b6b4ba0-d36f-47bd-b4ea-6a5b91842d29"},
	}
	kida := rescan.AlbumCandidate{
		Name: "kid-a", Title: "Kid A", Year: 2000, ArtistNames: []string{"Radiohead"},
		ReleaseGroupID: kidaGroup, ReleaseIDs: []string{"5b2c8c7d-2d1e-4d22-9b0a-3b2d7a5a6f01", kidaUK},
	}
	// Another artist's album of Kid A's title: never a candidate for a
	// file in Radiohead's folder.
	cover := rescan.AlbumCandidate{Name: "kid-a-cover", Title: "Kid A", ArtistNames: []string{"Somebody Else"}, ReleaseGroupID: "x"}
	cands := []rescan.AlbumCandidate{okc, kida, cover}

	for _, tc := range []struct {
		desc string
		rel  string
		tags *commonv1.MediaTags
		want verdict
	}{
		{"the release-group id", "Radiohead/track.flac", &commonv1.MediaTags{MusicBrainzReleaseGroupID: kidaGroup}, verdict{name: "kid-a"}},
		{
			"the release-group id before the album folder", "Radiohead/OK Computer (1997)/track.flac",
			&commonv1.MediaTags{MusicBrainzReleaseGroupID: kidaGroup},
			verdict{name: "kid-a"},
		},
		{"a release id of the group", "Radiohead/track.flac", &commonv1.MediaTags{MusicBrainzReleaseID: kidaUK}, verdict{name: "kid-a"}},
		{
			"ids naming no album pass to the next rule", "Radiohead/OK Computer/track.flac",
			&commonv1.MediaTags{MusicBrainzReleaseGroupID: "unknown", MusicBrainzReleaseID: "unknown"},
			verdict{name: "ok-computer"},
		},
		{"the album folder", "Radiohead/OK Computer (1997)/track.flac", &commonv1.MediaTags{Title: "Airbag"}, verdict{name: "ok-computer"}},
		{"the ALBUM tag in a flat folder", "Radiohead/03 - Exit Music.flac", &commonv1.MediaTags{Album: "OK Computer"}, verdict{name: "ok-computer"}},
		{
			"the ALBUM tag when the album folder names nothing", "Radiohead/Rips/01.flac",
			&commonv1.MediaTags{Album: "Kid A"},
			verdict{name: "kid-a"},
		},
		{"the tag's year agrees", "Radiohead/01.flac", &commonv1.MediaTags{Album: "Kid A", Date: "2000-10-02"}, verdict{name: "kid-a"}},
		{
			// DATE is its own release's: a reissue's, an iTunes remaster's.
			"a reissue's date is after the album's first release", "Radiohead/01.flac",
			&commonv1.MediaTags{Album: "Kid A", Date: "2009-08-25"},
			verdict{name: "kid-a"},
		},

		{
			"a date before the album's first release contradicts", "Radiohead/01.flac", &commonv1.MediaTags{Album: "Kid A", Date: "1998"},
			verdict{code: rescan.CodeNoChild},
		},
		{
			// A tag dates a pre-release or leak a year early (talos,
			// 2026-11-16: K Camp's Float 2 London, 2023 against 2024-01-12).
			"a date a year before the album's first release is its", "Radiohead/01.flac", &commonv1.MediaTags{Album: "Kid A", Date: "1999"},
			verdict{name: "kid-a"},
		},
		{
			"an ALBUM tag the artist has no album of", "Radiohead/01.flac", &commonv1.MediaTags{Album: "I Might Be Wrong"},
			verdict{code: rescan.CodeNoChild},
		},
		{
			"another artist's release-group id", "Radiohead/01.flac", &commonv1.MediaTags{MusicBrainzReleaseGroupID: "x"},
			verdict{code: rescan.CodeUnrecognisedLayout},
		},
		{"tags naming no album, no album folder", "Radiohead/01.flac", &commonv1.MediaTags{Title: "Airbag"}, verdict{code: rescan.CodeUnrecognisedLayout}},
		{"no tags, no album folder", "Radiohead/01.flac", nil, verdict{code: rescan.CodeUnrecognisedLayout}},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			check(t, rescan.MatchAlbum(filepath.Join(root, tc.rel), tc.rel, tc.tags, cands), tc.want)
		})
	}

	t.Run("an ALBUM tag no album has names it", func(t *testing.T) {
		got := rescan.MatchAlbum(filepath.Join(root, "Radiohead/01.flac"), "Radiohead/01.flac",
			&commonv1.MediaTags{Album: "I Might Be Wrong"}, cands)
		assert.Contains(t, got.Reason, `no album of Radiohead is titled "I Might Be Wrong"`)
	})
	t.Run("a date before the album's first release says so", func(t *testing.T) {
		got := rescan.MatchAlbum(filepath.Join(root, "Radiohead/01.flac"), "Radiohead/01.flac",
			&commonv1.MediaTags{Album: "Kid A", Date: "1998"}, cands)
		assert.Contains(t, got.Reason, `the album of Radiohead titled "Kid A" was first released after 1998`)
		assert.Equal(t, []string{"kid-a"}, got.Candidates)
	})
	t.Run("albums sharing a title are told apart by the first release's year", func(t *testing.T) {
		hits90 := rescan.AlbumCandidate{Name: "hits-1990", Title: "Greatest Hits", Year: 1990, ArtistNames: []string{"Queen"}}
		hits05 := rescan.AlbumCandidate{Name: "hits-2005", Title: "Greatest Hits", Year: 2005, ArtistNames: []string{"Queen"}}
		both := []rescan.AlbumCandidate{hits90, hits05}
		for date, want := range map[string]verdict{
			"2005-03-01": {name: "hits-2005"},               // the later album's first release
			"1995":       {name: "hits-1990"},               // only the earlier album was out
			"2011":       {code: rescan.CodeAmbiguousTitle}, // a reissue of either
			"":           {code: rescan.CodeAmbiguousTitle}, // no date
			"1980":       {code: rescan.CodeNoChild},        // before both
		} {
			check(t, rescan.MatchAlbum(filepath.Join(root, "Queen/01.flac"), "Queen/01.flac",
				&commonv1.MediaTags{Album: "Greatest Hits", Date: date}, both), want)
		}
	})
	t.Run("a name CleanTitle empties is its own folder's and tag's", func(t *testing.T) {
		utada := rescan.AlbumCandidate{Name: "hatsukoi", Title: "初恋", ArtistNames: []string{"宇多田ヒカル"}}
		check(t, rescan.MatchAlbum(filepath.Join(root, "宇多田ヒカル/01.flac"), "宇多田ヒカル/01.flac",
			&commonv1.MediaTags{Album: "初恋"}, []rescan.AlbumCandidate{utada}), verdict{name: "hatsukoi"})
		check(t, rescan.MatchAlbum(filepath.Join(root, "宇多田ヒカル/初恋/01.flac"), "宇多田ヒカル/初恋/01.flac",
			nil, []rescan.AlbumCandidate{utada}), verdict{name: "hatsukoi"})
		bang := rescan.AlbumCandidate{Name: "myth-takes", Title: "Myth Takes", ArtistNames: []string{"!!!"}}
		check(t, rescan.MatchAlbum(filepath.Join(root, "!!!/01.flac"), "!!!/01.flac",
			&commonv1.MediaTags{Album: "Myth Takes"}, []rescan.AlbumCandidate{bang}), verdict{name: "myth-takes"})
	})
	// talos, 2026-11-16: 230 of 386 files whose ALBUM tag named no album
	// spelled an existing one loosely or named an edition of it.
	t.Run("an album title spelled loosely or naming an edition is the album's", func(t *testing.T) {
		al := func(name, title string) rescan.AlbumCandidate {
			return rescan.AlbumCandidate{Name: name, Title: title, ArtistNames: []string{"X"}}
		}
		cands := []rescan.AlbumCandidate{
			al("naughty", "19 Naughty III"), al("nappiness", "Love, Peace and Nappiness"), al("motor", "Motor Booty Affair"),
			al("nonetheless", "Nonetheless"), al("yellow", "Yellow Tape 2"), al("kool", "Still Kool"), al("siren", "Siren"),
			al("skylarking", "Skylarking"), al("platinum", "Already Platinum"), al("rare", "RARE Family"),
			al("bodytalk", "Body Talk Pt. 1"), al("fearless", "Fearless"), al("fearless-tv", "Fearless (Taylor's Version)"),
			al("sremm", "SremmLife 2"),
			al("being-there", "Being There"), al("sky-blue-sky", "Sky Blue Sky"), al("flesh", "Flesh + Blood"),
			al("ego-remixes", "Age of the Ego: The Remixes"), al("ego", "Age of the Ego"), al("boss", "Boss of All Bosses"),
			al("late-nite", "Late Nite Tip"),
			al("electronica", "Electronica 2: The Heart of Noise"),
			{Name: "evolution", Title: "Ciara: The Evolution", ArtistNames: []string{"X", "Ciara"}},
			// A release of the group under its own title (talos, 2026-11-16).
			{Name: "f1", Title: "F-1 Trillion", ArtistNames: []string{"X"}, ReleaseTitles: []string{"F‐1 Trillion: Long Bed"}},
			{Name: "boat", Title: "Lil Boat 3", ArtistNames: []string{"X"}, ReleaseTitles: []string{"Lil Boat 3.5"}},
		}
		for album, want := range map[string]verdict{
			"19NaughtyIII":                            {name: "naughty"},
			"Love, Peace & Nappiness":                 {name: "nappiness"},
			"Motor-Booty Affair":                      {name: "motor"},
			"Nonetheless (Expanded Edition)":          {name: "nonetheless"},
			"Yellow Tape 2 Deluxe":                    {name: "yellow"},
			"Still Kool CD":                           {name: "kool"},
			"Siren (2015 SHM-SACD)":                   {name: "siren"},
			"Skylarking (Corrected Polarity Edition)": {name: "skylarking"},
			"Already Platinum: Reloaded":              {name: "platinum"},
			"RARE Family (Reloaded)":                  {name: "rare"},
			"Body Talk Pt.1 CD":                       {name: "bodytalk"},
			"Fearless (Taylor's Version)":             {name: "fearless-tv"},
			"Fearless (Platinum Edition)":             {name: "fearless"},
			"SremmLife II":                            {name: "sremm"},
			"F-1 Trillion: Long Bed":                  {name: "f1"},
			"Lil Boat 3.5":                            {name: "boat"},
			// talos, 2026-11-16, the second full scan's leftovers.
			"Being There  (Reprise LP)":                                      {name: "being-there"},
			"Sky Blue Sky  (180g 24/96)":                                     {name: "sky-blue-sky"},
			"Flesh and Blood CD":                                             {name: "flesh"},
			"Age Of The Ego (Remixes)":                                       {name: "ego-remixes"},
			"Age Of The Ego (Instrumental)":                                  {code: rescan.CodeNoChild},
			"Late Nite Tip / Hit 'Em":                                        {name: "late-nite"},
			"Electronica 2- The Heart of Noise [88875196672]":                {name: "electronica"},
			"The Evolution (Proper)":                                         {name: "evolution"},
			"Boss Of All Bosses Chopped & Screwed By Michael \"5000\" Watts": {name: "boss"},
			// Another recording is never an edition of the studio album.
			"Siren (Live Edition)":      {code: rescan.CodeNoChild},
			"Siren (Remixes)":           {code: rescan.CodeNoChild},
			"Skylarking - Instrumental": {code: rescan.CodeNoChild},
			"Deluxe":                    {code: rescan.CodeNoChild},
		} {
			t.Run(album, func(t *testing.T) {
				check(t, rescan.MatchAlbum(filepath.Join(root, "X/01.flac"), "X/01.flac",
					&commonv1.MediaTags{Album: album}, cands), want)
			})
		}
		check(t, rescan.MatchAlbum(filepath.Join(root, "X/Love, Peace & Nappiness/01.flac"), "X/Love, Peace & Nappiness/01.flac",
			nil, cands), verdict{name: "nappiness"})
	})
	// talos, 2026-11-16: Stephan Bodzin's Boavista single and album, both of
	// 2021, held all 17 of the album's files as ambiguous.
	t.Run("albums sharing a title are told apart by the file's track", func(t *testing.T) {
		single := rescan.AlbumCandidate{
			Name: "boavista-single", Title: "Boavista", Year: 2021, ArtistNames: []string{"Stephan Bodzin"},
			Media: 1, Tracks: []catalogv1alpha1.Track{{RecordingID: "s1", Medium: 1, Number: 1, Title: "Boavista"}},
		}
		album := rescan.AlbumCandidate{
			Name: "boavista", Title: "Boavista", Year: 2021, ArtistNames: []string{"Stephan Bodzin"},
			Media: 1, Tracks: []catalogv1alpha1.Track{
				{RecordingID: "a1", Medium: 1, Number: 1, Title: "Boavista"},
				{RecordingID: "a2", Medium: 1, Number: 2, Title: "Singularity"},
				{RecordingID: "a3", Medium: 1, Number: 3, Title: "Odysseus"},
			},
		}
		both := []rescan.AlbumCandidate{single, album}
		for _, c := range []struct {
			desc string
			tags commonv1.MediaTags
			want verdict
		}{
			{"a title only one holds", commonv1.MediaTags{Title: "Singularity"}, verdict{name: "boavista"}},
			{"a title at its number only one holds", commonv1.MediaTags{Title: "Odysseus", TrackNumber: 3}, verdict{name: "boavista"}},
			{"a title both hold, told by the track total", commonv1.MediaTags{Title: "Boavista", TrackNumber: 1, TrackTotal: 3}, verdict{name: "boavista"}},
			// Both hold the file's title at its number and nothing tells them
			// apart: the album with more tracks holds it as well as the other
			// (talos, 2026-11-16: WOPTOBER's 14- and 13-track groups).
			{"a title both hold and nothing else", commonv1.MediaTags{Title: "Boavista", TrackNumber: 1}, verdict{name: "boavista"}},
			{"a title neither holds", commonv1.MediaTags{Title: "Rotation", TrackNumber: 4}, verdict{code: rescan.CodeAmbiguousTitle}},
		} {
			t.Run(c.desc, func(t *testing.T) {
				c.tags.Album, c.tags.Date = "Boavista", "2021"
				check(t, rescan.MatchAlbum(filepath.Join(root, "Stephan Bodzin/01.flac"), "Stephan Bodzin/01.flac", &c.tags, both), c.want)
			})
		}
	})
	t.Run("two albums of one release group are ambiguous", func(t *testing.T) {
		twin := kida
		twin.Name = "kid-a-twin"
		got := rescan.MatchAlbum(filepath.Join(root, "Radiohead/01.flac"), "Radiohead/01.flac",
			&commonv1.MediaTags{MusicBrainzReleaseGroupID: kidaGroup}, []rescan.AlbumCandidate{kida, twin})
		check(t, got, verdict{code: rescan.CodeAmbiguousTitle})
		assert.Equal(t, []string{"kid-a", "kid-a-twin"}, got.Candidates)
	})
}

// MatchArtist names the existing artist of the root an artist folder is,
// in layers, never guessing, and never another root's.
func TestMatchArtist(t *testing.T) {
	const mbid = "a74b1b7f-71a5-4011-9441-d0b5e4122711"
	radiohead := rescan.ArtistCandidate{Name: "radiohead", MusicBrainzID: mbid, Names: []string{"Radiohead", "On a Friday"}}
	moved := rescan.ArtistCandidate{Name: "portishead", Path: "Portishead (Bristol)", Names: []string{"Portishead"}}
	pinned := rescan.ArtistCandidate{Name: "bjork", Folder: "Bjork", Names: []string{"Björk"}}
	elsewhere := rescan.ArtistCandidate{Name: "nirvana", Names: []string{"Nirvana"}, OtherRootFolder: "music-lossy"}
	cands := []rescan.ArtistCandidate{radiohead, moved, pinned, elsewhere}

	for _, tc := range []struct {
		folder string
		want   verdict
	}{
		{"Radiohead", verdict{name: "radiohead"}},
		{"On a Friday", verdict{name: "radiohead"}},
		{"Radiohead [mbid-" + mbid + "]", verdict{name: "radiohead"}},
		{"Portishead (Bristol)", verdict{name: "portishead"}},
		{"Bjork", verdict{name: "bjork"}},

		{"Nirvana", verdict{code: rescan.CodeNoMatch}},
		{"Radiohead {mbid-00000000-0000-0000-0000-000000000000}", verdict{code: rescan.CodeNoMatch}},
		{"Radiohed", verdict{code: rescan.CodeNoMatch}},
	} {
		t.Run(tc.folder, func(t *testing.T) {
			got := rescan.MatchArtist(tc.folder, cands)
			check(t, got, tc.want)
			if tc.want.name != "" {
				assert.Equal(t, commonv1.MediaKindArtist, got.Ref.Kind)
			}
		})
	}
	t.Run("two artists of one name are ambiguous", func(t *testing.T) {
		got := rescan.MatchArtist("Genesis", []rescan.ArtistCandidate{
			{Name: "genesis-uk", Names: []string{"Genesis"}}, {Name: "genesis-us", Names: []string{"Genesis"}},
		})
		check(t, got, verdict{code: rescan.CodeAmbiguousTitle})
	})
}

func TestMatchBook(t *testing.T) {
	dune := rescan.BookCandidate{Name: "dune", Title: "Dune", Year: 1965, AuthorNames: []string{"Frank Herbert"}}
	messiah := rescan.BookCandidate{Name: "dune-messiah", Title: "Dune Messiah", AuthorNames: []string{"Frank Herbert"}}
	solo := rescan.BookCandidate{Name: "solo", Title: "Flatland", Standalone: true}
	stand := rescan.BookCandidate{Name: "stand-by-me", Title: "Stand by Me", AuthorNames: []string{"Stephen King"}}
	cands := []rescan.BookCandidate{dune, messiah, solo, stand}

	for _, tc := range []struct {
		desc string
		rel  string
		want verdict
	}{
		{"pkg/naming layout", "Frank Herbert/Dune/Frank Herbert.epub", verdict{name: "dune"}},
		{"book folder with year", "Frank Herbert/Dune (1965)/Frank Herbert.epub", verdict{name: "dune"}},
		{"author/title file", "Frank Herbert/Dune Messiah.mobi", verdict{name: "dune-messiah"}},
		{"release-shaped name at the root", "Frank Herbert - Dune (1965) [EPUB].epub", verdict{name: "dune"}},
		{"release-shaped name in its author's folder", "Frank Herbert/Frank Herbert - Dune (1965) [EPUB].epub", verdict{name: "dune"}},
		{"\"Title by Author\" at the root", "Dune by Frank Herbert (1965) [EPUB].epub", verdict{name: "dune"}},
		{"a title with \"by\" in it, in its author's folder", "Stephen King/Stand by Me.epub", verdict{name: "stand-by-me"}},
		{"standalone book: the author folder cannot contradict an unknown author", "Edwin Abbott/Flatland/x.pdf", verdict{name: "solo"}},

		{"wrong author", "Brian Herbert/Dune/x.epub", verdict{code: rescan.CodeNoMatch}},
		{"wrong year", "Frank Herbert/Dune (1984)/x.epub", verdict{code: rescan.CodeNoMatch}},
		{"unknown title", "Frank Herbert/Children of Dune/x.epub", verdict{code: rescan.CodeNoMatch}},
		{"bare file at the root", "Dune.epub", verdict{code: rescan.CodeUnrecognisedLayout}},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			check(t, rescan.MatchBook(tc.rel, cands), tc.want)
		})
	}
}

func TestMatchAudiobook(t *testing.T) {
	wizard := rescan.AudiobookCandidate{
		Name: "wizards-first-rule", ASIN: "B002V0QK4C", Year: 1994,
		Titles:  []string{"Wizard's First Rule", "Wizard's First Rule Sam Tsoutsouvas"},
		Authors: []string{"Terry Goodkind", "Terry Goodkind"},
	}
	messiah := rescan.AudiobookCandidate{
		Name: "dune-messiah", ASIN: "B002V1OF70", Year: 2007,
		Titles:  []string{"Dune Messiah", "Dune Messiah Scott Brick"},
		Authors: []string{"Frank Herbert", "Frank Herbert"},
	}
	cands := []rescan.AudiobookCandidate{wizard, messiah}

	for _, tc := range []struct {
		desc  string
		rel   string
		cands []rescan.AudiobookCandidate
		want  verdict
	}{
		{"Audiobookshelf bare ASIN", "Whoever/Anything [B002V0QK4C]/01.mp3", cands, verdict{name: "wizards-first-rule"}},
		{"pkg/release ASIN token", "X/Y [ASIN B002V1OF70]/01.m4b", cands, verdict{name: "dune-messiah"}},
		{
			"Audiobookshelf folder grammar", "Terry Goodkind/Sword of Truth/Vol 1 - 1994 - Wizard's First Rule {Sam Tsoutsouvas}/01.mp3",
			cands,
			verdict{name: "wizards-first-rule"},
		},
		{
			"pkg/naming preset, narrator without braces", "Frank Herbert/Dune/2 - 2007 - Dune Messiah Scott Brick/Part 1.m4b",
			cands,
			verdict{name: "dune-messiah"},
		},
		{"disc folders are skipped", "Frank Herbert/Dune Messiah/Disc 2/03.mp3", cands, verdict{name: "dune-messiah"}},

		// An embedded id is the identity. The title here matches
		// wizard exactly, and it must still not be attributed there.
		{
			"unknown ASIN never falls back to the title",
			"Terry Goodkind/Wizard's First Rule [B00UNKNOWN]/01.mp3", cands,
			verdict{code: rescan.CodeUnknownID},
		},
		{
			"one ASIN in two marketplaces is ambiguous", "A/B [B002V0QK4C]/01.mp3",
			[]rescan.AudiobookCandidate{wizard, {Name: "wizards-first-rule-uk", ASIN: "B002V0QK4C"}},
			verdict{code: rescan.CodeAmbiguousTitle},
		},
		{"wrong author", "Someone Else/Dune Messiah/01.mp3", cands, verdict{code: rescan.CodeNoMatch}},
		{"wrong year", "Frank Herbert/1999 - Dune Messiah/01.mp3", cands, verdict{code: rescan.CodeNoMatch}},
		{"too shallow", "Dune Messiah/01.mp3", cands, verdict{code: rescan.CodeUnrecognisedLayout}},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			check(t, rescan.MatchAudiobook(filepath.Join(root, tc.rel), tc.rel, tc.cands), tc.want)
		})
	}
}

func TestMatchIssue(t *testing.T) {
	comics := []rescan.ComicCandidate{
		{Name: "saga", Titles: []string{"Saga"}, Year: 2012},
		{Name: "paper-girls", Titles: []string{"Paper Girls"}, Year: 2015, Path: filepath.Join(root, "PG")},
	}
	issues := []rescan.IssueCandidate{
		{Name: "saga-00001.0", ComicRef: "saga", Number: "1", Centis: 100},
		{Name: "saga-00012.5", ComicRef: "saga", Number: "12.5", Centis: 1250},
		{Name: "saga-annual", ComicRef: "saga", Number: "Annual 1", Centis: 0},
		{Name: "pg-00003.0", ComicRef: "paper-girls", Number: "3", Centis: 300},
	}

	for _, tc := range []struct {
		desc string
		rel  string
		want verdict
	}{
		{"release-shaped issue", "Saga/Saga 001 (2012).cbz", verdict{name: "saga-00001.0"}},
		{"pkg/naming preset", "Saga/Saga c001.cbz", verdict{name: "saga-00001.0"}},
		{"decimal issue", "Saga/Saga c12.5.cbr", verdict{name: "saga-00012.5"}},
		{"series folder with year", "Saga (2012)/Saga 001 (2012).cbz", verdict{name: "saga-00001.0"}},
		{"declared comic folder", "PG/Paper Girls 003 (2016).cbz", verdict{name: "pg-00003.0"}},
		{"file at the root, series from the name", "Saga 001 (2012).cbz", verdict{name: "saga-00001.0"}},

		{"comic found, issue missing", "Saga/Saga 099 (2012).cbz", verdict{code: rescan.CodeNoChild}},
		{"unknown series", "Monstress/Monstress 001 (2015).cbz", verdict{code: rescan.CodeNoMatch}},
		{"series year contradicts", "Saga (1999)/Saga 001 (1999).cbz", verdict{code: rescan.CodeNoMatch}},
		{"no issue number", "Saga/Saga.cbz", verdict{code: rescan.CodeParseError}},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			check(t, rescan.MatchIssue(filepath.Join(root, tc.rel), tc.rel, comics, issues), tc.want)
		})
	}
}

// A comic file carries two years that are not the same thing (owner,
// 2026-12-14: "The year in the issue title represents the year *that*
// issue was released while the folder year represents when the first issue
// of the series was released"). The file's year was read as the volume's,
// so an issue of any year but the volume's first matched no comic outside a
// dated folder, and nothing told volumes of one title apart: ComicVine
// lists seven named "Transmetropolitan".
func TestMatchIssueReadsAFilesYearAsItsIssuesAndAFoldersAsTheVolumes(t *testing.T) {
	comics := []rescan.ComicCandidate{
		{Name: "saga", Titles: []string{"Saga"}, Year: 2012},
		{Name: "transmet-1997", Titles: []string{"Transmetropolitan", "Transmetropolitan (1997)"}, Year: 1997},
		{Name: "transmet-2014", Titles: []string{"Transmetropolitan", "Transmetropolitan (2014)"}, Year: 2014},
	}
	issues := []rescan.IssueCandidate{
		{Name: "saga-020", ComicRef: "saga", Number: "20", Centis: 2000, Year: 2014},
		{Name: "t97-004", ComicRef: "transmet-1997", Number: "4", Centis: 400, Year: 1997},
		{Name: "t97-014", ComicRef: "transmet-1997", Number: "14", Centis: 1400, Year: 1998},
		{Name: "t14-004", ComicRef: "transmet-2014", Number: "4", Centis: 400, Year: 2015},
		{Name: "t97-060", ComicRef: "transmet-1997", Number: "60", Centis: 6000},
	}
	for _, tc := range []struct {
		desc string
		rel  string
		want verdict
	}{
		{"an issue of a later year than its volume's", "Saga/Saga 020 (2014).cbz", verdict{name: "saga-020"}},
		{"the same at the root", "Saga 020 (2014).cbz", verdict{name: "saga-020"}},
		{"a dated folder is the volume, whatever the file's year", "Transmetropolitan (1997)/Transmetropolitan 14 (1998) (c2c).cbr", verdict{name: "t97-014"}},
		{"a dated folder of another volume", "Transmetropolitan (2014)/Transmetropolitan 004 (2015).cbz", verdict{name: "t14-004"}},
		{"an undated folder: the volume whose issue 4 is of that year", "Transmetropolitan/Transmetropolitan 04 (1997) (Digital).cbz", verdict{name: "t97-004"}},
		{"and the other volume's", "Transmetropolitan/Transmetropolitan 004 (2015).cbz", verdict{name: "t14-004"}},
		{"an issue only one volume has", "Transmetropolitan/Transmetropolitan 14 (1998).cbr", verdict{name: "t97-014"}},
		{"no year in the name tells nothing", "Transmetropolitan/Transmetropolitan c004.cbr", verdict{code: rescan.CodeAmbiguousTitle}},
		{"a year no volume's issue 4 has", "Transmetropolitan/Transmetropolitan 004 (2009).cbz", verdict{code: rescan.CodeAmbiguousTitle}},
		{"a folder dated for no volume", "Transmetropolitan (2009)/Transmetropolitan 004 (2009).cbz", verdict{code: rescan.CodeNoMatch}},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			check(t, rescan.MatchIssue(filepath.Join(root, tc.rel), tc.rel, comics, issues), tc.want)
		})
	}
}
