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

package k8s

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The lease is this process's when it names this host's holder and does
// not run out before the write it guards is over.
func TestALeaseIsHeldByItsHostUntilItRunsOut(t *testing.T) {
	now := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	lease := func(holder string, renewed time.Time, seconds int32) *coordinationv1.Lease {
		l := &coordinationv1.Lease{}
		if holder != "" {
			l.Spec.HolderIdentity = &holder
		}
		if !renewed.IsZero() {
			l.Spec.RenewTime = &metav1.MicroTime{Time: renewed}
		}
		if seconds > 0 {
			l.Spec.LeaseDurationSeconds = &seconds
		}
		return l
	}
	const host = "clustarr-manager-56686945d8-qfr6t"
	until := now.Add(15 * time.Second)
	for _, tc := range []struct {
		name  string
		lease *coordinationv1.Lease
		want  bool
	}{
		{"held and renewed just now", lease(host+"_3f1c", now.Add(-5*time.Second), 60), true},
		{"another pod holds it", lease("clustarr-manager-56686945d8-zzzzz_3f1c", now, 60), false},
		{"a pod whose name this one's begins", lease(host+"x_3f1c", now, 60), false},
		{"released: no holder", lease("", now, 60), false},
		{"it runs out before the write is over", lease(host+"_3f1c", now.Add(-50*time.Second), 60), false},
		{"it has run out", lease(host+"_3f1c", now.Add(-2*time.Minute), 60), false},
		{"never renewed", lease(host+"_3f1c", time.Time{}, 60), false},
		{"no duration", lease(host+"_3f1c", now, 0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, leaseHeldBy(tc.lease, host, until))
		})
	}
}
