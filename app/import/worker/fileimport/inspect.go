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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/fsops"
	"github.com/mediactl/clustarr/pkg/mediainfo"
	"github.com/mediactl/clustarr/pkg/naming"
	"github.com/mediactl/clustarr/pkg/naming/catalogctx"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/records/agentrecords"
	"github.com/mediactl/clustarr/pkg/release"
)

// handleInspect answers one ImportInspectTask (ADR-0019 §6.9, step 1): it
// reads the payload, says what each file is -- parsed, probed, classed,
// mapped to its target, its import fields frozen and its library path
// rendered -- with every rejection and its class, and writes the record at
// RecordSubKey(entry, "inspect"). It decides nothing and writes no
// Kubernetes object: the manager's importplan decides.
func (w *Worker) handleInspect(ctx context.Context, m events.Message, env *events.Envelope) error {
	var task schema.ImportInspectTask
	if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
		return events.Discard("fileimport: malformed ImportInspectTask", err)
	}
	if task.Entry.UID == "" || task.Owner.Namespace == "" {
		return events.Discard("fileimport: an inspect task names no entry or owner", nil)
	}
	key := agentrecords.ImportKey(task.Entry.UID, schema.ImportSubInspect)
	if cur, _, ok, err := w.reader().Get(ctx, key); err != nil {
		return fmt.Errorf("fileimport: read the inspect record: %w", err)
	} else if ok && cur.Seq >= task.Seq {
		return nil // superseded, or already answered
	}
	log := logging.FromContext(ctx).With("namespace", task.Owner.Namespace, "owner", task.Owner.Name, "entry", task.Entry.ID)
	ctx = logging.NewContext(ctx, log)

	insp, err := w.inspect(ctx, m, &task)
	if err != nil {
		return err
	}
	now := w.now().UTC()
	rec := &schema.ImportRecord{
		RecordHeader: schema.RecordHeader{
			Item: &task.Owner, Sub: schema.ImportSubInspect, Seq: task.Seq, State: records.StateAnswered, AnsweredAt: &now,
		},
		Entry: task.Entry, Inspect: insp,
	}
	_, err = w.writer().Write(ctx, key, rec)
	if errors.Is(err, records.ErrTooLarge) {
		rec.Inspect = &schema.ImportInspection{Rejections: []schema.InspectRejection{blockedRejection(
			"the payload's inspection is larger than the import record holds (%d files); import its files by hand", len(insp.Files))}}
		_, err = w.writer().Write(ctx, key, rec)
	}
	if err != nil {
		return fmt.Errorf("fileimport: write the inspect record: %w", err)
	}
	log.Info("fileimport: inspected a completed download", "files", len(insp.Files), "rejections", len(insp.Rejections))
	return nil
}

// inspectRejection is one inspect rejection.
func inspectRejection(class commonv1.ImportRejectionClass, kind, format string, args ...any) schema.InspectRejection {
	return schema.InspectRejection{Class: string(class), Kind: kind, Text: fmt.Sprintf(format, args...)}
}

func transientRejection(format string, args ...any) schema.InspectRejection {
	return inspectRejection(commonv1.ImportClassTransient, "", format, args...)
}

func needsPersonRejection(format string, args ...any) schema.InspectRejection {
	return inspectRejection(commonv1.ImportClassNeedsPerson, "", format, args...)
}

// unattributedRejection is a needsPerson rejection of a file whose name does
// not say which item it is (schema.InspectKindUnattributed).
func unattributedRejection(format string, args ...any) schema.InspectRejection {
	return inspectRejection(commonv1.ImportClassNeedsPerson, schema.InspectKindUnattributed, format, args...)
}

func blockedRejection(format string, args ...any) schema.InspectRejection {
	return inspectRejection(commonv1.ImportClassNeedsPerson, schema.InspectKindBlocked, format, args...)
}

// notMediaRejection refuses a file the prober found is no media
// (mediainfo.ErrNotMedia), or damaged (mediainfo.ErrDamaged), as the
// release's fault: it is blocklisted and searched for again, never imported
// under its name. A file the import ran out of time to judge (errUnjudged)
// is no fault of the release: it is rejected as transient, so the import is
// inspected again and nothing of it reaches the library unread.
func notMediaRejection(rel string, err error) schema.InspectRejection {
	if errors.Is(err, errUnjudged) {
		return transientRejection("%s: %v, so it was not imported", rel, err)
	}
	if errors.Is(err, mediainfo.ErrDamaged) {
		return inspectRejection(commonv1.ImportClassReleaseFault, "", "%s: not a whole media file: %v", rel, err)
	}
	return inspectRejection(commonv1.ImportClassReleaseFault, "", "%s: not a playable media file: %v", rel, err)
}

func incidentalRejection(format string, args ...any) schema.InspectRejection {
	return inspectRejection("", schema.InspectKindIncidental, format, args...)
}

// resolution is the rejection a target resolution failure stands for: a
// target that does not exist or names no root folder (errBlocked) needs a
// person; anything else -- the cache, metadata not fetched yet -- is
// transient.
func resolution(err error) schema.InspectRejection {
	if errors.Is(err, errBlocked) {
		return blockedRejection("%s", blockedMessage(err))
	}
	return transientRejection("%v", err)
}

