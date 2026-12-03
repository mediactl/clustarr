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

package rollup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"time"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// The entry forms of the Download rollups (ADR-0019 §6.11): the same rules
// over an owner's status.downloads[] as DownloadNonTerminal, ActiveDownload,
// DonorDownloading and DownloadOverlay have over Download objects, which stay
// until the grab worker and the search worker's queue stop reading
// Downloads (A4.4).

// EntryNonTerminal reports whether an entry can still deliver content to
// its owner: DownloadNonTerminal's rule over an entry. Imported, Failed,
// Blocklisted and Removing are terminal, and so is a held import (import
// phase held or expired): the entry keeps its files for a person's decision
// but nothing more comes of it on its own, so a transcoded movie reads
// Transcoded, not Downloading, while it waits. So is a finished import
// (import phase imported): a torrent entry stays Seeding after its import
// (app/grab/lifecycle's afterImport) until its seed goal, and its content is
// already the owner's, so the owner reads Downloaded or Transcoded, not
// Downloading, for the whole seeding period (found by the smoke test,
// 2026-10-07). Completed, and Seeding before the import, are not terminal:
// the content is one import away.
func EntryNonTerminal(e *catalogv1alpha1.DownloadEntry) bool {
	if e == nil {
		return false
	}
	if imp := e.Import; imp != nil && (imp.Phase == catalogv1alpha1.ImportPhaseHeld ||
		imp.Phase == catalogv1alpha1.ImportPhaseExpired || imp.Phase == catalogv1alpha1.ImportPhaseImported) {
		return false
	}
	switch e.Phase {
	case commonv1.DownloadPhaseImported, commonv1.DownloadPhaseFailed,
		commonv1.DownloadPhaseBlocklisted, commonv1.DownloadPhaseRemoving:
		return false
	}
	return true
}

// IsDonor reports an audio donor entry (anime dual-audio spec §6.1).
func IsDonor(e *catalogv1alpha1.DownloadEntry) bool {
	return e != nil && e.Purpose == commonv1.DownloadPurposeAudioDonor
}

// ActiveEntry picks the entry an item's activeDownloadRef names among the
// entries covers passes (nil passes all): the oldest non-terminal one by
// grabbedAt, the id breaking a tie; donors are skipped, since a donor moves
// neither the ref nor the phase. nil means none.
func ActiveEntry(entries []catalogv1alpha1.DownloadEntry, covers func(*catalogv1alpha1.DownloadEntry) bool) *catalogv1alpha1.DownloadEntry {
	var best *catalogv1alpha1.DownloadEntry
	for i := range entries {
		e := &entries[i]
		if !EntryNonTerminal(e) || IsDonor(e) || (covers != nil && !covers(e)) {
			continue
		}
		if best == nil || entryOlder(e, best) {
			best = e
		}
	}
	return best
}

// DonorEntryOpen reports an open audio donor entry among those covers
// passes: status.audio.graft's grabbed.
func DonorEntryOpen(entries []catalogv1alpha1.DownloadEntry, covers func(*catalogv1alpha1.DownloadEntry) bool) bool {
	for i := range entries {
		e := &entries[i]
		if IsDonor(e) && EntryNonTerminal(e) && (covers == nil || covers(e)) {
			return true
		}
	}
	return false
}

// EntryOverlay is DownloadOverlay's table over an entry's phase: every
// non-terminal entry overlays Downloading and is active; every terminal one
// has no opinion.
func EntryOverlay(e *catalogv1alpha1.DownloadEntry) (Overlay, bool) {
	if !EntryNonTerminal(e) {
		return OverlayNone, false
	}
	return OverlayDownloading, true
}

// EntryPhase is the downloadPhase an owner shows: the active entry's phase,
// "" when none.
func EntryPhase(entries []catalogv1alpha1.DownloadEntry) commonv1.DownloadPhase {
	if e := ActiveEntry(entries, nil); e != nil {
		return e.Phase
	}
	return ""
}

func entryOlder(a, b *catalogv1alpha1.DownloadEntry) bool {
	at, bt := a.GrabbedAt.Time, b.GrabbedAt.Time
	if !at.Equal(bt) {
		return at.Before(bt)
	}
	return a.ID < b.ID
}

