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

package searchplan

import (
	"math"
	"sync"
	"time"
)

// DonorPeriod is the time over which a namespace's donor budget refills
// whole: DonorSearchesPerSweep a DonorPeriod, one token every 36 minutes
// (the period of the twelve-hourly sweep that refilled it until the
// ADR-0025 batch's C6).
const DonorPeriod = 12 * time.Hour

// DonorBudget is leader-local: a token bucket per namespace of first-time
// live donor searches (§7.3, P4), holding at most DonorSearchesPerSweep and
// refilled continuously at DonorSearchesPerSweep a DonorPeriod (the ADR-0025
// batch, C6, D-6). A donor -- an old DVD rip -- seldom comes by RSS, so an
// item's first donor search is live; a pool of them must never hit an
// indexer at once (CLAUDE.md, 2026-10-06). A namespace's first read starts
// it empty, as a new leader always has. The bucket is computed when read:
// no sweep refills it.
type DonorBudget struct {
	mu sync.Mutex
	ns map[string]*donorBucket
}

type donorBucket struct {
	tokens float64
	at     time.Time
}

// donorRate is tokens a second.
var donorRate = float64(DonorSearchesPerSweep) / DonorPeriod.Seconds()

// NewDonorBudget is an empty budget.
func NewDonorBudget() *DonorBudget { return &DonorBudget{ns: map[string]*donorBucket{}} }

// fill is namespace's bucket refilled to now; the caller holds mu.
func (b *DonorBudget) fill(namespace string, now time.Time) *donorBucket {
	if b.ns == nil {
		b.ns = map[string]*donorBucket{}
	}
	bk := b.ns[namespace]
	if bk == nil {
		bk = &donorBucket{at: now}
		b.ns[namespace] = bk
		return bk
	}
	if now.After(bk.at) {
		bk.tokens = min(float64(DonorSearchesPerSweep), bk.tokens+now.Sub(bk.at).Seconds()*donorRate)
		bk.at = now
	}
	return bk
}

// Room reports namespace's budget has a search at now.
func (b *DonorBudget) Room(namespace string, now time.Time) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fill(namespace, now).tokens >= 1
}

// Take spends one of namespace's searches at now, false when none is left.
func (b *DonorBudget) Take(namespace string, now time.Time) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	bk := b.fill(namespace, now)
	if bk.tokens < 1 {
		return false
	}
	bk.tokens--
	return true
}

// NextAt is when namespace's budget next has a search: now when it has
// one, else when the next token comes; zero for no budget.
func (b *DonorBudget) NextAt(namespace string, now time.Time) time.Time {
	if b == nil {
		return time.Time{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	bk := b.fill(namespace, now)
	if bk.tokens >= 1 {
		return now
	}
	// The seconds to the next token, rounded up (less a float's slack).
	return now.Add(time.Duration(math.Ceil((1-bk.tokens)/donorRate-1e-6)) * time.Second)
}
