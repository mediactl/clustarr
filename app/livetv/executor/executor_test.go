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

package executor_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/app/livetv/executor"
	"github.com/mediactl/clustarr/app/livetv/tuner"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/records"
)

const (
	uid   = "0b0e7c6a-6d0e-4b58-9f0a-5a0c7c0f3d11"
	wait  = 5 * time.Second
	every = 5 * time.Millisecond
)

var (
	key      = types.NamespacedName{Namespace: "media", Name: "argon"}
	provider = schema.Ref{Namespace: "media", Name: "argon", UID: uid}
)

// fakeTuner records what the executor asks of the tuner.
type fakeTuner struct {
	mu sync.Mutex
	// slow is a tuner whose render of a plan lands only when the test says
	// (render): Apply does not name the plan in the snapshot.
	slow    bool
	applied []tuner.Config
	removed []types.NamespacedName
	snaps   map[types.NamespacedName]tuner.Snapshot
}

func (f *fakeTuner) Apply(c tuner.Config) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, c)
	if f.snaps == nil {
		f.snaps = map[types.NamespacedName]tuner.Snapshot{}
	}
	// A render of the plan, at once, unless the tuner is slow.
	s := f.snaps[c.Key]
	if !f.slow {
		s.Plan = c.Plan
	}
	f.snaps[c.Key] = s
}

func (f *fakeTuner) Remove(k types.NamespacedName) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, k)
	delete(f.snaps, k)
}

func (f *fakeTuner) Snapshot(k types.NamespacedName) (tuner.Snapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.snaps[k]
	return s, ok
}

func (f *fakeTuner) set(k types.NamespacedName, edit func(*tuner.Snapshot)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.snaps[k]
	edit(&s)
	f.snaps[k] = s
}

func (f *fakeTuner) configs() []tuner.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tuner.Config(nil), f.applied...)
}

func (f *fakeTuner) gone() []types.NamespacedName {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]types.NamespacedName(nil), f.removed...)
}

// secretStore is a namespace's Secrets by name, counting each read.
type secretStore struct {
	mu    sync.Mutex
	data  map[string]map[string][]byte
	reads int
}

func (s *secretStore) get(_ context.Context, namespace, name string) (map[string][]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	d, ok := s.data[namespace+"/"+name]
	switch {
	case !ok:
		return nil, tunerconfig.ErrSecretNotFound
	case d == nil:
		return nil, errors.New("the apiserver is away")
	}
	return d, nil
}

func (s *secretStore) put(name, username, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data["media/"+name] = map[string][]byte{"username": []byte(username), "password": []byte(password)}
}

func (s *secretStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

type rig struct {
	bus     *membus.Bus
	planner *tunerconfig.Planner
	status  *records.Reader[*livetvstatus.Record]
	tuner   *fakeTuner
	secrets *secretStore
	run     *executor.Runner
	clock   atomic.Int64 // UnixNano; the executor's Now
	// emptyGrace is the executor's EmptyGrace; zero is its two minutes.
	emptyGrace time.Duration
}

func newRig(t *testing.T) *rig {
	t.Helper()
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	g := &rig{
		bus:     bus,
		planner: &tunerconfig.Planner{W: records.NewWriter(bus.KV(events.BucketLiveTVPlans), tunerconfig.PlanSpec(), "manager-0", "v-test")},
		status:  records.NewReader(bus.KV(events.BucketLiveTVStatus), livetvstatus.Spec()),
		tuner:   &fakeTuner{},
		secrets: &secretStore{data: map[string]map[string][]byte{}},
	}
	g.clock.Store(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC).UnixNano())
	g.secrets.put("account", "viewer", "hunter2")
	g.secrets.data["media/plex"] = map[string][]byte{"token": []byte("plex-token")}
	return g
}

