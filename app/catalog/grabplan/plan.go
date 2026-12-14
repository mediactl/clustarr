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
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/lifecycle"
	"github.com/mediactl/clustarr/app/intake"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/rankscore"
	"github.com/mediactl/clustarr/pkg/release"
)

// CandidateWindow is how long a search answer stays grab input (ruling R7):
// below lifecycle.BlockYield, the least a blocked release's tombstone stays,
// so no answer computed before a block can regrab the release once its
// tombstone is gone.
const CandidateWindow = 30 * time.Minute

// CapacityRetry is how long a release held because its owner is at its
// entry cap waits before it is tried again: the cap frees when an entry is
// imported or a failed one's tombstone is dropped, which nothing announces.
const CapacityRetry = 5 * time.Minute

// The grab planner's Event reasons.
const (
	// ReasonAtCapacity: the owner holds EntryCap entries; a candidate is
	// refused, never an entry truncated.
	ReasonAtCapacity = "AtCapacity"
)

// Candidate is one release proposed for the owner's grab.
type Candidate struct {
	// MsgID is the intake message's Msg-Id; "" for a search answer or a
	// delayed grab come due, which settle nothing.
	MsgID   string
	Release schema.ScoredRelease
	// Source is how an engine fetches the release
	// (grabsource.ResolveSource); a zero Source refuses the candidate.
	Source    commonv1.DownloadSource
	GrabbedBy commonv1.GrabSource
	Purpose   commonv1.DownloadPurpose
	// Manual is a person's pick: exempt from TranscodedFinal and temporary
	// rejections. Override is spec.override: exempt from every permanent
	// rejection, a Blocklisted tombstone included.
	Manual   bool
	Override bool
	// NoDelay grabs at once whatever the delay profile says: a Search's
	// pick or grabBest (the Search controller always grabbed at once), and
	// a delayed grab come due.
	NoDelay bool
	// Targets are the covered Episodes or Issues; empty for a single-item
	// owner.
	Targets []schema.ItemRef
	// Season is the season a season answer or a season search's pick is
	// for (Wave S): its coverage, without the agent's, is the season's
	// episodes its parsed facts name.
	Season *int32
	At     time.Time
	// Parts are a set candidate's parts, resolved (a movie released in
	// parts, ReleaseInfo.Parts): its grab is an entry per part.
	Parts []PartSource

	// pending is the index of the stored pending grab this candidate came
	// from (a delayed grab come due), -1 otherwise.
	pending int
}

// Covered is one item a candidate may cover: the owner itself, or one of a
// Series' Episodes or a Comic's Issues.
type Covered struct {
	Ref            schema.ItemRef
	Season, Number int32
	Absolute       *int32
	Issue          string
	// Year is an Issue's cover year (its status.date), 0 when unknown: a
	// volume answer's release is this issue's only within a year of it
	// (issueFacts).
	Year int32
	// Monitored is the item and its container monitored (P2).
	Monitored bool
	// Wanted is the item out (aired, released): an automatic grab never
	// takes a release for an item not yet available. A file at or above
	// the cutoff, a transcoded file and the queue are ItemStateRejections'
	// rules.
	Wanted  bool
	Current *decision.Current
	// DonorRejected are the donor releases a graft of this item already
	// failed with (the item's status.audio.rejectedReleases).
	DonorRejected []string
	// GraftOpen is an item whose file lacks a wanted language and whose
	// graft can still supply it (rollup.GraftOpen): a torrent pack is
	// passed over for it (grafts), unless such items are more than half
	// of what the pack brings (graftsOutweigh).
	GraftOpen bool
}

// View is everything Decide reads for one owner.
type View struct {
	Owner     schema.ItemRef
	Kind      commonv1.MediaKind
	Now       time.Time
	Monitored bool
	// Profile is the owner's resolved QualityProfile, ProfileRef its name;
	// a nil Profile refuses every candidate.
	Profile    *quality.Profile
	ProfileRef string
	// Delay is the DelayProfile spec governing the owner (nil: no delay).
	Delay *catalogv1alpha1.DelayProfileSpec
	// Protocols are the protocols an enabled DownloadClient serves (P7).
	Protocols           map[commonv1.Protocol]bool
	OriginalLanguageTag string
	// Entries are the stored entries: the queue and the Blocklisted
	// tombstones. Pending is pendingGrab (as a one-element list) or
	// pendingGrabs.
	Entries    []catalogv1alpha1.DownloadEntry
	Pending    []catalogv1alpha1.PendingGrab
	Covered    []Covered
	Candidates []Candidate
	// GrabLimited maps an Indexer at its grab limit to when its window next
	// has room (the ring, read without reserving: the index agent's payload
	// fetch reserves, P95).
	GrabLimited map[string]time.Time
	// Seeds are each Indexer's seed criteria.
	Seeds    map[string]*commonv1.SeedCriteria
	EntryCap int
	// PendingCap caps Pending (status.pendingGrabs' MaxItems; 1 for a
	// single-item owner).
	PendingCap int
	// Anime is a Series' type being anime: pack preference
	// (decision.CompareEpisodeCount) prefers more episodes then.
	Anime bool
}

// Plan is Decide's answer.
type Plan struct {
	// NewEntries are Pending entries, uid and dispatch.seq issued, for the
	// downloads stage to admit through lifecycle.
	NewEntries []catalogv1alpha1.DownloadEntry
	// Pending is the complete pending set the owner keeps.
	Pending []catalogv1alpha1.PendingGrab
	// Settle is every intake candidate's outcome, by Msg-Id.
	Settle map[string]intake.Outcome
	// Refusals is why each refused intake candidate was refused, by Msg-Id:
	// what the Search that sent a person's pick reports to them.
	Refusals map[string]string
	// Due is the soonest grabAt.
	Due    time.Time
	Events []lifecycle.Event
	// Decisions counts the plan's verdicts for metrics: "grabbed",
	// "delayed", "grabLimited", "atCapacity", "refused", and the release-level refusals
	// "overlapsLive", "seasonNotAired" and "tooManyEpisodes" (Wave S).
	Decisions map[string]int
}

// verdict is one candidate's re-check: the id its grab gets (id), the
// items it is taken for (items), every item its coverage names (covered),
// or why it is refused (reason, and the metric decision).
type verdict struct {
	c  Candidate
	id string
	// ids are a set's entries' ids, one per part (id is the first).
	ids      []string
	items    []Covered
	covered  []Covered
	reason   string
	decision string
	// complete is whether the release carries every language the profile's
	// audio policy wants, read only under Audio.CompleteFirst.
	complete bool
	// missing are the wanted languages the release lacks
	// (decision.ReleaseMissingAudio), read only under a grafting audio policy.
	missing []string
}

// Decide is the owner key's grab decision (ADR-0019 §6.6 steps 1-5), its
// settle lines logged nowhere: DecideContext under a background context.
func Decide(v View) Plan {
	return DecideContext(ctxBackground, v)
}