// targetOf is what the task imports to: the intent's target override, else
// the owner, keyed to the one Episode or Issue a Series or Comic entry
// covers. A lone target that is no Episode or Issue keys nothing: the
// downloads stage gives an entry covering no item (one re-created from its
// transfer's claim) the owner itself, and read as a key it named an episode
// after the series (talos, 2026-11-02), so such an import is attributed by
// its files' names, as a pack's is.
func targetOf(task *schema.ImportInspectTask) importtarget.ImportTarget {
	if o := task.TargetOverride; o != nil {
		return importtarget.ImportTarget{Kind: commonv1.MediaKind(strings.ToLower(o.Kind)), Name: o.Name}
	}
	t := importtarget.ImportTarget{Kind: commonv1.MediaKind(strings.ToLower(task.Owner.Kind)), Name: task.Owner.Name}
	if len(task.Targets) != 1 {
		return t
	}
	switch kind := commonv1.MediaKind(strings.ToLower(task.Targets[0].Kind)); {
	case t.Kind == commonv1.MediaKindSeries && kind == commonv1.MediaKindEpisode,
		t.Kind == commonv1.MediaKindComic && kind == commonv1.MediaKindIssue:
		t.Key = task.Targets[0].Name
	}
	return t
}

// grantedEpisodes are the series' episodes a task's targets name: the
// Episodes its download was grabbed for. A target that is the owner itself
// (an entry re-created from its transfer's claim) names none.
func grantedEpisodes(task *schema.ImportInspectTask, episodes []EpisodeCandidate) []EpisodeCandidate {
	var out []EpisodeCandidate
	for _, t := range task.Targets {
		if !strings.EqualFold(t.Kind, string(commonv1.MediaKindEpisode)) {
			continue
		}
		if i := slices.IndexFunc(episodes, func(c EpisodeCandidate) bool { return c.Name == t.Name }); i >= 0 {
			out = append(out, episodes[i])
		}
	}
	return out
}

