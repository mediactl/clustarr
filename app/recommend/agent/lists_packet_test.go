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
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// stubbed is a model server that answers a packet with reply and every other
// request with a failure, keeping the packet's requests.
type stubbed struct {
	mu       sync.Mutex
	requests []string
}

func (s *stubbed) serve(t *testing.T, reply string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), packet.SchemaName) {
			http.Error(w, "not this stub's", http.StatusServiceUnavailable)
			return
		}
		s.mu.Lock()
		s.requests = append(s.requests, string(body))
		s.mu.Unlock()
		content, _ := json.Marshal(reply)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":`+string(content)+`},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (s *stubbed) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func five5() []rt.Watch {
	return append(seen(), rt.Watch{ID: rt.ID("scifi", 22), DaysAgo: 5}, rt.Watch{ID: rt.ID("scifi", 23), DaysAgo: 6})
}

// askPacket publishes the packet's turn, as the manager's due pass does after
// a settle.
func (r *listRig) askPacket(t *testing.T) {
	t.Helper()
	r.publish(t, events.WorkRecommendTurnSubject(fmt.Sprint(rt.Account)), schema.RecommendTurnTask{
		Account: rt.Account, Kind: recommend.TurnUpdate, Packet: true, Collections: settleTask(6, rt.Account).Collections,
	})
}

// TestAListsShelfIsAskedOfItsPacketAndTheAnswerStandsThroughAPlay drives the
// domain as Register wires it: the packet's turn asks, and the rows are formed
// again under the answer.
func TestAListsShelfIsAskedOfItsPacketAndTheAnswerStandsThroughAPlay(t *testing.T) {
	model := &stubbed{}
	url := model.serve(t, `{"moves":[{"n":12,"nudge":"up2","reason":"The stub's reason."},{"n":2,"nudge":"drop","why":"wrong_mood","reason":"no"},{"n":99,"nudge":"up2","reason":"x"}]}`)
	r := listOf(t, listedCatalog(), url, true, true, five5()...)
	r.settle(t)
	rec := r.list(t, anyList)
	engine := entryIDs(rec)
	r.picks(t, fromList)
	r.askPacket(t)

	moved := r.picks(t, func(p recommend.Picks) bool {
		return slices.ContainsFunc(p.Picks, func(pk recommend.Pick) bool { return pk.Source == "turn" })
	})
	ids := pickIDs(moved.Picks)
	assert.Equal(t, engine[11], ids[3], "eight places up, the dropped title ahead of it gone")
	assert.NotContains(t, ids, engine[1], "the dropped title")
	assert.Equal(t, "The stub's reason.", moved.Picks[3].Reason)
	assert.Positive(t, moved.Picks[3].Moved)
	assert.Contains(t, moved.Picks[0].Reason, "Like crime", "no word from the model, a reason from because")
	assert.Empty(t, moved.Picks[0].Source)

	require.Len(t, model.asked(), 1)
	body := model.asked()[0]
	assert.Contains(t, body, `"chat_template_kwargs":{"enable_thinking":false}`)
	assert.Contains(t, body, `recommend.packet/v1`)
	assert.NotContains(t, body, `"tools"`)

	// A play: the watched title leaves at once, the answer's other moves
	// stand, and the thirty minutes hold the next ask.
	r.watched(t, true, append(five5(), rt.Watch{ID: engine[0], DaysAgo: 0.01})...)
	r.settle(t)
	got := r.picks(t, func(p recommend.Picks) bool { return len(p.Picks) > 0 && !slices.Contains(pickIDs(p.Picks), engine[0]) })
	assert.NotContains(t, pickIDs(got.Picks), engine[1])
	assert.True(t, slices.ContainsFunc(got.Picks, func(p recommend.Pick) bool { return p.Reason == "The stub's reason." }))
	r.askPacket(t)
	assert.Never(t, func() bool { return len(model.asked()) > 1 }, 2*time.Second, 20*time.Millisecond)
}