// start runs an executor as its command wires one, until the test ends.
func (g *rig) start(t *testing.T) {
	t.Helper()
	g.run = &executor.Runner{
		Plans: g.bus.KV(events.BucketLiveTVPlans), Secrets: g.secrets.get, Tuner: g.tuner,
		Status: &livetvstatus.Publisher{W: records.NewWriter(g.bus.KV(events.BucketLiveTVStatus), livetvstatus.Spec(), "livetv-0", "v-test")},
		Retry:  20 * time.Millisecond, MaxRetry: 40 * time.Millisecond, Reread: time.Minute,
		EmptyGrace: g.emptyGrace,
		Now:        func() time.Time { return time.Unix(0, g.clock.Load()).UTC() },
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- g.run.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	select {
	case <-g.run.Synced():
	case <-time.After(wait):
		t.Fatal("the executor never held the plans on record")
	}
}

func config(name string) tunerconfig.Config {
	return tunerconfig.Config{
		Key: types.NamespacedName{Namespace: "media", Name: name}, Type: "Xtream", Server: "https://panel.example",
		Every:    time.Hour,
		Blocks:   []tunerconfig.BlockConfig{{Start: "1", DeviceID: "c1u57a22", Numbers: []string{"1"}}},
		Channels: []tunerconfig.ChannelConfig{{Object: name + "-news", Key: "100", Number: "1", Active: true}},
		Plex:     &tunerconfig.PlexConfig{LineupID: "lineup-a"},
	}
}

func refs(account string) tunerconfig.SecretRefs {
	return tunerconfig.SecretRefs{
		Namespace: "media", Account: &tunerconfig.KeyRef{Name: account, Version: "1"},
		PlexGuide: &tunerconfig.KeyRef{Name: "plex", Key: "token", Version: "1"},
	}
}

func (g *rig) plan(t *testing.T, c tunerconfig.Config, r tunerconfig.SecretRefs) string {
	t.Helper()
	digest, _, err := g.planner.Publish(t.Context(), schema.Ref{Namespace: c.Key.Namespace, Name: c.Key.Name, UID: uid}, c, r)
	require.NoError(t, err)
	return digest
}

func (g *rig) record(t *testing.T) (livetvstatus.Record, bool) {
	t.Helper()
	rec, ok, err := livetvstatus.Read(t.Context(), g.status, uid)
	require.NoError(t, err)
	return rec, ok
}

// applied waits for the tuner to be given plan digest, and answers that
// Config.
func (g *rig) applied(t *testing.T, digest string) tuner.Config {
	t.Helper()
	var out tuner.Config
	require.Eventually(t, func() bool {
		for _, c := range g.tuner.configs() {
			if c.Plan == digest {
				out = c
				return true
			}
		}
		return false
	}, wait, every, "the plan was never applied")
	return out
}

func refusals(t *testing.T, reason string) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, metrics.LiveTVPlansRefusedTotal.WithLabelValues(reason).Write(&m))
	return m.GetCounter().GetValue()
}

// TestAPlanIsAppliedWithItsCredentials: the executor serves the Config the
// manager decided, whole, with the credentials it read itself, and says in
// its status record which plan it serves.
func TestAPlanIsAppliedWithItsCredentials(t *testing.T) {
	g := newRig(t)
	g.start(t)
	digest := g.plan(t, config("argon"), refs("account"))

	c := g.applied(t, digest)
	assert.Equal(t, "viewer", c.Username)
	assert.Equal(t, "hunter2", c.Password)
	require.NotNil(t, c.Plex)
	assert.Equal(t, "plex-token", c.Plex.Token)
	want := config("argon").WithCredentials(tunerconfig.Credentials{Username: "viewer", Password: "hunter2", PlexToken: "plex-token"})
	want.Plan = digest
	assert.Equal(t, tuner.Config(want), c, "the Config applied is not the Config planned")

	require.Eventually(t, func() bool {
		rec, ok := g.record(t)
		return ok && rec.Snapshot.Plan == digest && rec.PlanError == ""
	}, wait, every, "the status record never named the plan served")
}

// TestAWithdrawnPlanRemovesTheProvider: a provider deleted or disabled is
// no longer served.
func TestAWithdrawnPlanRemovesTheProvider(t *testing.T) {
	g := newRig(t)
	g.start(t)
	g.applied(t, g.plan(t, config("argon"), refs("account")))
	require.NoError(t, g.planner.Withdraw(t.Context(), key))
	require.Eventually(t, func() bool { return len(g.tuner.gone()) == 1 }, wait, every, "a withdrawn plan's provider is still served")
	assert.Equal(t, key, g.tuner.gone()[0])

	// Enabled again, it is served again.
	again := config("argon")
	again.Refresh = "again"
	g.applied(t, g.plan(t, again, refs("account")))
}

// TestASwappedAccountIsReadAtOnce (the plan's review focus 1): a provider
// pointed at another Secret is given that Secret's credentials with the
// plan that names it, and the old account's are in no Config after it.
// Falsify by keeping the credentials a provider was first read with.
func TestASwappedAccountIsReadAtOnce(t *testing.T) {
	g := newRig(t)
	g.secrets.put("other", "second-viewer", "second-password")
	g.start(t)
	first := g.plan(t, config("argon"), refs("account"))
	g.applied(t, first)

	second := g.plan(t, config("argon"), refs("other"))
	c := g.applied(t, second)
	assert.Equal(t, "second-viewer", c.Username)
	assert.Equal(t, "second-password", c.Password)
	seen := false
	for _, c := range g.tuner.configs() {
		if c.Plan == second {
			seen = true
		}
		if seen {
			assert.NotEqual(t, "hunter2", c.Password, "the old account was applied after the swap")
		}
	}
}