// objectKind is a MediaKind as an object Kind.
func objectKind(k commonv1.MediaKind) string {
	s := string(k)
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// inspect reads the task's payload. Its error is only one the delivery
// must retry (a failed heartbeat, a cancelled context); every finding is
// in the inspection.
func (w *Worker) inspect(ctx context.Context, m events.Message, task *schema.ImportInspectTask) (*schema.ImportInspection, error) {
	insp := &schema.ImportInspection{}
	root := task.ContentRoot
	if root == "" {
		root = task.OutputPath
	}
	if root == "" {
		insp.Rejections = append(insp.Rejections, transientRejection("the transfer reports no content root yet"))
		return insp, nil
	}
	if _, err := statDir(root); err != nil {
		insp.Rejections = append(insp.Rejections, transientRejection("content root %q is not accessible: %v", root, err))
		return insp, nil
	}
	target := targetOf(task)
	if task.Purpose == commonv1.DownloadPurposeAudioDonor {
		return insp, w.inspectDonor(ctx, m, task, root, target, insp)
	}
	ref := target.FileRef()
	switch {
	case ref.Kind == commonv1.MediaKindMovie:
		return insp, w.inspectMovie(ctx, m, task, root, ref.Name, insp)
	case IsNonVideoFileKind(ref.Kind):
		return insp, w.inspectNonVideo(ctx, m, task, root, target, insp)
	case ref.Kind == commonv1.MediaKindSeries || ref.Kind == commonv1.MediaKindEpisode:
		return insp, w.inspectEpisodes(ctx, m, task, root, target, insp)
	case ref.Kind == commonv1.MediaKindComic:
		// A comic's download that keys no one issue: a volume pack, each
		// file attributed by the issue its name numbers.
		return insp, w.inspectIssuePack(ctx, m, task, root, target, insp)
	}
	// An artist or author holds no files itself: choosing which child
	// they belong to is a guess (P53).
	insp.Rejections = append(insp.Rejections, blockedRejection(
		"target %s is a %s, which holds no files itself; import it naming the album or book the files belong to",
		target, ref.Kind))
	return insp, nil
}

// walk classifies every file under root for kind, beating on m, and hands
// each media file (and, under a manual import with no real media beside it,
// each suspected sample) to visit; a suspected sample otherwise and an
// unreadable entry are recorded as rejected files.
func (w *Worker) walk(
	ctx context.Context, m events.Message, kind commonv1.MediaKind, root string, manual bool, insp *schema.ImportInspection,
	visit func(path string, info os.FileInfo) error,
) error {
	classifier := ClassifierFor(kind, root, w.SampleMaxBytes)
	besideMedia := false
	if manual {
		n, err := countMedia(ctx, classifier, root, 1)
		if err != nil {
			insp.Rejections = append(insp.Rejections, transientRejection("%v", err))
			return nil
		}
		besideMedia = n > 0
	}
	var (
		last     time.Time
		visitErr error
	)
	err := classifier.Walk(ctx, root, func(path string, info os.FileInfo, class fsops.FileClass) error {
		if err := w.beat(ctx, m, &last); err != nil {
			visitErr = err
			return err
		}
		rel := relPath(root, path)
		switch class {
		case fsops.ClassMedia:
			if err := visit(path, info); err != nil {
				visitErr = err
				return err
			}
		case fsops.ClassSuspectedSample:
			reason := SuspectedSampleReason(info.Size(), w.SampleMaxBytes)
			switch {
			case manual && !besideMedia:
				if err := visit(path, info); err != nil {
					visitErr = err
					return err
				}
			case manual:
				insp.Files = append(insp.Files, schema.InspectedFile{
					Path: path, SizeBytes: info.Size(), Sample: true,
					Rejections: []schema.InspectRejection{incidentalRejection("%s: %s; left behind by this manual import because "+
						"the download also holds real media, and this is the promo clip beside it", rel, reason)},
				})
			default:
				insp.Files = append(insp.Files, schema.InspectedFile{
					Path: path, SizeBytes: info.Size(), Sample: true,
					Rejections: []schema.InspectRejection{inspectRejection(commonv1.ImportClassNeedsPerson, schema.InspectKindSample,
						"%s: %s; only a manual import imports it", rel, reason)},
				})
			}
		}
		return nil
	}, func(path string, err error) error {
		insp.Files = append(insp.Files, schema.InspectedFile{Path: path, Rejections: []schema.InspectRejection{
			transientRejection("%s: could not be read, so nothing in it was imported: %v", relPath(root, path), err),
		}})
		return nil
	})
	switch {
	case visitErr != nil:
		return visitErr
	case err != nil && ctx.Err() == nil:
		insp.Rejections = append(insp.Rejections, transientRejection("the payload could not be walked: %v", err))
		return nil
	}
	return err
}

// videoFacts is what one video file's read settles before its target's
// naming.
type videoFacts struct {
	parsed  *release.ParsedRelease
	mi      *commonv1.MediaInfo
	score   int
	matched []string
	// notMedia is the probe's verdict that the file is no media
	// (mediainfo.ErrNotMedia); the caller refuses it (notMediaRejection).
	notMedia error
}

// readVideo probes a parsed video file, corrects its quality from the probe
// and scores it against prof: ReleaseTitle custom formats read sceneName
// (the release's name for this file) else the file name.
func (w *Worker) readVideo(
	ctx context.Context, m events.Message, path, rel, sceneName string, parsed *release.ParsedRelease,
	prof quality.Profile, originalLanguageName string, grabbed []string, pre *probed,
) (videoFacts, error) {
	parsed.Languages = parsed.LanguagesWith(originalLanguageName, release.GroupLanguagesFrom(ctx))
	p := pre
	if p == nil {
		pp, err := w.probeFile(ctx, m, path, rel)
		if err != nil {
			return videoFacts{}, err
		}
		p = &pp
	}
	if p.notMedia != nil {
		return videoFacts{parsed: parsed, notMedia: p.notMedia}, nil
	}
	mi := p.mi
	// The probe's tagged audio tracks name the file's languages (Sonarr's
	// AggregateLanguage, where MediaInfo outranks the file's and the
	// release's names): a title's MULTI names nothing, so Solo Leveling's
	// OldT pack froze as Japanese alone with fourteen tracks (talos,
	// 2026-10-27). An untagged track leaves the names' reading -- unless
	// the grab read the release's languages (grabbed, the indexer's reading
	// where it reports one): then the file's are its tagged tracks' and
	// those (owner, 2026-11-26: a Blu-ray remux listed English and Japanese
	// whose English dub carried no tag froze as Japanese alone). The
	// transcode names the untagged track by them (standard.nameUntagged).
	if names := probedLanguageNames(mi); len(names) > 0 {
		parsed.Languages = names
	} else if names := untaggedLanguageNames(mi, grabbed); len(names) > 0 {
		parsed.Languages = names
	}
	parsed.Quality, _ = quality.AugmentFromMediaInfo(parsed.Quality, mi)
	// Names that say no quality leave it to the file: the profile judges
	// what the probe found (quality.ResolveUnknown).
	if q, ok := quality.ResolveUnknown(parsed.Quality, mi); ok {
		parsed.Quality = q
	}
	title := sceneName
	if title == "" {
		title = filepath.Base(path)
	}
	ic := catalogue.ItemContext{
		OriginalLanguageName: originalLanguageName, ReleaseType: parsed.ReleaseType,
		ReleaseTitle: title, Filename: filepath.Base(path),
	}
	score, matched := prof.Score(ctx, w.Catalogue, parsed, ic)
	return videoFacts{parsed: parsed, mi: mi, score: score, matched: matched}, nil
}

// probed is one file's probe, read once. readVideo probes the file itself,
// or takes a probe read before it had a parse to judge: inspectEpisodes
// reads a hashed pack file's container title for the numbering its name
// lacks, and the import must not probe the file twice for it.
type probed struct {
	mi       *commonv1.MediaInfo
	raw      *mediainfo.Raw
	notMedia error
}

func (w *Worker) probeFile(ctx context.Context, m events.Message, path, rel string) (probed, error) {
	mi, raw, notMedia, err := w.probeVideo(ctx, m, path, rel)
	return probed{mi: mi, raw: raw, notMedia: notMedia}, err
}

// titleNames reads the numbering a pack file's name lacks from its
// container's title tag, which uploaders who hash the file names of an
// obfuscated season pack ("02fb98288e35eea0f5b10ea420980959.mkv") often
// leave as the episode's release name. No usenet client can restore such a
// name: the job's name is the season's, not any episode's (SABnzbd's
// "Deobfuscate final filenames" stops at one file). It returns the title's
// parse when the title names an episode, else the title it read, for the
// rejection to say so.
func titleNames(raw *mediainfo.Raw) (*release.ParsedRelease, string) {
	title := mediainfo.FormatTag(raw, "title")
	if title == "" {
		return nil, ""
	}
	p, err := release.Parse(title, release.Options{Kind: commonv1.MediaKindEpisode})
	if err != nil || (len(p.Episodes)+len(p.Absolute) == 0 && p.AirDate == nil) {
		return nil, title
	}
	return p, title
}

// frozenFields is the import fields a video file freezes (P49).
func frozenFields(v videoFacts, prof quality.Profile) schema.FrozenFields {
	q, rev := v.parsed.Quality, v.parsed.Revision
	score := int32(v.score) //nolint:gosec // a custom-format score is a small bounded sum
	original := true
	f := schema.FrozenFields{
		Quality: &q, Revision: &rev, ReleaseType: v.parsed.ReleaseType,
		ReleaseGroup: importText(v.parsed.Group, catalogv1alpha1.MaxReleaseGroupLength),
		Languages:    v.parsed.Languages, FormatScore: &score,
		MatchedFormats: capMatchedFormats(v.matched), ProfileHash: prof.Hash, Original: &original,
	}
	if ed := importText(v.parsed.Edition, catalogv1alpha1.MaxEditionLength); ed != "" {
		f.Edition = &ed
	}
	return f
}

// maxFileLanguages is MediaFileSpec.Languages' MaxItems.
const maxFileLanguages = 64

// probedLanguageNames is the file's languages as its probe's audio tracks
// name them, in the catalogue's vocabulary ("Japanese"), in track order,
// each once -- or nil when a track is untagged (decision.AudioLanguages
// then names none) or no track's code has a name.
func probedLanguageNames(mi *commonv1.MediaInfo) []string {
	var out []string
	for _, code := range decision.AudioLanguages(mi) {
		name, ok := catalogue.LanguageName(code)
		if !ok || slices.Contains(out, name) {
			continue
		}
		out = append(out, name)
		if len(out) == maxFileLanguages {
			break
		}
	}
	return out
}

// untaggedLanguageNames is the languages of a file whose probe leaves them
// unknown because a track is untagged, when the grab read the release's
// (grabbed, in the catalogue's names): the tagged tracks' names in track
// order, then the grab's, each once. nil when the probe names every track
// or none is tagged, when it has no audio, or when the grab read none: the
// names' reading stands.
func untaggedLanguageNames(mi *commonv1.MediaInfo, grabbed []string) []string {
	if mi == nil || len(mi.Audio) == 0 || len(grabbed) == 0 || decision.AudioLanguages(mi) != nil {
		return nil
	}
	var out []string
	add := func(name string) {
		if name != "" && !slices.Contains(out, name) && len(out) < maxFileLanguages {
			out = append(out, name)
		}
	}
	for _, a := range mi.Audio {
		// A code the catalogue cannot name is an untagged one ("und") or
		// one it has no word for; neither names a language here.
		if name, ok := catalogue.ResolveLanguageName(a.Language); ok {
			add(name)
		}
	}
	if len(out) == 0 {
		return nil
	}
	for _, g := range grabbed {
		if name, ok := catalogue.ResolveLanguageName(g); ok {
			add(name)
		}
	}
	return out
}

// bitDepth is mi's video bit depth, read from its pixel format when the
// probe recorded none.
func bitDepth(mi *commonv1.MediaInfo) int32 {
	if mi.VideoBitDepth == 0 && strings.Contains(mi.PixelFormat, "10") {
		return 10
	}
	return mi.VideoBitDepth
}

// summaryOf is a probe as an inspection reports it; recorded are the
// languages the file's record will name (its frozen spec.languages), which
// name a single untagged audio track (decision.FileAudioLanguages).
func summaryOf(mi *commonv1.MediaInfo, recorded []string) *schema.ProbeSummary {
	if mi == nil {
		return nil
	}
	return &schema.ProbeSummary{
		VideoCodec: mi.VideoCodec, Width: mi.Width, Height: mi.Height, HDR: string(mi.Hdr),
		DisplayAspectMilli: mi.DisplayAspectMilli,
		VideoBitDepth:      bitDepth(mi),
		AudioLanguages:     decision.FileAudioLanguages(mi, recorded),
		DurationSeconds:    mi.RuntimeMillis / 1000,
		Transcoded:         mi.TranscodeProfile != "" || mi.TranscodedElsewhere(),
		ProfileTag:         mi.TranscodeProfile,
	}
}

// factsOf is a parse as an inspection reports it.
func factsOf(p *release.ParsedRelease) schema.ParsedFacts {
	var f schema.ParsedFacts
	for _, n := range p.Seasons {
		f.Seasons = append(f.Seasons, int32(n)) //nolint:gosec // a season number
	}
	for _, n := range p.Episodes {
		f.Episodes = append(f.Episodes, int32(n)) //nolint:gosec // an episode number
	}
	for _, n := range p.Absolute {
		f.Absolute = append(f.Absolute, int32(n)) //nolint:gosec // an absolute number
	}
	if p.AirDate != nil {
		f.AirDate = p.AirDate.UTC().Format("2006-01-02")
	}
	f.FullSeason, f.MultiSeason = p.FullSeason, p.MultiSeason
	return f
}

// frozenSpec is the MediaFileSpec catalogctx.File renders a file's name
// from: the fields the import freezes.
func frozenSpec(f schema.FrozenFields, releaseTitle string) *catalogv1alpha1.MediaFileSpec {
	s := &catalogv1alpha1.MediaFileSpec{
		ReleaseGroup: f.ReleaseGroup, MatchedFormats: f.MatchedFormats,
		ImportedFrom: &catalogv1alpha1.ImportSource{ReleaseTitle: importText(releaseTitle, catalogv1alpha1.MaxReleaseTitleLength)},
	}
	if f.Quality != nil {
		s.Quality = *f.Quality
	}
	if f.Revision != nil {
		s.Revision = *f.Revision
	}
	if f.Edition != nil {
		s.Edition = *f.Edition
	}
	return s
}

// originalName is a language tag's name in the catalogue's vocabulary.
func originalName(tag string) string {
	if tag == "" {
		return ""
	}
	n, _ := catalogue.LanguageName(tag)
	return n
}

// inspectMovie reads a movie's payload.
func (w *Worker) inspectMovie(
	ctx context.Context, m events.Message, task *schema.ImportInspectTask, root, name string, insp *schema.ImportInspection,
) error {
	ns := task.Owner.Namespace
	var movie catalogv1alpha1.Movie
	if err := w.getItem(ctx, ns, "movie", name, &movie); err != nil {
		insp.Rejections = append(insp.Rejections, resolution(err))
		return nil
	}
	if movie.Status.Metadata == nil {
		insp.Rejections = append(insp.Rejections, transientRejection("movie %s has no metadata yet", name))
		return nil
	}
	rf, err := w.getRoot(ctx, ns, movie.Spec.RootFolderRef)
	if err != nil {
		insp.Rejections = append(insp.Rejections, resolution(err))
		return nil
	}
	prof, err := w.resolveProfile(ctx, task.QualityProfile, movie.Spec.QualityProfileRef)
	if err != nil {
		insp.Rejections = append(insp.Rejections, resolution(err))
		return nil
	}
	setRoot(insp, rf)
	base, _ := catalogctx.Movie(&movie)
	base.Language = catalogctx.ConfiguredLanguage(&prof)
	lang := originalName(movie.Status.Metadata.OriginalLanguage)
	target := &schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: ns, Name: movie.Name, UID: string(movie.UID)}}
	manual := task.Manual || task.Override
	if err := w.walk(ctx, m, commonv1.MediaKindMovie, root, manual,
		insp, w.movieVisit(ctx, m, insp, &movie, rf, prof, base, lang, task.Release.Languages, target, root, task.Release.Title, task.Part)); err != nil {
		return err
	}
	// A set's other parts (a movie released in parts): each part's payload
	// is walked as the first's, its files tagged with the part.
	for _, part := range task.Parts {
		pr := part.Root()
		if pr == "" {
			insp.Rejections = append(insp.Rejections, transientRejection("part %d of the set reports no content root yet", part.Part))
			continue
		}
		if _, err := statDir(pr); err != nil {
			insp.Rejections = append(insp.Rejections, transientRejection("part %d's content root %q is not accessible: %v", part.Part, pr, err))
			continue
		}
		if err := w.walk(ctx, m, commonv1.MediaKindMovie, pr, manual,
			insp, w.movieVisit(ctx, m, insp, &movie, rf, prof, base, lang, task.Release.Languages, target, pr, part.Title, part.Part)); err != nil {
			return err
		}
	}
	return nil
}

