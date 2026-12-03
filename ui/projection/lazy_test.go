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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui/projection"
)

// TestARoundBuildsNeitherTheGrabRowsNorTheDashboard: the rounds a Library
// page's stream asks for build only what the streams are sent; the grab rows
// and the dashboard are built by the first reader after a round, once, and
// follow the next round's changes. On talos (2026-12-03) the two were 60% of
// a round's CPU, rebuilt every five seconds for one open Library page while
// an album metadata refresh changed a few albums a minute.
func TestARoundBuildsNeitherTheGrabRowsNorTheDashboard(t *testing.T) {
	heat := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "default", UID: "heat-uid", ResourceVersion: "1"},
		Status: catalogv1.MovieStatus{
			Metadata:  &catalogv1.MovieMetadata{Title: "Heat"},
			Downloads: []catalogv1.DownloadEntry{grabEntry("heat-grab", commonv1.DownloadPhaseDownloading)},
		},
	}
	sch := testScheme(t)
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(heat).Build()
	informers := &informertest.FakeInformers{Scheme: sch}
	served := datatest.Serve(t, c, datatest.Options{Namespace: "default", Layer: func(o *data.Options) { o.Informers = informers }})
	proj := projection.New(served, "default", 10*time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()
	require.Eventually(t, func() bool { return proj.Projected() && proj.Mirror().Watched() }, 5*time.Second, 5*time.Millisecond)
	stream, unsubscribe := proj.SubscribeLibrary()
	defer unsubscribe()

	// A change with a stream open runs a round; nothing reads the rows.
	inf, err := informers.FakeInformerFor(ctx, &catalogv1.Movie{})
	require.NoError(t, err)
	retitled := heat.DeepCopy()
	retitled.ResourceVersion = "2"
	retitled.Status.Metadata.Title = "Heat (1995)"
	before := projection.Rounds(proj)
	inf.Update(heat, retitled)
	require.Eventually(t, func() bool { return projection.Rounds(proj) > before }, 5*time.Second, 5*time.Millisecond)
	<-stream
	rows, dash := projection.Built(proj)
	assert.Zero(t, rows, "a round built the grab rows nobody read")
	assert.Zero(t, dash, "a round built the dashboard nobody read")

	d := proj.Dashboard(ctx)
	require.Len(t, d.Downloads.Active.Rows, 1)
	round := projection.Rounds(proj)
	rows, dash = projection.Built(proj)
	assert.Equal(t, round, rows, "the dashboard builds the rows it counts")
	assert.Equal(t, round, dash)
	assert.Equal(t, d, proj.Dashboard(ctx), "a second reader of the round is given the same")

	// The next round's change is in the next read.
	failed := retitled.DeepCopy()
	failed.ResourceVersion = "3"
	failed.Status.Downloads[0].Phase = commonv1.DownloadPhaseFailed
	inf.Update(retitled, failed)
	require.Eventually(t, func() bool {
		d := proj.Dashboard(ctx)
		return len(d.Downloads.Active.Rows) == 0 && len(d.Downloads.Failed.Rows) == 1
	}, 5*time.Second, 5*time.Millisecond, "the dashboard kept an earlier round's grab")
	got := proj.Downloads(ctx)
	require.Len(t, got, 1)
	assert.Equal(t, "heat-grab", got[0].Entry.GetId())
}
