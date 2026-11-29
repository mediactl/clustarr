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

package remediation

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// A write the start-up pass made first, which a leader-local ledger's own
// wake would have made anyway (the resumable-reconcile design §9, "woken
// live"; the architect's R1, 2026-11-29). The admission ledger and the
// dispatch ledger are rebuilt from indexed status at every start, a
// resumable one too, and reword a waiting key's block from what they find:
// set 14's start on talos rewrote the transcode block of 35 waiting files
// while the Intel pool was drained for its new image, ahead of the
// admission ledger's wake for each of them. Such a miss is held until the
// start settles; if the ledger's own source wakes the key before then, the
// write was that source's to make and is counted apart
// (clustarr_start_shadow_live_total), else it is a miss.
//
// Narrowly: only these sources excuse, and only a write confined to the
// block each owns. A record bucket's wake excuses only under R1b below: its
// wakes can follow from the start-up pass's own writes (an agent answering
// a task that pass published), so only an answer to a request its record
// stamps before the lease may. The transfers and the engines may not. The
// rule stands on the in-flight proof that a waiting file is woken after a
// restart with no pass of its own
// (TestAPlannedFileIsWokenAfterARestartWithNoPassOfItsOwn).

// liveExcusers are the sources whose wake may excuse a start-up pass's
// write: each with the status blocks it owns, and for each block the
// position a wait of that ledger's is in. Only a rewording inside such a
// wait is excused (the architect's tightening of R1, 2026-11-29): the
// block's phase or state did not move and was that waiting one, and what
// moved is a reason. A file the start-up pass newly planned is observed by
// the ledger through that very pass and woken by it; excused, that new plan
// -- which a start that passed only what changed would never have made --
// would hide behind its own consequence.
var liveExcusers = map[string]map[string]string{
	"S22/admission": {"transcode": "phase:Planned"},
	"ledger": {
		"searchDispatch": "delivery.state:waiting", "seasonSearch": "delivery.state:waiting",
		"volumeSearch": "delivery.state:waiting", "metadataDispatch": "delivery.state:waiting",
	},
}

// A worker's answer to a request made before the start (R1b, the
// architect's ruling on set 15's start, 2026-11-29): set 15's start-up pass
// took in markers analyses of files probed before the roll, answered while
// it ran, ahead of the segments bucket's own wake. Such an answer is no
// consequence of the start-up pass, and its bucket's live wake excuses the
// write, when all three hold: the request predates the lease, by the
// record's own stamp (a bucket whose records carry none excuses nothing);
// the entry was delivered live, above the floor the reckoning opened from
// (a catch-up's entry is the reckoning's own, under its trigger); and every
// moved field is in the block that bucket feeds.

// A file planned on admission's own window grant (R1c, the architect's
// ruling on set 15's start, 2026-11-29): transcodes finished in the start,
// admission granted the window places they freed to the best files of its
// backlog, and the start-up pass wrote the plans ahead of the grants' own
// wakes. A resumable start rebuilds admission from the indexed phases and its
// scan of the backlog -- status and profiles, not passes -- so the same
// completions free the same places, the same grants follow and the same
// plans are written. Excused: a write whose only moved field is the
// transcode block, moved from none into Planned and no further, when
// admission granted that file a window place after the lease. Planned to
// Running, and every other move, stays a miss.
const sourceWindowGrant = "S22/admission/window"

// bucketFeeds are the record buckets whose live wake may excuse a write,
// each with the status fields its answers feed (itemstatus.MovedFields'
// names: a block, or a condition as conditions[Type]).
var bucketFeeds = map[string]map[string]bool{
	"S16/clustarr-probes": {
		"probeHash": true, "probedAt": true, "probeVersion": true, "formerProbeHashes": true, "mediaInfo": true,
		"conditions[Probed]": true,
	},
	"S17/clustarr-transcodes": {"transcode": true},
	"S18/clustarr-grafts":     {"graft": true, "graftTag": true, "graftedAt": true},
	"S19/clustarr-subtitles":  {"subtitles": true, "sidecars": true},
	"S20/clustarr-markers":    {"markers": true},
	"S21/clustarr-segments":   {"markers": true},
}

