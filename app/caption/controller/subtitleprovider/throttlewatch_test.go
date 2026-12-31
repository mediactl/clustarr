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

package subtitleprovider

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	subtitlev1alpha1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	"github.com/mediactl/clustarr/app/caption/throttle"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/subtitles"
)

// OpenSubtitles.com's window is a minute and the steady tick fifteen: the
// provider's own reconcile is woken by the worker's write, once a window, and
// not by its successes.
func TestAThrottleWakesItsProviderOnce(t *testing.T) {
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	kv := bus.KV(events.BucketProviderThrottle)
	scheme := runtime.NewScheme()
	require.NoError(t, subtitlev1alpha1.AddToScheme(scheme))
	mine := &subtitlev1alpha1.SubtitleProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "os", UID: "uid-os"}}
	other := &subtitlev1alpha1.SubtitleProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "gd", UID: "uid-gd"}}
	r := NewReconciler(fake.NewClientBuilder().WithScheme(scheme).WithObjects(mine, other).Build(), kv, nil)

	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	t.Cleanup(q.ShutDown)
	require.NoError(t, r.throttleSource().Start(t.Context(), q))

	now := time.Now().UTC()
	_, err := throttle.RecordSuccess(t.Context(), kv, "uid-gd", now)
	require.NoError(t, err)
	_, err = throttle.RecordError(t.Context(), kv, "opensubtitlescom", "uid-os", subtitles.ErrRateLimited, now)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return q.Len() == 1 }, 5*time.Second, 5*time.Millisecond)
	req, _ := q.Get()
	q.Done(req)
	assert.Equal(t, "os", req.Name)

	_, err = throttle.RecordSuccess(t.Context(), kv, "uid-os", now)
	require.NoError(t, err)
	assert.Never(t, func() bool { return q.Len() > 0 }, 200*time.Millisecond, 10*time.Millisecond, "a success wakes nothing")
}