// DecideContext is Decide with the pass's logger: every candidate's settle
// -- its outcome, the decision label the plan counts and, for a refusal,
// the reason the re-check gave (verdict.reason, which until 2026-11-10
// reached no log: Decide read it as a guard and the plan recorded the
// label alone) -- is one Debug line to logging.FromContext(ctx). The grab
// stage passes its pass's context; the rules' own lines (pkg/decision's)
// still go to ctxBackground, so the planner stays as quiet as it was.
func DecideContext(ctx context.Context, v View) Plan {
	d := &decider{ctx: ctx, v: v, now: v.Now.UTC()}
	d.plan.Settle = map[string]intake.Outcome{}
	d.plan.Refusals = map[string]string{}
	d.plan.Decisions = map[string]int{}
	d.taken = map[string]bool{}

	// Delayed grabs come due are candidates again, from status alone
	// (P17-P18 retire); the rest are kept.
	cands := make([]Candidate, 0, len(v.Candidates)+len(v.Pending))
	for i := range v.Candidates {
		c := v.Candidates[i]
		c.pending = -1
		cands = append(cands, c)
	}
	for i := range v.Pending {
		pg := v.Pending[i]
		if pg.GrabAt.After(d.now) {
			d.pending = append(d.pending, *pg.DeepCopy())
			continue
		}
		if c, ok := fromPending(pg, v.Covered, i); ok {
			cands = append(cands, c)
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].At.After(cands[j].At) })

	var approved []verdict
	for _, c := range cands {
		vd := d.check(c)
		if vd.reason != "" {
			label := vd.decision
			if label == "" {
				label = decisionRefused
			}
			d.settle(c, intake.Refused, label, vd.reason)
			continue
		}
		approved = append(approved, vd)
	}
	sort.SliceStable(approved, func(i, j int) bool { return d.better(approved[i], approved[j]) })

	var limited []verdict
	for _, vd := range approved {
		// The delay first: the grab limit matters when the grab is made,
		// which for a delayed release is when its delay has passed.
		switch {
		case d.outranked(vd, approved):
			d.settle(vd.c, intake.Refused, decisionRefused, reasonLastResortOutranked)
		case d.overlaps(vd):
			d.settle(vd.c, intake.Refused, "refused", reasonOverlapsPass)
		case d.usenetCovers(vd, approved):
			d.settle(vd.c, intake.Refused, decisionRefused, reasonUsenetCovers)
		case len(vd.c.Parts) > 0 && d.limitedUntil(vd).After(d.now):
			// A set is grabbed now or not at all: a pending grab keeps
			// one release, never its parts.
			d.settle(vd.c, intake.Refused, "grabLimited", "its indexer is at its grab limit, and a set is grabbed now or not at all")
		case len(vd.c.Parts) > 0:
			d.grab(vd)
		case d.delays(vd):
			d.hold(vd, d.now.Add(d.wait(vd)), holdDelayed)
		case d.limitedUntil(vd).After(d.now):
			limited = append(limited, vd)
		default:
			d.grab(vd)
		}
	}
	// Every approved release's indexer was at its grab limit: hold the one
	// whose indexer has room soonest (P13), never a donor (the next donor
	// search tries again).
	sort.SliceStable(limited, func(i, j int) bool { return d.limitedUntil(limited[i]).Before(d.limitedUntil(limited[j])) })
	for _, vd := range limited {
		switch {
		case vd.c.Purpose != "":
			d.settle(vd.c, intake.Refused, "grabLimited", "its indexer is at its grab limit; a donor waits for the next donor search")
			continue
		case d.overlaps(vd):
			d.settle(vd.c, intake.Refused, "grabLimited", reasonOverlapsPass)
			continue
		}
		d.hold(vd, d.limitedUntil(vd), holdGrabLimited)
	}

	d.plan.Pending = d.pending
	for i := range d.pending {
		if at := d.pending[i].GrabAt.UTC(); d.plan.Due.IsZero() || at.Before(d.plan.Due) {
			d.plan.Due = at
		}
	}
	if at := d.landingEnd; !at.IsZero() && (d.plan.Due.IsZero() || at.Before(d.plan.Due)) {
		d.plan.Due = at
	}
	return d.plan
}

// parseForItemState is decision.ParseForItemState, swapped by a test that
// counts the planner's parses.
var parseForItemState = decision.ParseForItemState

type decider struct {
	// landingEnd is the earliest end of a landing grace that held an
	// item this pass (landing): the plan is due then.
	landingEnd time.Time
	// ctx is DecideContext's: the pass's logger, read at each settle.
	ctx     context.Context
	v       View
	now     time.Time
	plan    Plan
	pending []catalogv1alpha1.PendingGrab
	// taken are the purpose/item keys a grab or a hold this pass covers.
	taken     map[string]bool
	atCapOnce bool
	// parses are this decision's releases parsed for item state, by kind,
	// title and indexer languages: a pack is judged for every episode it
	// covers, and was parsed again for each.
	parses map[parseKey]parseResult
	// packs are the stored entries' releases read as packs or not, by title
	// (entryPack).
	packs map[string]bool
}

type parseKey struct {
	kind               commonv1.MediaKind
	title, originalTag string
	indexerLanguages   string
}

type parseResult struct {
	parsed *release.ParsedRelease
	err    error
}

// parsed is rel parsed for an item of kind as decision.ItemStateRejections
// would, once per decision; every caller gets its own copy.
func (d *decider) parsed(kind commonv1.MediaKind, originalTag string, rel commonv1.ReleaseInfo) (*release.ParsedRelease, error) {
	k := parseKey{kind: kind, title: rel.Title, originalTag: originalTag, indexerLanguages: strings.Join(rel.IndexerLanguages, "\x00")}
	r, ok := d.parses[k]
	if !ok {
		r.parsed, r.err = parseForItemState(ctxBackground, kind, originalTag, rel)
		if d.parses == nil {
			d.parses = map[parseKey]parseResult{}
		}
		d.parses[k] = r
	}
	if r.err != nil {
		return nil, r.err
	}
	cp := *r.parsed
	return &cp, nil
}

// reasonOverlapsPass is a settle's reason for a release an earlier grab or
// hold of the same pass already covers (overlaps).
const reasonOverlapsPass = "a grab or a hold of this pass already covers an item it covers"

// The refusals of a release of a last-resort tier (quality.Profile.LastResort;
// owner, 2026-11-26: "The only time a 720p release should be allowed is if
// there are literally no other releases that exist").
const (
	// reasonLastResortAlone: an RSS match or a pushed release is one
	// release, which says nothing of what else exists; the item's own
	// search, or its season's, answers that.
	reasonLastResortAlone = "it is a last resort, taken only from a search that finds nothing better"
	// reasonLastResortOutranked: a release of a better tier approved in the
	// same pass covers an item it covers, a pack included, whether that one
	// is grabbed now, delayed or waiting on its indexer's grab limit.
	reasonLastResortOutranked = "it is a last resort, and a better release covers an item it covers"
)

// lastResort reports an automatic video candidate of a last-resort tier, or
// one matching a custom format the profile takes only as a last resort
// (quality.Profile.LastResortFormats; owner, 2026-11-27, for the anime
// low-quality groups), or a dub alone under a grafting audio policy
// (decision.DubAlone; owner, the same day: "Allow dubs-only"). A person's
// pick and a donor are not held to the rule.
func (d *decider) lastResort(c Candidate) bool {
	return !c.Manual && !c.Override && c.Purpose == "" && d.v.Profile != nil &&
		(d.v.Profile.LastResort(c.Release.Decision.Quality) || d.lastResortFormat(c))
}

// lastResortFormat reports a candidate that is a last resort whatever its
// tier: by a format the profile names one, or as a dub alone.
func (d *decider) lastResortFormat(c Candidate) bool {
	return d.v.Profile.LastResortFormat(c.Release.Decision.MatchedFormats) || d.dubAlone(c)
}

func (d *decider) dubAlone(c Candidate) bool {
	if !d.v.Profile.GraftAudio {
		return false
	}
	parsed, _ := d.parsed(d.v.Kind, d.v.OriginalLanguageTag, c.Release.Decision.ReleaseInfo)
	return decision.DubAlone(ctxBackground, *d.v.Profile, d.v.OriginalLanguageTag, parsed)
}

// reasonUsenetCovers is the refusal of a torrent pack the season does not
// need (usenetCovers).
const reasonUsenetCovers = "usenet releases cover the episodes it would be taken for, and are taken in its place"

