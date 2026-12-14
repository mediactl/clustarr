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

package decision

import (
	"context"
	"math"
	"slices"

	common "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
	"github.com/mediactl/clustarr/pkg/release"
)

// Evaluate runs the §8.2 checklist against every release in rels for one
// Target, in the order: identity (is the release for this item at all --
// identity.go), protocol enabled, availability (skipped when o.UserInvoked),
// size, quality-in-profile + MinFormatScore, language, sample, blocklist +
// already-imported, queue preference, the transcoded-final check (a
// transcoded current file is never upgraded automatically; skipped when
// o.UserInvoked), then the UpgradableSpecification table via
// p.UpgradeDecision. Every applicable
// check runs (nothing short-circuits except an unparseable title), so a
// release can carry more than one Rejection -- matching the real
// DownloadDecision's Rejections list, which Approved/TemporarilyRejected
// are then derived from exactly as Radarr's DownloadDecision does
// (Disagreement 6).
//
// It is EvaluateRelease and ItemStateRejections in one pass, in today's
// order (ADR-0019 §3.5 P8): an agent runs the release half, the manager's
// grab planner the item-state half against fresh state.
func Evaluate(ctx context.Context, t Target, p quality.Profile, cat *catalogue.Catalogue, rels []common.ReleaseInfo, o Options) []Decision {
	return evaluate(ctx, t, p, cat, rels, o, true)
}

// EvaluateRelease is Evaluate without the item-state rules (ADR-0019 §3.5
// P8, §6.6): identity, protocol, availability, size, quality and custom
// format score, language or audio policy, sample, and a donor's languages --
// everything a release can be judged on without the item's current file,
// its queue, its blocklist or its rejected donors, which ItemStateRejections
// adds where that state lives (the manager). t.Current, t.Queue,
// t.Blocklist and t.Donor.Rejected are not read.
func EvaluateRelease(ctx context.Context, t Target, p quality.Profile, cat *catalogue.Catalogue, rels []common.ReleaseInfo, o Options) []Decision {
	return evaluate(ctx, t, p, cat, rels, o, false)
}

// ItemStateRejections is the item-state half of Evaluate (ADR-0019 §6.6
// step 2): for a video release, blocklist and already-imported
// (t.Blocklist, t.Current), the queue preference (t.Queue), the
// transcoded-final check and the upgrade table against t.Current; for an
// audio donor (t.Donor), the item's rejected donors, a donor in flight and
// the blocklist. d is the release's decision from EvaluateRelease, or one
// rebuilt from a record (d.Parsed nil: the title is parsed again, which
// costs no regexp2). The rules are pkg/decision's own, cheap, and read no
// catalogue: the grab planner runs them on every candidate it re-checks.
func ItemStateRejections(ctx context.Context, t Target, p quality.Profile, d Decision, o Options) []common.Rejection {
	_ = o
	rel := d.Release
	parsed := d.Parsed
	lang := originalLanguageName(ctx, t.OriginalLanguageTag)
	if parsed == nil {
		pr, err := ParseForItemState(ctx, t.Kind, t.OriginalLanguageTag, rel)
		if err != nil {
			// A release nothing can be read of is refused, never passed:
			// until 2026-11-27 this returned no rejection, so a title whose
			// read failed -- a timeout under load, most of all -- was held
			// to no item-state rule at all, and was taken over a file that
			// is final and beside a pack still downloading.
			return []common.Rejection{newRejection(ReasonUnableToParse, "the release's title could not be read for the item's state: %v", err)}
		}
		parsed = pr
	}
	if t.Donor != nil {
		var out []common.Rejection
		out = append(out, donorItemState(t, rel)...)
		return append(out, blocklistAndHistoryRejections(t, rel)...)
	}
	score := d.Score
	if score == 0 {
		score = int(rel.FormatScore)
	}
	an := resolveAudioNames(ctx, p, lang)
	complete := false
	if len(p.AudioLanguages) > 0 {
		_, complete = audioRejection(an, p, parsed)
	}
	return videoItemState(t, p, an, parsed, rel, score, complete)
}

