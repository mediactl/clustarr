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

package manager

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/test/starttest"
)

// replayPure is every source of a library kind's watch that a start's
// replay dry-runs: its handler's Create is declared to do nothing but name
// keys from the object as it stands (remediation.Pure). Adding a name here
// is a claim a reviewer checks: the handler's Create reads, and adds keys,
// and nothing else -- no book, ledger or wake told, nothing written.
var replayPure = []string{
	"Album: S12/Album", "Album: own/Album", "Album: own/Album",
	"Audiobook: S12/Audiobook", "Audiobook: own/Audiobook", "Audiobook: own/Audiobook",
	"Book: S12/Book", "Book: own/Book", "Book: own/Book", "Book: own/Book",
	"Episode: S3'/Episode", "Episode: own/Episode", "Episode: own/Episode",
	"Issue: S12/Issue", "Issue: own/Issue", "Issue: own/Issue",
	"MediaFile: S1", "MediaFile: S1/items",
}

// replayUndeclared is the rest: sources of a library kind's watch that a
// replay does not run, by name. At a replay their keys are the ones their
// objects' events last woke (the stored refs), which costs wakes and
// loses none. A source lands here by default; it moves to replayPure only
// with its declaration. (A name twice is two kinds' watches of the one
// kind: an Album's own, and its Artist's.)
var replayUndeclared = []string{
	"Album: S32/Album", "Album: intent/Album",
	"Audiobook: S32/Audiobook", "Audiobook: intent/Audiobook",
	"Book: S32/Book", "Book: intent/Book",
	"Episode: S32/Episode",
	"Issue: S32/Issue",
	"MediaFile: S12/MediaFile",
}

// TestEveryReplaySourceIsListed holds the two lists to what the manager
// registers (the resumable-reconcile design §9): a new source of a library
// kind's watch is listed by name, on the side its handler was declared.
func TestEveryReplaySourceIsListed(t *testing.T) {
	env := starttest.StartEnv(t)
	o := testOptions()
	o.Autoscale = false
	var loop *remediation.Reconciler
	o.loop = func(r *remediation.Reconciler) { loop = r }
	mgr, err := newManager(t, env.Config, o)
	require.NoError(t, err)
	_, err = register(t.Context(), newRecordingManager(mgr), membus.New(clockwork.NewRealClock()), o, dubs.NewIndex())
	require.NoError(t, err)
	require.NotNil(t, loop, "the loop was not handed over")
	pure, undeclared := loop.ReplaySources()
	require.NotEmpty(t, pure, "the loop reported no source a replay runs")
	assert.Equal(t, replayPure, pure, "the sources a replay dry-runs are not the listed ones: a handler declared pure is listed here once its Create is seen to do nothing but name keys")
	assert.Equal(t, replayUndeclared, undeclared, "the sources a replay does not run are not the listed ones: list a new source of a library kind's watch here")
}

// guard is what a dry run may not touch: while it is armed every call on
// the bus, on a bucket or object store the bus handed out, and every write
// through the manager's client, fails the test. Reads through the client
// are what a map function is for.
type guard struct {
	mu      sync.Mutex
	armed   bool
	touched []string
	buses   []*busHolder
	kvs     []*kvHolder
	stores  []*storeHolder
}

// The holders embed the real thing; arming sets it nil, so any method at
// all called through one panics, which the dry run's caller records. The
// bus's is the in-memory bus itself, with every interface register asks a
// bus for.
type (
	busHolder   struct{ *membus.Bus }
	kvHolder    struct{ events.KV }
	storeHolder struct{ events.ObjectStore }
)

type guardedBus struct {
	*busHolder
	g    *guard
	real *membus.Bus
}

func (g *guard) bus(real *membus.Bus) *guardedBus {
	h := &busHolder{Bus: real}
	g.buses = append(g.buses, h)
	return &guardedBus{busHolder: h, g: g, real: real}
}

func (b *guardedBus) KV(bucket string) events.KV {
	b.g.mu.Lock()
	defer b.g.mu.Unlock()
	if b.g.armed {
		b.g.touched = append(b.g.touched, "bus.KV("+bucket+")")
	}
	h := &kvHolder{KV: b.real.KV(bucket)}
	b.g.kvs = append(b.g.kvs, h)
	return h
}