// usenetCovers reports a torrent pack that is passed over for episode
// releases (owner, 2026-11-27: "I *would* prefer usenet based episode
// downloads for a season over torrent season downloads ... But *only* if
// **all** episodes are found and approved", then "It would also be worth
// taking usenet downloads over torrent series if usenet accounts for *most*
// downloads and torrent episodes fill the rest"; a torrent here runs under
// 1 MB/s most of the time and usenet at 20 to 80, several episodes at
// once): every episode it would be taken for has another release -- a
// usenet release of any shape, live or approved in this pass, or a torrent
// single approved in this pass -- and usenet has more than half of them. A
// pack that would be taken for one episode alone is passed over for any
// single of it, a torrent's too: a season is not downloaded for an episode
// while the episode can be had by itself.
//
// The other release must be no worse a choice than the pack: not a last
// resort unless the pack is one, of no worse a tier, and, under a profile
// taking complete audio first, carrying every wanted language when the pack
// does. When the episode releases fail, they are no longer live or
// approved, and the pack is taken after all.
//
// Episodes only a graft would complete count towards the pack, not against
// it, once they are more than half of what the pack brings (graftsOutweigh).
//
// It is the rule for an automatic grab on a Series; a person's pick is
// theirs.
func (d *decider) usenetCovers(vd verdict, approved []verdict) bool {
	c := vd.c
	if d.v.Kind != commonv1.MediaKindSeries || c.Manual || c.Override || c.Purpose != "" || len(c.Parts) > 0 ||
		c.Release.Decision.Protocol != commonv1.ProtocolTorrent || len(payload(vd)) < 2 || len(vd.items) == 0 || d.v.Profile == nil {
		return false
	}
	usenet, grafted, all := d.cover(vd, approved)
	if !all || graftsOutweigh(vd, grafted) {
		return false
	}
	return len(vd.items) == 1 || usenet*2 > len(vd.items)
}

// graftsOutweigh reports a torrent pack more than half of whose payload
// would otherwise be completed by grafts (owner, 2026-11-27, of Sacrificial
// Princess and the King of Beasts' first season, 24 episodes whose 17
// files were Japanese alone and whose other 7 had no file, with one
// dual-audio pack of exactly that season: "we should take a season release
// over episodes when episodes are already present for a season ... We
// should have a limit for which it's preferable to download individual
// episodes", the limit being half of the episodes the pack brings): the
// pack is taken rather than a donor download and a graft for each of
// them. A pack that brings far more than it is taken for -- JoJo's
// Bizarre Adventure's five seasons, taken for 26 episodes (grafts) --
// still waits for the grafts.
func graftsOutweigh(pack verdict, grafted int) bool {
	return grafted*2 > len(payload(pack))
}

// cover counts the items torrent pack `pack` would be taken for that
// another release brings without it: usenet are those a usenet release
// brings (live, or approved in this pass) or a graft completes (grafts),
// grafted those of them only a graft completes, and all is false when one
// item has neither these nor an approved torrent single.
func (d *decider) cover(pack verdict, approved []verdict) (usenet, grafted int, all bool) {
	c := pack.c
	p := d.v.Profile
	packQ, packLast := c.Release.Decision.Quality, d.lastResort(c)
	all = true
	for _, it := range pack.items {
		byUsenet, bySingle := false, false
		for i := range d.v.Entries {
			e := &d.v.Entries[i]
			if e.Purpose == "" && live(e) && e.Release.Protocol == commonv1.ProtocolUsenet && covers(e, it) &&
				!p.Outranks(packQ, e.Release.Quality) && (packLast || !p.LastResort(e.Release.Quality)) {
				byUsenet = true
				break
			}
		}
		for _, o := range approved {
			if byUsenet {
				break
			}
			oc := o.c
			torrent := oc.Release.Decision.Protocol == commonv1.ProtocolTorrent
			if oc.Manual || oc.Override || oc.Purpose != "" || len(oc.Parts) > 0 || o.id == pack.id ||
				(torrent && len(payload(o)) > 1) || p.Outranks(packQ, oc.Release.Decision.Quality) ||
				(!packLast && d.lastResort(oc)) || (p.AudioCompleteFirst && pack.complete && !o.complete) {
				continue
			}
			for _, oi := range o.items {
				if oi.Ref.Name != it.Ref.Name {
					continue
				}
				if torrent {
					bySingle = true
				} else {
					byUsenet = true
				}
				break
			}
		}
		switch {
		case byUsenet:
			usenet++
		case d.grafts(pack, it, approved):
			usenet++
			grafted++
		case !bySingle:
			all = false
		}
	}
	return usenet, grafted, all
}

// torrentPack reports a torrent that brings more than one item.
func torrentPack(vd verdict) bool {
	return vd.c.Release.Decision.Protocol == commonv1.ProtocolTorrent && len(payload(vd)) > 1
}

// grafts reports an item a grafting audio policy completes without the
// torrent pack `pack` (owner, 2026-11-27, of JoJo's Bizarre Adventure,
// where a 162 GB pack of five seasons was taken for 26 episodes: "For jojo
// episodes where we can't find a working dual audio, download the jpn
// release and an eng release and perform the audio graft. If no eng release
// exists whatsoever that we can download (unlikely) - we can then finally
// fallback to a full season re-download from torrent for dual", and "a
// dual lang or eng lang release of the single episode will **also** be
// higher priority than the season torrent at that point"):
//
//   - its file lacks a wanted language and its graft can still supply it
//     (Covered.GraftOpen), a donor of it is live, or a donor of it is
//     approved in this pass; or
//   - releases approved in this pass, none a donor, a person's pick or a
//     torrent pack, and none of a worse tier than the pack, bring it and
//     together carry every wanted language: the best is grabbed as any
//     release is, and the donor search finds the other for its graft.
//
// A release that carries them all by itself is usenetCovers' own case, and
// counts here too. When the donors fail or none exists, the graft is no
// longer open and the pack is taken after all.
func (d *decider) grafts(pack verdict, it Covered, approved []verdict) bool {
	p := d.v.Profile
	if p == nil || !p.GraftAudio {
		return false
	}
	if it.GraftOpen {
		return true
	}
	for i := range d.v.Entries {
		if e := &d.v.Entries[i]; e.Purpose == commonv1.DownloadPurposeAudioDonor && live(e) && covers(e, it) {
			return true
		}
	}
	packQ, packLast := pack.c.Release.Decision.Quality, p.LastResort(pack.c.Release.Decision.Quality)
	// lacking is what every release counted so far lacks: empty once they
	// carry every wanted language between them.
	var lacking []string
	counted := false
	for _, o := range approved {
		oc := o.c
		brings := false
		for _, oi := range o.items {
			if oi.Ref.Name == it.Ref.Name {
				brings = true
				break
			}
		}
		if !brings || oc.Manual || oc.Override || len(oc.Parts) > 0 || o.id == pack.id {
			continue
		}
		if oc.Purpose == commonv1.DownloadPurposeAudioDonor {
			return true
		}
		if oc.Purpose != "" || torrentPack(o) || p.Outranks(packQ, oc.Release.Decision.Quality) ||
			(!packLast && p.LastResort(oc.Release.Decision.Quality)) {
			continue
		}
		if !counted {
			lacking, counted = slices.Clone(o.missing), true
			continue
		}
		lacking = slices.DeleteFunc(lacking, func(w string) bool { return !slices.Contains(o.missing, w) })
	}
	return counted && len(lacking) == 0
}

// outranked reports a last-resort candidate one of approved outranks: a
// release of a better tier that would be taken for an item vd's payload
// brings.
func (d *decider) outranked(vd verdict, approved []verdict) bool {
	if !d.lastResort(vd.c) {
		return false
	}
	q := vd.c.Release.Decision.Quality
	brings := map[string]bool{}
	for _, it := range payload(vd) {
		brings[it.Ref.Name] = true
	}
	byFormat := d.lastResortFormat(vd.c)
	for _, o := range approved {
		// A release of a better tier outranks it; one that is a last resort
		// by its format is outranked by every release that is no last
		// resort at all, whatever its tier.
		if o.c.Purpose != "" || (!d.v.Profile.Outranks(o.c.Release.Decision.Quality, q) && (!byFormat || d.lastResort(o.c))) {
			continue
		}
		// A release that lacks a wanted language is not outranked, as a
		// last resort by its format, by a torrent pack its items are
		// grafted without (grafts): the pack is the last of the three,
		// until the grafts would be most of what it brings (graftsOutweigh).
		if !d.v.Profile.Outranks(o.c.Release.Decision.Quality, q) && torrentPack(o) && d.graftsEvery(o, vd, approved) &&
			!d.packOutweighed(o, approved) {
			continue
		}
		for _, it := range o.items {
			if brings[it.Ref.Name] {
				return true
			}
		}
	}
	return false
}