// seriesBatch reads title as the pack of the one season t's search is for,
// when no release pattern takes it: the search is a season's
// (Identity.SeasonSearch), the series has that season alone
// (Identity.OnlySeason), and the title names the series and nothing else
// (release.SeriesBatchTitle, which holds it to an exact title). nil
// otherwise. The Decision keeps the title as the indexer wrote it; what it
// was read as -- quality, group, languages, a season pack -- rides its
// ReleaseInfo, which is what ParseForItemState falls back on when the grab
// planner reads the title again without the search's identity.
//
// Owner, 2026-11-27: "Yes - do it", of Rozen Maiden: Zurückspulen, whose
// only complete release was "[GERMini] Rozen Maiden 2013 Zurückspulen
// [BD.1080p.x265.HEVC][Dual Audio]", refused as unparseable in every
// search.
//
// A title that names one of the searched season's own scene names and
// nothing else is that season's pack too, whatever number of seasons the
// series has (batchNames): a scene name says which season it is
// ("[Golumpa] LUPIN THE 3rd PART4 (Batch) [English Dub] [...]", TheXEM's
// "Lupin the 3rd Part 4", season 4 of Lupin III; owner, 2026-12-01).
func seriesBatch(t Target, title string) *release.ParsedRelease {
	if (t.Kind != common.MediaKindSeries && t.Kind != common.MediaKindEpisode) ||
		!t.Identity.SeasonSearch || t.Identity.Season < 1 {
		return nil
	}
	names := batchNames(t.Identity)
	if len(names) == 0 {
		return nil
	}
	alt := release.SeriesBatchTitle(title, names, t.Identity.Season)
	if alt == "" {
		return nil
	}
	p, err := release.Parse(alt, release.Options{Kind: t.Kind})
	if err != nil || !p.FullSeason || len(p.Seasons) != 1 || p.Seasons[0] != t.Identity.Season {
		return nil
	}
	return p
}

// batchNames are the names a title may carry alone and be read as the pack
// of id's season: the series' titles when that season is its only one
// (Identity.OnlySeason), and the scene names of that season. A scene name
// that says no one season is left out: one whose key (release.BatchKey,
// which drops a year) another season's name has ("New Game!" and "New
// Game!!"), or a name for every season, or the series' primary title has
// (TheXEM's season 4 "Lupin III (2015)" is the series' "Lupin III").
func batchNames(id Identity) []string {
	var out []string
	if id.OnlySeason {
		out = append(out, id.Titles...)
	}
	others := map[string]bool{}
	for _, n := range id.SceneSeasonNames {
		if n.Season != id.Season {
			others[release.BatchKey(n.Title)] = true
		}
	}
	if len(id.Titles) > 0 {
		others[release.BatchKey(id.Titles[0])] = true
	}
	for _, n := range id.SceneSeasonNames {
		if n.Season >= 1 && n.Season == id.Season && !others[release.BatchKey(n.Title)] {
			out = append(out, n.Title)
		}
	}
	return out
}

// parseTitle is release.Parse, swapped by the test of a read that fails.
var parseTitle = release.Parse

// ParseForItemState parses rel as ItemStateRejections does when its Decision
// carries no Parsed: the title for kind, its languages read for the item's
// original language (originalTag) and the release groups' learned ones, the
// indexer's over them. A caller judging one release for several items parses
// it once and passes a copy as each Decision.Parsed (owner, 2026-10-28: the
// grab planner parsed a pack again for every episode it covers, 78% of the
// manager's CPU).
func ParseForItemState(ctx context.Context, kind common.MediaKind, originalTag string, rel common.ReleaseInfo) (*release.ParsedRelease, error) {
	pr, err := parseTitle(rel.Title, release.Options{Kind: kind})
	if err != nil {
		// A title no pattern reads that a season search read as its
		// season's pack (seriesBatch): the search's identity is not here to
		// read it again, and what it was read as is on the release. Without
		// this the item-state rules judged nothing of such a release -- no
		// queue, no current file -- and every one passed.
		//
		// The same holds for any release whose title fails to read here --
		// a read that timed out (release.IsTimeout) after Parse's own
		// retries, or a title only the search's identity reads: what the
		// search read it as is on the release, and the item's file and
		// queue are judged against that. A release that carries no quality
		// was read as nothing, and its error stands.
		if rel.Quality.Name == "" {
			return nil, err
		}
		if release.IsTimeout(err) {
			logging.FromContext(ctx).Warn("decision: a release's title timed out being read; it is judged by what its search read it as",
				"release", rel.Title, "err", err)
		}
		return &release.ParsedRelease{
			Quality: rel.Quality, Revision: rel.Revision, Group: rel.ReleaseGroup, Edition: rel.Edition,
			Languages: slices.Clone(rel.Languages), LanguageUnknown: len(rel.Languages) == 0,
			ReleaseType: rel.ReleaseType, FullSeason: rel.ReleaseType == common.ReleaseTypeSeasonPack,
		}, nil
	}
	pr.Languages = pr.LanguagesWith(originalLanguageName(ctx, originalTag), release.GroupLanguagesFrom(ctx))
	indexerLanguages(pr, rel)
	return pr, nil
}