// movieVisit inspects one media file of a movie's payload under root, the
// release title its file name falls back to and scores by being title, and
// part the set part the payload is (zero for no set).
func (w *Worker) movieVisit(
	ctx context.Context, m events.Message, insp *schema.ImportInspection, movie *catalogv1alpha1.Movie,
	rf *catalogv1alpha1.RootFolder, prof quality.Profile, base naming.Context, lang string, grabbed []string,
	target *schema.ItemRef, root, title string, part int32,
) func(path string, info os.FileInfo) error {
	return func(path string, info os.FileInfo) error {
		rel := relPath(root, path)
		f := schema.InspectedFile{Path: path, SizeBytes: info.Size(), Part: part}
		parsed, perr := parseMediaFile(path, title, commonv1.MediaKindMovie)
		if perr != nil {
			f.Rejections = append(f.Rejections, unattributedRejection("%s: could not parse the filename: %v", rel, perr))
			insp.Files = append(insp.Files, f)
			return nil
		}
		v, err := w.readVideo(ctx, m, path, rel, title, parsed, prof, lang, grabbed, nil)
		if err != nil {
			return err
		}
		if v.notMedia != nil {
			f.Rejections = append(f.Rejections, notMediaRejection(rel, v.notMedia))
			insp.Files = append(insp.Files, f)
			return nil
		}
		f.Parsed, f.Probe = factsOf(v.parsed), summaryOf(v.mi, v.parsed.Languages)
		f.Frozen = frozenFields(v, prof)
		nctx := catalogctx.File(ctx, base, frozenSpec(f.Frozen, title), v.mi)
		dest, derr := catalogctx.MovieFilePath(rf, movie, nctx, catalogctx.ContainerExt(v.mi, path))
		if derr != nil {
			f.Rejections = append(f.Rejections, blockedRejection("%s: could not render a destination path: %v", rel, derr))
			insp.Files = append(insp.Files, f)
			return nil
		}
		f.Proposed, f.Keys, f.Dest = target, []string{movie.Name}, dest
		insp.Files = append(insp.Files, f)
		return nil
	}
}

