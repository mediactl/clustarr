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

package grabplan

import (
	"strings"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// Narrowing (P23): which of a container's items a candidate covers, and
// the episode and issue numbers an entry or a pending grab records for
// them. A pack covering no wanted item is refused (check); one covering
// some is taken as covering those (Decide).

// covers reports an entry covering it: an episode by season and number, an
// issue by number, the owner always.
func covers(e *catalogv1alpha1.DownloadEntry, it Covered) bool {
	switch {
	case it.Issue != "":
		for _, n := range e.Issues {
			if n == it.Issue {
				return true
			}
		}
		return false
	case strings.EqualFold(it.Ref.Kind, "Episode"):
		for _, n := range e.Episodes {
			if n.Season == it.Season && n.Number == it.Number {
				return true
			}
		}
		return false
	}
	return true
}

// coverage is the covered items a candidate names: the owner's one item,
// or the container's items its targets name -- and, on a Series, every
// Episode the search agent's scene-mapped coverage names (any season: a
// multi-season pack is judged against every episode it brings, Wave S).
// Without the agent's coverage (an older agent's record): for a season
// answer or a season search's pick, the searched season's episodes its
// parsed facts name; for a search answer, every episode of the same season
// its parsed numbers name (a multi-episode release found for one of them).
// On a Comic a volume answer (design D10: the Series' season machinery
// with the season layer removed) covers the Issue its parsed issue number
// names (issueFacts), since a comic release is keyed by series and issue.
func (d *decider) coverage(c Candidate) []Covered {
	if len(d.v.Covered) == 0 {
		return nil
	}
	if !container(d.v.Kind) {
		return d.v.Covered[:1]
	}
	var out []Covered
	seen := map[string]bool{}
	add := func(it Covered) {
		if !seen[it.Ref.Name] {
			seen[it.Ref.Name] = true
			out = append(out, it)
		}
	}
	for _, t := range c.Targets {
		for _, it := range d.v.Covered {
			if (t.UID != "" && t.UID == it.Ref.UID) || (t.UID == "" && t.Name == it.Ref.Name) {
				add(it)
			}
		}
	}
	if d.v.Kind == commonv1.MediaKindSeries && c.pending < 0 {
		if cov := c.Release.Parsed.Coverage; cov != nil {
			coveredBy(cov, d.v.Covered, add)
			return out
		}
		if c.Season != nil {
			seasonFacts(c.Release.Parsed, *c.Season, d.v.Covered, add)
			if len(out) == 0 && c.Manual && c.Override && unnumbered(c.Release.Parsed) {
				// A person's override pick from a season search of a
				// release whose title names no episode -- a batch no
				// pattern reads, "[Pixel] (2015) Lupin III Part 4/Part IV
				// [Dual Audio] [HEVC-QAAC BD 1080p]" -- is the season the
				// person picked it for; the importer files each of its
				// files by its own name, in that season (owner,
				// 2026-12-01).
				seasonFacts(schema.ParsedFacts{FullSeason: true}, *c.Season, d.v.Covered, add)
			}
			return out
		}
	}
	if d.v.Kind == commonv1.MediaKindComic && c.pending < 0 && c.Season != nil {
		issueFacts(c.Release.Parsed, d.v.Covered, add)
		return out
	}
	if c.MsgID == "" && c.pending < 0 && len(out) > 0 && strings.EqualFold(out[0].Ref.Kind, "Episode") {
		season := out[0].Season
		for _, n := range c.Release.Parsed.Episodes {
			for _, it := range d.v.Covered {
				if it.Season == season && it.Number == n && (len(c.Release.Parsed.Seasons) == 0 || containsInt32(c.Release.Parsed.Seasons, season)) {
					add(it)
				}
			}
		}
	}
	return out
}

// issueFacts are the covered Issues a volume answer's parsed facts name:
// the one whose number is the release's (decision.IssueNumberKey, so "001"
// and "1" are one issue) and whose cover year the release's is within a
// year of (decision.IssueYearAgrees, the per-issue search's rule; a year
// unknown on either side tests nothing). A release naming no issue covers
// none.
//
// The year is what tells one volume's issue 4 from another's when the
// volumes share a title, which the volume search's own rule cannot: a
// volume's issues span years (decision's volumeRejection). By number alone,
// "Transmetropolitan 04 (1997)" was issue 4 of the 2014 French volume, dated
// 2015, and of three more, and the 1997 series it is an issue of came last
// to a transfer already imported elsewhere (talos, 2026-12-14).
func issueFacts(p schema.ParsedFacts, covered []Covered, add func(Covered)) {
	want := decision.IssueNumberKey(p.Issue)
	if want == "" {
		return
	}
	for _, it := range covered {
		if it.Issue != "" && decision.IssueNumberKey(it.Issue) == want && decision.IssueYearAgrees(int(it.Year), int(p.Year)) {
			add(it)
		}
	}
}

func containsInt32(s []int32, v int32) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func container(k commonv1.MediaKind) bool {
	return k == commonv1.MediaKindSeries || k == commonv1.MediaKindComic
}

// numbers is the covered items' episode numbers and issue numbers. A
// candidate covering more than maxCovered is refused before it is taken
// (check), so nothing here truncates.
func numbers(items []Covered) ([]catalogv1alpha1.EpisodeNumber, []string) {
	var (
		eps    []catalogv1alpha1.EpisodeNumber
		issues []string
	)
	for _, it := range items {
		switch {
		case it.Issue != "":
			issues = append(issues, clamp(it.Issue, 16))
		case strings.EqualFold(it.Ref.Kind, "Episode"):
			eps = append(eps, catalogv1alpha1.EpisodeNumber{Season: it.Season, Number: it.Number})
		}
	}
	return eps, issues
}

// unnumbered reports a release's facts name no season, episode, absolute
// number or air date: its title said nothing a season search could read.
func unnumbered(p schema.ParsedFacts) bool {
	return len(p.Seasons) == 0 && len(p.Episodes) == 0 && len(p.Absolute) == 0 && p.AirDate == "" && !p.FullSeason && p.Coverage == nil
}