// readyRollup is the one field that may move beside a bucket's fed fields
// (the architect, on set 16b's start): Ready is computed from the rest of
// the status, and any other cause of its moving would itself be a moved
// field outside the feeds. A first probe answer moves Probed and Ready.
const readyRollup = "conditions[Ready]"

// heldMiss is a miss a live wake may yet excuse: any of sources.
type heldMiss struct {
	by       string
	sources  []string
	triggers []string
	fields   []string
}

// excusers are the sources that could excuse a write confined to fields,
// none when none can. For a ledger, every moved field must be a block that
// ledger owns, reworded inside its wait: its enumerated changes
// (itemstatus.MovedFields) hold the waiting position as unchanged context,
// and every change is a reason, never a phase or a state. A block whose
// change names no value (only a number or a text moved) is not excused by
// a ledger: nothing says what moved. For a record bucket, every moved field
// must be one the bucket feeds; its wake itself must still carry a stamp
// from before the lease (liveWake).
func excusers(fields []string) []string {
	if len(fields) == 0 {
		return nil
	}
	var out []string
	for source, blocks := range liveExcusers {
		all := true
		for _, f := range fields {
			all = all && rewordedInWait(f, blocks)
		}
		if all {
			out = append(out, source)
		}
	}
	if len(fields) == 1 && newlyPlanned(fields[0]) {
		out = append(out, sourceWindowGrant)
	}
	for source, feeds := range bucketFeeds {
		fed, all := false, true
		for _, f := range fields {
			name, _, _ := strings.Cut(f, "{")
			switch {
			case feeds[name]:
				fed = true
			case name == readyRollup:
				// Ready is computed from the rest of the status: beside
				// only fed fields, only they can have moved it.
			default:
				all = false
			}
		}
		if all && fed {
			out = append(out, source)
		}
	}
	slices.Sort(out)
	return out
}

// rewordedInWait reports a moved field, as MovedFields names it, that is a
// block of blocks reworded inside the wait blocks names for it.
func rewordedInWait(field string, blocks map[string]string) bool {
	name, values, ok := strings.Cut(field, "{")
	if !ok {
		return false
	}
	wait, owned := blocks[name]
	if !owned {
		return false
	}
	values = strings.TrimSuffix(values, "}")
	inWait, reworded := false, false
	for _, v := range strings.Split(values, ",") {
		key, change, _ := strings.Cut(v, ":")
		switch {
		case v == wait:
			inWait = true
		case !strings.Contains(change, ">"):
			// Other context: a phase or state that did not move.
		case lifecycle(key):
			return false // a phase or a state moved: no wait reworded
		default:
			reworded = true
		}
	}
	return inWait && reworded
}

// newlyPlanned reports a moved transcode block whose only lifecycle move is
// its phase, from none into Planned (transcode{phase:->Planned,...}).
func newlyPlanned(field string) bool {
	name, values, ok := strings.Cut(field, "{")
	if !ok || name != "transcode" {
		return false
	}
	planned := false
	for _, v := range strings.Split(strings.TrimSuffix(values, "}"), ",") {
		key, change, _ := strings.Cut(v, ":")
		switch {
		case !strings.Contains(change, ">"):
			// Context: something that did not move.
		case key == "phase" && change == "->Planned":
			planned = true
		case lifecycle(key):
			return false
		}
	}
	return planned
}

// lifecycle reports a key naming a phase or a state.
func lifecycle(key string) bool {
	k := strings.ToLower(key)
	if i := strings.LastIndex(k, "."); i >= 0 {
		k = k[i+1:]
	}
	return strings.HasSuffix(k, "phase") || strings.HasSuffix(k, "state")
}

