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

package trailers_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/trailerplan"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/trailers"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records/recordsource"
	pkgtrailers "github.com/mediactl/clustarr/pkg/trailers"
)

const ns = "media"

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

type rig struct {
	t     *testing.T
	api   client.Client
	bus   events.Bus
	stage *trailers.Stage
}

func newRig(t *testing.T, objs ...client.Object) *rig {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	bus := membus.New(clockwork.NewRealClock())
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(context.Background(), events.Default().ForSingleNode()))
	api := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	return &rig{t: t, api: api, bus: bus, stage: trailers.New(trailers.Options{Reader: api, Bus: bus})}
}

// plan is one pass of the stage over a stored item.
func (r *rig) plan(kind remediation.KeyKind, name string, at time.Time) remediation.ItemResult {
	r.t.Helper()
	var obj client.Object = &catalogv1.Movie{}
	if kind == remediation.KindSeries {
		obj = &catalogv1.Series{}
	}
	require.NoError(r.t, r.api.Get(r.t.Context(), types.NamespacedName{Namespace: ns, Name: name}, obj))
	res, err := r.stage.Plan(r.t.Context(), nil, &remediation.ItemView{
		Key: remediation.Key{Kind: kind, Namespace: ns, Name: name}, Item: obj, Now: metav1.NewTime(at),
	})
	require.NoError(r.t, err)
	return res
}

// answer writes the item's record as the trailers agent does.
func (r *rig) answer(kind, uid, name string, e pkgtrailers.Entry) {
	r.t.Helper()
	e.Item = &pkgtrailers.Item{Kind: map[string]string{pkgtrailers.KindMovie: "Movie", pkgtrailers.KindSeries: "Series"}[kind], Namespace: ns, Name: name, UID: uid}
	b, err := pkgtrailers.Encode(e)
	require.NoError(r.t, err)
	_, err = r.bus.KV(events.BucketTrailers).Put(r.t.Context(), pkgtrailers.Key(kind, uid), b)
	require.NoError(r.t, err)
}

func movie(name string, uid types.UID, hasFile bool, ids map[string]string) *catalogv1.Movie {
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: uid},
		Spec:       catalogv1.MovieSpec{RootFolderRef: "movies"},
		Status:     catalogv1.MovieStatus{HasFile: hasFile},
	}
	if ids != nil {
		m.Status.Metadata = &catalogv1.MovieMetadata{ExternalIDs: ids}
	}
	return m
}

func looks(res remediation.ItemResult) []remediation.DispatchPublish {
	var out []remediation.DispatchPublish
	for _, e := range res.Effects {
		if p, ok := e.(remediation.DispatchPublish); ok {
			out = append(out, p)
		}
	}
	return out
}

func settled(res remediation.ItemResult) bool {
	for _, e := range res.Effects {
		if a, ok := e.(remediation.DispatchAnswered); ok && a.Durable == events.ConsumerTrailers {
			return true
		}
	}
	return false
}

