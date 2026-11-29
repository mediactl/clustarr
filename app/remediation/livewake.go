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
	"strings"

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
// block each owns. A record bucket, the transfers and the engines may not:
// their wakes can follow from the start-up pass's own writes (an agent
// answering a task that pass published). The rule stands on the in-flight
// proof that a waiting file is woken after a restart with no pass of its
// own (TestAPlannedFileIsWokenAfterARestartWithNoPassOfItsOwn).

// liveExcusers are the sources whose wake may excuse a start-up pass's
// write, each with the status blocks it owns.
var liveExcusers = map[string][]string{
	"S22/admission": {"transcode"},
	"ledger":        {"searchDispatch", "seasonSearch", "volumeSearch", "metadataDispatch"},
}

// heldMiss is a miss a live wake may yet excuse.
type heldMiss struct {
	by       string
	source   string
	triggers []string
	fields   []string
}

// excusedBy is the source that could excuse a write confined to fields,
// "" when none can: every moved field must be a block that source owns.
func excusedBy(fields []string) string {
	if len(fields) == 0 {
		return ""
	}
	for source, blocks := range liveExcusers {
		all := true
		for _, f := range fields {
			name := f
			if i := strings.IndexAny(name, "{["); i >= 0 {
				name = name[:i]
			}
			owned := false
			for _, b := range blocks {
				owned = owned || name == b
			}
			all = all && owned
		}
		if all {
			return source
		}
	}
	return ""
}

// liveWake notes that source woke k during the start: a miss held for that
// source is excused, and a later one will be.
func (w *wakeTable) liveWake(k Key, source string) {
	if _, ok := liveExcusers[source]; !ok {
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
	if sh.woke == nil {
		sh.woke = map[Key]map[string]bool{}
	}
	if sh.woke[k] == nil {
		sh.woke[k] = map[string]bool{}
	}
	sh.woke[k][source] = true
	if h, ok := sh.held[k]; ok && h.source == source {
		delete(sh.held, k)
		sh.countLiveLocked(k, source)
	}
}

// holdMiss holds a miss that source may excuse, or excuses it at once if
// source has already woken k in this start. It reports whether the miss is
// held or excused (not to be counted now).
func (sh *shadowStart) holdMiss(k Key, info *passInfo, triggers []string) bool {
	source := excusedBy(info.fields)
	if source == "" {
		return false
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.woke[k][source] {
		sh.countLiveLocked(k, source)
		return true
	}
	if sh.held == nil {
		sh.held = map[Key]heldMiss{}
	}
	if _, ok := sh.held[k]; !ok {
		sh.held[k] = heldMiss{by: info.by, source: source, triggers: triggers, fields: info.fields}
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
				"fields", strings.Join(h.fields, " "), "unexcused", h.source)
		}
	}
	sh.held = nil
}
