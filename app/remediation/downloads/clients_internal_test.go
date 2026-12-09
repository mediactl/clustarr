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

package downloads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/lifecycle"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// A direct client as the lifecycle reads it (ADR-0031): one engine bound at
// once, a stall of 30 min unless the client says otherwise (0 is never),
// and a total time only when set.
func TestADirectClientIsOneEngineWithAStallTimeout(t *testing.T) {
	direct := func(name string, d downloadv1alpha1.DirectSpec) *downloadv1alpha1.DownloadClient {
		return &downloadv1alpha1.DownloadClient{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name},
			Spec:       downloadv1alpha1.DownloadClientSpec{Protocol: commonv1.ProtocolDirect, Direct: &d},
		}
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(
		direct("defaults", downloadv1alpha1.DirectSpec{}),
		direct("own", downloadv1alpha1.DirectSpec{
			StallTimeout:    &metav1.Duration{Duration: 5 * time.Minute},
			DownloadTimeout: &metav1.Duration{Duration: 2 * time.Hour},
		}),
		direct("never", downloadv1alpha1.DirectSpec{StallTimeout: &metav1.Duration{}}),
	).Build()
	got, err := (&Stage{o: Options{Reader: c}}).clients(context.Background(), "media")
	require.NoError(t, err)
	byName := map[string]lifecycle.Client{}
	for _, cl := range got {
		byName[cl.Name] = cl
	}
	require.Len(t, byName, 3)
	for name, cl := range byName {
		assert.Equal(t, commonv1.ProtocolDirect, cl.Protocol, name)
		assert.Equal(t, int32(1), cl.Replicas, name)
		assert.True(t, cl.Enabled, name)
		assert.False(t, cl.LateBinding, name)
	}
	assert.Equal(t, 30*time.Minute, byName["defaults"].StallTimeout)
	assert.Zero(t, byName["defaults"].DownloadTimeout)
	assert.Equal(t, 5*time.Minute, byName["own"].StallTimeout)
	assert.Equal(t, 2*time.Hour, byName["own"].DownloadTimeout)
	assert.Zero(t, byName["never"].StallTimeout, "0 is never")
}