// packOutweighed reports a torrent pack the grafts it would spare outweigh
// (graftsOutweigh): one taken, not passed over for them.
func (d *decider) packOutweighed(pack verdict, approved []verdict) bool {
	_, grafted, _ := d.cover(pack, approved)
	return graftsOutweigh(pack, grafted)
}

// graftsEvery reports a release lacking a wanted language every item of
// whose payload is completed without the torrent pack (grafts).
func (d *decider) graftsEvery(pack, vd verdict, approved []verdict) bool {
	if len(vd.missing) == 0 {
		return false
	}
	for _, it := range payload(vd) {
		if !d.grafts(pack, it, approved) {
			return false
		}
	}
	return true
}

// settle records a candidate's outcome -- the decision label the plan
// counts and, for an intake candidate, the outcome its Msg-Id is answered
// with -- and says so at Debug, with the reason when the candidate was
// refused or held for one.
func (d *decider) settle(c Candidate, o intake.Outcome, decision, reason string) {
	d.plan.Decisions[decision]++
	if c.MsgID != "" {
		d.plan.Settle[c.MsgID] = o
		if o == intake.Refused && reason != "" {
			d.plan.Refusals[c.MsgID] = reason
		}
	}
	rel := c.Release.Decision.ReleaseInfo
	attrs := []any{
		"kind", d.v.Owner.Kind, "namespace", d.v.Owner.Namespace, "owner", d.v.Owner.Name,
		"release", rel.Title, "indexer", rel.IndexerRef, "msgID", c.MsgID,
		"outcome", string(o), "decision", decision,
	}
	if reason != "" {
		attrs = append(attrs, "reason", reason)
	}
	logging.FromContext(d.ctx).Debug("grab candidate settled", attrs...)
}

// check re-checks one candidate against the owner's fresh state.
func (d *decider) check(c Candidate) verdict {
	vd := verdict{c: c}
	rel := c.Release.Decision.ReleaseInfo
	id, free := d.entryID(c)
	if len(c.Parts) > 0 {
		vd.ids, free = d.partIDs(c)
		id = vd.ids[0]
	}
	vd.id = id
	switch {
	case d.v.Profile == nil:
		vd.reason = "the owner has no usable quality profile"
	case c.MsgID == "" && c.pending < 0 && d.now.Sub(c.At) > CandidateWindow:
		vd.reason = "the search answer is older than the candidate window"
	case len(rel.GUID) > maxGUID || partGUIDTooLong(c):
		vd.reason = "the release GUID is too long to keep"
	case sourceEmpty(c.Source):
		vd.reason = "the release has nothing to download it by"
	case !d.v.Monitored && !c.Manual:
		vd.reason = "the owner is not monitored"
	case !d.protocolEnabled(rel.Protocol):
		vd.reason = "no enabled DownloadClient or delay profile takes " + string(rel.Protocol)
	case !free:
		vd.reason = "the release is already a grab of the owner"
	case len(c.Parts) > 0 && d.v.Kind != commonv1.MediaKindMovie:
		vd.reason = "only a movie is grabbed in parts"
	case len(c.Parts) == 0 && strings.HasPrefix(rel.GUID, decision.PartSetGUIDPrefix):
		// A set's GUID is no indexer's: without its parts there is
		// nothing to fetch.
		vd.reason = "the set's parts are missing"
	}
	if vd.reason != "" {
		return vd
	}
	if ok, why := releaseOK(c); !ok {
		vd.reason = why
		return vd
	}
	if d.lastResort(c) && (c.GrabbedBy == commonv1.GrabSourceRSS || c.GrabbedBy == commonv1.GrabSourcePush) {
		vd.reason = reasonLastResortAlone
		return vd
	}
	if d.v.Profile.AudioCompleteFirst {
		parsed, _ := d.parsed(d.v.Kind, d.v.OriginalLanguageTag, rel)
		vd.complete = decision.ReleaseCompletesAudio(ctxBackground, *d.v.Profile, d.v.OriginalLanguageTag, parsed)
	}
	if d.v.Profile.GraftAudio {
		parsed, _ := d.parsed(d.v.Kind, d.v.OriginalLanguageTag, rel)
		vd.missing = decision.ReleaseMissingAudio(ctxBackground, *d.v.Profile, d.v.OriginalLanguageTag, parsed)
	}
	vd.covered = d.coverage(c)
	if len(vd.covered) == 0 {
		vd.reason = "no item it covers wants it"
		return vd
	}
	// Each covered item's re-check, folded into the release's verdict
	// (Wave S, §6.3): a live grab of an episode it covers refuses it
	// whole unless it upgrades that grab, as does a full-season pack of a
	// season still airing; P23 narrows it to the items that want it.
	checks := make([]ItemCheck, len(vd.covered))
	for i, it := range vd.covered {
		checks[i] = d.itemCheck(c, it, vd.complete)
	}
	season := vd.covered[0].Season
	if c.Season != nil {
		season = *c.Season
	}
	if rejs := CoverageRejections(coveredKind(vd.covered[0]), checks, season, c.Release.Parsed.FullSeason, c.Manual, c.Override); rejs != nil {
		vd.reason, vd.decision = rejs[0].Reason, refusalDecision(rejs)
		switch vd.decision {
		case decisionRefused:
			// P23: a pack covering no wanted episode is refused; one
			// covering some is taken as covering those.
			vd.reason = "no item it covers wants it: " + rejs[0].Reason
		case decisionOverlapsLive:
			// Which grab, and where it stands: "already downloading" over
			// a download finished hours ago, its import held for a person,
			// told the person who picked another release nothing they
			// could act on (talos, 2026-11-27).
			if e := d.liveCovering(vd.covered, c.Purpose); e != nil {
				vd.reason += "; that grab is " + describeLive(e)
			}
		}
		return vd
	}
	for i, it := range vd.covered {
		if len(checks[i].Rejections) == 0 {
			vd.items = append(vd.items, it)
		}
	}
	if len(vd.items) > maxCovered {
		// An entry names at most maxCovered episodes or issues; the rest of
		// the payload would be attributed to nothing, so it is refused,
		// never truncated (§6.3 rule 3).
		vd.items = nil
		vd.reason, vd.decision = "the release covers more wanted items than a grab can name", decisionTooManyEpisodes
	}
	return vd
}

// MaxAspectTries is how many releases are tried for an item whose file is
// not the shape its series is kept in (decision.Current.WrongAspect): a
// release's shape is known only once its file is probed, so each try is a
// download, and for some series no release of the wanted shape exists. A
// try that was not it is refused by import and blocklisted for the owner;
// once this many of the releases covering the item carry such a block, the
// file is judged as any other (a transcode is final again), until the
// blocks lapse.
const MaxAspectTries = 3

// current is it's current file as the item-state rules read it: with
// WrongAspect cleared once MaxAspectTries releases covering the item were
// refused by import.
func (d *decider) current(it Covered) *decision.Current {
	if it.Current == nil || !it.Current.WrongAspect {
		return it.Current
	}
	tried := 0
	for i := range d.v.Candidates {
		c := d.v.Candidates[i]
		if b := c.Release.Blocked; b == nil || b.Reason != string(commonv1.DownloadFailureImportRejected) {
			continue
		}
		for _, cov := range d.coverage(c) {
			if cov.Ref.Name == it.Ref.Name {
				tried++
				break
			}
		}
	}
	if tried < MaxAspectTries {
		return it.Current
	}
	cur := *it.Current
	cur.WrongAspect = false
	return &cur
}

