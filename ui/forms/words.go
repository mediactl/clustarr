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

package forms

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/mediactl/clustarr/ui/schema"
)

// The words a person reads in a settings form (HIG Writing: no jargon).
// An enumerated field's values are identifiers (preferAndUpgrade,
// spaceDashSpace, anime-sonarr); a CRD's description names Go fields and
// design records. This file turns the first into labels and keeps the
// second out of the form.

// valueWords are the words a value's pieces are shown as, by lower case:
// the proper nouns and acronyms Title Case would spoil.
var valueWords = map[string]string{
	"tmdb": "TMDB", "imdbcsv": "IMDb CSV", "tvdb": "TVDB", "imdb": "IMDb", "omdb": "OMDb", "mdblist": "MDBList", "comicvine": "ComicVine",
	"fanart": "Fanart", "opensubtitlescom": "OpenSubtitles.com", "subdl": "SubDL", "subsource": "SubSource",
	"theintrodb": "TheIntroDB", "mediux": "MediUX", "anilist": "AniList", "musicbrainz": "MusicBrainz", "listenbrainz": "ListenBrainz",
	"openlibrary": "OpenLibrary", "stevenlu": "StevenLu", "trakt": "Trakt", "plex": "Plex", "http": "HTTP",
	"https": "HTTPS", "socks4": "SOCKS4", "socks5": "SOCKS5", "flaresolverr": "FlareSolverr", "m3u": "M3U",
	"xtream": "Xtream", "nzb": "NZB", "ocr": "OCR", "rss": "RSS", "hevc": "HEVC", "hdr": "HDR", "sdr": "SDR",
	"srt": "SRT", "ass": "ASS", "pgs": "PGS", "csv": "CSV", "json": "JSON", "xml": "XML", "url": "URL", "uri": "URI",
	"api": "API", "id": "ID", "uid": "UID", "ip": "IP", "tv": "TV", "qsv": "QSV", "nvenc": "NVENC", "vaapi": "VAAPI",
	"cpu": "CPU", "gpu": "GPU", "dts": "DTS", "mp4": "MP4", "mkv": "MKV", "x264": "x264", "x265": "x265", "bd": "BD",
	"uhd": "UHD", "hd": "HD", "sd": "SD", "nfo": "NFO", "bcp": "BCP", "llm": "LLM",
}

// lowerWords stay lower case inside a label unless it opens it.
var lowerWords = map[string]bool{"and": true, "or": true, "of": true, "in": true, "to": true, "a": true, "the": true}

// brands are the proper nouns with a capital inside them a form may name.
var brands = []string{
	"MusicBrainz", "ListenBrainz", "OpenLibrary", "AniList", "OpenSubtitles", "TRaSH", "IMDb", "TMDB", "TVDB", "iPhone",
	"MediUX", "MDBList", "StevenLu", "FlareSolverr", "ComicVine", "OMDb", "SubDL", "SubSource", "TheIntroDB",
	"Newznab", "Torznab", "Cardigann", "BitTorrent", "FFmpeg", "QuickSync", "NVENC", "Plex", "Trakt", "VobSub",
}

// HumanizeValue turns an enumerated value into the words a person reads:
// camelCase and kebab-case split into words in Title Case, 'and', 'or',
// 'of', 'in', 'to', 'a' and 'the' lower case unless first (preferAndUpgrade
// is "Prefer and Upgrade", spaceDashSpace "Space Dash Space", inCinemas "In
// Cinemas"). The empty value stays empty.
func HumanizeValue(v string) string {
	if w, ok := valueWords[strings.ToLower(v)]; ok {
		return w
	}
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = nil
		}
	}
	runes := []rune(v)
	for i, r := range runes {
		switch {
		case r == '-' || r == '_' || r == ' ' || r == '.':
			flush()
			continue
		case i > 0 && unicode.IsUpper(r):
			prev := runes[i-1]
			if unicode.IsLower(prev) || unicode.IsDigit(prev) ||
				(unicode.IsUpper(prev) && i+1 < len(runes) && unicode.IsLower(runes[i+1])) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	for i, w := range words {
		lower := strings.ToLower(w)
		switch {
		case valueWords[lower] != "":
			words[i] = valueWords[lower]
		case i > 0 && lowerWords[lower]:
			words[i] = lower
		case strings.ToUpper(w) == w && len(w) > 1 && !strings.ContainsFunc(w, unicode.IsDigit):
			words[i] = w // an acronym the split found
		default:
			words[i] = strings.ToUpper(lower[:1]) + lower[1:]
		}
	}
	return strings.Join(words, " ")
}

// enumLabel is what a person reads for value of the enumerated field at
// path: the overlay's own word, else the value made into words.
func (b *builder) enumLabel(path, value string) string {
	if l, ok := b.kind.EnumLabels[path][value]; ok {
		return l
	}
	return HumanizeValue(value)
}

// help is a field's help: the overlay's own, else the first sentence of the
// CRD's description when that reads as plain language.
func (b *builder) help(f *schema.Field) string {
	if h, ok := b.kind.FieldHelp[f.Path]; ok {
		return h
	}
	if s := firstSentence(f.Description); plainHelp(s) {
		return s
	}
	return ""
}

var (
	// goName is a Go identifier in prose: a word with a capital inside it
	// (RootFolderRef, UpgradeAllowed, AnimeRoot, aiTranslated).
	goName = regexp.MustCompile(`\b[A-Za-z]*[a-z][A-Z]\w*`)
	// record is a word of the design records.
	record = regexp.MustCompile(`§|\bCRD\b|\bADR\b|design|\d{4}-\d{2}-\d{2}|(?i)sonarr|radarr|lidarr|readarr|prowlarr`)
)

// plainHelp reports whether s is fit for a person to read: no Go
// identifier (a brand's own capitals aside), no CRD, section sign, ADR,
// design record or date.
func plainHelp(s string) bool {
	for _, b := range brands {
		s = strings.ReplaceAll(s, b, "")
	}
	return s != "" && !goName.MatchString(s) && !record.MatchString(s)
}