// PackTitle reports a release title that names a pack: a whole season, or
// several episodes or absolute numbers. A grab entry keeps its release's
// title and the episodes it was taken for, not the release's type, and a
// pack taken for the one episode that wants it is still a pack: it brings
// the season, and holds the episode as one (ReasonPackDownloading).
func PackTitle(title string) bool {
	p, err := release.Parse(title, release.Options{Kind: common.MediaKindEpisode})
	return err == nil && (p.FullSeason || len(p.Episodes) > 1 || len(p.Absolute) > 1)
}

// ReleaseCompletesAudio reports whether a release, parsed by
// ParseForItemState, carries every language p's audio policy wants for an
// item whose original language is originalTag, as Evaluate ranks
// LanguagesComplete. True without a policy; false for a nil parse, and for
// a release of a last-resort tier (quality.Profile.LastResort), whose audio
// earns it nothing: it is taken only when nothing better exists.
func ReleaseCompletesAudio(ctx context.Context, p quality.Profile, originalTag string, parsed *release.ParsedRelease) bool {
	if len(p.AudioLanguages) == 0 {
		return true
	}
	if parsed == nil {
		return false
	}
	if p.LastResortFrom > 0 {
		var rel common.ReleaseInfo
		parsed.ApplyTo(&rel)
		if p.LastResort(rel.Quality) {
			return false
		}
	}
	_, complete := audioRejection(resolveAudioNames(ctx, p, originalLanguageName(ctx, originalTag)), p, parsed)
	return complete
}

// AudioOutranks reports whether a release replaces the queued grab q by its
// audio alone: under a profile taking complete audio first
// (Audio.CompleteFirst), a release carrying every wanted language (complete)
// over a grab whose release does not, a pack included. Neither the grab's
// tier nor its score holds it then (owner, 2026-11-02: "Ensure we use dual
// audio as the highest priority"): Remake our Life!'s dual-audio EMBER pack
// was refused for SENPAI's Japanese-only singles downloading, one 1080p
// tier and a format cutoff of 0 making each "equal or higher preference".
func AudioOutranks(ctx context.Context, p quality.Profile, originalTag string, complete bool, q Queued) bool {
	if !p.AudioCompleteFirst || !complete {
		return false
	}
	return !queuedComplete(resolveAudioNames(ctx, p, originalLanguageName(ctx, originalTag)), p, q)
}

// AudioOutranked reports the queued grab q outranking a release by its
// audio, the reverse of AudioOutranks: under a profile taking complete
// audio first, q's release carries every wanted language and the release
// (complete) does not. Only such a grab holds a pack back (owner,
// 2026-11-03).
func AudioOutranked(ctx context.Context, p quality.Profile, originalTag string, complete bool, q Queued) bool {
	if !p.AudioCompleteFirst || complete {
		return false
	}
	return queuedComplete(resolveAudioNames(ctx, p, originalLanguageName(ctx, originalTag)), p, q)
}

// queuedComplete reports whether the queued grab q's release carries every
// language an names; never for a grab of a last-resort tier, whose audio
// holds nothing back.
func queuedComplete(an audioNames, p quality.Profile, q Queued) bool {
	if p.LastResort(q.Quality) {
		return false
	}
	_, complete := audioRejection(an, p, &release.ParsedRelease{Languages: q.Languages})
	return complete
}

// WithItemState is d with extra rejections folded in: Approved and
// TemporarilyRejected are derived again exactly as Evaluate derives them.
// d's RankKey is kept (it ranks d among the releases its agent approved).
func WithItemState(d Decision, extra []common.Rejection) Decision {
	if len(extra) == 0 {
		return d
	}
	d.Rejections = append(append([]common.Rejection(nil), d.Rejections...), extra...)
	d.Approved = false
	d.TemporarilyRejected = allTemporary(d.Rejections)
	return d
}