// itemStateRejections are pkg/decision's item-state rejections of the
// candidate for one covered item: the queue preference over the live
// entries, the current file, its cutoff and TranscodedFinal, the release
// index's block and the owner's Blocklisted tombstones.
func (d *decider) itemStateRejections(c Candidate, it Covered, queue []decision.Queued) []commonv1.Rejection {
	rel := c.Release.Decision.ReleaseInfo
	t := decision.Target{
		Kind:                coveredKind(it),
		OriginalLanguageTag: d.v.OriginalLanguageTag,
		Current:             d.current(it),
		Queue:               queue,
	}
	blocked := c.Release.Blocked != nil || d.tombstoned(it, rel)
	t.Blocklist = func(string, string) bool { return blocked }
	if c.Purpose != "" {
		t.Donor = &decision.Donor{Rejected: it.DonorRejected}
	}
	dec := decision.Decision{Release: rel, Score: int(c.Release.Score)}
	if pr, err := d.parsed(t.Kind, t.OriginalLanguageTag, rel); err == nil {
		dec.Parsed = pr
	}
	return decision.ItemStateRejections(ctxBackground, t, *d.v.Profile, dec, decision.Options{})
}

// releaseOK is the agent's verdict, with a person's exemptions: an approved
// release; a pick with only temporary rejections or TranscodedFinal; any
// release with spec.override.
func releaseOK(c Candidate) (bool, string) {
	d := c.Release.Decision
	if d.Approved {
		return true, ""
	}
	if !c.Manual && !c.Override {
		return false, "the release was not approved"
	}
	for _, rej := range d.Rejections {
		if !exempt(c, rej) {
			return false, "the release was rejected: " + rej.Reason
		}
	}
	return true, ""
}

// exempt reports a rejection a person's pick passes (resolveGrab's rule):
// with spec.override every permanent one; a pick TranscodedFinal,
// FullSeasonNotAired (Wave S), LosesHDR and AVCOverHEVC (2026-10-16) and
// every temporary one.
//
// None passes decision.Unoverridable (H.264 10-bit, HEVC 12-bit; owner,
// 2026-11-27: "Never - nor HEVC 12-bit").
func exempt(c Candidate, rej commonv1.Rejection) bool {
	if decision.Unoverridable(rej) {
		return false
	}
	if c.Override && rej.Type == commonv1.RejectionPermanent {
		return true
	}
	return c.Manual && (decision.ReasonTranscodedFinal.Of(rej) || decision.ReasonFullSeasonNotAired.Of(rej) ||
		decision.ReasonLosesHDR.Of(rej) || decision.ReasonAVCOverHEVC.Of(rej) ||
		rej.Type == commonv1.RejectionTemporary)
}

// better orders approved candidates best first (decision.Rank's order, P13,
// over what a scored release carries): a person's pick, then the rank score
// (rankscore.Score: the format score plus a bonus for complete audio
// under a profile taking it first (Audio.CompleteFirst), the quality tier,
// the revision unless the profile does not prefer it, on a Series a whole
// season and on a Comic a whole volume (design D10), and the profile's
// preferred protocol; owner, 2026-11-03), the
// smallest under a profile preferring it, then on a Series Sonarr's
// CompareEpisodeCount (anime more episodes and any other series fewer;
// Wave S) and elsewhere more items first, indexer priority, the agent's own
// rank, and the newest.
func (d *decider) better(a, b verdict) bool {
	if a.c.Manual != b.c.Manual {
		return a.c.Manual
	}
	ra, rb := a.c.Release.Decision.ReleaseInfo, b.c.Release.Decision.ReleaseInfo
	if a.c.Purpose == "" && b.c.Purpose == "" {
		if sa, sb := d.rankScore(a), d.rankScore(b); sa != sb {
			return sa > sb
		}
		// A profile preferring the smallest takes it next, as decision.Rank
		// does (QualityProfileSpec.PreferSmallest).
		if d.v.Profile != nil && d.v.Profile.PreferSmallest {
			if sa, sb := ra.SizeBytes, rb.SizeBytes; sa != sb && sa > 0 && sb > 0 {
				return sa < sb
			}
		}
	}
	if d.v.Kind == commonv1.MediaKindSeries {
		if c := decision.CompareEpisodeCount(d.whole(a), len(a.items), d.whole(b), len(b.items), d.v.Anime); c != 0 {
			return c < 0
		}
	} else if len(a.items) != len(b.items) {
		// A Comic keeps more issues first.
		return len(a.items) > len(b.items)
	}
	if pa, pb := priority(a.c.Release.IndexerPriority), priority(b.c.Release.IndexerPriority); pa != pb {
		return pa < pb
	}
	if ka, kb := rank(a.c.Release.Decision.Rank), rank(b.c.Release.Decision.Rank); ka != kb {
		return ka < kb
	}
	return a.c.At.After(b.c.At)
}

// rankScore is a video candidate's rank score (rankscore.Score), from the
// manager's own reading of its audio and coverage.
func (d *decider) rankScore(v verdict) int64 {
	p := d.v.Profile
	rel := v.c.Release.Decision.ReleaseInfo
	return rankscore.Score(rankscore.Inputs{
		FormatScore:       int(v.c.Release.Score),
		PreferredProtocol: preferredProtocol(p, rel.Protocol),
		WholeSeason:       container(d.v.Kind) && d.whole(v),
		PreferRevision:    p.ProperPolicy != "doNotPrefer",
		Revision:          rel.Revision,
		Tier:              tier(p, rel.Quality),
		Tiers:             len(p.Tiers),
		Complete:          v.complete,
		CompleteFirst:     p.AudioCompleteFirst,
	})
}

// preferredProtocol reports whether protocol is the profile's preferred one
// (decision.buildRankKey's rule): any protocol is, under "any" or none set.
func preferredProtocol(p *quality.Profile, protocol commonv1.Protocol) bool {
	return p == nil || p.PreferredProtocol == "" || p.PreferredProtocol == "any" || string(protocol) == p.PreferredProtocol ||
		protocol == commonv1.ProtocolDirect
}

func tier(p *quality.Profile, q commonv1.Quality) int {
	if i, ok := p.Index(q); ok {
		return i
	}
	return 1 << 20
}

func priority(p int32) int32 {
	if p == 0 {
		return 25
	}
	return p
}

func rank(r int32) int32 {
	if r <= 0 {
		return 1 << 30
	}
	return r
}

// coverKey is one item under one purpose.
func coverKey(purpose commonv1.DownloadPurpose, it Covered) string {
	return string(purpose) + "/" + it.Ref.Name
}

// overlaps reports a candidate covering an item a grab or hold this pass
// already covers: every item its payload brings, not only those it is
// taken for (Sonarr's IsEpisodeProcessed; Wave S, no episode twice).
func (d *decider) overlaps(vd verdict) bool {
	for _, it := range payload(vd) {
		if d.taken[coverKey(vd.c.Purpose, it)] {
			return true
		}
	}
	return false
}

func (d *decider) take(vd verdict) {
	for _, it := range payload(vd) {
		d.taken[coverKey(vd.c.Purpose, it)] = true
	}
}

// payload is every item a verdict's release brings: its coverage, or the
// items it is taken for when it has none recorded.
func payload(vd verdict) []Covered {
	if len(vd.covered) > 0 {
		return vd.covered
	}
	return vd.items
}

// limitedUntil is when the candidate's indexer next has a grab slot, zero
// when it has one now.
func (d *decider) limitedUntil(vd verdict) time.Time {
	ref := vd.c.Release.Decision.IndexerRef
	if ref == "" {
		return time.Time{}
	}
	return d.v.GrabLimited[ref]
}