// inspectEpisodes reads an episode's or a season pack's payload: each file
// is attributed by the numbering its name carries (MatchEpisodes) to
// episodes of the target's series (P63), or under a manual import to one
// named episode a file whose name carries no numbering.
func (w *Worker) inspectEpisodes(
	ctx context.Context, m events.Message, task *schema.ImportInspectTask, root string, target importtarget.ImportTarget,
	insp *schema.ImportInspection,
) error {
	ns := task.Owner.Namespace
	plan, err := w.resolveSeries(ctx, ns, target, task.QualityProfile)
	if err != nil {
		insp.Rejections = append(insp.Rejections, resolution(err))
		return nil
	}
	setRoot(insp, plan.rootFolder)
	manual := task.Manual || task.Override
	classifier := ClassifierFor(commonv1.MediaKindEpisode, root, w.SampleMaxBytes)
	videos, err := countMedia(ctx, classifier, root, 2)
	if err != nil {
		insp.Rejections = append(insp.Rejections, transientRejection("%v", err))
		return nil
	}
	// The release title is the scene name of an episode file only when it
	// is not a full season's and the download holds no other video file
	// (Sonarr's SceneNameCalculator).
	titled, terr := release.Parse(task.Release.Title, release.Options{Kind: commonv1.MediaKindEpisode})
	if terr != nil {
		titled = nil
	}
	if videos == 1 {
		if titled != nil && !titled.FullSeason {
			plan.sceneName, plan.sceneParsed = task.Release.Title, titled
		}
		if !manual {
			plan.granted = grantedEpisodes(task, plan.episodes)
		}
	}
	// The season a file's bare number is read in is its download's: the
	// one its release title names, else the one it was grabbed for. A
	// person's own target says nothing of what the grab took it for, and
	// the episode a person names is that person's to say.
	if !manual || plan.named == nil {
		var grabbed []EpisodeCandidate
		if task.TargetOverride == nil {
			grabbed = grantedEpisodes(task, plan.episodes)
		}
		plan.season = downloadSeason(titled, plan.numbering, grabbed)
	}
	series := plan.series
	language := catalogctx.ConfiguredLanguage(&plan.profile)
	// What the files no name pattern reads are, from what is known of the
	// download: one season's, whose episodes have numbers and titles
	// (packEpisodes). Read over all of them at once, since what tells a
	// pack's files apart is only seen across them.
	var packRead map[string]int
	if plan.season > 0 && videos > 1 {
		unread, err := unreadPackFiles(ctx, classifier, root, plan.sceneName, seriesTitles(plan.series), plan.season)
		if err != nil {
			insp.Rejections = append(insp.Rejections, transientRejection("%v", err))
			return nil
		}
		// By name: two files of one name in different folders are told
		// apart by nothing here, and neither is read.
		names, twice := make([]string, 0, len(unread)), false
		for _, p := range unread {
			twice = twice || slices.Contains(names, baseName(p))
			names = append(names, baseName(p))
		}
		if !twice {
			packRead = packEpisodes(names, plan.episodes, plan.season)
		}
	}
	return w.walk(ctx, m, commonv1.MediaKindEpisode, root, manual, insp, func(path string, info os.FileInfo) error {
		rel := relPath(root, path)
		f := schema.InspectedFile{Path: path, SizeBytes: info.Size()}
		parsed, perr := parseMediaFile(path, plan.sceneName, commonv1.MediaKindEpisode)
		if perr != nil {
			// A pack's file named for its episode alone, with no title for
			// a release pattern to read: "S02EP01.mkv", "[Prof] Episode 01
			// - The Wind Blows.mkv" (bareEpisode).
			if bp := bareEpisode(path, plan.season); bp != nil {
				parsed, perr = bp, nil
			} else if tp := titledEpisode(path, seriesTitles(plan.series), plan.season); tp != nil {
				// "<the series' title> 01.mkv" (titledEpisode).
				parsed, perr = tp, nil
			} else if n, ok := packRead[baseName(path)]; ok {
				// Named by nothing a pattern reads, and told apart from the
				// pack's other files by its episode's number or title.
				logging.FromContext(ctx).Info("fileimport: a pack's file is read from its download's season and episodes",
					"source", rel, "season", plan.season, "episode", n)
				parsed, perr = packEpisode(plan.season, n), nil
			}
		}
		if perr != nil && manual && plan.named != nil {
			// A person named the episode, and a name no episode pattern reads
			// carries no numbering either: it is the named episode's file,
			// its quality read from the name as any title's is. Before, the
			// rejection's own hint -- import it by hand with a target --
			// could never take such a file (found by the smoke test,
			// 2026-10-07).
			if np, nerr := release.ParsePath(path, release.Options{Kind: commonv1.MediaKindMovie}); nerr == nil {
				parsed, perr = np, nil
			}
		}
		var pre *probed
		if perr != nil {
			// A name that names nothing, and no person's pick: a hashed
			// file of an obfuscated season pack. Its container title may
			// still name the episode (titleNames); the probe that reads it
			// is the import's one probe of the file.
			p, err := w.probeFile(ctx, m, path, rel)
			if err != nil {
				return err
			}
			pre = &p
			if p.notMedia != nil {
				f.Rejections = append(f.Rejections, notMediaRejection(rel, p.notMedia))
				insp.Files = append(insp.Files, f)
				return nil
			}
			switch tp, title := titleNames(p.raw); {
			case tp != nil:
				logging.FromContext(ctx).Info("fileimport: the file's container title names it", "source", rel, "title", title)
				parsed, perr = tp, nil
			case title != "":
				perr = fmt.Errorf("%w; its container title %.120q names no episode", perr, title)
			}
		}
		if perr != nil {
			f.Rejections = append(f.Rejections, unattributedRejection("%s: could not parse the filename: %v", rel, perr))
			insp.Files = append(insp.Files, f)
			return nil
		}
		fillFromRelease(parsed, task.Release.Title, commonv1.MediaKindEpisode)
		eps, reason := MatchDownloaded(parsed, series.Spec.SeriesType, plan.episodes, plan.numbering)
		if own, ok := inDownloadSeason(parsed, eps, reason, plan.episodes, plan.numbering, plan.season); ok {
			// "Show - 07" in a download of season 2: the number is that
			// season's episode, not the seventh of the series.
			counted := reason
			if counted == "" {
				counted = strings.Join(names(eps), ", ")
			}
			logging.FromContext(ctx).Info("fileimport: the file's number is read in the season its download is of",
				"source", rel, "season", plan.season, "counted", counted, "episodes", names(own))
			parsed.Seasons, parsed.Episodes, parsed.Absolute = []int{plan.season}, slices.Clone(parsed.Absolute), nil
			eps, reason = own, ""
		}
		if reason != "" && plan.sceneParsed != nil {
			// The download's one video file names no episode of the series,
			// and its release title names one: the file is the release's,
			// as Sonarr takes a lone file's episodes from the download
			// client's title. GUACAMOLE's "gua-drifters.2016.e08-1080p.mkv"
			// read as absolute episode 1080 (talos, 2026-11-02), and an
			// engine-renamed file as its entry id's hash (2026-10-27).
			if reps, rreason := MatchDownloaded(plan.sceneParsed, series.Spec.SeriesType, plan.episodes, plan.numbering); rreason == "" {
				logging.FromContext(ctx).Info("fileimport: the release title names the episode the file's name does not",
					"source", rel, "file", reason, "episodes", names(reps))
				takeNumbering(parsed, plan.sceneParsed)
				eps, reason = reps, ""
			}
		}
		if kept := narrowToGranted(eps, plan.granted); reason == "" && len(kept) < len(eps) {
			logging.FromContext(ctx).Info("fileimport: the file is taken for the episodes its download was grabbed for",
				"source", rel, "names", names(eps), "episodes", names(kept))
			eps = kept
		}
		f.Parsed = factsOf(parsed)
		if reason != "" {
			// A person's named episode takes a file whose name carries no
			// numbering, or the download's one video file whatever its name
			// says; a pack's numbered files are never all the named one.
			numbered := len(parsed.Episodes)+len(parsed.Absolute) > 0 || parsed.AirDate != nil
			if !manual || plan.named == nil || (numbered && videos != 1) {
				f.Rejections = append(f.Rejections, unattributedRejection("%s: not attributable to an episode of series %s: %s",
					rel, series.Name, reason))
				insp.Files = append(insp.Files, f)
				return nil
			}
			eps = []EpisodeCandidate{*plan.named}
		}
		v, err := w.readVideo(ctx, m, path, rel, plan.sceneName, parsed, plan.profile, plan.originalLanguageName, task.Release.Languages, pre)
		if err != nil {
			return err
		}
		if v.notMedia != nil {
			f.Rejections = append(f.Rejections, notMediaRejection(rel, v.notMedia))
			insp.Files = append(insp.Files, f)
			return nil
		}
		f.Probe = summaryOf(v.mi, v.parsed.Languages)
		f.Frozen = frozenFields(v, plan.profile)
		nctx, _ := catalogctx.Episode(series, episodesFor(eps))
		nctx.Language = language
		nctx = catalogctx.File(ctx, nctx, frozenSpec(f.Frozen, task.Release.Title), v.mi)
		dest, derr := catalogctx.EpisodeFilePath(plan.rootFolder, series, nctx, catalogctx.ContainerExt(v.mi, path))
		if derr != nil {
			f.Rejections = append(f.Rejections, blockedRejection("%s: could not render a destination path: %v", rel, derr))
			insp.Files = append(insp.Files, f)
			return nil
		}
		f.Proposed = &schema.ItemRef{Kind: "Episode", Ref: schema.Ref{Namespace: ns, Name: eps[0].Name}}
		f.Keys, f.Dest = names(eps), dest
		insp.Files = append(insp.Files, f)
		return nil
	})
}