func (b *guardedBus) ObjectStore(bucket string) events.ObjectStore {
	b.g.mu.Lock()
	defer b.g.mu.Unlock()
	if b.g.armed {
		b.g.touched = append(b.g.touched, "bus.ObjectStore("+bucket+")")
	}
	h := &storeHolder{ObjectStore: b.real.ObjectStore(bucket)}
	b.g.stores = append(b.g.stores, h)
	return h
}

// during runs fn with the guard armed and returns what it touched: a
// recorded call, or the panic of a call on something set nil.
func (g *guard) during(fn func()) (touched []string) {
	g.mu.Lock()
	g.armed, g.touched = true, nil
	type saved struct {
		bus    []*membus.Bus
		kvs    []events.KV
		stores []events.ObjectStore
	}
	var was saved
	for _, h := range g.buses {
		was.bus = append(was.bus, h.Bus)
		h.Bus = nil
	}
	for _, h := range g.kvs {
		was.kvs = append(was.kvs, h.KV)
		h.KV = nil
	}
	for _, h := range g.stores {
		was.stores = append(was.stores, h.ObjectStore)
		h.ObjectStore = nil
	}
	g.mu.Unlock()
	defer func() {
		r := recover()
		g.mu.Lock()
		defer g.mu.Unlock()
		for i, h := range g.buses {
			h.Bus = was.bus[i]
		}
		for i, h := range g.kvs {
			h.KV = was.kvs[i]
		}
		for i, h := range g.stores {
			h.ObjectStore = was.stores[i]
		}
		g.armed = false
		touched = g.touched
		if r != nil {
			touched = append(touched, fmt.Sprintf("a call on the bus or one of its stores: %v", r))
		}
	}()
	fn()
	return nil
}

func (g *guard) wrote(what string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.armed {
		g.touched = append(g.touched, what)
	}
	return nil
}

// guardedClient is the manager's client with its writes told to the guard.
type guardedClient struct {
	client.Client
	g *guard
}

func (c guardedClient) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	_ = c.g.wrote("client.Create")
	return c.Client.Create(ctx, o, opts...)
}

func (c guardedClient) Update(ctx context.Context, o client.Object, opts ...client.UpdateOption) error {
	_ = c.g.wrote("client.Update")
	return c.Client.Update(ctx, o, opts...)
}

func (c guardedClient) Patch(ctx context.Context, o client.Object, p client.Patch, opts ...client.PatchOption) error {
	_ = c.g.wrote("client.Patch")
	return c.Client.Patch(ctx, o, p, opts...)
}

func (c guardedClient) Apply(ctx context.Context, o runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
	_ = c.g.wrote("client.Apply")
	return c.Client.Apply(ctx, o, opts...)
}

func (c guardedClient) Delete(ctx context.Context, o client.Object, opts ...client.DeleteOption) error {
	_ = c.g.wrote("client.Delete")
	return c.Client.Delete(ctx, o, opts...)
}

func (c guardedClient) DeleteAllOf(ctx context.Context, o client.Object, opts ...client.DeleteAllOfOption) error {
	_ = c.g.wrote("client.DeleteAllOf")
	return c.Client.DeleteAllOf(ctx, o, opts...)
}

func (c guardedClient) Status() client.SubResourceWriter {
	_ = c.g.wrote("client.Status()")
	return c.Client.Status()
}

func (c guardedClient) SubResource(sub string) client.SubResourceClient {
	_ = c.g.wrote("client.SubResource(" + sub + ")")
	return c.Client.SubResource(sub)
}

func named(ns, name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: ns, Name: name} }

// guardedManager hands every registrant the guarded client.
type guardedManager struct {
	ctrl.Manager
	c client.Client
}

func (m guardedManager) GetClient() client.Client { return m.c }