// evaluate is Evaluate (itemState) or EvaluateRelease (!itemState).
func evaluate(ctx context.Context, t Target, p quality.Profile, cat *catalogue.Catalogue, rels []common.ReleaseInfo, o Options, itemState bool) []Decision {
	// Resolved once per call, not once per release: the lookup is the same
	// for every candidate, and an unresolvable tag must warn once about the
	// item rather than once about every release of it.
	lang := originalLanguageName(ctx, t.OriginalLanguageTag)
	// Likewise the item's identity keys (title keys, scene mapping): the same
	// for every candidate.
	idx := newIdentityIndex(t.Kind, t.Identity)
	// And the audio policy's and a donor's languages, in the same
	// vocabulary.
	an := resolveAudioNames(ctx, p, lang)
	var donorNeed []string
	if t.Donor != nil {
		donorNeed = donorNames(ctx, t.Donor)
	}
	out := make([]Decision, 0, len(rels))
	for _, rel := range rels {
		out = append(out, evaluateOne(ctx, t, lang, an, donorNeed, idx, p, cat, rel, o, itemState))
	}
	return out
}

// evaluateOne takes originalLanguage -- the item's original language already
// resolved into the English display-name vocabulary, "" when unknown --
// rather than re-deriving it from t, so there is exactly one conversion per
// Evaluate and both consumers below are fed from it. idx is
// newIdentityIndex(t.Kind, t.Identity), computed once per Evaluate for the
// same reason.
func evaluateOne(ctx context.Context, t Target, originalLanguage string, an audioNames, donorNeed []string, idx identityIndex,
	p quality.Profile, cat *catalogue.Catalogue, rel common.ReleaseInfo, o Options, itemState bool,
) Decision {
	parsed, err := release.Parse(rel.Title, release.Options{Kind: t.Kind})
	if err != nil {
		// A title that names the series and nothing else, answering the
		// search of the series' one season, is that season's pack
		// (seriesBatch).
		if bp := seriesBatch(t, rel.Title); bp != nil {
			parsed, err = bp, nil
		}
	}
	// A book's name no shape reads, or one whose shape reads as another
	// book, is read against the book the search asked for (bookNamed).
	if err != nil || (parsed.Book != nil && bookRejection(t.Identity, idx, parsed) != nil) {
		if bp := bookNamed(t, rel.Title); bp != nil {
			parsed, err = bp, nil
		}
	}
	if err != nil {
		logging.FromContext(ctx).Debug("decision: release title did not parse", "title", rel.Title, "err", err)
		return Decision{
			Release:    rel,
			Rejections: []common.Rejection{newRejection(ReasonUnableToParse, "%v", err)},
		}
	}
	// A title that names no language takes the item's original language
	// before anything reads the languages -- custom-format scoring, the
	// language check, and the ReleaseInfo this Decision carries -- which
	// is the order Radarr's AggregateLanguages runs in (see
	// release.ParsedRelease.LanguagesFor).
	parsed.Languages = parsed.LanguagesWith(originalLanguage, release.GroupLanguagesFrom(ctx))
	// The indexer's own reading of the file's audio, from its MediaInfo, is
	// the release's languages wherever it reports one (indexerLanguages).
	indexerLanguages(parsed, rel)
	parsed.ApplyTo(&rel)

	// ReleaseTitle is the indexer's full release name: ReleaseTitle custom
	// format conditions (repack, HDR, codecs, streaming services) read it, not
	// the parsed item title. A release has no file yet, so no Filename.
	ic := catalogue.ItemContext{
		OriginalLanguageName: originalLanguage, IndexerFlags: rel.IndexerFlags, ReleaseType: parsed.ReleaseType,
		ReleaseTitle: rel.Title,
	}
	score, matched := p.Score(ctx, cat, parsed, ic)
	rel.FormatScore = int32(score)
	rel.MatchedFormats = capMatchedFormats(matched)

	var rejections []common.Rejection
	add := func(r *common.Rejection) {
		if r != nil {
			rejections = append(rejections, *r)
		}
	}

	add(identityRejection(t, idx, parsed, rel))
	add(protocolRejection(rel, o))
	add(availabilityRejection(t, o))
	rejections = append(rejections, sizeRejections(t, p, parsed, rel)...)
	rejections = append(rejections, bitrateRejections(t, p, parsed, rel)...)
	if t.Donor != nil {
		return evaluateDonor(t, originalLanguage, donorNeed, p, parsed, rel, score, matched, rejections, itemState)
	}
	rejections = append(rejections, qualityRejections(p, rel, score)...)
	languagesComplete := true
	if len(p.AudioLanguages) > 0 {
		var r *common.Rejection
		r, languagesComplete = audioRejection(an, p, parsed)
		add(r)
	} else {
		add(languageRejection(originalLanguage, p, parsed))
	}
	add(sampleRejection(rel))
	if isVideoKind(t.Kind) {
		add(dolbyVisionRejection(parsed))
		add(offLimitsRejection(cat, matched))
	}
	if itemState {
		rejections = append(rejections, videoItemState(t, p, an, parsed, rel, score, languagesComplete)...)
	}

	d := Decision{
		Release:             rel,
		Parsed:              parsed,
		Approved:            len(rejections) == 0,
		TemporarilyRejected: len(rejections) > 0 && allTemporary(rejections),
		Rejections:          rejections,
		Score:               score,
		Matched:             matched,
	}
	// Every parsed decision is ranked, approved or not (Wave S): a caller
	// orders the rejected band by the same comparator.
	d.Rank = buildRankKey(p, o, t, parsed, rel, score)
	d.Rank.LanguagesComplete = languagesComplete && !p.LastResort(rel.Quality)
	if t.Kind == common.MediaKindEpisode || t.Kind == common.MediaKindSeries {
		// What the release covers, through the identity index's scene
		// table (Wave S): the search agent records it, and the grab
		// planner judges a pack by it without reparsing.
		c := releaseCoverage(parsed, idx.scene)
		if wholeSeasonOf(t.Identity, c) {
			d.Rank.EpisodeCount = math.MaxInt32
		}
		cov := c.export()
		d.Coverage = &cov
	}
	return d
}

