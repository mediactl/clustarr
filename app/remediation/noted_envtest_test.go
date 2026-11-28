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
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// wroteBy runs do with a pass's context and returns the pass's record.
func wroteBy(do func(ctx context.Context)) remediation.PassReport {
	ctx, report := remediation.Reported(context.Background())
	do(ctx)
	return report()
}

// TestAHandleNotesItsWritesInThePassesRecord: the bus a kind is handed
// notes a publish, a write of a bucket and a write of an object store in
// the record of the pass whose context it is called with; what only reads
// notes nothing, and a write outside a pass has no record to note it in.
// A kind published its refresh task on every pass and the record of each
// said nothing was written (2026-11-28).
func TestAHandleNotesItsWritesInThePassesRecord(t *testing.T) {
	plain := membus.New(nil)
	t.Cleanup(func() { _ = plain.Close() })
	require.NoError(t, plain.Ensure(context.Background(), events.Default()))
	bus := remediation.NotedBus(plain)
	// The task a kind awaiting its document publishes, as the kind builds it.
	asking := &catalogv1alpha1.Movie{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat", UID: "uid-heat"},
		Spec:       catalogv1alpha1.MovieSpec{TmdbID: 949},
	}
	subject, env, err := metadatainputs.Task(asking, metadatainputs.For(asking), events.PriorityNormal, time.Now())
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		do   func(ctx context.Context) error
		by   string
	}{
		{"a publish", func(ctx context.Context) error {
			_, err := bus.Publish(ctx, subject, env)
			return err
		}, "publish"},
		{"a bucket's put", func(ctx context.Context) error {
			_, err := bus.KV(events.BucketProbes).Put(ctx, "media.heat", []byte("{}"))
			return err
		}, "record"},
		{"a bucket's delete", func(ctx context.Context) error {
			return bus.KV(events.BucketProbes).Delete(ctx, "media.heat")
		}, "record"},
		{"an object's put", func(ctx context.Context) error {
			_, err := bus.ObjectStore(events.BucketArtwork).Put(ctx, "poster", bytes.NewReader([]byte("p")), events.ObjectMeta{})
			return err
		}, "object"},
		{"an object's delete", func(ctx context.Context) error {
			return bus.ObjectStore(events.BucketArtwork).Delete(ctx, "poster")
		}, "object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := wroteBy(func(ctx context.Context) { require.NoError(t, tc.do(ctx)) })
			assert.True(t, got.Wrote, "the write was not noted in the pass's record")
			assert.Equal(t, tc.by, got.By)
		})
	}
	t.Run("what only reads notes nothing", func(t *testing.T) {
		_, err := plain.KV(events.BucketProbes).Put(context.Background(), "media.ronin", []byte("{}"))
		require.NoError(t, err)
		got := wroteBy(func(ctx context.Context) {
			_, err := bus.KV(events.BucketProbes).Get(ctx, "media.ronin")
			require.NoError(t, err)
			_, err = bus.KV(events.BucketProbes).Keys(ctx)
			require.NoError(t, err)
		})
		assert.False(t, got.Wrote)
	})
	t.Run("a write that fails is none", func(t *testing.T) {
		got := wroteBy(func(ctx context.Context) {
			_, err := bus.KV(events.BucketProbes).Update(ctx, "media.ronin", []byte("{}"), 999999)
			require.Error(t, err)
		})
		assert.False(t, got.Wrote)
	})
	t.Run("outside a pass there is no record", func(t *testing.T) {
		_, err := bus.Publish(context.Background(), subject, env)
		require.NoError(t, err)
	})
}

