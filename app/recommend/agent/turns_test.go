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

package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// turnModel is a model behind harness.Model that picks the first titles the
// answer's schema allows, or fails as told.
type turnModel struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (m *turnModel) Chat(_ context.Context, req llm.Chat) (llm.Answer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.err != nil {
		return llm.Answer{}, m.err
	}
	if req.ToolChoice != "none" {
		return llm.Answer{}, nil
	}
	enum := req.Schema["properties"].(map[string]any)["top"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"].([]string)
	var top []map[string]any
	for _, id := range enum[:2] {
		top = append(top, map[string]any{"id": id, "reason": "Quiet wonder.", "basis": []string{}})
	}
	b, _ := json.Marshal(map[string]any{"top": top, "notes": []any{}, "passed": []any{}})
	return llm.Answer{Content: string(b)}, nil
}

type turnRig struct {
	clock *clockwork.FakeClock
	bus   *membus.Bus
	model *turnModel
	picks events.KV
	mem   memory.Store
}

func turnNew(t *testing.T, model *turnModel, settle ...func(context.Context, recommend.Settle) error) *turnRig {
	t.Helper()
	r := &turnRig{clock: clockwork.NewFakeClockAt(rt.Now), model: model}
	r.bus = membus.New(r.clock)
	require.NoError(t, r.bus.Ensure(t.Context(), events.Default()))
	r.picks = r.bus.KV(events.BucketRecommend)
	r.mem = memory.Store{KV: r.bus.KV(events.BucketRecommendMemory)}
	h := &harness.Harness{
		Model: model, ModelName: "qwen", Profiles: settleProfiles{rt.Profile(false, nil, rt.Loved()...)},
		Gateway: nil, Memory: r.mem, Signals: r.bus.KV(events.BucketRecommendSignals), Picks: r.picks, Clock: r.clock.Now,
	}
	spec, ok := events.Default().Consumer(events.ConsumerRecommend)
	require.True(t, ok)
	turns := &agent.Turns{Harness: h, MaxDeliver: spec.MaxDeliver}
	if len(settle) > 0 {
		turns.Settle = settle[0]
	}
	stop, err := r.bus.Subscribe(t.Context(), spec.Subscription(), turns.Handle)
	require.NoError(t, err)
	t.Cleanup(stop)
	return r
}

func (r *turnRig) publish(t *testing.T, p schema.Payload) {
	t.Helper()
	name, data, err := schema.Encode(p)
	require.NoError(t, err)
	_, err = r.bus.Publish(t.Context(), events.WorkRecommendTurnSubject(fmt.Sprint(rt.Account)), &events.Envelope{
		ID: fmt.Sprintf("turn-%d", r.clock.Now().UnixNano()), Type: "catalog.RecommendTurnTask", Schema: name, Source: "test", Key: "k", Time: r.clock.Now(), Data: data,
	})
	require.NoError(t, err)
}

func (r *turnRig) read(uid string) (recommend.Picks, bool) {
	e, err := r.picks.Get(context.Background(), uid)
	if errors.Is(err, events.ErrKeyNotFound) {
		return recommend.Picks{}, false
	}
	var p recommend.Picks
	_ = json.Unmarshal(e.Value, &p)
	return p, err == nil
}

func turnTask(kind string) schema.RecommendTurnTask {
	return schema.RecommendTurnTask{
		Account: rt.Account, Kind: kind, Collections: []recommend.Declared{rt.Declared(1, 2)}, Reasons: []string{"test"},
	}
}

func TestATurnTaskOnTheBusRunsTheHarnessAndWritesThePicks(t *testing.T) {
	r := turnNew(t, &turnModel{})
	r.publish(t, turnTask(recommend.TurnRebuild))
	require.Eventually(t, func() bool {
		r.clock.Advance(time.Second) // the bus polls its consumers on its fake clock
		p, ok := r.read(rt.Declared(1, 2).UID)
		return ok && len(p.Picks) == 2
	}, 5*time.Second, 10*time.Millisecond)
	p, _ := r.read(rt.Declared(1, 2).UID)
	assert.Equal(t, "qwen", p.Model)
	assert.Equal(t, "Quiet wonder.", p.Picks[0].Reason)
	mem, _, err := r.mem.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	assert.Len(t, mem.Journal, 1)
}

// served publishes a good turn after a bad message and waits for its picks:
// the consumer is alive and went past the bad one without asking the model.
func (r *turnRig) served(t *testing.T) {
	t.Helper()
	r.publish(t, turnTask(recommend.TurnRebuild))
	require.Eventually(t, func() bool {
		r.clock.Advance(time.Second)
		p, ok := r.read(rt.Declared(1, 2).UID)
		return ok && len(p.Picks) == 2
	}, 5*time.Second, 10*time.Millisecond)
	r.clock.Advance(time.Hour)
	time.Sleep(50 * time.Millisecond)
	r.model.mu.Lock()
	defer r.model.mu.Unlock()
	assert.Equal(t, 2, r.model.calls, "the explore and the commit of the one good turn, nothing for the bad message, which is not redelivered")
}

func TestAnotherSchemaIsDiscardedAndAsksNoModel(t *testing.T) {
	r := turnNew(t, &turnModel{})
	name, data, err := schema.Encode(schema.RecommendTask{})
	require.NoError(t, err)
	_, err = r.bus.Publish(t.Context(), events.WorkRecommendTurnSubject(fmt.Sprint(rt.Account)), &events.Envelope{
		ID: "old", Type: "catalog.RecommendTask", Schema: name, Source: "test", Key: "k", Time: rt.Now, Data: data,
	})
	require.NoError(t, err)
	r.served(t)
}

func TestAnUndecodableTurnIsDiscarded(t *testing.T) {
	r := turnNew(t, &turnModel{})
	_, err := r.bus.Publish(t.Context(), events.WorkRecommendTurnSubject(fmt.Sprint(rt.Account)), &events.Envelope{
		ID: "bad", Type: "catalog.RecommendTurnTask", Schema: (schema.RecommendTurnTask{}).Schema(), Source: "test", Key: "k", Time: rt.Now, Data: []byte(`{"account":`),
	})
	require.NoError(t, err)
	r.served(t)
}

func TestAModelThatIsDownIsRetriedAndTheLastDeliveryTopsTheShelfUp(t *testing.T) {
	r := turnNew(t, &turnModel{err: fmt.Errorf("%w: down", llm.ErrUnavailable)})
	uid := rt.Declared(1, 2).UID
	r.publish(t, turnTask(recommend.TurnRebuild))
	spec, _ := events.Default().Consumer(events.ConsumerRecommend)

	require.Eventually(t, func() bool {
		r.clock.Advance(time.Second)
		r.model.mu.Lock()
		defer r.model.mu.Unlock()
		return r.model.calls >= 1
	}, 5*time.Second, 5*time.Millisecond)
	_, ok := r.read(uid)
	assert.False(t, ok, "the first delivery writes nothing")

	// Each redelivery waits its back-off; the third is the last.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := r.read(uid); ok {
			break
		}
		r.clock.Advance(spec.BackOff[len(spec.BackOff)-1])
		time.Sleep(5 * time.Millisecond)
	}
	p, ok := r.read(uid)
	require.True(t, ok, "the last delivery tops the shelf up from its window")
	assert.Len(t, p.Picks, 2)
	assert.Empty(t, p.Model)
	assert.Equal(t, spec.MaxDeliver, r.model.calls, "one ask of the model for each delivery")
}