// TestAnUnreadableSecretKeepsWhatIsServed: a plan whose account cannot be
// read is not applied -- the provider keeps what it was served with -- and
// the status record says why, naming the Secret and no value; the read is
// tried again, and the plan applied once it answers. Falsify by applying a
// plan without its credentials, or by never trying again.
func TestAnUnreadableSecretKeepsWhatIsServed(t *testing.T) {
	g := newRig(t)
	g.start(t)
	first := g.plan(t, config("argon"), refs("account"))
	g.applied(t, first)
	before := refusals(t, "secret")

	second := g.plan(t, config("argon"), refs("missing"))
	require.Eventually(t, func() bool {
		rec, ok := g.record(t)
		return ok && rec.PlanError != ""
	}, wait, every, "a plan that could not be applied was not said")
	rec, _ := g.record(t)
	assert.Contains(t, rec.PlanError, "Secret media/missing does not exist")
	assert.NotContains(t, rec.PlanError, "hunter2")
	assert.Equal(t, first, rec.Snapshot.Plan, "the snapshot is of what is still served")
	for _, c := range g.tuner.configs() {
		assert.NotEqual(t, second, c.Plan, "a plan was applied without its credentials")
	}
	assert.Empty(t, g.tuner.gone(), "a provider whose Secret is away was taken off Plex")

	// The read is tried again, and again, while the Secret is away.
	tried := g.secrets.count()
	require.Eventually(t, func() bool { return g.secrets.count() >= tried+2 }, wait, every, "a refused plan's Secret was not read again")

	// The Secret arrives, and no new plan with it: the next try applies it.
	g.secrets.put("missing", "late-viewer", "late-password")
	c := g.applied(t, second)
	assert.Equal(t, "late-password", c.Password)
	require.Eventually(t, func() bool {
		rec, ok := g.record(t)
		return ok && rec.PlanError == "" && rec.Snapshot.Plan == second
	}, wait, every, "the refusal was never cleared")
	assert.InDelta(t, before+1, refusals(t, "secret"), 0, "a refusal is counted once per plan, however often it is tried")
}

// TestAPlanOfAnotherVersionIsRefused: an executor older than the manager
// keeps serving the last plan it could read and says so. Falsify by applying
// what Decode refused.
func TestAPlanOfAnotherVersionIsRefused(t *testing.T) {
	g := newRig(t)
	g.start(t)
	first := g.plan(t, config("argon"), refs("account"))
	g.applied(t, first)
	before := refusals(t, "version")

	next, err := tunerconfig.Encode(provider, config("argon"), refs("account"))
	require.NoError(t, err)
	next.Version, next.Seq = tunerconfig.PlanVersion+1, time.Now().Add(time.Hour).UnixMilli()
	w := records.NewWriter(g.bus.KV(events.BucketLiveTVPlans), tunerconfig.PlanSpec(), "manager-1", "v-next")
	_, err = w.Write(t.Context(), tunerconfig.PlanKey(key), next)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		rec, ok := g.record(t)
		return ok && rec.PlanError != ""
	}, wait, every, "a plan of a version it does not read was not said")
	rec, _ := g.record(t)
	assert.Contains(t, rec.PlanError, "version")
	assert.Equal(t, first, rec.Snapshot.Plan)
	assert.Len(t, g.tuner.configs(), 1, "a plan it could not read was applied")
	assert.Empty(t, g.tuner.gone())
	assert.InDelta(t, before+1, refusals(t, "version"), 0)
}

// TestARestartedExecutorAppliesEveryPlanOnRecord: the plans written while
// no executor ran are served by the time it says it holds the bucket.
func TestARestartedExecutorAppliesEveryPlanOnRecord(t *testing.T) {
	g := newRig(t)
	a := g.plan(t, config("argon"), refs("account"))
	other := config("talos")
	b, _, err := g.planner.Publish(t.Context(), schema.Ref{Namespace: "media", Name: "talos", UID: "7d1b8f6e-52a4-4a8e-8f0e-3f1f6f3f9a20"}, other, refs("account"))
	require.NoError(t, err)
	require.NoError(t, g.planner.Withdraw(t.Context(), types.NamespacedName{Namespace: "media", Name: "talos"}))
	c, _, err := g.planner.Publish(t.Context(), schema.Ref{Namespace: "media", Name: "xenon", UID: "3c2a1f6e-52a4-4a8e-8f0e-3f1f6f3f9a21"}, config("xenon"), refs("account"))
	require.NoError(t, err)

	g.start(t) // returns once the executor holds the bucket
	plans := map[string]bool{}
	for _, cfg := range g.tuner.configs() {
		plans[cfg.Plan] = true
	}
	assert.True(t, plans[a] && plans[c], "a plan on record was not applied before the executor said it held them")
	assert.False(t, plans[b], "a withdrawn plan was applied")
}