// wholeSeasonOf reports a season search's release covering every episode
// of the searched season, in-season or by absolute number: an anime batch
// ranks as the whole season it is (CompareEpisodeCount).
func wholeSeasonOf(id Identity, c coverage) bool {
	if !id.SeasonSearch || len(id.Episodes) == 0 {
		return false
	}
	if c.coversInSeason(id.Season, id.Episodes) {
		return true
	}
	return len(id.Absolute) == len(id.Episodes) && len(c.absolutes) > 0 && c.coversAbsolute(id.Absolute)
}

// videoItemState is a video release's item-state rules, in Evaluate's
// order: blocklist and already-imported, the queue preference, the
// transcoded-final check and the upgrade table. complete is whether the
// release carries every language the profile's audio policy wants
// (audioRejection): such a release replaces a file ReplaceableAudio holds
// whatever its quality, a transcoded one included, so the transcoded,
// baseline and upgrade rules do not hold it. Under a profile taking
// complete audio first, a release that does not carry them never replaces
// a file that does, whatever else it upgrades.
//
// A release of a last-resort tier (quality.Profile.LastResort; owner,
// 2026-11-26) is judged as one that does not carry them, so its audio
// replaces no file and passes no grab; and a file of such a tier is held
// by neither its audio nor its transcode against a release of a better
// tier, which the upgrade table then takes, the file being below the cutoff.
func videoItemState(t Target, p quality.Profile, an audioNames, parsed *release.ParsedRelease, rel common.ReleaseInfo, score int, complete bool) []common.Rejection {
	var out []common.Rejection
	add := func(r *common.Rejection) {
		if r != nil {
			out = append(out, *r)
		}
	}
	out = append(out, blocklistAndHistoryRejections(t, rel)...)
	candidate := quality.Candidate{Quality: rel.Quality, Revision: rel.Revision, FormatScore: score}
	pack := parsed != nil && (parsed.FullSeason || len(parsed.Episodes) > 1 || len(parsed.Absolute) > 1)
	complete = complete && !p.LastResort(rel.Quality)
	overLastResort := t.Current != nil && p.LastResort(t.Current.Quality) && p.Outranks(rel.Quality, t.Current.Quality)
	add(queueRejection(p, t, candidate, an, complete, pack))
	if complete && t.Current != nil && AudioUpgradeable(p, t.OriginalLanguageTag, t.Current.AudioLanguages) {
		return out
	}
	if p.AudioCompleteFirst && !complete && !overLastResort && t.Current != nil && CompletesAudio(p, t.OriginalLanguageTag, t.Current.AudioLanguages) {
		r := newRejection(ReasonExistingHigherPreference, "the file carries every wanted language and the release does not")
		add(&r)
		return out
	}
	// A file outside the profile's bitrate range does not fit it: a
	// release of any quality the profile takes replaces it, a transcode
	// included, the best tier ranked first (the release's own bitrate is
	// bitrateRejections').
	if t.Current != nil && p.BitrateOutOfRange(t.Current.Quality, t.Current.BytesPerSecond) != "" &&
		p.Lists(rel.Quality) {
		return out
	}
	// So does a file whose video no GPU here decodes (Current.Undecodable:
	// H.264 10-bit, XviD), which the transcode skips.
	if t.Current != nil && t.Current.Undecodable && p.Lists(rel.Quality) {
		return out
	}
	// And a file that is not the shape its series is kept in
	// (Current.WrongAspect): the release may be, which only its file says.
	if t.Current != nil && t.Current.WrongAspect && p.Lists(rel.Quality) {
		return out
	}
	// And a file whose download was cut short (Current.Truncated): part of
	// the film is not in it.
	if t.Current != nil && t.Current.Truncated && p.Lists(rel.Quality) {
		return out
	}
	if !overLastResort {
		add(transcodedRejection(t, Options{}))
	}
	out = append(out, baselineRejections(p, t, parsed, rel)...)
	add(upgradeRejection(p, t, candidate, namesWantedLanguages(an, p, parsed)))
	return out
}