// CoversEpisode reports whether a Series entry covers the episode
// (season, number) in the Series' stored order. Every Series entry records
// the numbers it covers -- a single-episode grab one, a pack each of its
// episodes, an adopted Download its target's (A8.1) -- so the Episode's
// name is not needed to decide; it is taken for the callers' symmetry with
// CoversIssue and for logs.
func CoversEpisode(e *catalogv1alpha1.DownloadEntry, _ string, season, number int32) bool {
	if e == nil {
		return false
	}
	for _, n := range e.Episodes {
		if n.Season == season && n.Number == number {
			return true
		}
	}
	return false
}

// CoversIssue reports whether a Comic entry covers the issue number.
func CoversIssue(e *catalogv1alpha1.DownloadEntry, _, number string) bool {
	return e != nil && number != "" && slices.Contains(e.Issues, number)
}

// DownloadsSignature hashes what an Episode's or Issue's view reads of its
// container (S24, ADR-0019 §6.11): each entry's id, phase and covered
// numbers, and each pending grab's covered numbers. A status change that
// leaves it equal wakes no covered key.
func DownloadsSignature(entries []catalogv1alpha1.DownloadEntry, pending []catalogv1alpha1.PendingGrab) uint64 {
	h := fnv.New64a()
	w := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	for i := range entries {
		e := &entries[i]
		w("e")
		w(e.ID)
		w(string(e.Phase))
		w(string(e.Purpose))
		if e.Import != nil {
			w(string(e.Import.Phase))
		}
		for _, n := range e.Episodes {
			w(strconv.Itoa(int(n.Season)) + "x" + strconv.Itoa(int(n.Number)))
		}
		for _, n := range e.Issues {
			w(n)
		}
	}
	for i := range pending {
		p := &pending[i]
		w("p")
		w(p.GrabAt.UTC().String())
		for _, n := range p.Episodes {
			w(strconv.Itoa(int(n.Season)) + "x" + strconv.Itoa(int(n.Number)))
		}
		for _, n := range p.Issues {
			w(n)
		}
	}
	return h.Sum64()
}

