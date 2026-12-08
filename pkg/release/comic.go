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
var comicIssueRegex = mustCompile(
	`(?<series>.+?)(?<!\b(?:vol\.?|volume|tpb|book))\s#?(?<issue>\d{1,4}(?:\.\d{1,2})?)(?:\s\(of\s\d{1,4}\))?\s\((?<year>\d{4})\)`,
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

// parseComic parses a comic or manga release title.
func parseComic(title string) (*ParsedRelease, error) {
	base, format := splitComicExtension(title)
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
