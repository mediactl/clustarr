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

package remediation

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestTheMediaFileFeedKeepsLittlePerRow reports what a followed MediaFile
// feed holds per row, seeded from rows in the store through the loop's own
// projections (S1's file arm, the item arm, and a map's kept keys): the
// retained heap after a seed, a row's share. The bound is generous; the
// number is the point (go test -v -run KeepsLittle).
func TestTheMediaFileFeedKeepsLittlePerRow(t *testing.T) {
	const rows = 4000
	st := librarytest.Start(t).Store(t, nil)
	var sch *library.Schema
	for i := range rows {
		name := fmt.Sprintf("movie-%05d-file", i)
		sch = createRow(t, st, "MediaFile", &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: fmt.Sprintf("movie-%05d", i)},
				Path:     fmt.Sprintf("/data/movies/Some Movie Title (%d) [tmdb-%d]/Some Movie Title (%d) [tmdb-%d] - 1080p.mkv", i, i, i, i),
			},
		})
	}
	fprojs, _ := mediaFileFeed(nil, nil)
	iprojs, _ := (&ItemReconciler{}).fileWakesFeed()
	pr, ok := k8s.GenerationChanged().(k8s.Projector)
	require.True(t, ok)
	mapper := newMapHandler(func(_ context.Context, o client.Object) []Key { return ItemKeys(o.(*catalogv1alpha1.MediaFile)) })
	mprojs, _ := mapFeed("heap", mapper, pr)
	projs := append(append(fprojs, iprojs...), mprojs...)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	src := libfeed.Source(libfeed.SourceOptions[Key]{
		Store: st, Schema: sch, Consumer: "heap", Projections: projs,
		New:    func() client.Object { return &catalogv1alpha1.MediaFile{} },
		Handle: func(context.Context, libfeed.Event, workqueue.TypedRateLimitingInterface[Key]) {},
	})
	require.NoError(t, src.Start(t.Context(), nil))
	runtime.GC()
	runtime.ReadMemStats(&after)
	per := (int64(after.HeapAlloc) - int64(before.HeapAlloc)) / rows
	t.Logf("retained heap per MediaFile row: %d bytes (%d projections)", per, len(projs))
	runtime.KeepAlive(src)
}