// CoveredEpisodes is every (season, number) the entries and pending grabs
// name, each once.
func CoveredEpisodes(entries []catalogv1alpha1.DownloadEntry, pending []catalogv1alpha1.PendingGrab) []catalogv1alpha1.EpisodeNumber {
	var out []catalogv1alpha1.EpisodeNumber
	add := func(ns []catalogv1alpha1.EpisodeNumber) {
		for _, n := range ns {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	for i := range entries {
		add(entries[i].Episodes)
	}
	for i := range pending {
		add(pending[i].Episodes)
	}
	return out
}

// MovedCoverage is the episode numbers and issue numbers covered by an
// entry or a pending grab that was added, removed or changed between two
// readings of a container, by what DownloadsSignature reads of each (S24).
// An Episode's or Issue's view reads only the entries and the pending grab
// that cover it (the downloads and grab stages' views, the Episode's own
// downloadView), so a key none of whose covering entries moved has nothing
// to render again. Until 2026-11-28 any change woke every key any entry
// covered: a Series with a pack over hundreds of episodes woke them all
// each time another of its entries changed phase -- 13,849 of the 14,998
// passes of a settled half hour on talos. An entry is known by its id; a
// pending grab, which has none, by what it says.
func MovedCoverage(oldEntries, newEntries []catalogv1alpha1.DownloadEntry, oldPending, newPending []catalogv1alpha1.PendingGrab) (episodes []catalogv1alpha1.EpisodeNumber, issues []string) {
	return MovedCoverageOf(CoverageOf(oldEntries, oldPending), CoverageOf(newEntries, newPending))
}

// Coverage is a container's entries and pending grabs reduced to what S24
// compares: each entry's id, the digest of its signature and the numbers it
// covers, and the same of each pending grab. A change feed holds no old
// object, so a feed's source keeps this, encoded, as the value S24 compares
// the next change against (CoverageOf, MovedCoverageOf).
type Coverage struct {
	Entries []CoveredBy `json:"entries,omitempty"`
	Pending []CoveredBy `json:"pending,omitempty"`
}

// CoveredBy is one entry, or one pending grab, as S24 reads it.
type CoveredBy struct {
	// ID is an entry's id; empty for a pending grab, which has none.
	ID string `json:"id,omitempty"`
	// Sum is the digest of the entry's signature, or of the pending grab whole.
	Sum      string                          `json:"sum"`
	Episodes []catalogv1alpha1.EpisodeNumber `json:"episodes,omitempty"`
	Issues   []string                        `json:"issues,omitempty"`
}

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

// CoverageOf reduces entries and pending grabs to their Coverage.
func CoverageOf(entries []catalogv1alpha1.DownloadEntry, pending []catalogv1alpha1.PendingGrab) Coverage {
	var c Coverage
	for i := range entries {
		e := &entries[i]
		c.Entries = append(c.Entries, CoveredBy{ID: e.ID, Sum: digest(entrySignature(e)), Episodes: e.Episodes, Issues: e.Issues})
	}
	for i := range pending {
		p := &pending[i]
		c.Pending = append(c.Pending, CoveredBy{Sum: digest(pendingSignature(p)), Episodes: p.Episodes, Issues: p.Issues})
	}
	return c
}

// Encode is c as a string a change feed keeps; nothing covered is "".
func (c Coverage) Encode() string {
	if len(c.Entries) == 0 && len(c.Pending) == 0 {
		return ""
	}
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return string(b)
}

// DecodeCoverage is Encode's Coverage; what does not decode is nothing
// covered, so a change from it wakes everything the new reading covers.
func DecodeCoverage(s string) Coverage {
	var c Coverage
	if s != "" {
		_ = json.Unmarshal([]byte(s), &c)
	}
	return c
}

// MovedCoverageOf is MovedCoverage over two Coverages.
func MovedCoverageOf(oldC, newC Coverage) (episodes []catalogv1alpha1.EpisodeNumber, issues []string) {
	add := func(eps []catalogv1alpha1.EpisodeNumber, iss []string) {
		for _, n := range eps {
			if !slices.Contains(episodes, n) {
				episodes = append(episodes, n)
			}
		}
		for _, n := range iss {
			if !slices.Contains(issues, n) {
				issues = append(issues, n)
			}
		}
	}
	was := make(map[string]*CoveredBy, len(oldC.Entries))
	for i := range oldC.Entries {
		was[oldC.Entries[i].ID] = &oldC.Entries[i]
	}
	seen := make(map[string]struct{}, len(newC.Entries))
	for i := range newC.Entries {
		e := &newC.Entries[i]
		seen[e.ID] = struct{}{}
		o, had := was[e.ID]
		switch {
		case !had:
			add(e.Episodes, e.Issues)
		case o.Sum != e.Sum:
			add(o.Episodes, o.Issues)
			add(e.Episodes, e.Issues)
		}
	}
	for i := range oldC.Entries {
		if _, kept := seen[oldC.Entries[i].ID]; !kept {
			add(oldC.Entries[i].Episodes, oldC.Entries[i].Issues)
		}
	}
	// Pending grabs: those said on one side and not, or not as often, on
	// the other.
	count := map[string]int{}
	for i := range oldC.Pending {
		count[oldC.Pending[i].Sum]++
	}
	for i := range newC.Pending {
		count[newC.Pending[i].Sum]--
	}
	for _, side := range [][]CoveredBy{oldC.Pending, newC.Pending} {
		for i := range side {
			if count[side[i].Sum] != 0 {
				add(side[i].Episodes, side[i].Issues)
			}
		}
	}
	return episodes, issues
}

// SeasonSearchKept is a season search reduced to what SeasonsChanged reads
// -- the request's uid and each season's phase and reason -- as a string a
// change feed keeps; no search is "".
func SeasonSearchKept(s *catalogv1alpha1.SeasonSearchState) string {
	if s == nil {
		return ""
	}
	r := catalogv1alpha1.SeasonSearchState{Request: catalogv1alpha1.SeasonSearchRequest{UID: s.Request.UID}}
	for _, se := range s.Seasons {
		r.Seasons = append(r.Seasons, catalogv1alpha1.SeasonSearchSeason{Number: se.Number, Phase: se.Phase, Reason: se.Reason})
	}
	b, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return string(b)
}

// SeasonsChangedKept is SeasonsChanged between two SeasonSearchKept values.
func SeasonsChangedKept(oldKept, newKept string) []int32 {
	read := func(s string) *catalogv1alpha1.SeasonSearchState {
		if s == "" {
			return nil
		}
		var r catalogv1alpha1.SeasonSearchState
		if json.Unmarshal([]byte(s), &r) != nil {
			return nil
		}
		return &r
	}
	return SeasonsChanged(read(oldKept), read(newKept))
}

// entrySignature is one entry as a child's view reads it: what
// DownloadsSignature read (phase, purpose, import phase, the numbers
// covered) and when it was grabbed, which decides which of two covering
// entries is the active one (ActiveEntry). The views' own tests hold this
// to the fields they read (TestS24ComparesEveryFieldAnEpisodesViewReads):
// a field a view comes to read is added here, or its change wakes no one.
func entrySignature(e *catalogv1alpha1.DownloadEntry) string {
	var b strings.Builder
	b.WriteString(string(e.Phase))
	b.WriteByte(0)
	b.WriteString(e.GrabbedAt.UTC().Format(time.RFC3339Nano))
	b.WriteByte(0)
	b.WriteString(string(e.Purpose))
	b.WriteByte(0)
	if e.Import != nil {
		b.WriteString(string(e.Import.Phase))
	}
	b.WriteByte(0)
	for _, n := range e.Episodes {
		b.WriteString(strconv.Itoa(int(n.Season)) + "x" + strconv.Itoa(int(n.Number)))
		b.WriteByte(0)
	}
	b.WriteByte(1)
	for _, n := range e.Issues {
		b.WriteString(n)
		b.WriteByte(0)
	}
	return b.String()
}

// pendingSignature is one pending grab whole: an Episode's view copies
// the grab covering it into its own status (all of it but the numbers), so
// any field of one moving is a change its episodes show. DownloadsSignature
// read only its time and numbers, and a grab whose candidate was replaced
// at the same time woke no one (found by the field test, 2026-11-28).
func pendingSignature(p *catalogv1alpha1.PendingGrab) string {
	b, err := json.Marshal(p)
	if err != nil {
		return p.GrabAt.UTC().String()
	}
	return string(b)
}

// CoveredIssues is every issue number the entries and pending grabs name,
// each once.
func CoveredIssues(entries []catalogv1alpha1.DownloadEntry, pending []catalogv1alpha1.PendingGrab) []string {
	var out []string
	add := func(ns []string) {
		for _, n := range ns {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	for i := range entries {
		add(entries[i].Issues)
	}
	for i := range pending {
		add(pending[i].Issues)
	}
	return out
}

// SeasonSearchSignature hashes a Series' season search as season -> phase
// (and reason, so an answer that counts for no episode differs): S24's
// second signature (Wave S, series search design §7). A change wakes the
// changed seasons' Episodes, which fold the answer or stop waiting for it.
func SeasonSearchSignature(s *catalogv1alpha1.SeasonSearchState) uint64 {
	h := fnv.New64a()
	if s == nil {
		return h.Sum64()
	}
	_, _ = h.Write([]byte(s.Request.UID))
	_, _ = h.Write([]byte{0})
	for _, se := range s.Seasons {
		_, _ = h.Write([]byte(strconv.Itoa(int(se.Number)) + ":" + string(se.Phase) + ":" + string(se.Reason)))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

// SeasonsChanged are the seasons whose phase or reason differs between o
// and n (a season present in only one of them counts), ascending.
func SeasonsChanged(o, n *catalogv1alpha1.SeasonSearchState) []int32 {
	type ps struct {
		phase  catalogv1alpha1.SeasonSearchPhase
		reason catalogv1alpha1.SeasonSearchReason
	}
	read := func(s *catalogv1alpha1.SeasonSearchState) map[int32]ps {
		out := map[int32]ps{}
		if s == nil {
			return out
		}
		for _, se := range s.Seasons {
			out[se.Number] = ps{se.Phase, se.Reason}
		}
		return out
	}
	om, nm := read(o), read(n)
	replaced := o != nil && n != nil && o.Request.UID != n.Request.UID
	var out []int32
	for num, v := range nm {
		if w, ok := om[num]; !ok || w != v || replaced {
			out = append(out, num)
		}
	}
	for num := range om {
		if _, ok := nm[num]; !ok {
			out = append(out, num)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
