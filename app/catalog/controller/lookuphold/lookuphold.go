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

// Package lookuphold holds an item's next metadata lookup back after one
// that failed, for as long as the lookup has been failing: the track
// listing every Album's pass asks the gateway for, and the album listing
// every Artist's. Every pass of such an item asked again 30 s after any
// failure until 2026-11-15, and on talos 1,082 Albums asked the gateway for
// about 70 MusicBrainz requests a second against the one it may make, so
// almost none were answered.
package lookuphold

import (
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mediactl/clustarr/pkg/events"
)

// Min and Max bound the wait a failed lookup holds an item to.
const (
	Min = 30 * time.Second
	Max = time.Hour
)

// size bounds how many items' holds are kept, least recently used out first.
// It covers the library: a hold evicted while its item still fails takes the
// growth of its wait with it, and the item asks again after Min (talos,
// 2026-12-03: 6,897 Albums failing at once through 4,096 holds re-asked
// MusicBrainz every 15-30 s). A hold is a few hundred bytes, kept only
// while its item fails.
const size = 16384

// Hold is a failed lookup an item waits out before it asks again.
type Hold struct {
	// Until is when the next lookup may run.
	Until time.Time
	// Err is the failure, reported again while the item waits, so its
	// condition holds still.
	Err error
	// since is when the lookup started failing.
	since time.Time
	// failures is how many lookups in a row have failed (next).
	failures int
}

// Holds keeps each item's hold under a key its caller chooses: a key that
// moves with the item's metadata (a refresh) is not held by the old one's
// failure. The zero value is ready to use.
type Holds[K comparable] struct {
	once sync.Once
	lru  *lru.Cache[K, Hold]
}

func (h *Holds[K]) cache() *lru.Cache[K, Hold] {
	h.once.Do(func() {
		c, err := lru.New[K, Hold](size)
		if err != nil { // lru.New fails only for a size below 1
			panic(err)
		}
		h.lru = c
	})
	return h.lru
}

// Held is k's hold while it lasts at now: no lookup may run before Until.
func (h *Holds[K]) Held(k K, now time.Time) (Hold, bool) {
	hold, ok := h.cache().Get(k)
	if !ok || !now.Before(hold.Until) {
		return Hold{}, false
	}
	return hold, true
}

// Failed holds k's next lookup back after one that failed at now with err,
// and returns the hold. The wait is how long the lookup has been failing,
// between Min and Max, so each wait about doubles the last, jittered to
// between half and all of it, so items that failed together do not ask
// again together. The lookup has been failing since its first failure this
// process saw under k; for that first failure, since: the caller passes its
// condition's (Since), so a restarted manager asks once for an item failing
// for days and then waits the longest, rather than every 30 s again. A
// condition is read only then: one that went false for another reason
// first (an Artist's metadata pending for hours) would otherwise date a
// second failure back past the first (review of 1ac67d89, 2026-11-16).
func (h *Holds[K]) Failed(k K, now, since time.Time, err error) Hold {
	failures := 0
	if prev, ok := h.cache().Peek(k); ok {
		since, failures = prev.since, prev.failures
	}
	if since.After(now) {
		since = now
	}
	failures = next(failures, err)
	d := min(max(now.Sub(since), Min), Max)
	hold := Hold{Until: now.Add(d/2 + rand.N(d/2+1)), Err: &counted{err: err, n: failures}, since: since, failures: failures}
	h.cache().Add(k, hold)
	return hold
}

// Clear ends k's hold: its lookup succeeded.
func (h *Holds[K]) Clear(k K) { h.cache().Remove(k) }

// Persistent is how many lookups in a row must have failed before an item
// that holds a synced listing reports the failure (rollup.KeptOverFailure):
// one failed refresh is a hiccup, the third in a row an item that fails
// (the architect, 2026-12-02). The count is this process's: a restarted
// manager counts again from one, which only keeps a listing longer.
const Persistent = 3

// counted is a failed lookup with how many in a row had failed when it did.
// It reads and unwraps as the failure it carries.
type counted struct {
	err error
	n   int
}

func (c *counted) Error() string { return c.err.Error() }
func (c *counted) Unwrap() error { return c.err }

// Consecutive is how many lookups in a row had failed when err, a failure a
// hold or a streak returned, was counted; zero for any other error.
func Consecutive(err error) int {
	var c *counted
	if errors.As(err, &c) {
		return c.n
	}
	return 0
}

// next is the count after one more lookup ended in err: a lookup nobody
// ran (no agent served it, or a busy one turned it away, a provider's
// throttle included) is not a failed lookup and leaves the count as it was.
func next(failures int, err error) int {
	if events.ClassifyRequestError(err).NotRun() {
		return failures
	}
	return failures + 1
}

// Streaks counts each item's failed lookups in a row, for a lookup that
// keeps no hold: Failed wraps the failure with the count (Consecutive), and
// Clear ends the run when a lookup succeeds. The zero value is ready to
// use; it keeps as many items as Holds does.
type Streaks[K comparable] struct {
	once sync.Once
	lru  *lru.Cache[K, int]
}

func (s *Streaks[K]) cache() *lru.Cache[K, int] {
	s.once.Do(func() {
		c, err := lru.New[K, int](size)
		if err != nil { // lru.New fails only for a size below 1
			panic(err)
		}
		s.lru = c
	})
	return s.lru
}

// Failed counts k's lookup that ended in err and returns err carrying the
// count; nil stays nil.
func (s *Streaks[K]) Failed(k K, err error) error {
	if err == nil {
		return nil
	}
	prev, _ := s.cache().Peek(k)
	n := next(prev, err)
	s.cache().Add(k, n)
	return &counted{err: err, n: n}
}

// Clear ends k's run: its lookup succeeded.
func (s *Streaks[K]) Clear(k K) { s.cache().Remove(k) }

// Since is when conds' condition of type condType went false over a failed
// lookup, or now: a false condition whose reason is one of notFailures (a
// verdict, not a failed lookup) is none.
func Since(conds []metav1.Condition, condType string, now time.Time, notFailures ...string) time.Time {
	cond := meta.FindStatusCondition(conds, condType)
	if cond == nil || cond.Status != metav1.ConditionFalse || !cond.LastTransitionTime.Time.Before(now) {
		return now
	}
	for _, r := range notFailures {
		if cond.Reason == r {
			return now
		}
	}
	return cond.LastTransitionTime.Time
}
