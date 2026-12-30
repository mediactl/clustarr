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

package segmentplan_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/segmentplan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestAFilesDeleteRemovesItsSegmentRecord (the ADR-0025 batch, E7): a
// MediaFile's row deleted, its clustarr-segments record goes once the
// grace has passed -- from the MediaFiles' change feed, with no sweep -- and
// not before.
func TestAFilesDeleteRemovesItsSegmentRecord(t *testing.T) {
	ctx := t.Context()
	clock := clockwork.NewFakeClock()
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(ctx, events.Default()))
	kv := bus.KV(events.BucketSegments)
	st := librarytest.Start(t).Store(t, nil)
	c := readwrite.NewClient(fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build(), st, false, string(k8s.DefaultFieldOwner))
	positions := &readwrite.Progress{DB: st.DB()}

	s := &segmentplan.Sweeper{KV: kv, Reader: c, Library: st, Positions: positions, Clock: clock}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- s.Run(runCtx) }()
	t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
	require.Eventually(t, func() bool {
		_, ok, _ := positions.Position(ctx, libfeed.DeleteSource("segments", "MediaFile"))
		return ok
	}, 10*time.Second, 10*time.Millisecond, "the first start's sweep records a position")

	mf := &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat-file"},
		Spec:       catalogv1alpha1.MediaFileSpec{MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}, Path: "/m/heat.mkv"},
	}
	require.NoError(t, c.Create(ctx, mf))
	key := events.KVKeyToken(string(mf.UID))
	_, err := kv.Put(ctx, key, []byte(`{"file":{"uid":"`+string(mf.UID)+`"}}`))
	require.NoError(t, err)
	present := func() bool {
		_, err := kv.Get(ctx, key)
		return !errors.Is(err, events.ErrKeyNotFound)
	}

	require.NoError(t, c.Delete(ctx, mf))
	require.Never(t, func() bool { return !present() }, 300*time.Millisecond, 20*time.Millisecond, "nothing goes inside the grace")
	require.Eventually(t, func() bool {
		clock.Advance(segmentplan.DefaultGrace + time.Minute)
		return !present()
	}, 10*time.Second, 20*time.Millisecond, "the deleted file's record goes once its grace has passed")
	assert.False(t, present())
}