// TestWithTheModelStoppedTheSettleStillFormsRows: the packet's ask fails and
// the engine's order stands.
func TestWithTheModelStoppedTheSettleStillFormsRows(t *testing.T) {
	r := listOf(t, listedCatalog(), "http://127.0.0.1:1", true, true, five5()...)
	r.settle(t)
	rec := r.list(t, anyList)
	p := r.picks(t, fromList)
	require.NotEmpty(t, p.Rows)
	assert.Equal(t, entryIDs(rec)[:5], pickIDs(p.Picks)[:5])
	r.askPacket(t)
	require.Eventually(t, func() bool {
		a, ok, err := packet.Read(context.Background(), r.bus.KV(events.BucketRecommendLists), rt.Account, rt.Section)
		return err == nil && ok && !a.Asked.IsZero()
	}, 10*time.Second, 10*time.Millisecond, "the ask was made and failed")
	a, _, err := packet.Read(t.Context(), r.bus.KV(events.BucketRecommendLists), rt.Account, rt.Section)
	require.NoError(t, err)
	assert.Empty(t, a.Digest)
}

// packetModel answers a packet with reply and fails every other request.
type packetModel struct {
	mu      sync.Mutex
	reply   string
	schemas []string
	tools   int
}

func (m *packetModel) Chat(_ context.Context, req llm.Chat) (llm.Answer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schemas = append(m.schemas, req.SchemaName)
	if len(req.Tools) > 0 {
		m.tools++
	}
	if req.SchemaName != packet.SchemaName {
		return llm.Answer{}, llm.ErrUnavailable
	}
	return llm.Answer{Content: m.reply}, nil
}

func (m *packetModel) packets() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.schemas {
		if s == packet.SchemaName {
			n++
		}
	}
	return n
}

func TestAPacketIsAskedAtMostOnceInThirtyMinutes(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(6, rt.Account)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	before, _ := r.read(t, "uid-top")
	clock := r.settler.Clock.(*clockwork.FakeClock)
	model := &packetModel{reply: "I would watch the third."}
	h := &harness.Harness{
		Model: model, ModelName: "qwen", Profiles: r.settler.Profiles, Memory: r.memory,
		Signals: r.settler.Signals, Picks: r.picks, Lists: r.settler.Lists, Clock: clock.Now,
	}
	turn := recommend.Turn{Account: rt.Account, Kind: recommend.TurnUpdate, Packet: true, Collections: task.Collections}
	answer := func() packet.Answer {
		a, ok, err := packet.Read(t.Context(), r.settler.Lists, rt.Account, rt.Section)
		require.NoError(t, err)
		require.True(t, ok)
		return a
	}

	// A broken reply is no answer: the order stands, and the floor runs.
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.Equal(t, 1, model.packets())
	assert.Empty(t, answer().Digest)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	same, _ := r.read(t, "uid-top")
	assert.Equal(t, pickIDs(before.Picks), pickIDs(same.Picks))

	clock.Advance(10 * time.Minute)
	model.reply = `{"moves":[{"n":2,"nudge":"down2","reason":""}]}`
	var retry *events.RetryError
	require.ErrorAs(t, h.Run(t.Context(), turn, false), &retry, "asked again when the floor ends")
	assert.Equal(t, 20*time.Minute, retry.After)
	require.NoError(t, h.Run(t.Context(), turn, true), "the last delivery is not dead-lettered")
	assert.Equal(t, 1, model.packets())

	clock.Advance(20 * time.Minute)
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.Equal(t, 2, model.packets())
	assert.NotEmpty(t, answer().Digest)
	// The same packet is not asked about twice.
	clock.Advance(time.Hour)
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.Equal(t, 2, model.packets())
}

