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

package k8s_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestLeaderGaugeFollowsElection is clustarr_manager_leader: 0 until this
// replica is elected, then 1 (control-plane placement design §5.4).
func TestLeaderGaugeFollowsElection(t *testing.T) {
	var mu sync.Mutex
	var values []float64
	set := func(v float64) { mu.Lock(); values = append(values, v); mu.Unlock() }
	got := func() []float64 { mu.Lock(); defer mu.Unlock(); return append([]float64(nil), values...) }
	elected := make(chan struct{})
	r := k8s.LeaderGauge(elected, set)
	assert.False(t, r.NeedLeaderElection(), "a standby reports 0")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Start(ctx) }()

	require.Eventually(t, func() bool { return len(got()) == 1 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []float64{0}, got())
	close(elected)
	require.Eventually(t, func() bool { return len(got()) == 2 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []float64{0, 1}, got())
	cancel()
	require.NoError(t, <-done)
}
