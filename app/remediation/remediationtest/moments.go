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

package remediationtest

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The time test's moments (the resumable-reconcile design §5): a key at
// rest, read again at a later moment with nothing else changed, plans what
// it planned before until the due time it named. The item path's test
// (app/remediation/itemtest/timetest) and the file path's
// (app/remediation/transcode) read it at the same moments.

// Far is how far past its last word a key with no due time is read: past
// every backoff, window and ttl a rule uses.
const Far = 400 * 24 * time.Hour

var stampRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z`)

// Stamps is every moment written in objs, as the apiserver (or the library
// store) holds them now, read through c.
func Stamps(ctx context.Context, c client.Reader, objs ...client.Object) ([]time.Time, error) {
	var out []time.Time
	for _, o := range objs {
		fresh := o.DeepCopyObject().(client.Object)
		if err := c.Get(ctx, client.ObjectKeyFromObject(o), fresh); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(fresh)
		if err != nil {
			return nil, err
		}
		for _, s := range stampRE.FindAllString(string(raw), -1) {
			if at, err := time.Parse(time.RFC3339Nano, s); err == nil {
				out = append(out, at)
			}
		}
	}
	return out, nil
}

// Moments are the moments after from and before until at which a key is
// read again, ascending: spread from a second on, each half as far again
// as the last, and at every edge a rule could have -- each moment written
// in the key's objects, shifted by each window its rules use, a second
// before, on, and a second after. Bugs live at the edges, and a spread
// alone steps over them.
func Moments(from, until time.Time, written []time.Time, windows []time.Duration) []time.Time {
	var out []time.Time
	add := func(at time.Time) {
		if at.After(from) && at.Before(until) {
			out = append(out, at)
		}
	}
	for d := time.Second; from.Add(d).Before(until); d += d/2 + time.Second {
		add(from.Add(d))
	}
	shifts := append([]time.Duration{0}, windows...)
	for _, w := range written {
		for _, s := range shifts {
			for _, edge := range []time.Duration{-time.Second, 0, time.Second} {
				add(w.Add(s + edge))
				add(w.Add(-s + edge))
			}
		}
	}
	add(until.Add(-time.Second))
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	uniq := out[:0]
	for i, at := range out {
		if i == 0 || !at.Equal(out[i-1]) {
			uniq = append(uniq, at)
		}
	}
	return uniq
}