// TestAPromptedCollectionKeepsTheExploringTurnAndTheListedOneHasNone: one
// turn over a collection the list orders and one with a prompt.
func TestAPromptedCollectionKeepsTheExploringTurnAndTheListedOneHasNone(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(1, rt.Account)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	asked := task.Collections[0]
	asked.UID, asked.Name, asked.Prompt = "uid-asked", "asked", "lighter things"
	model := &packetModel{reply: `{"moves":[]}`}
	h := &harness.Harness{
		Model: model, ModelName: "qwen", Profiles: r.settler.Profiles, Memory: r.memory,
		Signals: r.settler.Signals, Picks: r.picks, Lists: r.settler.Lists, Clock: r.settler.Clock.Now,
	}
	turn := recommend.Turn{Account: rt.Account, Kind: recommend.TurnRebuild, Collections: task.Collections}
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.Equal(t, []string{packet.SchemaName}, model.schemas, "no tools and no shelf asked for the listed one")
	assert.Zero(t, model.tools)

	turn.Collections = []recommend.Declared{asked}
	require.Error(t, h.Run(t.Context(), turn, false), "the exploring turn asks, and this model only answers packets")
	assert.Positive(t, model.tools)
	assert.Equal(t, 1, model.packets())
}

// packetHarness is a harness over the settle rig, after one settle.
func packetHarness(t *testing.T, model harness.Model) (settleRig, *harness.Harness, recommend.Settle) {
	t.Helper()
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(6, rt.Account)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	return r, &harness.Harness{
		Model: model, ModelName: "qwen", Profiles: r.settler.Profiles, Memory: r.memory,
		Signals: r.settler.Signals, Picks: r.picks, Lists: r.settler.Lists, Clock: r.settler.Clock.Now,
	}, task
}

// TestAPacketsReasonIsCheckedAsTheExploringTurnsIs: a reason naming a title
// they have not watched, or a person the packet did not show, is blank; the
// move stands.
func TestAPacketsReasonIsCheckedAsTheExploringTurnsIs(t *testing.T) {
	model := &packetModel{}
	r, h, task := packetHarness(t, model)
	rec, ok := r.listOf(t)
	require.True(t, ok)
	prof, err := r.settler.Profiles.Load(t.Context(), rt.Account, rt.Now)
	require.NoError(t, err)
	pk := harness.PacketOf(prof, rec)

	titles := prof.Titles(rt.Section, recommend.KindMovie)
	first := pk.Candidates[0]
	var unwatched, stranger string
	for _, ti := range titles {
		if unwatched == "" && !prof.Seen(ti.ID) && ti.Title != first.Title && len(strings.Fields(ti.Title)) > 1 && !slices.Contains(first.Because, ti.Title) {
			unwatched = ti.Title
		}
		for _, n := range ti.Cast {
			if stranger == "" && len(n) >= 5 && !slices.Contains(first.By, n) {
				stranger = n
			}
		}
	}
	require.NotEmpty(t, unwatched)
	require.NotEmpty(t, stranger)
	require.NotEmpty(t, first.By)
	require.NotEmpty(t, first.Because)
	model.reply = fmt.Sprintf(`{"moves":[{"n":%d,"nudge":"down2","reason":%q},{"n":%d,"nudge":"down1","reason":%q},{"n":%d,"nudge":"down1","reason":%q}]}`,
		pk.Candidates[1].N, "If you liked "+unwatched+" try this",
		pk.Candidates[2].N, "With "+stranger+" again",
		first.N, "Like "+first.Because[0]+", from "+first.By[0])
	require.NoError(t, h.Run(t.Context(), recommend.Turn{Account: rt.Account, Kind: recommend.TurnUpdate, Packet: true, Collections: task.Collections}, false))

	answer, _, err := packet.Read(t.Context(), r.settler.Lists, rt.Account, rt.Section)
	require.NoError(t, err)
	at := func(n int) packet.Change { return answer.Titles[rec.Entries[n-1].ID] }
	assert.Equal(t, packet.Change{Nudge: packet.Down2}, at(pk.Candidates[1].N))
	assert.Equal(t, packet.Change{Nudge: packet.Down1}, at(pk.Candidates[2].N))
	assert.Equal(t, "Like "+first.Because[0]+", from "+first.By[0], at(first.N).Reason)
}

