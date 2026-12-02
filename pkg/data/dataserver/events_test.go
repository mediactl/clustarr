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

package dataserver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// nextEvent is the next event of a watch, or the test's end.
func nextEvent(t *testing.T, stream grpc.ServerStreamingClient[pb.Event]) *pb.Event {
	t.Helper()
	got := make(chan *pb.Event, 1)
	failed := make(chan error, 1)
	go func() {
		ev, err := stream.Recv()
		if err != nil {
			failed <- err
			return
		}
		got <- ev
	}()
	select {
	case ev := <-got:
		return ev
	case err := <-failed:
		require.NoError(t, err)
	case <-time.After(15 * time.Second):
		require.Fail(t, "no event")
	}
	return nil
}

// TestAWatchCarriesEachChangeAsItsObjectsMessage (ADR-0028, the design's
// §5 and §3A): a watch streams the changes of the kinds it names -- a
// custom resource's from the manager's informer, a library row's from the
// store's feed -- each with the object as it then stands, as the message
// of its kind; a selector with an id follows that one object; and the
// stream's header says the watch is in place.
func TestAWatchCarriesEachChangeAsItsObjectsMessage(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()

	stream, err := r.c.Events.Watch(ctx, &pb.WatchRequest{Selectors: []*pb.WatchSelector{
		{Kind: pb.ResourceKind_RESOURCE_KIND_ROOT_FOLDER, Id: "tv"},
		{Kind: pb.ResourceKind_RESOURCE_KIND_EPISODE},
	}})
	require.NoError(t, err)
	_, err = stream.Header()
	require.NoError(t, err, "the header arrives once the watch is in place")

	// A custom resource: the manager's informer hands the change over.
	inf, err := r.informers.FakeInformerFor(ctx, &catalogv1.RootFolder{})
	require.NoError(t, err)
	tv := &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "tv", Namespace: ns, ResourceVersion: "7"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/tv", Kind: catalogv1.RootFolderKindSeries},
	}
	other := tv.DeepCopy()
	other.Name = "movies"
	inf.Add(other)
	inf.Add(tv)
	ev := nextEvent(t, stream)
	assert.Equal(t, pb.EventType_EVENT_TYPE_ADDED, ev.GetType())
	assert.Equal(t, pb.ResourceKind_RESOURCE_KIND_ROOT_FOLDER, ev.GetKind())
	assert.Equal(t, "tv", ev.GetId(), "the one root folder the watch names, not the other")
	assert.Equal(t, "7", ev.GetVersion())
	assert.Equal(t, "/data/media/tv", ev.GetRootFolder().GetPath())
	assert.Equal(t, pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES, ev.GetRootFolder().GetKind())

	changed := tv.DeepCopy()
	changed.ResourceVersion, changed.Status.ItemCount = "8", 509
	inf.Update(tv, changed)
	ev = nextEvent(t, stream)
	assert.Equal(t, pb.EventType_EVENT_TYPE_MODIFIED, ev.GetType())
	assert.Equal(t, int32(509), ev.GetRootFolder().GetState().GetItemCount(), "the object as it then stands")

	// A row of the library store: the store's feed does. Writes made one
	// after the other may come as one event, of the row as it last stands:
	// the watch is read until the row's status is seen.
	id := r.addEpisode("the-wire", 1, 1, true, catalogv1.EpisodePhaseWanted, "")
	for {
		ev = nextEvent(t, stream)
		assert.Contains(t, []pb.EventType{pb.EventType_EVENT_TYPE_ADDED, pb.EventType_EVENT_TYPE_MODIFIED}, ev.GetType())
		assert.Equal(t, pb.ResourceKind_RESOURCE_KIND_EPISODE, ev.GetKind())
		assert.Equal(t, id, ev.GetId())
		assert.Equal(t, "the-wire", ev.GetEpisode().GetSeries())
		if ev.GetEpisode().GetTitle() != "" {
			break
		}
	}
	assert.Equal(t, "Chapter 1.1", ev.GetEpisode().GetTitle())
	assert.Equal(t, pb.EpisodePhase_EPISODE_PHASE_WANTED, ev.GetEpisode().GetState().GetPhase())
	assert.NotEmpty(t, ev.GetVersion())

	inf.Delete(changed)
	ev = nextEvent(t, stream)
	assert.Equal(t, pb.EventType_EVENT_TYPE_DELETED, ev.GetType())
	assert.Equal(t, "/data/media/tv", ev.GetRootFolder().GetPath(), "a deleted object is carried as it last was")

	// What cannot be watched.
	for name, req := range map[string]*pb.WatchRequest{
		"nothing":      {},
		"no such kind": {Selectors: []*pb.WatchSelector{{Kind: pb.ResourceKind(999)}}},
		"no kind":      {Selectors: []*pb.WatchSelector{{Id: "tv"}}},
	} {
		bad, err := r.c.Events.Watch(ctx, req)
		require.NoError(t, err, name)
		_, err = bad.Recv()
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", name, err)
	}
}

// TestEveryKindCanBeWatched (§3A): every kind the service holds has its
// place in an Event and its ResourceKind, each named for the other: a kind
// added to the API without them fails here. Opening a watch of every kind
// at once shows each is one the layer serves.
func TestEveryKindCanBeWatched(t *testing.T) {
	object := (&pb.Event{}).ProtoReflect().Descriptor().Oneofs().ByName("object")
	carried := map[string]protoreflect.FullName{}
	for i := range object.Fields().Len() {
		fd := object.Fields().Get(i)
		carried[string(fd.Name())] = fd.Message().FullName()
	}
	var every []*pb.WatchSelector
	for n, name := range pb.ResourceKind_name {
		if n == 0 {
			continue
		}
		field := strings.ToLower(strings.TrimPrefix(name, "RESOURCE_KIND_"))
		assert.Contains(t, carried, field, "%s has no field of an Event", name)
		delete(carried, field)
		every = append(every, &pb.WatchSelector{Kind: pb.ResourceKind(n)})
	}
	assert.Empty(t, carried, "a field of an Event with no ResourceKind")

	// A message that is a kind's own -- one a Get of a service answers --
	// is one an Event carries.
	r := newRig(t, true, "", "")
	stream, err := r.c.Events.Watch(t.Context(), &pb.WatchRequest{Selectors: every})
	require.NoError(t, err)
	_, err = stream.Header()
	require.NoError(t, err, "every kind is one the layer serves and the service maps")
	assert.Len(t, every, 32)
}