// TestATunersChangeIsPublished: what the tuner says changed -- a stream
// starting, a render ending -- reaches the provider's status record.
func TestATunersChangeIsPublished(t *testing.T) {
	g := newRig(t)
	g.start(t)
	digest := g.plan(t, config("argon"), refs("account"))
	g.applied(t, digest)

	g.tuner.set(key, func(s *tuner.Snapshot) {
		s.TunersInUse, s.PlaylistFetched = 1, true
		s.Blocks = []tuner.BlockState{{Start: "1", DeviceID: "c1u57a22", LineupHash: "aa"}}
	})
	g.run.Changed(key)
	require.Eventually(t, func() bool {
		rec, ok := g.record(t)
		return ok && rec.Snapshot.TunersInUse == 1
	}, wait, every, "a tuner's change never reached the status record")
	rec, _ := g.record(t)
	assert.Equal(t, "aa", rec.Snapshot.Blocks[0].LineupHash)
	assert.Equal(t, schema.ItemRef{Kind: livetvstatus.Kind, Ref: provider}, *rec.Item)

	// A provider the executor does not serve has nothing to publish.
	g.run.Changed(types.NamespacedName{Namespace: "media", Name: "nobody"})
}

// TestAnAuthFailureReadsTheSecretAgain: a Secret rewritten in place reaches
// the tuner when its upstream refuses the old credentials, and a panel that
// keeps refusing does not have the Secret read at every refusal. Falsify by
// ignoring the refusal, or by reading at each one.
func TestAnAuthFailureReadsTheSecretAgain(t *testing.T) {
	g := newRig(t)
	g.start(t)
	digest := g.plan(t, config("argon"), refs("account"))
	g.applied(t, digest)
	reads := g.secrets.count()

	// Too soon after the plan's own read: nothing is read.
	g.run.AuthFailed(key)
	g.run.Changed(key)
	require.Never(t, func() bool { return g.secrets.count() > reads }, 100*time.Millisecond, every, "a refusal right after a read read the Secret again")

	g.secrets.put("account", "viewer", "rotated")
	g.clock.Add(int64(2 * time.Minute))
	g.run.AuthFailed(key)
	require.Eventually(t, func() bool {
		cs := g.tuner.configs()
		return cs[len(cs)-1].Password == "rotated"
	}, wait, every, "a refused account's Secret was not read again")
	cs := g.tuner.configs()
	assert.Equal(t, digest, cs[len(cs)-1].Plan, "the plan is the same one")
}

// TestASecretsVersionAloneIsAPlanServedAtOnce (the architect, 2026-12-02):
// a Secret's resourceVersion moves on any touch of its metadata, so a plan
// may differ from the one before in that alone. The executor reads the
// Secret again and gives the tuner the same Config under the new plan,
// which the tuner serves already; the status record names the new plan, or
// the provider controller would wait for a render nothing asks for.
func TestASecretsVersionAloneIsAPlanServedAtOnce(t *testing.T) {
	g := newRig(t)
	g.start(t)
	first := g.plan(t, config("argon"), refs("account"))
	was := g.applied(t, first)

	touched := refs("account")
	touched.Account = &tunerconfig.KeyRef{Name: "account", Version: "2"}
	second := g.plan(t, config("argon"), touched)
	require.NotEqual(t, first, second)
	is := g.applied(t, second)
	was.Plan, is.Plan = "", ""
	assert.Equal(t, was, is, "the Config under the new plan is not the Config before")
	require.Eventually(t, func() bool {
		rec, ok := g.record(t)
		return ok && rec.Snapshot.Plan == second
	}, wait, every, "the status record never named the plan that changed nothing served")
}

