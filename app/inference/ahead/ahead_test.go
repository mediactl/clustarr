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

package ahead_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/inference/ahead"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/inference/hold/fake"
	"github.com/mediactl/clustarr/pkg/k8s"
)

func served(m *fake.Manager, name string, now *time.Time) *ahead.Model {
	return &ahead.Model{
		Reader: fakeclient.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(&clustarrv1.Model{
			Name: "q", Namespace: fake.Namespace, Spec: clustarrv1.ModelSpec{WakeAhead: &metav1.Duration{Duration: 7 * time.Minute}},
		}).Build(),
		Holds: &hold.Client{
			Holds: m.Bus().KV(events.BucketProgress), States: m.Bus().KV(events.BucketModels),
			Namespace: fake.Namespace, Who: "manager", Ahead: true,
		},
		Name: name, Why: "a turn is due", Now: func() time.Time { return *now },
	}
}

// The model is held from the first ask, once however often it is asked for,
// and is ready when its state says so with that hold counted.
func TestAModelIsHeldAheadOfItsWork(t *testing.T) {
	mgr := fake.New(t, "q", "http://q", inference.PhaseWaking)
	now := time.Now()
	m := served(mgr, "q", &now)
	assert.Equal(t, 7*time.Minute, m.Lead(t.Context()))
	assert.Equal(t, ahead.DefaultLead, served(mgr, "none", &now).Lead(t.Context()))

	assert.False(t, m.Ready(t.Context()))
	require.Eventually(t, func() bool { return mgr.Held() == 1 }, 5*time.Second, time.Millisecond)
	assert.False(t, m.Ready(t.Context()), "still waking")
	mgr.Say(inference.PhaseReady, "")
	require.Eventually(t, func() bool { return m.Ready(t.Context()) }, 5*time.Second, time.Millisecond)
	require.Len(t, mgr.Taken(), 1)
	assert.True(t, mgr.Taken()[0].Ahead)

	m.Idle()
	m.Idle()
	require.Eventually(t, func() bool { return mgr.Held() == 0 }, 5*time.Second, time.Millisecond)
}

// A model that will not wake is let go, and left alone for RetryAfter.
func TestAModelThatWillNotWakeIsLeftAlone(t *testing.T) {
	for _, phase := range []string{inference.PhaseFailed, inference.PhaseAsleep} {
		mgr := fake.New(t, "q", "http://q", phase)
		now := time.Now()
		m := served(mgr, "q", &now)
		assert.Eventually(t, func() bool {
			return !m.Ready(t.Context()) && len(mgr.Taken()) == 1 && mgr.Held() == 0
		}, 5*time.Second, time.Millisecond, phase)
		mgr.Say(inference.PhaseReady, "")
		now = now.Add(ahead.RetryAfter - time.Second)
		assert.False(t, m.Ready(t.Context()))
		assert.Len(t, mgr.Taken(), 1, "asked again too soon")
		now = now.Add(time.Second)
		require.Eventually(t, func() bool { return m.Ready(t.Context()) }, 5*time.Second, time.Millisecond, phase)
	}
	mgr := fake.New(t, "q", "http://q", inference.PhaseReady)
	now := time.Now()
	assert.False(t, served(mgr, "none", &now).Ready(t.Context()), "a name no Model has")
}