// inspectNonVideo reads an album's, book's, audiobook's or issue's
// payload: its quality frozen by extension or an audio probe, its path
// under the item's folder.
func (w *Worker) inspectNonVideo(
	ctx context.Context, m events.Message, task *schema.ImportInspectTask, root string, target importtarget.ImportTarget,
	insp *schema.ImportInspection,
) error {
	ns := task.Owner.Namespace
	plan, err := w.resolveNonVideo(ctx, ns, target, task.QualityProfile)
	if err != nil {
		insp.Rejections = append(insp.Rejections, resolution(err))
		return nil
	}
	setRoot(insp, plan.rootFolder)
	kind := plan.ref.Kind
	lone := false
	if kind == commonv1.MediaKindAlbum {
		// A one-track album's lone file is that track whatever its name
		// says; two files for it are not both that track.
		if n, err := countMedia(ctx, ClassifierFor(kind, root, w.SampleMaxBytes), root, 2); err == nil && n == 1 {
			lone = true
		}
	}
	// Every track takes one file (2026-11-10 design D6): the second file
	// attributed to a track is held for a person with the first's name --
	// unless the two are of different qualities the profile ranks, when
	// the better is the track's and the other is left behind
	// (betterTrackFile).
	taken := map[string]string{}
	takenAt := map[string]int{}
	proposed := &schema.ItemRef{Kind: objectKind(kind), Ref: schema.Ref{Namespace: ns, Name: plan.ref.Name}}
	first := len(insp.Files)
	err = w.walk(ctx, m, kind, root, task.Manual || task.Override, insp, func(path string, info os.FileInfo) error {
		rel := relPath(root, path)
		f := schema.InspectedFile{Path: path, SizeBytes: info.Size()}
		var hbErr error
		q, known, ap, perr := frozenFileQualityProbe(ctx, w.audioProbe(m, &hbErr), kind, path, task.Release.Title, rel)
		if hbErr != nil {
			return hbErr
		}
		if bad := emptyOrUnplayable(info, perr); bad != nil {
			f.Rejections = append(f.Rejections, notMediaRejection(rel, bad))
			insp.Files = append(insp.Files, f)
			return nil
		}
		original := true
		f.Frozen = schema.FrozenFields{ReleaseType: ReleaseTypeFor(kind), Original: &original}
		if known {
			f.Frozen.Quality = &q
		}
		switch kind {
		case commonv1.MediaKindAlbum:
			id, reason := AttributeTrack(plan.tracks, plan.media, ap, rel, lone)
			switch {
			case id == "":
				f.Rejections = append(f.Rejections, needsPersonRejection("%s", reason))
			case taken[id] != "":
				old := &insp.Files[takenAt[id]]
				switch betterTrackFile(plan.profile, old.Frozen.Quality, f.Frozen.Quality) {
				case -1:
					f.Rejections = append(f.Rejections, incidentalRejection(
						"%s: %s, of a better quality, is track %s", rel, taken[id], id))
				case 1:
					old.Frozen.Track = ""
					old.Rejections = append(old.Rejections, incidentalRejection(
						"%s: %s, of a better quality, is track %s", taken[id], rel, id))
					taken[id], takenAt[id] = rel, len(insp.Files)
					f.Frozen.Track = id
				default:
					f.Rejections = append(f.Rejections, needsPersonRejection("%s and %s are both track %s of the selected release", taken[id], rel, id))
				}
			default:
				taken[id], takenAt[id] = rel, len(insp.Files)
				f.Frozen.Track = id
			}
		case commonv1.MediaKindAudiobook:
			f.Frozen.PartIndex = PartIndexOf(ap, rel)
		}
		f.Proposed, f.Keys = proposed, []string{plan.ref.Name}
		if kind != commonv1.MediaKindAudiobook {
			f.Dest = plan.dest(ctx, &f, rel, task.Release.Title, audiobookPart{})
		}
		insp.Files = append(insp.Files, f)
		return nil
	})
	switch kind {
	case commonv1.MediaKindAlbum:
		keepOwnNamesOnCollision(insp.Files[first:], func(f *schema.InspectedFile) string {
			return naming.SanitizePath(filepath.Join(plan.folder, plan.fileName(relPath(root, f.Path))), naming.DefaultSanitizeOptions())
		})
	case commonv1.MediaKindAudiobook:
		// A part's name carries its place among the import's parts, so the
		// parts are placed once the walk has found them all.
		plan.placeParts(ctx, insp.Files[first:], root, task.Release.Title)
	}
	return err
}