// settles records what a turn asked to be settled, and fails as told.
type settles struct {
	mu   sync.Mutex
	got  []recommend.Settle
	fail error
}

func (s *settles) settle(_ context.Context, task recommend.Settle) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, task)
	return s.fail
}

func (s *settles) seen() []recommend.Settle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recommend.Settle(nil), s.got...)
}

// A turn settles the person's rows when it ends: the settle the manager
// publishes beside a rebuild runs before there is an answer to form them
// from, and a turn that asks no model forms none. A settle that fails is
// not the turn's failure: the model is not asked again for it.
func TestATurnThatEndsSettlesThePersonsRows(t *testing.T) {
	st := &settles{fail: errors.New("the rows could not be formed")}
	r := turnNew(t, &turnModel{}, st.settle)
	task := turnTask(recommend.TurnRebuild)
	r.publish(t, task)
	require.Eventually(t, func() bool {
		r.clock.Advance(time.Second)
		return len(st.seen()) == 1
	}, 5*time.Second, 10*time.Millisecond)
	p, ok := r.read(rt.Declared(1, 2).UID)
	require.True(t, ok, "the answer is written before the rows are formed from it")
	assert.Len(t, p.Picks, 2)
	assert.Equal(t, []recommend.Settle{{Account: rt.Account, Collections: task.Collections}}, st.seen())

	r.clock.Advance(time.Hour)
	time.Sleep(50 * time.Millisecond)
	r.model.mu.Lock()
	defer r.model.mu.Unlock()
	assert.Equal(t, 2, r.model.calls, "the turn is not delivered again for the settle's failure")
	assert.Len(t, st.seen(), 1)
}

// A turn that fails settles nothing: there is no answer to form rows from.
func TestATurnThatFailsSettlesNothing(t *testing.T) {
	st := &settles{}
	r := turnNew(t, &turnModel{err: fmt.Errorf("%w: down", llm.ErrUnavailable)}, st.settle)
	r.publish(t, turnTask(recommend.TurnRebuild))
	require.Eventually(t, func() bool {
		r.clock.Advance(time.Second)
		r.model.mu.Lock()
		defer r.model.mu.Unlock()
		return r.model.calls >= 1
	}, 5*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, st.seen())
}