// TestAClientNotesTheWritesThatMoveAVersion: the client a kind is handed
// notes a create and a delete, and an update, a patch or an apply when it
// left the object at another version -- so a declaration applied again
// unchanged is no write, as the item path's own apply has always counted
// it.
func TestAClientNotesTheWritesThatMoveAVersion(t *testing.T) {
	e := remediationtest.Start(t)
	c := remediation.NotedClient(e.Admin)
	bg := context.Background()
	const ns = "noted-client"
	require.NoError(t, client.IgnoreAlreadyExists(e.Admin.Create(bg, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})))
	movie := &catalogv1alpha1.Movie{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "heat"},
		Spec:       catalogv1alpha1.MovieSpec{TmdbID: 949, QualityProfileRef: "hd", RootFolderRef: "movies"},
	}

	got := wroteBy(func(ctx context.Context) { require.NoError(t, c.Create(ctx, movie)) })
	assert.True(t, got.Wrote)
	assert.Equal(t, "create", got.By)

	got = wroteBy(func(ctx context.Context) {
		var read catalogv1alpha1.Movie
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(movie), &read))
		var list catalogv1alpha1.MovieList
		require.NoError(t, c.List(ctx, &list, client.InNamespace(ns)))
	})
	assert.False(t, got.Wrote, "a read was noted as a write")

	// A patch that changes a label moves the version; the same patch
	// again does not.
	label := func(ctx context.Context) {
		var m catalogv1alpha1.Movie
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(movie), &m))
		base := m.DeepCopy()
		m.Labels = map[string]string{"seen": "yes"}
		require.NoError(t, c.Patch(ctx, &m, client.MergeFrom(base)))
	}
	got = wroteBy(label)
	assert.True(t, got.Wrote)
	assert.Equal(t, "patch", got.By)
	assert.False(t, wroteBy(label).Wrote, "a patch that changed nothing was noted as a write")

	// A status apply: the first moves the version, the same one again
	// does not, and another does.
	apply := func(phase catalogv1alpha1.MoviePhase) func(context.Context) {
		return func(ctx context.Context) {
			_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.Movie("heat", ns).WithStatus(catalogac.MovieStatus().WithPhase(phase)))
			require.NoError(t, err)
		}
	}
	got = wroteBy(apply(catalogv1alpha1.MoviePhasePending))
	assert.True(t, got.Wrote)
	assert.Equal(t, "apply", got.By)
	assert.False(t, wroteBy(apply(catalogv1alpha1.MoviePhasePending)).Wrote, "a status apply that changed nothing was noted as a write")
	assert.True(t, wroteBy(apply(catalogv1alpha1.MoviePhaseWanted)).Wrote)

	got = wroteBy(func(ctx context.Context) { require.NoError(t, c.Delete(ctx, movie)) })
	assert.True(t, got.Wrote)
	assert.Equal(t, "delete", got.By)

	assert.True(t, remediation.Noted(c))
	assert.False(t, remediation.Noted(e.Admin))
}

// TestAnEventIsCountedAgainstTheObjectItIsAbout: a recorder has no context,
// so an Event is laid to a pass by its object (the item path reads the
// count either side of the kind's pass).
func TestAnEventIsCountedAgainstTheObjectItIsAbout(t *testing.T) {
	notes := remediation.NewEventNotes()
	fake := k8sevents.NewFakeRecorder(8)
	rec := notes.Recorder(fake)
	require.True(t, remediation.Noted(rec))
	heat := &catalogv1alpha1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "heat", UID: "uid-heat"}}
	ronin := &catalogv1alpha1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "ronin", UID: "uid-ronin"}}
	assert.Zero(t, remediation.EventsOf(notes, heat))
	rec.Eventf(heat, nil, corev1.EventTypeNormal, "Wanted", "Wanted", "phase %s", "Wanted")
	rec.Eventf(heat, nil, corev1.EventTypeNormal, "Wanted", "Wanted", "again")
	rec.Eventf(ronin, nil, corev1.EventTypeNormal, "Wanted", "Wanted", "other")
	rec.Eventf((*catalogv1alpha1.Movie)(nil), nil, corev1.EventTypeNormal, "Wanted", "Wanted", "about nothing")
	assert.EqualValues(t, 2, remediation.EventsOf(notes, heat))
	assert.EqualValues(t, 1, remediation.EventsOf(notes, ronin))
	assert.Len(t, fake.Events, 4, "the Events were not recorded")
	assert.Nil(t, (*remediation.EventNotes)(nil).Recorder(nil))
}