// TestAPacketsTurnWaitsForTheListOfItsSettle: until the last delivery, which
// asks about the list that stands.
func TestAPacketsTurnWaitsForTheListOfItsSettle(t *testing.T) {
	model := &packetModel{reply: `{"moves":[]}`}
	r, h, task := packetHarness(t, model)
	rec, ok := r.listOf(t)
	require.True(t, ok)
	turn := recommend.Turn{Account: rt.Account, Kind: recommend.TurnUpdate, Packet: true, Collections: task.Collections, Settled: rec.BuiltAt.Add(time.Second)}
	var retry *events.RetryError
	require.ErrorAs(t, h.Run(t.Context(), turn, false), &retry)
	assert.Equal(t, time.Minute, retry.After)
	assert.Zero(t, model.packets())
	require.NoError(t, h.Run(t.Context(), turn, true))
	assert.Equal(t, 1, model.packets(), "the last delivery asks about what stands")

	// A list as new as the settle is asked about at once.
	model = &packetModel{reply: `{"moves":[]}`}
	_, h, _ = packetHarness(t, model)
	turn.Settled = rec.BuiltAt
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.Equal(t, 1, model.packets())
}

// passing answers the packet with no move and every other ask by passing over
// the title id.
type passing struct {
	mu    sync.Mutex
	id    string
	asked []string
}

func (m *passing) Chat(_ context.Context, req llm.Chat) (llm.Answer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.SchemaName == packet.SchemaName {
		return llm.Answer{Content: `{"moves":[]}`}, nil
	}
	if req.ToolChoice != "none" {
		return llm.Answer{}, nil
	}
	m.asked = append(m.asked, req.SchemaName)
	return llm.Answer{Content: fmt.Sprintf(`{"next":[],"panels":[],"sources":[],"far":[],"notes":[],"passed":[{"id":%q,"why":"not for them"}]}`, m.id)}, nil
}

// TestATitleTheNearOrFarAskPassedOverLeavesAListedShelf.
func TestATitleTheNearOrFarAskPassedOverLeavesAListedShelf(t *testing.T) {
	model := &passing{}
	r, h, task := packetHarness(t, model)
	before, ok := r.read(t, "uid-top")
	require.True(t, ok)
	require.NotEmpty(t, before.Picks)
	model.id = recommend.TitleID(before.Picks[0].Kind, before.Picks[0].TmdbID)
	require.NoError(t, h.Run(t.Context(), recommend.Turn{Account: rt.Account, Kind: recommend.TurnRebuild, Collections: task.Collections}, false))
	require.NotEmpty(t, model.asked, "the near or far ask was made")

	held := func() []string {
		p, _ := r.read(t, "uid-top")
		ids := pickIDs(p.Picks)
		for _, row := range p.Rows {
			ids = append(ids, pickIDs(row.Picks)...)
		}
		return ids
	}
	assert.NotContains(t, held(), model.id, "after the turn")
	mem, _, err := r.memory.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	assert.True(t, mem.IsPassed(model.id))
	require.NoError(t, r.settler.Settle(t.Context(), task))
	assert.NotContains(t, held(), model.id, "after the next settle")
}

// TestAnAnswerWhoseFormingFailedIsFormedByTheNextDelivery: the model is asked
// once, and the shelf does not wait for the next settle.
func TestAnAnswerWhoseFormingFailedIsFormedByTheNextDelivery(t *testing.T) {
	model := &packetModel{reply: `{"moves":[{"n":2,"nudge":"down2","reason":""}]}`}
	_, h, task := packetHarness(t, model)
	formed := 0
	h.Form = func(context.Context, int64, []recommend.Declared) error {
		if formed++; formed == 1 {
			return errors.New("the bucket is away")
		}
		return nil
	}
	turn := recommend.Turn{Account: rt.Account, Kind: recommend.TurnUpdate, Packet: true, Collections: task.Collections}
	require.Error(t, h.Run(t.Context(), turn, false))
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.Equal(t, 2, formed)
	assert.Equal(t, 1, model.packets())
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.Equal(t, 2, formed, "formed once is formed")
}
