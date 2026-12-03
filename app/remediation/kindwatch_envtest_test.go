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

package remediation_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestTheLoopsWatchSaysWhenItsInitialListIsDealtWith holds the loop's own
// watch of a kind (kindwatch.go) to what the start's reckoning relies on,
// against a real informer: the controller is made to wait, and the watch
// says its initial list is not dealt with, for as long as the kind's
// handler is still busy with an object of that list -- not merely until
// the informer has listed. On talos (set 12's start, 2026-11-28) the
// RootFolder handler was busy with its initial list for half a minute
// after the cache had it, and the reckoning read the resources meanwhile.
func TestTheLoopsWatchSaysWhenItsInitialListIsDealtWith(t *testing.T) {
	e := remediationtest.Start(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	const ns = "kind-watch"
	require.NoError(t, client.IgnoreAlreadyExists(e.Admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})))
	// A custom resource: every item kind is a row since ADR-0030, and a row has
	// no informer (its watch follows the change feed).
	folder := func(name string) *catalogv1alpha1.RootFolder {
		return &catalogv1alpha1.RootFolder{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Spec:       catalogv1alpha1.RootFolderSpec{Path: "/data/media/" + name, Kind: catalogv1alpha1.RootFolderKindMovie},
		}
	}
	require.NoError(t, client.IgnoreAlreadyExists(e.Admin.Create(ctx, folder("heat"))))

	opts := ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             config.Controller{SkipNameValidation: new(true)},
		Cache:                  cache.Options{DefaultTransform: cache.TransformStripManagedFields()},
	}
	mgr, err := librarytest.NewManager(e.Config, opts)
	require.NoError(t, err)

	busy, goOn := make(chan struct{}, 4), make(chan struct{})
	var initial, live []string
	h := handler.TypedFuncs[client.Object, remediation.Key]{
		CreateFunc: func(_ context.Context, ev event.TypedCreateEvent[client.Object], _ workqueue.TypedRateLimitingInterface[remediation.Key]) {
			if ev.IsInInitialList {
				busy <- struct{}{}
				<-goOn // the kind's source is still at work on the list's object
				initial = append(initial, ev.Object.GetName())
				return
			}
			live = append(live, ev.Object.GetName())
		},
	}
	src, listed := remediation.KindWatchForTest(mgr.GetCache(), &catalogv1alpha1.RootFolder{}, h)
	q := priorityqueue.New[remediation.Key]("kind-watch-test")
	t.Cleanup(q.ShutDown)
	go func() { _ = mgr.Start(ctx) }()
	require.NoError(t, src.Start(ctx, q))
	synced := make(chan error, 1)
	go func() { synced <- src.WaitForSync(ctx) }()

	select {
	case <-busy:
	case <-time.After(60 * time.Second):
		t.Fatal("the kind's handler was never handed the initial list")
	}
	// The informer has listed, and the cache says it has synced; the
	// handler has not finished with the list.
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))
	assert.Never(t, listed, time.Second, 20*time.Millisecond, "the watch said its initial list was dealt with while its handler was still at work on it")
	select {
	case err := <-synced:
		t.Fatalf("the controller was let past the watch while its handler was still at work on the initial list (err %v)", err)
	default:
	}

	close(goOn)
	select {
	case err := <-synced:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the watch never said its initial list was dealt with")
	}
	assert.True(t, listed())
	assert.Equal(t, []string{"heat"}, initial)

	// What appears afterwards is a live event.
	require.NoError(t, e.Admin.Create(ctx, folder("ronin")))
	require.Eventually(t, func() bool { return len(live) == 1 }, 30*time.Second, 20*time.Millisecond, "an object that appeared after the list never reached the handler as a live event")
	assert.Equal(t, []string{"ronin"}, live)
}
