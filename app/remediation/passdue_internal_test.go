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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestEveryReturnPathRecordsItsDue (the ADR-0025 batch, C1, A1-6): after
// C2 a due beyond the loader's window is not queued in memory, so a pass
// that ends owing nothing must flush its due -- or NULL for none -- or the
// key is never woken by time again; an error or a retry is owed (its old
// due stands and the owed row wakes it); a gone key is forgotten. A pass in
// the pacer's lanes is audited, and every pass records its parents.
func TestEveryReturnPathRecordsItsDue(t *testing.T) {
	series := Key{Kind: KindSeries, Namespace: "media", Name: "dune"}
	for _, tc := range []struct {
		name     string
		triggers []string
		res      reconcileResult
		err      error
		gone     bool
		parents  []Key
		want     string
	}{
		{name: "a timed due", triggers: []string{"S1/items"}, res: reconcileResult{after: 10 * time.Minute, timed: true}, want: "passed x uid=uid-x due=16:10:00"},
		{name: "a due beyond the loader's window", triggers: []string{"S1/items"}, res: reconcileResult{after: 30 * time.Hour, timed: true}, want: "passed x uid=uid-x due=22:00:00"},
		{name: "no due", triggers: []string{"S1/items"}, want: "passed x uid=uid-x due=none"},
		{name: "an error", triggers: []string{"S1/items"}, err: errors.New("boom"), want: "owe error x"},
		{name: "a retry", triggers: []string{"S1/items"}, res: reconcileResult{after: time.Second}, want: "owe retry x"},
		{name: "a gone key", triggers: []string{"S1/items"}, gone: true, want: "forget Episode/x"},
		{name: "the pacer's pass is audited", triggers: []string{TriggerPacer}, res: reconcileResult{after: time.Hour, timed: true}, want: "passed x uid=uid-x due=17:00:00 audited"},
		{name: "an on-demand audit is audited", triggers: []string{TriggerAudit}, want: "passed x uid=uid-x due=none audited"},
		{name: "its parents", triggers: []string{"S1/items"}, parents: []Key{series}, want: "passed x uid=uid-x due=none parents=Series/dune"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _, p, _ := floorHarness(t)
			k := Key{Kind: KindEpisode, Namespace: "media", Name: "x"}
			began := p.Begin(k)
			w.take(k)
			w.done()
			now := time.Date(2026, 11, 28, 16, 0, 0, 0, time.UTC)
			w.ended(withTriggers(context.Background(), tc.triggers), k, began, &passInfo{uid: "uid-x", gone: tc.gone, parents: tc.parents}, tc.res, tc.err, now)
			assert.Contains(t, p.take(), tc.want)
		})
	}
}