// maxMatchedFormats is ReleaseInfo.MatchedFormats' +kubebuilder:validation:MaxItems.
// Decision.Release is what lands in Search.status.results and
// Download.spec.release, and an apply carrying a longer list is rejected
// whole -- one over-matching release would fail the entire Search. Only
// the copy on the Release is capped; Decision.Matched keeps every match.
const maxMatchedFormats = 200

func capMatchedFormats(matched []string) []string {
	if len(matched) > maxMatchedFormats {
		return matched[:maxMatchedFormats]
	}
	return matched
}

func allTemporary(rejections []common.Rejection) bool {
	for _, r := range rejections {
		if r.Type != common.RejectionTemporary {
			return false
		}
	}
	return true
}

// buildRankKey computes every field of RankKey that Evaluate alone has
// enough context to fill in (Profile and Target); Rank's own comparator
// chain supplies the remaining keys (indexer priority/flags, seeders/age)
// from Options and the Decision's Release at sort time.
func buildRankKey(p quality.Profile, o Options, t Target, parsed *release.ParsedRelease, rel common.ReleaseInfo, score int) RankKey {
	idx, ok := p.Index(rel.Quality)
	if !ok {
		idx = len(p.Tiers) // below every tier, and no tier's bonus (RankScore)
	}

	preferredProtocol := o.PreferredProtocol
	if preferredProtocol == "" {
		preferredProtocol = p.PreferredProtocol
	}
	// The preference orders usenet against torrent; a direct file is neither
	// and loses nothing to it (ADR-0031).
	protocolMatch := preferredProtocol == "any" || string(rel.Protocol) == preferredProtocol ||
		rel.Protocol == common.ProtocolDirect

	episodeCount := 1
	switch {
	case parsed.FullSeason:
		episodeCount = math.MaxInt32
	case len(parsed.Episodes) > 1 || len(parsed.Absolute) > 1:
		// An anime release numbers by absolute range.
		episodeCount = max(len(parsed.Episodes), len(parsed.Absolute))
	}

	sl := p.Sizes[rel.Quality.Name]
	key := RankKey{
		QualityIndex:           idx,
		Tiers:                  len(p.Tiers),
		PreferRevision:         p.ProperPolicy != "doNotPrefer",
		Revision:               rel.Revision,
		FormatScore:            score,
		PreferredProtocolMatch: protocolMatch,
		EpisodeCount:           episodeCount,
		Anime:                  t.Anime,
		CompleteFirst:          p.AudioCompleteFirst,
	}
	if p.PreferSmallest {
		key.PreferSmallestSize = true
		key.SizeBytes = rel.SizeBytes
		return key
	}
	if preferLargest(sl) {
		key.PreferLargestSize = true
		key.SizeBytes = rel.SizeBytes
		return key
	}
	if minutes, ok := targetRuntimeMinutes(t, parsed); ok {
		prefBytes := int64(sl.PrefMBPerMin * float64(minutes) * 1024 * 1024)
		key.SizeDeltaBucket = roundTo200MiB(abs64(rel.SizeBytes - prefBytes))
	}
	return key
}

