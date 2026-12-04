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

package fileimport

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/release"
)

// packIssueFileRE is pkg/naming's own issue-file preset, "{Comic Series
// Title} c{issue:000}", which pkg/release's comic parser does not read (the
// rescan's issueFileRE).
var packIssueFileRE = regexp.MustCompile(`^(.+?)\s+c(\d+(?:\.\d+)?)$`)

// inspectIssuePack reads a comic's download that covers more than one of
// its issues -- a volume pack, which the volume search grabs for a comic
// with two or more issues missing (design D10) -- attributing each file to
// the issue its own name numbers, as a season pack's files are attributed
// to episodes. Every such import was refused before, as a comic "which
// holds no files itself" (2026-12-03 parity audit), so every volume grab
// waited for a person.
//
// A file is attributed only when its name reads an issue number of the
// comic and, where it names a series, the comic's: a crossover issue of
// another series in the pack, or a file no number can be read from, is
// held for a person, never guessed. Each attributed file is the issue's
// one file, judged by the planner against the issue's own as a single
// issue's download is.
func (w *Worker) inspectIssuePack(
	ctx context.Context, m events.Message, task *schema.ImportInspectTask, root string, target importtarget.ImportTarget,
	insp *schema.ImportInspection,
) error {
	ns := task.Owner.Namespace
	var comic catalogv1alpha1.Comic
	if err := w.getItem(ctx, ns, "comic", target.Name, &comic); err != nil {
		insp.Rejections = append(insp.Rejections, resolution(err))
		return nil
	}
	var issues catalogv1alpha1.IssueList
	if err := w.Client.List(ctx, &issues, client.InNamespace(ns), client.MatchingFields{"spec.comicRef": comic.Name}); err != nil {
		insp.Rejections = append(insp.Rejections, transientRejection("list the issues of comic %s: %v", comic.Name, err))
		return nil
	}
	byNumber := map[string][]string{}
	for i := range issues.Items {
		is := &issues.Items[i]
		if is.Spec.ComicRef != comic.Name {
			continue
		}
		k := decision.IssueNumberKey(is.Spec.Number)
		byNumber[k] = append(byNumber[k], is.Name)
	}
	titles := comicTitles(&comic)

	plans := map[string]nonVideoPlan{}
	unresolved := false
	original := true
	return w.walk(ctx, m, commonv1.MediaKindIssue, root, task.Manual || task.Override, insp, func(path string, info os.FileInfo) error {
		if unresolved {
			return nil
		}
		rel := relPath(root, path)
		f := schema.InspectedFile{Path: path, SizeBytes: info.Size()}
		if bad := emptyOrUnplayable(info, nil); bad != nil {
			f.Rejections = append(f.Rejections, notMediaRejection(rel, bad))
			insp.Files = append(insp.Files, f)
			return nil
		}
		series, number := packIssueOf(rel)
		var names []string
		if number != "" {
			names = byNumber[decision.IssueNumberKey(number)]
		}
		switch {
		case number == "":
			f.Rejections = append(f.Rejections, unattributedRejection(
				"%s: no issue number could be read from its name (want \"Series 001 (Year)\" or \"Series c001\")", rel))
		case series != "" && !titles[release.CleanTitle(series)]:
			f.Rejections = append(f.Rejections, unattributedRejection(
				"%s: names series %q, not comic %s", rel, series, comic.Name))
		case len(names) == 0:
			f.Rejections = append(f.Rejections, unattributedRejection("%s: comic %s has no issue %s", rel, comic.Name, number))
		case len(names) > 1:
			f.Rejections = append(f.Rejections, unattributedRejection(
				"%s: issue %s of comic %s is any of %s", rel, number, comic.Name, strings.Join(names, ", ")))
		}
		if len(f.Rejections) > 0 {
			insp.Files = append(insp.Files, f)
			return nil
		}
		name := names[0]
		plan, ok := plans[name]
		if !ok {
			var err error
			plan, err = w.resolveNonVideo(ctx, ns, importtarget.ImportTarget{Kind: commonv1.MediaKindComic, Name: comic.Name, Key: name}, task.QualityProfile)
			if err != nil {
				insp.Rejections = append(insp.Rejections, resolution(err))
				unresolved = true
				return nil
			}
			if len(plans) == 0 {
				setRoot(insp, plan.rootFolder)
			}
			plans[name] = plan
		}
		var hbErr error
		q, known, _ := FrozenFileQualityProbe(ctx, w.audioProbe(m, &hbErr), commonv1.MediaKindIssue, path, task.Release.Title, rel)
		if hbErr != nil {
			return hbErr
		}
		f.Frozen = schema.FrozenFields{ReleaseType: ReleaseTypeFor(commonv1.MediaKindIssue), Original: &original}
		if known {
			f.Frozen.Quality = &q
		}
		f.Proposed = &schema.ItemRef{Kind: objectKind(commonv1.MediaKindIssue), Namespace: ns, Name: name}
		f.Keys = []string{name}
		f.Dest = plan.dest(ctx, &f, rel, task.Release.Title, audiobookPart{})
		insp.Files = append(insp.Files, f)
		return nil
	})
}

// packIssueOf is the series and issue number a pack file's name reads: the
// comic parser's, else pkg/naming's own "{Comic Series Title} c{issue:000}".
// Both are "" when neither reads it.
func packIssueOf(rel string) (series, number string) {
	base := filepath.Base(rel)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	if p, err := release.ParseKind(base, commonv1.MediaKindComic); err == nil && p.Comic != nil && p.Comic.Issue != "" {
		return p.Comic.Series, p.Comic.Issue
	}
	if m := packIssueFileRE.FindStringSubmatch(base); m != nil {
		return m[1], m[2]
	}
	return "", ""
}

// comicTitles is every title a pack file may name the comic by, cleaned:
// its metadata's title and alternate titles and its folder's name.
func comicTitles(c *catalogv1alpha1.Comic) map[string]bool {
	out := map[string]bool{}
	add := func(t string) {
		if k := release.CleanTitle(t); k != "" {
			out[k] = true
		}
	}
	if md := c.Status.Metadata; md != nil {
		add(md.Title)
		for _, t := range md.AlternateTitles {
			add(t)
		}
	}
	if c.Status.Path != "" {
		add(stripYear(filepath.Base(c.Status.Path)))
	}
	return out
}

// folderYearRE is a folder name's trailing " (Year)".
var folderYearRE = regexp.MustCompile(`\s*\(\d{4}\)\s*$`)

// stripYear is a folder name without its trailing " (Year)".
func stripYear(name string) string { return folderYearRE.ReplaceAllString(name, "") }