// delays reports a candidate the delay profile holds (P15): never a donor,
// a person's pick or a Search's grab, nor one the profile bypasses.
func (d *decider) delays(vd verdict) bool {
	if vd.c.NoDelay || vd.c.Manual || vd.c.Purpose != "" || d.v.Delay == nil {
		return false
	}
	wait := d.wait(vd)
	if wait <= 0 {
		return false
	}
	rel := vd.c.Release.Decision.ReleaseInfo
	idx, ok := d.v.Profile.Index(rel.Quality)
	return !bypasses(*d.v.Delay, ok && idx == 0, vd.c.Release.Score)
}

func (d *decider) wait(vd verdict) time.Duration {
	if d.v.Delay == nil {
		return 0
	}
	return delayFor(*d.v.Delay, vd.c.Release.Decision.Protocol)
}

// grab makes the candidate a new Pending entry. At the owner's cap it is
// held as a pending grab until there is room (CapacityRetry), where it was
// refused: the refusal dropped the release and the search that found it
// had counted as the failure's, so the item's retries ended while approved
// releases remained (owner, 2026-11-17: Succession held 24 entries, eleven
// of them an hour's failed tombstones, and nine episodes were never tried
// again). A set and a donor are still refused: a set is grabbed now or not
// at all, and a donor waits for the next donor search.
func (d *decider) grab(vd verdict) {
	n := max(1, len(vd.c.Parts))
	if d.v.EntryCap > 0 && len(d.v.Entries)+len(d.plan.NewEntries)+n > d.v.EntryCap {
		if !d.atCapOnce {
			d.atCapOnce = true
			d.plan.Events = append(d.plan.Events, lifecycle.Event{
				Type: lifecycle.EventNormal, Reason: ReasonAtCapacity,
				Message: "the owner holds its maximum of grab entries; a release waits for room",
			})
		}
		if len(vd.c.Parts) > 0 || vd.c.Purpose != "" {
			d.settle(vd.c, intake.Refused, "refused", "the owner holds its maximum of grab entries")
			return
		}
		d.hold(vd, d.now.Add(CapacityRetry), holdAtCapacity)
		return
	}
	if len(vd.c.Parts) > 0 {
		d.plan.NewEntries = append(d.plan.NewEntries, d.partEntries(vd)...)
	} else {
		d.plan.NewEntries = append(d.plan.NewEntries, d.entry(vd))
	}
	d.take(vd)
	d.dropPending(vd)
	d.settle(vd.c, intake.Incorporated, "grabbed", "")
	d.logGrab(vd)
}

// maxLoggedItems caps logGrab's list: a pack of a long season names this
// many of its items and counts the rest.
const maxLoggedItems = 30

// logGrab is the one Info line a grab leaves: where the candidate came
// from, what exempted it, and what the planner read of the current file of
// each item it is taken for. No other line at this level says why a release
// was taken, so a grab over a file that is final left no trace of what the
// planner had read (talos, 2026-11-27).
//
// over names each item as "<item>=<quality>", with "/transcoded" for a
// file that is final and "/same-release" for a file imported from this
// very release, or "<item>=none" for an item that read as having no file
// (itemread.Current: the item's own status.hasFile and fileRef, then the
// MediaFile). source is "parked" for an intake candidate (an RSS match, a
// push, a Search's pick), "pending" for a held grab come due, and "answer"
// for a search record's release.
func (d *decider) logGrab(vd verdict) {
	c := vd.c
	source := "answer"
	switch {
	case c.pending >= 0:
		source = "pending"
	case c.MsgID != "":
		source = "parked"
	}
	rel := c.Release.Decision.ReleaseInfo
	over := make([]string, 0, min(len(vd.items), maxLoggedItems+1))
	for i, it := range vd.items {
		if i == maxLoggedItems {
			over = append(over, fmt.Sprintf("and %d more", len(vd.items)-i))
			break
		}
		s := "none"
		if cur := it.Current; cur != nil {
			s = cur.Quality.Name
			if cur.Transcoded {
				s += "/transcoded"
			}
			if (cur.SourceTitle != "" && strings.EqualFold(cur.SourceTitle, rel.Title)) ||
				(cur.SourceHash != "" && strings.EqualFold(cur.SourceHash, rel.InfoHash)) {
				s += "/same-release"
			}
		}
		over = append(over, it.Ref.Name+"="+s)
	}
	// beside names the stored entries of the same purpose that cover an
	// item it is taken for and are not terminal, each as "<id>=<phase>" with
	// "/held" for an import held: a grab taken beside a download in flight
	// is by a rule (a pack over singles, complete audio over a release
	// without it) or a defect, and this says which entries the planner saw.
	var beside []string
	for i := range d.v.Entries {
		e := &d.v.Entries[i]
		if e.Purpose != c.Purpose || (!live(e) && !refusedByItem(e)) {
			continue
		}
		for _, it := range vd.items {
			if covers(e, it) {
				s := e.ID + "=" + string(e.Phase)
				if refusedByItem(e) {
					s += "/held"
				}
				beside = append(beside, s)
				break
			}
		}
		if len(beside) == maxLoggedItems {
			break
		}
	}
	logging.FromContext(d.ctx).Info("grab: taking a release",
		"owner", d.v.Owner.Name, "entry", vd.id, "release", rel.Title, "quality", rel.Quality.Name,
		"source", source, "by", c.GrabbedBy, "purpose", c.Purpose, "manual", c.Manual, "override", c.Override,
		"complete", vd.complete, "covered", len(vd.covered), "over", over,
		"entries", len(d.v.Entries), "beside", beside)
}

// The reasons a candidate is held, which are its settle's decision label.
const (
	holdDelayed     = "delayed"
	holdGrabLimited = "grabLimited"
	holdAtCapacity  = "atCapacity"
)

// hold keeps the candidate as a pending grab until at (P16): it replaces an
// overlapping pending grab only when it is an upgrade of it, keeping the
// window's anchor for a delay, or the later instant for a grab-limit or
// capacity hold.
func (d *decider) hold(vd verdict, at time.Time, why string) {
	keepAnchor := why == holdDelayed
	pg := d.pendingGrab(vd, at)
	for i := range d.pending {
		cur := &d.pending[i]
		if !d.pendingOverlaps(cur, vd) {
			continue
		}
		if cur.Candidate != nil && d.v.Profile.UpgradeDecision(pendingQuality(cur), candidateQuality(vd.c)) != quality.Upgrade {
			d.settle(vd.c, intake.Refused, "refused", "a pending grab it overlaps is of equal or higher preference")
			return
		}
		switch {
		case keepAnchor:
			pg.GrabAt = cur.GrabAt
		case cur.GrabAt.After(at):
			pg.GrabAt = cur.GrabAt
		}
		*cur = pg
		d.take(vd)
		d.settle(vd.c, intake.Pended, why, "")
		return
	}
	if d.v.PendingCap > 0 && len(d.pending) >= d.v.PendingCap {
		d.settle(vd.c, intake.Refused, "refused", "the owner holds its maximum of pending grabs")
		return
	}
	d.pending = append(d.pending, pg)
	d.take(vd)
	d.settle(vd.c, intake.Pended, why, "")
}

// dropPending removes the stored pending grabs a grab now covers: their
// candidate is consumed or superseded.
func (d *decider) dropPending(vd verdict) {
	kept := d.pending[:0]
	for i := range d.pending {
		if !d.pendingOverlaps(&d.pending[i], vd) {
			kept = append(kept, d.pending[i])
		}
	}
	d.pending = kept
}

// pendingOverlaps reports a pending grab covering an item vd covers: on a
// single-item owner every pending grab does.
func (d *decider) pendingOverlaps(pg *catalogv1alpha1.PendingGrab, vd verdict) bool {
	if vd.c.Purpose != "" {
		return false // a donor is never held, and holds nothing
	}
	if len(pg.Episodes) == 0 && len(pg.Issues) == 0 {
		return true
	}
	for _, it := range vd.items {
		for _, n := range pg.Episodes {
			if n.Season == it.Season && n.Number == it.Number && it.Issue == "" {
				return true
			}
		}
		for _, iss := range pg.Issues {
			if iss == it.Issue && iss != "" {
				return true
			}
		}
	}
	return false
}

