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

package release

import (
	"github.com/dlclark/regexp2"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// episodeTokenRegex is the movie-vs-episode heuristic: an SxxEyy or
// season-only token anywhere in the title.
var episodeTokenRegex = mustCompile(`\bS\d{1,2}(?:E\d{1,4})?\b`, regexp2.IgnoreCase)

// comicExtOrMangaTokenRegex catches a .cbz/.cbr extension or a manga
// volume+chapter token ("v107c1088").
var comicExtOrMangaTokenRegex = mustCompile(`\.(?:cbz|cbr)$|\bv\d{1,4}c\d{1,4}\b`, regexp2.IgnoreCase)

// audiobookMarkerRegex catches the three audiobook-only tokens: an ASIN, an
// "(Unabridged)" tag, or a "{Narrator}" token.
//
// The narrator alternative is deliberately narrow. Braces are not an
// audiobook convention alone: Jellyfin, Plex and the *arr folder formats put
// provider ids in them ("{tmdb-603}", "{tvdbid-121361}") and Plex puts
// editions in them ("{edition-Director's Cut}"). An alternative matching ANY
// braced token classified "Some Show S01E01 {tvdbid-121361}" as an audiobook,
// whose parser then refused it, so the release shipped with no parsed fields
// at all. A narrator is a person's name, so the brace must hold no digit (every
// id token carries one), must not open with a known "key-" or "key=" tag, and
// must not be a bare format token -- Lidarr's own test corpus has music
// releases tagged "{FLAC}".
var audiobookMarkerRegex = mustCompile(
	`\[ASIN\s[A-Z0-9]{10}\]|\(Unabridged\)|`+
		`\{(?!\s*(?:tmdb|imdb|tvdb|tvmaze|anidb|anilist|mal|edition)(?:id)?\s*[-=])`+
		`(?!\s*(?:flac|alac|ape|wavpack|wav|mp3|aac|m4a|m4b|ogg|opus|wma|epub|mobi|azw3?|fb2|djvu|pdf|cbz|cbr|web|cd|vinyl)\s*\})`+
		`[^{}\d]+\}`,
	regexp2.IgnoreCase,
)

// ebookFormatBracketRegex catches a bracketed ebook format token: the
// formats fsops classifies as books (FB2 and DJVU, Calibre's, since
// 2026-11-10).
var ebookFormatBracketRegex = mustCompile(`\[(?:EPUB|MOBI|AZW3|FB2|DJVU|PDF)\]`, regexp2.IgnoreCase)

// musicFormatBracketRegex catches a bracketed music codec token, with an
// optional trailing bitrate.
var musicFormatBracketRegex = mustCompile(`\[(?:FLAC|MP3|AAC|ALAC|WavPack|WAV)(?:\s\d+)?\]`, regexp2.IgnoreCase)

// artistAlbumYearShapeRegex catches the "Artist - Album (Year)" shape music
// titles are wrapped in; musicFormatBracketRegex alone isn't enough (a movie
// edition could coincidentally carry a bracketed token), so ClassifyKind
// requires both.
var artistAlbumYearShapeRegex = mustCompile(`.+\s-\s.+\s\(\d{4}\)`, regexp2.IgnoreCase)

// animeBracketPrefixRegex catches a leading "[Group] " anime-style prefix.
var animeBracketPrefixRegex = mustCompile(`^\[[^\]]+\]`, regexp2.IgnoreCase)

// specialTokenRegex catches a standalone special-episode marker: SPECIAL,
// OVA (original video animation), OAD (original animation DVD), NCOP
// (non-credit opening) or NCED (non-credit ending). It is deliberately
// checked against a *tag region* (the part of a title after the series
// title/S-E match was consumed), not the whole title, in both tv.go and
// anime.go: a real show can be legitimately named "Special Ops", and
// checking the whole string would misfire on that.
var specialTokenRegex = mustCompile(`\b(?:SPECIAL|OVA|OAD|NCOP|NCED)\b`, regexp2.IgnoreCase)

func hasSpecialToken(s string) bool {
	ok, err := specialTokenRegex.MatchString(s)
	return err == nil && ok
}

func matchesAny(title string, res ...*regexp2.Regexp) bool {
	for _, re := range res {
		if ok, err := re.MatchString(title); err == nil && ok {
			return true
		}
	}
	return false
}

func matchesAll(title string, res ...*regexp2.Regexp) bool {
	for _, re := range res {
		ok, err := re.MatchString(title)
		if err != nil || !ok {
			return false
		}
	}
	return true
}

// ClassifyKind guesses the MediaKind of a release title when the caller
// doesn't already know it. It is a heuristic: Parse still runs the real
// per-kind regex family and returns an error if the guess was wrong for the
// actual title shape. The one place it parses is a leading "[Group]" with no
// SxxEyy, which fansub groups put on films as on episodes (bracketedKind).
//
// Dispatch order matters: comics and audiobooks are checked before the
// season/episode check, since a comic filename's issue number or an
// audiobook's narrator token can otherwise coincidentally look like
// something else, and books/music are checked before the generic episode
// and movie fallbacks for the same reason.
func ClassifyKind(title string) commonv1.MediaKind {
	switch {
	case matchesAny(title, comicExtOrMangaTokenRegex):
		return commonv1.MediaKindComic
	case matchesAny(title, audiobookMarkerRegex):
		return commonv1.MediaKindAudiobook
	case matchesAny(title, ebookFormatBracketRegex):
		return commonv1.MediaKindBook
	case matchesAll(title, musicFormatBracketRegex, artistAlbumYearShapeRegex):
		return commonv1.MediaKindAlbum
	case matchesAny(title, episodeTokenRegex):
		return commonv1.MediaKindEpisode
	case matchesAny(title, animeBracketPrefixRegex):
		return bracketedKind(title)
	default:
		return commonv1.MediaKindMovie
	}
}

// bracketedKind is the kind of a title with a leading "[Group]" and no
// SxxEyy token: an episode when the series parsers read one, else a movie
// when the movie pattern reads a title and year past the group, else an
// episode still (so a title neither reads fails with the anime parser's
// error, as before). The prefix says a fansub group named it, not that it is
// an episode: "[Kulot] Dead Leaves (2004) [BD 1080p HEVC FLAC]" is a film,
// and classified an episode it was refused by every series pattern and
// indexed with no title to match on (2026-12-01). A series batch named only
// "[Group] Title (Year) [BD]" reads as a film here; refused as an episode it
// matched nothing either. A timeout is no answer, so the episode stands.
func bracketedKind(title string) commonv1.MediaKind {
	if _, err := parseSeries(title, Options{}); err == nil || isRegexTimeout(err) {
		return commonv1.MediaKindEpisode
	}
	if _, err := parseMovie(title); err == nil {
		return commonv1.MediaKindMovie
	}
	return commonv1.MediaKindEpisode
}