// preferLargestRatio is how close PrefMBPerMin must sit to MaxMBPerMin before
// the pair is read as TRaSH's "no effective ceiling, take the biggest" sentinel
// rather than a real target. The real tables sit at 0.9995 (movies and anime,
// 1999/2000) and 0.9950 (series, 995/1000), while an ordinary profile's
// preferred size is far below its max, so 0.99 separates them with room to
// spare. An absolute tolerance does NOT work here: `Pref >= Max-1` matches
// 1999/2000 but misses 995/1000.
//
// Confirmed against the upstream tables (ruling R-12, TRaSH-Guides master
// docs/json/{radarr,sonarr}/quality-size/*.json, 2026-09-23): every entry of
// radarr movie.json, radarr anime.json and sqp-uhd.json is 1999/2000, and
// every entry of sonarr series.json and anime.json is 995/1000, so the
// lowest shipped ratio is 0.995 -- TestPreferLargestRatioAgainstEveryShippedEntry
// pins all of them. The one upstream table that lands on both sides of 0.99
// is radarr sqp-streaming.json (preferred = max - 1 on real caps: 84.7/85.7 =
// 0.9883 up to 221.2/222.2 = 0.9955). Clustarr does not ship it (sizeTable
// is movie, series, anime or none), and it would not matter if a profile
// override copied it: with preferred a hair under max and the runtime
// known, the closest-to-preferred branch and the largest branch order every
// release below preferred identically (smaller distance to preferred is
// larger size), and differ only within the last 1 MB/min under the cap.
// (With the runtime unknown the closest-to-preferred branch ranks no size at
// all; that difference is reachable only through such an override.)
const preferLargestRatio = 0.99

// preferLargest reports whether q's preferred size is TRaSH's own "biggest"
// sentinel rather than a real target: the shipped tables set PrefMBPerMin
// just below MaxMBPerMin (1999/2000 movies and anime, 995/1000 series) to
// mean exactly that (docs/research/quality.md §2.2: `"2000" is the UI value
// for unlimited, 1999 preferred = "biggest"`). A profile's SizeLimits
// override that sets a materially lower preferred value is a real target
// and takes the closest-to-preferred branch instead.
func preferLargest(sl quality.SizeLimit) bool {
	if sl.MaxMBPerMin == 0 {
		return true // unlimited
	}
	return sl.PrefMBPerMin >= sl.MaxMBPerMin*preferLargestRatio
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

const sizeBucket = 200 * 1024 * 1024 // 200 MiB, DownloadDecisionComparer.CompareSize's own bucket

func roundTo200MiB(n int64) int64 {
	return (n + sizeBucket/2) / sizeBucket * sizeBucket
}

// indexerLanguages makes rel's indexer-reported audio languages parsed's
// languages when the indexer reports any (ReleaseInfo.IndexerLanguages): they
// are read from the file's MediaInfo, so they beat the title -- hallowed's
// untagged Akira Blu-ray is Japanese and English, and "MULTi.Jpn.Eng" whose
// "Eng" was its subtitles is Japanese alone.
//
// Except for a dual-audio title the indexer's languages do not bear out:
// when the title says dual audio and the indexer names fewer than two
// languages, the title's reading (parsed's languages, already resolved)
// stands (owner, 2026-10-21). nzb-life names one language for many
// dual-audio TV posts (Kitsune's DUAL Monster, 86 and BLUE LOCK read Japanese
// alone, talos 2026-10-21) where it names every track of a film's.
func indexerLanguages(parsed *release.ParsedRelease, rel common.ReleaseInfo) {
	if len(rel.IndexerLanguages) == 0 || (parsed.DualAudio && len(rel.IndexerLanguages) < 2) {
		return
	}
	parsed.Languages = slices.Clone(rel.IndexerLanguages)
	parsed.LanguageUnknown = false
}