// liveWake notes that source woke k during the start: a miss held for that
// source is excused, and a later one will be. A record bucket's wake counts
// only when it was delivered live (at carries its entry's revision, not the
// catch-up's trigger) with a stamp from before the lease.
func (w *wakeTable) liveWake(k Key, source string, at wakeAt) {
	_, ledger := liveExcusers[source]
	_, bucket := bucketFeeds[source]
	if !ledger && !bucket {
		return
	}
	if ledger && at.windowGrant {
		w.windowGranted(k)
	}
	if bucket && (!at.hasSeq || at.requested.IsZero()) {
		return
	}
	sh := w.shadowOf()
	if sh == nil {
		return
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.closed {
		return
	}
	if bucket && (sh.leased.IsZero() || !at.requested.Before(sh.leased)) {
		return // asked for in this start, perhaps by the start-up pass itself
	}
	if sh.woke == nil {
		sh.woke = map[Key]map[string]bool{}
	}
	if sh.woke[k] == nil {
		sh.woke[k] = map[string]bool{}
	}
	sh.woke[k][source] = true
	if h, ok := sh.held[k]; ok && slices.Contains(h.sources, source) {
		delete(sh.held, k)
		sh.countLiveLocked(k, source)
	}
}

// windowGranted notes admission's window grant of k, made once this manager
// held the lease (R1c): before it, no admission of this process granted.
func (w *wakeTable) windowGranted(k Key) {
	sh := w.shadowOf()
	if sh == nil {
		return
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.closed || sh.leased.IsZero() || time.Now().Before(sh.leased) {
		return
	}
	if sh.woke == nil {
		sh.woke = map[Key]map[string]bool{}
	}
	if sh.woke[k] == nil {
		sh.woke[k] = map[string]bool{}
	}
	sh.woke[k][sourceWindowGrant] = true
	if h, ok := sh.held[k]; ok && slices.Contains(h.sources, sourceWindowGrant) {
		delete(sh.held, k)
		sh.countLiveLocked(k, sourceWindowGrant)
	}
}

// holdMiss holds a miss that one of the sources able to excuse it may yet
// excuse, or excuses it at once if one has already woken k in this start.
// It reports whether the miss is held or excused (not to be counted now).
func (sh *shadowStart) holdMiss(k Key, info *passInfo, triggers []string) bool {
	sources := excusers(info.fields)
	if len(sources) == 0 {
		return false
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	for _, source := range sources {
		if sh.woke[k][source] {
			sh.countLiveLocked(k, source)
			return true
		}
	}
	if sh.held == nil {
		sh.held = map[Key]heldMiss{}
	}
	if _, ok := sh.held[k]; !ok {
		sh.held[k] = heldMiss{by: info.by, sources: sources, triggers: triggers, fields: info.fields}
	}
	return true
}

// countLiveLocked counts a write a live wake excused. sh.mu is held.
func (sh *shadowStart) countLiveLocked(k Key, source string) {
	if sh.live == nil {
		sh.live = map[string]int{}
	}
	sh.live[string(k.Kind)+"/"+source]++
	metrics.StartShadowLiveTotal.WithLabelValues(string(k.Kind), source).Inc()
}

// releaseHeld counts the misses no live wake excused by the start's settle.
// sh.mu is held.
func (sh *shadowStart) releaseHeldLocked(ctx context.Context) {
	if sh.missed == nil {
		sh.missed = map[string]int{}
	}
	for k, h := range sh.held {
		metrics.StartShadowMissedTotal.WithLabelValues(string(k.Kind), h.by).Inc()
		sh.missed[string(k.Kind)+"/"+h.by]++
		if sh.missed[string(k.Kind)+"/"+h.by] <= shadowMissLog {
			logging.FromContext(ctx).Info("remediation: the start-up pass wrote for a key a resumable start would not have woken",
				"kind", string(k.Kind), "namespace", k.Namespace, "name", k.Name, "wrote", h.by, "triggers", h.triggers,
				"fields", strings.Join(h.fields, " "), "unexcused", strings.Join(h.sources, ","))
		}
	}
	sh.held = nil
}
