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

// Package daily places a key's recurring daily work at a time of day of
// its own (the ADR-0025 batch, C5; the architect's condition on A1-18):
// next_due = last + 24h keeps whatever clustering a start gave it, so a
// start that does every key's work at once makes the same wave every day
// (MusicBrainz's limiter, about a request a second, turns it into an
// hour-long queue). Each key's work recurs at its phase, hash(key) mod 24h:
// a clustered start spreads out within a day and stays spread.
package daily

import (
	"hash/fnv"
	"time"
)

// Period is the work's period.
const Period = 24 * time.Hour

// Phase is key's time of day, to the second.
func Phase(key string) time.Duration {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return time.Duration(h.Sum64()%uint64(Period/time.Second)) * time.Second
}

// After is when key's work done at last is next due: the first instant at
// key's phase at least half a period after last. A key whose work was done
// off its phase (a start) comes due between half a period and a period and
// a half later, at its phase; one done at its phase, a period later.
func After(key string, last time.Time) time.Time {
	earliest := last.UTC().Add(Period / 2)
	t := earliest.Truncate(Period).Add(Phase(key))
	if t.Before(earliest) {
		t = t.Add(Period)
	}
	return t
}
