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
	"fmt"
	"strconv"
	"strings"

	"github.com/dlclark/regexp2"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// comicIssueRegex matches a Western-style comic release, "Series 001
// (Year)", in the forms Mylar reads too: a "#" before the number ("Batman
// #1 (2016)"), one digit or a point issue ("Saga 1 (2012)", "Batman 0.5
// (2020)") and a limited series' "(of N)" ("Hellboy 01 (of 05) (2013)").
// Until 2026-12-03 only two to four digits right before the year parsed,
// and every other release was UnableToParse. The year stays required: it
// is what tells two volumes of one title apart, a release without it is
// any of them, and a TPB's "Vol. 01" collects issues it does not name.
//
// The year is read in square brackets as in round ones. An indexer lists a
// post's "(2001)" as "[2001]" ("The Incal 006 [2001]", "The Incal 002
// [2001] 1", "The Incal 004 [2001] [humanoids] [nuther]"), and with round
// brackets alone every issue of The Incal a search returned was
// UnableToParse (talos, 2026-12-14: 100 of 100, then 23 of 23).
var comicIssueRegex = mustCompile(
	`(?<series>.+?)(?<!\b(?:vol\.?|volume|tpb|book))\s#?(?<issue>\d{1,4}(?:\.\d{1,2})?)(?:\s\(of\s\d{1,4}\))?\s[(\[](?<year>\d{4})[)\]]`,
	regexp2.IgnoreCase,
)

// mangaVolChapterRegex matches a manga volume+chapter release,
// "Series v107 c1088 (Year)". Tried before comicIssueRegex since its "v\d+"
// token would otherwise also satisfy comicIssueRegex's looser series/issue
// split. The space between volume and chapter is optional because
// ClassifyKind's manga token is the unspaced "v107c1088": a title classified
// as a comic by that token must also parse as one.
var mangaVolChapterRegex = mustCompile(
	`(?<series>.+?)\sv(?<volume>\d{1,4})\s?c(?<chapter>\d{1,4})\s\((?<year>\d{4})\)`,
	regexp2.IgnoreCase,
)

// comicExtensions maps a recognized file extension to its canonical
// ComicInfo.Format spelling.
var comicExtensions = map[string]string{
	".cbz": "CBZ",
	".cbr": "CBR",
	".pdf": "PDF",
}

// splitComicExtension strips a recognized comic extension from title,
// returning the base title and the canonical format (empty when the title
// carries no recognized extension).
func splitComicExtension(title string) (base, format string) {
	lower := strings.ToLower(title)
	for ext, canonical := range comicExtensions {
		if strings.HasSuffix(lower, ext) {
			return title[:len(title)-len(ext)], canonical
		}
	}
	return title, ""
}

// comicSceneRegex matches the scene's name for one issue, read once its
// dots are spaces: "Publisher - Series No N Year ... COMIC", the comic
// counterpart of the book parser's "Author - Title Year RETAIL EPUB eBook".
// The year is bare and the number follows "No"; the COMIC tag after the
// year is required, so nothing else that names a "No 5 2010" reads as one.
// On talos, 2026-12-14, 85 of the 100 releases a search for Hellblazer
// returned were this form and none was read:
//
//	DC.Comics.-.Hellblazer.No.117.1997.HYBRID.COMIC.eBook-21A1-xpost
//	DC.Comics-Hellblazer.No.60.1992.HYBRID.COMIC
var comicSceneRegex = mustCompile(
	`^(?<publisher>[^-]+?)\s?-\s?(?<series>.+?)\sNo\s(?<issue>\d{1,4})\s(?<year>\d{4})\s(?:\S+\s)*?COMIC\b`,
	regexp2.IgnoreCase,
)

// comicWords is a comic release's name as words: a reposter's suffix left
// off ("-xpost"), and a name written with dots or underscores for spaces
// given its spaces back, as the book parser does for a scene name
// (bookShape). An indexer lists the same post both ways -- "Hellblazer 026
// (1990) (digital) (Marika-Empire)" and "Hellblazer.026.(1990).(digital).
// (Marika-Empire)" -- and only the first was read. A point issue written
// with dots ("Batman.0.5.(2020)") reads as issue 5 of "Batman 0", which
// names no series anybody asked for: a series that ends in a number
// ("Injustice.2.001.(2017)") is the commoner case, and it reads right.
func comicWords(name string) string {
	t := replaceAll(reposterSuffixRegex, strings.TrimSpace(name))
	if strings.ContainsAny(t, " \t") {
		return t
	}
	return strings.TrimSpace(strings.NewReplacer(".", " ", "_", " ").Replace(t))
}

// parseComic parses a comic or manga release title.
func parseComic(title string) (*ParsedRelease, error) {
	base, format := splitComicExtension(replaceAll(reposterSuffixRegex, strings.TrimSpace(title)))
	base = comicWords(base)
	quality := comicQuality(format, base)
	if format == "" && quality.Name != qUnknownComic {
		format = quality.Name
	}
	rev := revisionOrDefault(base)

	if m, err := mangaVolChapterRegex.FindStringMatch(base); err != nil {
		return nil, fmt.Errorf("release: comic: manga match: %w", err)
	} else if m != nil {
		series := strings.TrimSpace(groupString(m, "series"))
		volume, convErr := strconv.Atoi(groupString(m, "volume"))
		if convErr != nil {
			return nil, fmt.Errorf("release: comic: parsing volume: %w", convErr)
		}
		year, convErr := strconv.Atoi(groupString(m, "year"))
		if convErr != nil {
			return nil, fmt.Errorf("release: comic: parsing year: %w", convErr)
		}
		info := &ComicInfo{
			Series: series,
			Issue:  groupString(m, "chapter"),
			Volume: volume,
			Year:   year,
			Format: format,
			Manga:  true,
		}
		return &ParsedRelease{
			Title:       series,
			Year:        year,
			Quality:     quality,
			Revision:    rev,
			Comic:       info,
			ReleaseType: commonv1.ReleaseTypeIssue,
		}, nil
	}

	m, err := comicIssueRegex.FindStringMatch(base)
	if err != nil {
		return nil, fmt.Errorf("release: comic: issue match: %w", err)
	}
	if m == nil {
		if m, err = comicSceneRegex.FindStringMatch(base); err != nil {
			return nil, fmt.Errorf("release: comic: scene match: %w", err)
		}
	}
	if m == nil {
		return nil, fmt.Errorf("release: %q does not match any comic title pattern", title)
	}

	series := strings.TrimSpace(groupString(m, "series"))
	year, err := atoiGroup(m, "year")
	if err != nil {
		return nil, err
	}
	info := &ComicInfo{
		Series: series,
		Issue:  groupString(m, "issue"),
		Year:   year,
		Format: format,
	}
	return &ParsedRelease{
		Title:       series,
		Year:        year,
		Quality:     quality,
		Revision:    rev,
		Comic:       info,
		ReleaseType: commonv1.ReleaseTypeIssue,
	}, nil
}
