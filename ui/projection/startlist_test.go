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

package projection_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui/projection"
)

// TestTheStartListsTheLibraryOnce: while the mirror lists the library under
// its watch, the rounds wait for it rather than list it again, so the
// manager is asked for it once and the ui holds one decoded copy at a time
// (talos, 2026-12-03: the start listed everything twice at once, the ui's
// heap peaked at twice the library and the manager served both lists at its
// CPU limit).
func TestTheStartListsTheLibraryOnce(t *testing.T) {
	heat := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "default", UID: "heat-uid"},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: "Heat"}},
	}
	sch := testScheme(t)
	var movieLists atomic.Int64
	held := make(chan struct{})
	c := interceptor.NewClient(fake.NewClientBuilder().WithScheme(sch).WithObjects(heat).Build(), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if strings.HasSuffix(fmt.Sprintf("%T", list), "MovieList") && movieLists.Add(1) == 1 {
				select { // the first listing of the movies is held
				case <-held:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return c.List(ctx, list, opts...)
		},
	})
	informers := &informertest.FakeInformers{Scheme: sch}
	served := datatest.Serve(t, c, datatest.Options{Namespace: "default", Layer: func(o *data.Options) { o.Informers = informers }})
	proj := projection.New(served, "default", 10*time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()

	require.Eventually(t, func() bool { return movieLists.Load() >= 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(200 * time.Millisecond) // twenty ticks while the listing is held
	assert.EqualValues(t, 1, movieLists.Load(), "a round listed the library while the mirror was listing it")
	assert.False(t, proj.Projected(), "no round is done before the listing is")

	close(held)
	require.Eventually(t, proj.Projected, 5*time.Second, 5*time.Millisecond)
	assert.EqualValues(t, 1, movieLists.Load(), "the library was listed once")
	assert.True(t, proj.Mirror().Watched())
}