// betterTrackFile compares two files of one track by the profile: -1 when
// the first (the file taken) is of a quality it ranks above the second's,
// 1 for the reverse, 0 when it ranks neither above the other (the same
// quality, or two it does not rank). A release that carries each track
// twice -- "[FLAC+MP3]", a folder of each -- held every track for a person;
// two copies of one track in two formats are no guess to choose between.
func betterTrackFile(p quality.Profile, taken, next *commonv1.Quality) int {
	switch {
	case taken == nil && next == nil:
		return 0
	case next == nil:
		if _, ok := p.Index(*taken); ok {
			return -1
		}
		return 0
	case taken == nil:
		if _, ok := p.Index(*next); ok {
			return 1
		}
		return 0
	case p.Outranks(*taken, *next):
		return -1
	case p.Outranks(*next, *taken):
		return 1
	}
	return 0
}

// inspectDonor reads an audio donor's payload: its largest media or
// Matroska audio file, probed for its audio languages.
func (w *Worker) inspectDonor(
	ctx context.Context, m events.Message, task *schema.ImportInspectTask, root string, target importtarget.ImportTarget,
	insp *schema.ImportInspection,
) error {
	ns := task.Owner.Namespace
	item, err := w.donorItem(ctx, ns, target.FileRef())
	if err != nil {
		insp.Rejections = append(insp.Rejections, transientRejection("%v", err))
		return nil
	}
	if item == nil {
		insp.Rejections = append(insp.Rejections, inspectRejection(commonv1.ImportClassItemState, "",
			"a donor is for an episode or a movie; %s %q is gone or neither", target.Kind, target.Name))
		return nil
	}
	rf, err := w.getRoot(ctx, ns, item.rootFolder)
	if err != nil {
		insp.Rejections = append(insp.Rejections, resolution(err))
		return nil
	}
	setRoot(insp, rf)
	src, info, err := donorFile(root)
	if err != nil {
		insp.Rejections = append(insp.Rejections, transientRejection("content root %q: %v", root, err))
		return nil
	}
	if src == "" {
		return nil
	}
	// A donor is judged on its probe alone; a worker with no prober cannot
	// judge one, which is no fault of the release: the delivery is retried.
	if w.Prober == nil {
		return fmt.Errorf("fileimport: an audio donor and this worker has no prober to judge it")
	}
	// A donor that is no media is left unprobed, as a failed probe always
	// was: its plan reads that as "could not be probed".
	mi, _, _, err := w.probeVideo(ctx, m, src, relPath(root, src))
	if err != nil {
		return err
	}
	insp.Files = append(insp.Files, schema.InspectedFile{
		Path: src, SizeBytes: info.Size(), Probe: summaryOf(mi, nil),
		Proposed: &schema.ItemRef{Kind: objectKind(kindOf(item.obj)), Ref: schema.Ref{
			Namespace: ns, Name: item.obj.GetName(), UID: string(item.obj.GetUID()),
		}},
	})
	return nil
}

// setRoot records the root folder the files go under.
func setRoot(insp *schema.ImportInspection, rf *catalogv1alpha1.RootFolder) {
	if rf == nil {
		return
	}
	insp.RootFolder, insp.RecycleBin, insp.MinFreeBytes = rf.Spec.Path, rf.Spec.RecycleBin.Path, rf.Spec.MinFreeBytes
}