func pendingQuality(pg *catalogv1alpha1.PendingGrab) quality.Candidate {
	r := pg.Candidate.Release
	return quality.Candidate{Quality: r.Quality, Revision: r.Revision, FormatScore: int(r.FormatScore)}
}

func candidateQuality(c Candidate) quality.Candidate {
	r := c.Release.Decision.ReleaseInfo
	return quality.Candidate{Quality: r.Quality, Revision: r.Revision, FormatScore: int(c.Release.Score)}
}

// entryID is the id c's grab gets, and whether no stored entry holds it.
// It is lifecycle.EntryID, so a re-grab of a release -- a redelivered
// candidate -- finds the earlier grab and is refused. A person's
// spec.override pick of a release whose grab under that id is a
// Blocklisted tombstone (kept lifecycle.BlockQuarantine after its transfer
// is gone, so no answer from before the block regrabs it) is named after
// the tombstone it overrides instead (lifecycle.OverrideEntryID), and again
// past an override's own tombstone: the person's grab is a new entry beside
// the tombstone, which still refuses every automatic answer (tombstoned) and
// every pick without override (smoke T2).
func (d *decider) entryID(c Candidate) (string, bool) {
	id := lifecycle.EntryID(d.v.Owner.Name, c.Purpose, c.Release.Decision.GUID)
	// Each step names a different stored entry, so the walk is bounded.
	for range len(d.v.Entries) + 1 {
		e := d.stored(id)
		switch {
		case e == nil:
			return id, true
		case !c.Override || e.Phase != commonv1.DownloadPhaseBlocklisted:
			return id, false
		}
		id = lifecycle.OverrideEntryID(e.ID, e.UID)
	}
	return id, false
}

// stored is the stored entry of that id, nil for none.
func (d *decider) stored(id string) *catalogv1alpha1.DownloadEntry {
	for i := range d.v.Entries {
		if d.v.Entries[i].ID == id {
			return &d.v.Entries[i]
		}
	}
	return nil
}

// protocolEnabled: an enabled DownloadClient serves the protocol and the
// delay profile allows it.
func (d *decider) protocolEnabled(p commonv1.Protocol) bool {
	if !d.v.Protocols[p] {
		return false
	}
	return d.v.Delay == nil || protocolEnabled(*d.v.Delay, p)
}

// queue is the live entries covering it, of purpose, as pkg/decision's
// queue: a pack among them holds it (decision.ReasonPackDownloading). With
// refused it also holds the entries whose import the item refused
// (refusedByItem), each as a release to beat and never as a pack: a pack
// holds its items until it has imported or failed, and a held one will do
// neither on its own.
func (d *decider) queue(it Covered, purpose commonv1.DownloadPurpose, refused bool) []decision.Queued {
	var out []decision.Queued
	for i := range d.v.Entries {
		e := &d.v.Entries[i]
		byItem := refused && refusedByItem(e)
		if (!live(e) && !byItem && !d.landing(e, it)) || e.Purpose != purpose || !covers(e, it) {
			continue
		}
		out = append(out, decision.Queued{
			Candidate: quality.Candidate{Quality: e.Release.Quality, Revision: e.Release.Revision, FormatScore: int(e.Release.FormatScore)},
			Pack:      d.entryPack(e) && !byItem,
			Languages: e.Release.Languages,
		})
	}
	return out
}

// entryPack reports an entry that is a pack: one naming several episodes or
// issues (DownloadEntry.Pack), or one whose release is a pack by its title
// (decision.PackTitle) though it was taken for a single episode. An entry
// names the episodes its release was taken for (P23), so a season pack
// taken for the one episode that wanted it read as a single; a candidate
// pack passes every queued single (it replaces them), and so the answer's
// next pack was taken beside it at the following pass, and the next. On
// talos eight packs of Aharen-san wa Hakarenai's second season, 3 to 62 GB,
// were taken for one episode in under three minutes (2026-11-27).
func (d *decider) entryPack(e *catalogv1alpha1.DownloadEntry) bool {
	if e.Pack() {
		return true
	}
	if len(e.Episodes) != 1 {
		return false
	}
	pack, ok := d.packs[e.Release.Title]
	if !ok {
		pack = decision.PackTitle(e.Release.Title)
		if d.packs == nil {
			d.packs = map[string]bool{}
		}
		d.packs[e.Release.Title] = pack
	}
	return pack
}

// refusedCovers reports an entry of purpose covering it whose import the
// item refused (refusedByItem).
func (d *decider) refusedCovers(it Covered, purpose commonv1.DownloadPurpose) bool {
	for i := range d.v.Entries {
		if e := &d.v.Entries[i]; refusedByItem(e) && e.Purpose == purpose && covers(e, it) {
			return true
		}
	}
	return false
}

// liveCovering is the first live entry of purpose covering any of items,
// else the first whose import the item refused (refusedByItem), nil for
// none: the grab a release was refused over.
func (d *decider) liveCovering(items []Covered, purpose commonv1.DownloadPurpose) *catalogv1alpha1.DownloadEntry {
	always := func(*catalogv1alpha1.DownloadEntry, Covered) bool { return true }
	for _, is := range []struct {
		entry func(*catalogv1alpha1.DownloadEntry) bool
		item  func(*catalogv1alpha1.DownloadEntry, Covered) bool
	}{{live, always}, {func(*catalogv1alpha1.DownloadEntry) bool { return true }, d.landing}, {refusedByItem, always}} {
		for i := range d.v.Entries {
			e := &d.v.Entries[i]
			if !is.entry(e) || e.Purpose != purpose {
				continue
			}
			for _, it := range items {
				if covers(e, it) && is.item(e, it) {
					return e
				}
			}
		}
	}
	return nil
}

// describeLive names a live entry and where it stands, for a refusal a
// person reads: its release, its phase, and a held import as that.
func describeLive(e *catalogv1alpha1.DownloadEntry) string {
	state := strings.ToLower(string(e.Phase))
	switch {
	case e.Import != nil && e.Import.Phase == catalogv1alpha1.ImportPhaseHeld:
		state = "downloaded, and its import is held for a person"
	case e.Import != nil && e.Import.Phase == catalogv1alpha1.ImportPhaseImported:
		state = "imported, its files not yet recorded on every item"
	}
	return fmt.Sprintf("%q (%s), %s", e.Release.Title, e.ID, state)
}

// tombstoned reports a Blocklisted entry covering it for the same release,
// or a Failed releaseRefused one: a release its indexer kept refusing,
// which lifecycle keeps RefusedHold so the redownload takes another.
func (d *decider) tombstoned(it Covered, rel commonv1.ReleaseInfo) bool {
	for i := range d.v.Entries {
		e := &d.v.Entries[i]
		// A release its indexer kept refusing, or one that failed on a
		// local fault, is held as a tombstone without a block
		// (lifecycle.RefusedHold, LocalFaultHold).
		refused := e.Phase == commonv1.DownloadPhaseFailed &&
			(e.FailureReason == commonv1.DownloadFailureReleaseRefused || e.FailureReason.IsLocalFault())
		if (e.Phase != commonv1.DownloadPhaseBlocklisted && !refused) || !covers(e, it) {
			continue
		}
		if sameRelease(e.Release, rel) {
			return true
		}
	}
	return false
}

func sameRelease(r catalogv1alpha1.DownloadRelease, rel commonv1.ReleaseInfo) bool {
	if rel.InfoHash != "" && strings.EqualFold(r.InfoHash, rel.InfoHash) {
		return true
	}
	return rel.GUID != "" && r.GUID == rel.GUID && r.IndexerRef == rel.IndexerRef
}