// TestASecretThatDoesNotAnswerHoldsNoOtherProvider (the architect,
// 2026-12-02): plans are applied one at a time, so a Secret read that never
// returns would hold every provider's plan behind it, and an executor that
// starts while the apiserver is slow would never say it holds the plans.
// Each read is bounded: the provider whose Secret does not answer is refused
// and tried again, and the next provider is served. Falsify by reading
// without a bound.
func TestASecretThatDoesNotAnswerHoldsNoOtherProvider(t *testing.T) {
	g := newRig(t)
	slow := g.plan(t, config("argon"), refs("slow"))
	fine, _, err := g.planner.Publish(t.Context(), schema.Ref{Namespace: "media", Name: "xenon", UID: "3c2a1f6e-52a4-4a8e-8f0e-3f1f6f3f9a21"}, config("xenon"), refs("account"))
	require.NoError(t, err)

	get := g.secrets.get
	g.run = &executor.Runner{
		Plans: g.bus.KV(events.BucketLiveTVPlans), Tuner: g.tuner,
		Secrets: func(ctx context.Context, namespace, name string) (map[string][]byte, error) {
			if name == "slow" {
				<-ctx.Done() // an apiserver that never answers
				return nil, ctx.Err()
			}
			return get(ctx, namespace, name)
		},
		Status:        &livetvstatus.Publisher{W: records.NewWriter(g.bus.KV(events.BucketLiveTVStatus), livetvstatus.Spec(), "livetv-0", "v-test")},
		SecretTimeout: 50 * time.Millisecond, Retry: time.Hour,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- g.run.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	select {
	case <-g.run.Synced():
	case <-time.After(wait):
		t.Fatal("a Secret that does not answer kept the executor from holding the plans")
	}
	g.applied(t, fine)
	for _, c := range g.tuner.configs() {
		assert.NotEqual(t, slow, c.Plan, "a plan was applied without its Secret")
	}
	require.Eventually(t, func() bool {
		rec, ok := g.record(t)
		return ok && rec.PlanError != ""
	}, wait, every, "the provider whose Secret does not answer was not said to be unserved")
}

// TestTheExecutorIsStartedOnlyOnceItServesWhatWasOnRecord (the architect's
// bar, 2026-12-02: no device a provider's status names answers 404): the
// pod takes Plex's requests once the tuner has rendered every plan that was
// on record, not when it has merely read them -- between the two a
// published device is unknown to the tuner. A plan it refused holds nothing
// back, and a plan that changes later never takes the pod out of the
// Service again. Falsify by starting at Synced.
func TestTheExecutorIsStartedOnlyOnceItServesWhatWasOnRecord(t *testing.T) {
	g := newRig(t)
	g.tuner.slow = true
	served := g.plan(t, config("argon"), refs("account"))
	_, _, err := g.planner.Publish(t.Context(), schema.Ref{Namespace: "media", Name: "xenon", UID: "3c2a1f6e-52a4-4a8e-8f0e-3f1f6f3f9a21"}, config("xenon"), refs("missing"))
	require.NoError(t, err)
	g.start(t) // the plans are held
	started := func() bool {
		select {
		case <-g.run.Started():
			return true
		default:
			return false
		}
	}
	g.applied(t, served)
	require.Never(t, started, 150*time.Millisecond, every, "started before the tuner rendered the plan on record")

	// The render lands, and the tuner says so.
	g.tuner.set(key, func(s *tuner.Snapshot) { s.Plan = served })
	g.run.Changed(key)
	require.Eventually(t, started, wait, every, "never started, though every applied plan is rendered (the refused one holds nothing back)")

	// A later plan is served by the render before it until its own lands.
	next := config("argon")
	next.Refresh = "again"
	g.applied(t, g.plan(t, next, refs("account")))
	assert.True(t, started(), "a plan that changed took the executor out of the Service")
}

// TestAnExecutorWithNoPlanOnRecordWaitsForOne: the first executor a cluster
// runs starts before the manager that writes its plans, and the providers'
// statuses already name devices. Answering 404 for them is worse than not
// answering, which is what the tuner being away has always been, so an
// executor that finds nothing on record does not say it has started until a
// plan arrives and is rendered, or its grace ends (a cluster with no
// provider has none coming). Falsify by starting at once on an empty bucket.
func TestAnExecutorWithNoPlanOnRecordWaitsForOne(t *testing.T) {
	started := func(g *rig) func() bool {
		return func() bool {
			select {
			case <-g.run.Started():
				return true
			default:
				return false
			}
		}
	}
	g := newRig(t)
	g.emptyGrace = time.Hour
	g.start(t)
	require.Never(t, started(g), 150*time.Millisecond, every, "started with nothing on record, before any manager could write")
	g.applied(t, g.plan(t, config("argon"), refs("account")))
	require.Eventually(t, started(g), wait, every, "never started, though the plan that arrived is served")

	// A cluster with no provider: nothing is coming, and the grace ends.
	none := newRig(t)
	none.emptyGrace = 100 * time.Millisecond
	none.start(t)
	assert.False(t, started(none)(), "started before its grace")
	require.Eventually(t, started(none), wait, every, "an executor with no provider never started")
}
