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

package admission

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"

	"github.com/mediactl/clustarr/app/transcode/transcodeplan"
)

// markingQueue records each add and whether it came through the queue
// WindowGrant handed back.
type markingQueue struct {
	workqueue.TypedRateLimitingInterface[string]
	window bool
	got    *[]string
}

func (q markingQueue) Add(k string) {
	if q.window {
		k = "window " + k
	}
	*q.got = append(*q.got, k)
}

func (q markingQueue) WindowGrant() workqueue.TypedRateLimitingInterface[string] {
	q.window = true
	return q
}

// A window grant's wake reaches the loop marked as one, through the queue
// the loop's WindowGrant hands back (R1c: a start tells a file planned on
// admission's own grant from one its start-up pass planned); a dispatch
// grant's, and every other wake, is unmarked.
func TestAWindowGrantsWakeIsMarked(t *testing.T) {
	l, clk := newTestLedger(t, map[string]int32{"cpu": 1}, 4)
	var got []string
	q := markingQueue{got: &got}
	require.NoError(t, LoopSource(l, func(nn types.NamespacedName) string { return nn.Name }).Start(context.Background(), q))
	l.mu.Lock()
	l.grantLocked("u1", types.NamespacedName{Namespace: "media", Name: "one"}, transcodeplan.GrantWindow, "cpu", "hevc", clk.Now())
	l.grantLocked("u2", types.NamespacedName{Namespace: "media", Name: "two"}, transcodeplan.GrantDispatch, "cpu", "hevc", clk.Now())
	l.enqueueLocked(types.NamespacedName{Namespace: "media", Name: "three"}, GrantPriority)
	l.mu.Unlock()
	assert.Equal(t, []string{"window one", "two", "three"}, got)
}