// TestTheManagerAsksForALookAndTheRecordIsTheAnswer (ADR-0028, the data
// service design §7.2): a pass of a Movie that is owed a look publishes one
// task to the trailers agent's consumer, carrying what the look reads of
// the item -- the root folder's path from the manager's cache among it --
// and waits; the agent's record is the answer, after which the item is
// settled and next planned when the record lapses. An item that is not
// wanted, not ready, or being deleted is asked nothing.
func TestTheManagerAsksForALookAndTheRecordIsTheAnswer(t *testing.T) {
	root := &catalogv1.RootFolder{ObjectMeta: metav1.ObjectMeta{Name: "movies", Namespace: ns}, Spec: catalogv1.RootFolderSpec{Path: "/data/media/movies"}}
	unwanted := movie("unwanted", "uid-unwanted", false, map[string]string{"tmdb": "3"})
	rootless := movie("rootless", "uid-rootless", true, map[string]string{"tmdb": "4"})
	rootless.Spec.RootFolderRef = "nowhere"
	r := newRig(t, root,
		movie("heat", "uid-heat", true, map[string]string{"tmdb": "949", "plex": "plex-heat"}),
		movie("unresolved", "uid-unresolved", true, nil), unwanted, rootless)

	// Owed a look: one task, to the agent's consumer, and a wait for it.
	res := r.plan(remediation.KindMovie, "heat", now)
	asked := looks(res)
	require.Len(t, asked, 1)
	look := asked[0]
	assert.Equal(t, events.ConsumerTrailers, look.Durable)
	assert.Equal(t, events.StreamWorkCatalog, look.Publish.ExpectStream)
	assert.Equal(t, "clustarr.work.catalog.trailers.look.movie.uid-heat", look.Publish.Subject)
	assert.Equal(t, look.Publish.Envelope.ID, look.Publish.MsgID)
	var task schema.TrailerLookTask
	require.NoError(t, schema.Decode(look.Publish.Envelope.Schema, look.Publish.Envelope.Data, &task))
	assert.Equal(t, schema.TrailerLookTask{
		Item: schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: ns, Name: "heat", UID: "uid-heat"}},
		IDs:  map[string]string{"tmdb": "949", "plex": "plex-heat"}, PlexIDs: []string{"plex-heat"}, Root: "/data/media/movies",
	}, task)
	assert.Equal(t, now.Add(trailerplan.Lapse), res.Due, "asked for again once the look has lapsed")
	assert.False(t, settled(res))
	// A pass while the look is out asks for the same look: the stream
	// absorbs it.
	again := looks(r.plan(remediation.KindMovie, "heat", now.Add(time.Minute)))
	require.Len(t, again, 1)
	assert.Equal(t, look.Publish.MsgID, again[0].Publish.MsgID)

	// The agent's record is the answer: no look is out, and the next is
	// when the record lapses.
	r.answer(pkgtrailers.KindMovie, "uid-heat", "heat", pkgtrailers.Entry{State: pkgtrailers.StateNone, CheckedAt: now.Add(time.Minute)})
	res = r.plan(remediation.KindMovie, "heat", now.Add(2*time.Minute))
	assert.Empty(t, looks(res))
	assert.True(t, settled(res), "the look's slot is given back")
	assert.Equal(t, now.Add(time.Minute).Add(pkgtrailers.NoneRecheck), res.Due)
	res = r.plan(remediation.KindMovie, "heat", now.Add(pkgtrailers.NoneRecheck+time.Hour))
	require.Len(t, looks(res), 1, "the decision has lapsed")
	assert.NotEqual(t, look.Publish.MsgID, looks(res)[0].Publish.MsgID)

	// What is asked nothing.
	res = r.plan(remediation.KindMovie, "unwanted", now)
	assert.Empty(t, looks(res))
	assert.True(t, res.Due.IsZero(), "an item no trailer is kept for has no timer")
	for _, name := range []string{"unresolved", "rootless"} {
		res = r.plan(remediation.KindMovie, name, now)
		assert.Empty(t, looks(res), name)
		assert.Equal(t, now.Add(trailerplan.Unready), res.Due, "%s is planned again soon: what it waits for wakes nothing", name)
	}
	var heat catalogv1.Movie
	require.NoError(t, r.api.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "heat"}, &heat))
	heat.DeletionTimestamp = ptr.To(metav1.NewTime(now))
	res, err := r.stage.Plan(t.Context(), nil, &remediation.ItemView{Key: remediation.Key{Kind: remediation.KindMovie, Namespace: ns, Name: "heat"}, Item: &heat, Now: metav1.NewTime(now)})
	require.NoError(t, err)
	assert.Empty(t, res.Effects)
	assert.False(t, r.stage.Applies(remediation.KindEpisode))
	assert.True(t, r.stage.Applies(remediation.KindSeries))

	// The record names its item in the form the stage's source reads, so
	// the answer wakes the item.
	raw, err := r.bus.KV(events.BucketTrailers).Get(t.Context(), pkgtrailers.Key(pkgtrailers.KindMovie, "uid-heat"))
	require.NoError(t, err)
	item, state, ok := recordsource.ItemHeaderDecoder(raw.Value)
	require.True(t, ok)
	assert.Equal(t, schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: ns, Name: "heat", UID: "uid-heat"}}, item)
	assert.Equal(t, string(pkgtrailers.StateNone), state)
	sources, err := r.stage.Sources(nil)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	assert.Equal(t, "S42/"+events.BucketTrailers, sources[0].Name)
}