// live reports an entry that can still deliver content to its owner:
// lifecycle's and rollup.EntryNonTerminal's rule, restated (rollup links
// controller-runtime). Imported, Removing, Failed and Blocklisted are
// terminal, and so is an import that is held, expired or finished: a held
// one keeps its files for a person and nothing more comes of it on its own.
//
// Until 2026-11-27 this left the import out, alone of the three copies of
// the rule, so a download held at import went on holding its episodes
// against every other release for the 24 hours of its hold -- and, when it
// was a pack, against any release at all (PackDownloading, "judged again
// once the pack has imported or failed"). On talos three packs of How a
// Realist Hero Rebuilt the Kingdom held in turn kept the release that had
// the wanted episodes from being taken; the search agent and the Search
// controller, which read the queue through rollup's copy, had approved it
// each time (owner: "stop a download held at import from blocking other
// releases").
func live(e *catalogv1alpha1.DownloadEntry) bool {
	if imp := e.Import; imp != nil && (imp.Phase == catalogv1alpha1.ImportPhaseHeld ||
		imp.Phase == catalogv1alpha1.ImportPhaseExpired || imp.Phase == catalogv1alpha1.ImportPhaseImported) {
		return false
	}
	switch e.Phase {
	case commonv1.DownloadPhaseImported, commonv1.DownloadPhaseRemoving, commonv1.DownloadPhaseFailed, commonv1.DownloadPhaseBlocklisted:
		return false
	}
	return true
}

// LandingGrace is how long a finished import goes on holding an item that
// shows no file yet (landing): the Episode's or Movie's own pass records
// the file within seconds, and a pass delayed by a manager start within
// minutes.
const LandingGrace = 10 * time.Minute

// landing reports an entry whose import has placed its files while it, an
// item it covers, does not show one yet. The item's current file is read
// from its own status (itemread.Current: hasFile and fileRef), which its
// reconciler writes a pass after the MediaFile exists; in between the item
// has neither a live grab nor a file, and the planner took the answer's
// next release for it. On talos, the day a finished import stopped being
// live (2026-11-27), a twelve-episode batch of Rozen Maiden: Zurückspulen
// imported at 11:38:12Z and the rank-2 batch was grabbed at 11:38:13Z for
// the two episodes whose files had landed last. The entry holds such an
// item as a grab in flight does, for LandingGrace from its import; an item
// that shows its file is judged by that file, and after the grace an item
// with none has lost it since.
func (d *decider) landing(e *catalogv1alpha1.DownloadEntry, it Covered) bool {
	imp := e.Import
	if imp == nil || imp.Phase != catalogv1alpha1.ImportPhaseImported || it.Current != nil {
		return false
	}
	switch e.Phase {
	case commonv1.DownloadPhaseFailed, commonv1.DownloadPhaseBlocklisted:
		return false
	}
	if imp.ImportedAt == nil {
		return true
	}
	end := imp.ImportedAt.Add(LandingGrace)
	if !d.now.Before(end) {
		return false
	}
	// Held until the grace ends, which nothing else wakes the item for (the
	// stranded-due audit's I5, 2026-12-01).
	if d.landingEnd.IsZero() || end.Before(d.landingEnd) {
		d.landingEnd = end
	}
	return true
}

// refusedByItem reports a download whose import is held because the item
// does not take its files (class itemState: the file it has is final, or
// no worse). It is not live, but it is still the release to beat for an
// item another release would be taken for: import would refuse one no
// better for the same reason, and without it the planner takes the answer's
// next release at every pass, each a whole download held in its turn. A
// hold of any other class (files nobody could attribute, an import that
// could not be carried out) says nothing of the item and holds nothing.
func refusedByItem(e *catalogv1alpha1.DownloadEntry) bool {
	switch e.Phase {
	case commonv1.DownloadPhaseImported, commonv1.DownloadPhaseRemoving, commonv1.DownloadPhaseFailed, commonv1.DownloadPhaseBlocklisted:
		return false
	}
	return e.Import != nil && e.Import.Phase == catalogv1alpha1.ImportPhaseHeld && e.Import.Class == commonv1.ImportClassItemState
}

// entry is a new Pending entry for vd (§6.6 step 2).
func (d *decider) entry(vd verdict) catalogv1alpha1.DownloadEntry {
	c := vd.c
	rel := c.Release.Decision.ReleaseInfo
	now := metav1.NewTime(d.now)
	e := catalogv1alpha1.DownloadEntry{
		ID:                 vd.id,
		UID:                newUID(),
		Purpose:            c.Purpose,
		Release:            DownloadRelease(rel, c.Release.Score),
		Source:             *c.Source.DeepCopy(),
		GrabbedBy:          c.GrabbedBy,
		GrabbedAt:          now,
		Manual:             c.Manual,
		QualityProfileRef:  clamp(d.v.ProfileRef, 253),
		RemoveOnImport:     true,
		RemoveDataOnDelete: true,
		Phase:              commonv1.DownloadPhasePending,
		Dispatch:           catalogv1alpha1.Dispatch{Seq: nextSeq(d.now), DispatchedAt: now},
	}
	if s := d.v.Seeds[rel.IndexerRef]; s != nil {
		e.SeedCriteria = s.DeepCopy()
	}
	if container(d.v.Kind) {
		e.Episodes, e.Issues = numbers(vd.items)
	}
	if e.GrabbedBy == "" {
		e.GrabbedBy = commonv1.GrabSourceSearch
	}
	return e
}

// partEntries are a set's grab, an entry per part: each the part's own
// release and source under the id partIDs gave it, all naming the set.
func (d *decider) partEntries(vd verdict) []catalogv1alpha1.DownloadEntry {
	out := make([]catalogv1alpha1.DownloadEntry, 0, len(vd.c.Parts))
	set := vd.c.Release.Decision.GUID
	for i, part := range vd.c.Parts {
		e := d.entry(vd)
		e.ID = vd.ids[i]
		e.Release = DownloadRelease(part.Release, vd.c.Release.Score)
		e.Source = *part.Source.DeepCopy()
		e.Set = &catalogv1alpha1.EntrySet{ID: set, Part: part.Part, Of: int32(len(vd.c.Parts))} //nolint:gosec // at most MaxReleaseParts
		out = append(out, e)
	}
	return out
}

// partGUIDTooLong reports a set part whose GUID an entry cannot keep.
func partGUIDTooLong(c Candidate) bool {
	for _, part := range c.Parts {
		if len(part.Release.GUID) > maxGUID {
			return true
		}
	}
	return false
}

// partIDs are a set's entries' ids, one per part (lifecycle.EntryID of the
// part's GUID), and whether no stored entry holds any of them.
func (d *decider) partIDs(c Candidate) ([]string, bool) {
	ids := make([]string, 0, len(c.Parts))
	free := true
	for _, part := range c.Parts {
		id := lifecycle.EntryID(d.v.Owner.Name, c.Purpose, part.Release.GUID)
		if d.stored(id) != nil {
			free = false
		}
		ids = append(ids, id)
	}
	return ids, free
}

// pendingGrab is vd held until at.
func (d *decider) pendingGrab(vd verdict, at time.Time) catalogv1alpha1.PendingGrab {
	c := vd.c
	rel := c.Release.Decision.ReleaseInfo
	dr := DownloadRelease(rel, c.Release.Score)
	pg := catalogv1alpha1.PendingGrab{
		ReleaseTitle: dr.Title,
		Protocol:     rel.Protocol,
		GrabAt:       metav1.NewTime(at.UTC().Truncate(time.Second)),
		Candidate: &catalogv1alpha1.GrabCandidate{
			Release: dr, Source: *c.Source.DeepCopy(), Score: c.Release.Score,
			GrabbedBy: c.GrabbedBy, Purpose: c.Purpose, Manual: c.Manual,
		},
	}
	if container(d.v.Kind) {
		pg.Episodes, pg.Issues = numbers(vd.items)
	}
	return pg
}

// nextSeq is records.NextSeq(0, 0, now): a new entry's first seq.
func nextSeq(now time.Time) int64 { return max(1, now.UnixMilli()) }