// TestAReplaysDryRunOnlyNamesKeys runs an object of every library kind
// through its kind's sources as a start's replay does, on the manager as
// register builds it: the declared-pure handlers name keys -- reading what
// they must through the cache -- and touch nothing else. No call reaches
// the bus or a store it handed out, nothing is written through the
// manager's client, and nothing is queued (the resumable-reconcile design
// §9, "dry mode is pure").
func TestAReplaysDryRunOnlyNamesKeys(t *testing.T) {
	env := starttest.StartEnv(t)
	o := testOptions()
	o.Autoscale = false
	var loop *remediation.Reconciler
	o.loop = func(r *remediation.Reconciler) { loop = r }
	mgr, err := newManager(t, env.Config, o)
	require.NoError(t, err)
	g := &guard{}
	_, err = register(t.Context(), guardedManager{Manager: mgr, c: guardedClient{Client: mgr.GetClient(), g: g}},
		g.bus(membus.New(clockwork.NewRealClock())), o, dubs.NewIndex())
	require.NoError(t, err)
	require.NotNil(t, loop)

	// A movie with a file, and a series with an episode and its file.
	ctx := t.Context()
	admin, err := librarytest.NewClient(env.Config, client.Options{Scheme: mgr.GetScheme()})
	require.NoError(t, err)
	const ns = "replay-dry"
	remediationtest.MustNamespace(t, ctx, admin, ns)
	remediationtest.MustQualityProfile(t, ctx, admin, "hd")
	remediationtest.MustMovie(t, ctx, admin, ns, "heat", "hd")
	remediationtest.MustSeries(t, ctx, admin, ns, "show", "hd")
	remediationtest.MustEpisode(t, ctx, admin, ns, "show-s01e01", "show", 1, 1)
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	remediationtest.ImportCreatesMediaFileFor(t, ctx, admin, ns, "heat-file", commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"},
		"/data/movies/Heat (1995)/Heat (1995).mkv", 1000, at, remediationtest.Bluray1080p)
	remediationtest.ImportCreatesMediaFileFor(t, ctx, admin, ns, "show-file", commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "show-s01e01"},
		"/data/tv/Show/Season 01/Show - S01E01.mkv", 1000, at, remediationtest.Bluray1080p)

	// The cache alone: the map functions read through it, and no controller
	// runs to use the bus meanwhile.
	go func() { _ = mgr.GetCache().Start(ctx) }()
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))
	read := func(o client.Object, name string) client.Object {
		require.Eventually(t, func() bool {
			return mgr.GetClient().Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, o) == nil
		}, 30*time.Second, 50*time.Millisecond, "the cache never held %s", name)
		return o
	}
	objects := []client.Object{
		read(&catalogv1alpha1.MediaFile{}, "heat-file"),
		read(&catalogv1alpha1.MediaFile{}, "show-file"),
		read(&catalogv1alpha1.Episode{}, "show-s01e01"),
		// The kinds with nothing stored: their sources run all the same.
		&catalogv1alpha1.Album{ObjectMeta: named(ns, "album")},
		&catalogv1alpha1.Book{ObjectMeta: named(ns, "book")},
		&catalogv1alpha1.Audiobook{ObjectMeta: named(ns, "audiobook")},
		&catalogv1alpha1.Issue{ObjectMeta: named(ns, "issue")},
	}
	got := map[string][]remediation.Key{}
	for _, obj := range objects {
		var (
			keys    []remediation.Key
			watched bool
		)
		touched := g.during(func() { keys, watched = loop.DryRun(ctx, obj) })
		assert.True(t, watched, "%T is not a kind the loop watches as rows", obj)
		assert.Empty(t, touched, "the dry run of %T %s touched something besides the keys it named", obj, obj.GetName())
		got[obj.GetName()] = keys
	}
	key := func(kind remediation.KeyKind, name string) remediation.Key {
		return remediation.Key{Kind: kind, Namespace: ns, Name: name}
	}
	// The reads worked: a file names itself and its item; an episode its
	// file (through the cache's index) and its series.
	assert.Contains(t, got["heat-file"], key(remediation.KindMediaFile, "heat-file"))
	assert.Contains(t, got["heat-file"], key(remediation.KindMovie, "heat"))
	assert.Contains(t, got["show-file"], key(remediation.KindEpisode, "show-s01e01"))
	assert.Contains(t, got["show-s01e01"], key(remediation.KindMediaFile, "show-file"))
	assert.Contains(t, got["show-s01e01"], key(remediation.KindSeries, "show"))
}