// TestGoneItemsTrailersAreAskedToBeRemoved (§7.2): an item that is deleted
// is passed by no stage, so the leader compares the records with the
// library and asks the agent to remove each one whose item is gone, with
// every root folder's path; a library that reads as empty asks nothing.
func TestGoneItemsTrailersAreAskedToBeRemoved(t *testing.T) {
	r := newRig(t,
		&catalogv1.RootFolder{ObjectMeta: metav1.ObjectMeta{Name: "tv", Namespace: ns}, Spec: catalogv1.RootFolderSpec{Path: "/data/media/tv"}},
		&catalogv1.RootFolder{ObjectMeta: metav1.ObjectMeta{Name: "movies", Namespace: ns}, Spec: catalogv1.RootFolderSpec{Path: "/data/media/movies"}},
		movie("heat", "uid-heat", true, nil),
		&catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Name: "the-wire", Namespace: ns, UID: "uid-wire"}},
	)
	for _, key := range []struct{ kind, uid string }{
		{pkgtrailers.KindMovie, "uid-heat"}, {pkgtrailers.KindSeries, "uid-wire"}, {pkgtrailers.KindMovie, "uid-gone"}, {pkgtrailers.KindSeries, "uid-gone"},
	} {
		r.answer(key.kind, key.uid, "x", pkgtrailers.Entry{State: pkgtrailers.StateReady, CheckedAt: now})
	}
	var mu sync.Mutex
	var got []schema.TrailerForgetTask
	spec, ok := events.Default().ForSingleNode().Consumer(events.ConsumerTrailers)
	require.True(t, ok)
	stop, err := r.bus.Subscribe(t.Context(), spec.Subscription(), func(_ context.Context, m events.Message) error {
		var task schema.TrailerForgetTask
		if err := schema.Decode(m.Envelope().Schema, m.Envelope().Data, &task); err != nil {
			return err
		}
		mu.Lock()
		got = append(got, task)
		mu.Unlock()
		return nil
	})
	require.NoError(t, err)
	t.Cleanup(stop)

	f := &trailers.Forgetter{Reader: r.api, Bus: r.bus, Namespace: ns, Now: func() time.Time { return now }}
	n, err := f.Pass(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 2 }, 10*time.Second, 5*time.Millisecond)
	roots := []string{"/data/media/movies", "/data/media/tv"}
	assert.ElementsMatch(t, []schema.TrailerForgetTask{{Key: "movie.uid-gone", Roots: roots}, {Key: "series.uid-gone", Roots: roots}}, got)
	assert.True(t, f.NeedLeaderElection(), "one process asks")

	// Asked again within the hour: the same removals, absorbed.
	_, err = f.Pass(t.Context())
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	assert.Len(t, got, 2)
	mu.Unlock()

	// A library that reads as empty removes nothing.
	empty := newRig(t)
	empty.answer(pkgtrailers.KindMovie, "uid-heat", "heat", pkgtrailers.Entry{State: pkgtrailers.StateReady, CheckedAt: now})
	n, err = (&trailers.Forgetter{Reader: empty.api, Bus: empty.bus, Namespace: ns, Now: func() time.Time { return now }}).Pass(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n)
}
