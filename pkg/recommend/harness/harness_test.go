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

package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/prompt"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/window"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// model is a scripted language model behind harness.Model: what it says is
// decided by the test's script, which sees every request; it writes its
// picks from the schema's own list of allowed ids, as a real model must.
type model struct {
	mu       sync.Mutex
	requests []llm.Chat
	script   func(n int, req llm.Chat) (llm.Answer, error)
}

func (m *model) Chat(_ context.Context, req llm.Chat) (llm.Answer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, req)
	return m.script(len(m.requests)-1, req)
}

// explores says the model makes no tool calls and commits at once with
// answer.
func commitWith(answer func(req llm.Chat) map[string]any) func(int, llm.Chat) (llm.Answer, error) {
	return func(_ int, req llm.Chat) (llm.Answer, error) {
		if req.ToolChoice == "none" {
			b, _ := json.Marshal(answer(req))
			return llm.Answer{Content: string(b), FinishReason: "stop", Usage: llm.Usage{PromptTokens: 100, CompletionTokens: 20}}, nil
		}
		return llm.Answer{FinishReason: "stop", Usage: llm.Usage{PromptTokens: 100, CompletionTokens: 5}}, nil
	}
}

// allowedIn are the ids the schema lets the answer name.
func allowedIn(t *testing.T, req llm.Chat) []string {
	t.Helper()
	props := req.Schema["properties"].(map[string]any)
	top := props["top"].(map[string]any)
	enum := top["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"]
	var out []string
	return append(out, enum.([]string)...)
}

func picksOf(ids []string, reason func(i int, id string) string) map[string]any {
	var top []map[string]any
	for i, id := range ids {
		top = append(top, map[string]any{"id": id, "reason": reason(i, id), "basis": []string{}})
	}
	return map[string]any{"top": top, "notes": []any{}, "passed": []any{}}
}

func noReason(int, string) string { return "" }

// gateway is a provider with nothing to say.
type gateway struct{}

func (gateway) Title(context.Context, recommend.Kind, int64) (recommend.Title, error) {
	return recommend.Title{}, errors.New("not here")
}

func (gateway) Similar(context.Context, recommend.Kind, int64) ([]recommend.Title, error) {
	return nil, nil
}

func (gateway) Search(context.Context, recommend.Kind, string, int32) ([]recommend.Title, error) {
	return nil, nil
}

// rig is the harness on an in-memory bus with the buckets the agent reads.
type rig struct {
	h     *harness.Harness
	m     *model
	clock *clockwork.FakeClock
	sig   events.KV
	cat   events.KV
	mem   events.KV
	picks events.KV
}

func newRig(t *testing.T, script func(int, llm.Chat) (llm.Answer, error)) *rig {
	t.Helper()
	r := &rig{m: &model{script: script}, clock: clockwork.NewFakeClockAt(recommendtest.Now)}
	bus := membus.New(r.clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	r.sig = bus.KV(events.BucketRecommendSignals)
	r.cat = bus.KV(events.BucketRecommendCatalog)
	r.mem = bus.KV(events.BucketRecommendMemory)
	r.picks = bus.KV(events.BucketRecommend)
	for _, title := range recommendtest.Catalog() {
		b, err := json.Marshal(title)
		require.NoError(t, err)
		_, err = r.cat.Put(t.Context(), recommend.CatalogKey(title.Kind, title.TmdbID), b)
		require.NoError(t, err)
	}
	r.h = &harness.Harness{
		Model: r.m, ModelName: "qwen", Gateway: gateway{},
		Profiles: &profile.Loader{Signals: r.sig, Catalog: r.cat, Memory: r.mem},
		Memory:   memory.Store{KV: r.mem}, Signals: r.sig, Picks: r.picks,
		Clock: r.clock.Now,
	}
	return r
}

// moreFilms puts n more films on the server, below the fixture's in rating,
// so a person has more candidates than an update turn's window shows.
func (r *rig) moreFilms(t *testing.T, n int) []string {
	t.Helper()
	var ids []string
	for i := range n {
		title := recommendtest.Catalog()[0]
		title.TmdbID = int64(700 + i)
		title.ID = recommend.TitleID(recommend.KindMovie, title.TmdbID)
		title.Title, title.Name = fmt.Sprintf("extra %02d", i), fmt.Sprintf("extra-%02d", i)
		title.Rating, title.Votes = 4, 10
		title.Franchise, title.Similar, title.Genres, title.Keywords = fmt.Sprintf("Extra %d", i), nil, []string{"western"}, []string{fmt.Sprintf("extra-%d", i)}
		b, err := json.Marshal(title)
		require.NoError(t, err)
		_, err = r.cat.Put(t.Context(), recommend.CatalogKey(title.Kind, title.TmdbID), b)
		require.NoError(t, err)
		ids = append(ids, title.ID)
	}
	return ids
}

// watch writes the signals of account, built from what they watched.
func (r *rig) watch(t *testing.T, account int64, managed bool, watches ...recommendtest.Watch) {
	t.Helper()
	rec := recommendtest.Record(managed, recommendtest.Catalog(), watches...)
	rec.Account = account
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	_, err = r.sig.Put(t.Context(), signals.Key(account), b)
	require.NoError(t, err)
}

func (r *rig) picksFor(t *testing.T, uid string) (recommend.Picks, bool) {
	t.Helper()
	e, err := r.picks.Get(t.Context(), uid)
	if errors.Is(err, events.ErrKeyNotFound) {
		return recommend.Picks{}, false
	}
	require.NoError(t, err)
	var p recommend.Picks
	require.NoError(t, json.Unmarshal(e.Value, &p))
	return p, true
}

func (r *rig) memory(t *testing.T, account int64) memory.Record {
	t.Helper()
	rec, _, err := memory.Store{KV: r.mem}.Read(t.Context(), account)
	require.NoError(t, err)
	return rec
}

func turn(kind string, d ...recommend.Declared) recommend.Turn {
	return recommend.Turn{Account: recommendtest.Account, Kind: kind, Collections: d, Reasons: []string{"test"}}
}

func titleNames(p recommend.Picks) []string {
	var out []string
	for _, pk := range p.Picks {
		out = append(out, pk.Title)
	}
	return out
}

func TestRebuildTurnExploresCommitsAndStoresPicksAndMemory(t *testing.T) {
	crime5 := recommendtest.ID("crime", 5)
	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		switch {
		case n == 0:
			return llm.Answer{ToolCalls: []llm.ToolCall{
				{ID: "a", Name: "similar_titles", Arguments: fmt.Sprintf(`{"id":%q}`, crime5)},
				{ID: "b", Name: "search_library", Arguments: `{"kind":"movie","state":"watched","limit":3}`},
			}, FinishReason: "tool_calls", Usage: llm.Usage{PromptTokens: 100, CompletionTokens: 9}}, nil
		case req.ToolChoice == "none":
			ids := allowedIn(t, req)
			b, _ := json.Marshal(picksOf(ids[:5], func(_ int, id string) string { return "Fits the crime they love, " + id }))
			return llm.Answer{Content: string(b), FinishReason: "stop", Usage: llm.Usage{PromptTokens: 200, CompletionTokens: 30}}, nil
		}
		return llm.Answer{FinishReason: "stop"}, nil
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)

	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))

	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.Len(t, picks.Picks, 5)
	assert.Equal(t, "qwen", picks.Model)
	assert.Equal(t, recommendtest.Now, picks.BuiltAt)
	assert.Equal(t, recommendtest.Account, picks.Account)
	assert.Equal(t, prompt.Version, strings.Split(picks.Inputs, "/")[0])
	for i, pk := range picks.Picks {
		assert.Equal(t, i+1, pk.Rank)
		assert.Equal(t, recommend.KindMovie, pk.Kind)
		assert.Contains(t, pk.Reason, "Fits the crime")
		assert.NotZero(t, pk.TmdbID)
	}

	// The model was asked in the order of §7.3.
	require.Len(t, r.m.requests, 3)
	explore, again, commit := r.m.requests[0], r.m.requests[1], r.m.requests[2]
	assert.Equal(t, "auto", explore.ToolChoice)
	assert.Equal(t, llm.EffortHigh, explore.ReasoningEffort, "a rebuild thinks hard")
	assert.Len(t, explore.Tools, 6)
	assert.Equal(t, llm.RoleSystem, explore.Messages[0].Role)
	assert.True(t, strings.HasPrefix(explore.Messages[0].Content, "You are the film and television recommender"))
	assert.Equal(t, llm.RoleUser, explore.Messages[1].Role)
	assert.Contains(t, explore.Messages[1].Content, "## me/ledger")
	assert.Contains(t, explore.Messages[1].Content, "## me/window/recs", "the window is the session's last part")
	assert.Equal(t, "none", commit.ToolChoice, "the commit has tools off")
	assert.Equal(t, "shelf_top", commit.SchemaName)
	require.NotNil(t, commit.Schema)

	// Both calls of one message ran, and the answer names only shown titles.
	tools := 0
	for _, m := range again.Messages {
		if m.Role == llm.RoleTool {
			tools++
			assert.Contains(t, m.Content, "Calls left: ")
		}
	}
	assert.Equal(t, 2, tools)
	assert.Contains(t, again.Messages[len(again.Messages)-1].Content, "Calls left: 4", "a rebuild has six calls, two were used")
	allowed := allowedIn(t, commit)
	assert.NotEmpty(t, allowed)
	for _, id := range allowed {
		assert.False(t, strings.HasPrefix(id, "m100"), "a title they watched, though a tool showed it, may not go on the shelf: %s", id)
	}
	assert.Contains(t, again.Messages[len(again.Messages)-1].Content, "m1", "the tool showed the model their watched titles")
	last := commit.Messages[len(commit.Messages)-1]
	assert.Equal(t, llm.RoleUser, last.Role)
	assert.Contains(t, last.Content, "Now choose")

	mem := r.memory(t, recommendtest.Account)
	require.Len(t, mem.Journal, 1)
	j := mem.Journal[0]
	assert.Equal(t, recommend.TurnRebuild, j.Kind)
	assert.Equal(t, 2, j.Tools)
	assert.Equal(t, 100+9+200+30, j.Tokens)
	assert.Equal(t, []string{"test"}, j.Reasons)
	assert.Len(t, j.Changed, 5)
	for _, c := range j.Changed {
		assert.True(t, strings.HasPrefix(c, "+m"), c)
	}
	assert.NotEmpty(t, mem.Ledger, "a rebuild writes the ledger")
	assert.Len(t, mem.Rows[d.UID]["top"], 5)
}

func TestUpdateTurnHasThreeCallsAndTheRestAreTurnedDown(t *testing.T) {
	var commit llm.Chat
	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		if n == 0 {
			var calls []llm.ToolCall
			for i, state := range []string{"watched", "watched", "watched", "watched", "watched"} {
				calls = append(calls, llm.ToolCall{
					ID: fmt.Sprint(i), Name: "search_library",
					Arguments: fmt.Sprintf(`{"kind":"movie","state":%q,"limit":%d}`, state, i+1),
				})
			}
			return llm.Answer{ToolCalls: calls}, nil
		}
		if req.ToolChoice == "none" {
			commit = req
		}
		return commitWith(func(req llm.Chat) map[string]any {
			return picksOf(allowedIn(t, req)[:3], noReason)
		})(n, req)
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnUpdate, d), true))

	assert.Equal(t, llm.EffortLow, r.m.requests[0].ReasoningEffort, "an update thinks lightly")
	var results []string
	for _, m := range commit.Messages {
		if m.Role == llm.RoleTool {
			results = append(results, m.Content)
		}
	}
	require.Len(t, results, 5)
	refused := 0
	for _, res := range results {
		if strings.Contains(res, "No calls left") {
			refused++
		}
	}
	assert.Equal(t, 2, refused, "three calls ran, the other two were turned down")
	assert.Equal(t, 3, r.memory(t, recommendtest.Account).Journal[0].Tools, "only the calls that ran are counted")
}

func TestARepeatedCallIsAnsweredFromTheTurnAndCostsNothing(t *testing.T) {
	var third llm.Chat
	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		switch n {
		case 0:
			return llm.Answer{ToolCalls: []llm.ToolCall{{ID: "a", Name: "search_library", Arguments: `{"kind":"movie","state":"watched","limit":9}`}}}, nil
		case 1:
			// The same call, its arguments in another order.
			return llm.Answer{ToolCalls: []llm.ToolCall{{ID: "b", Name: "search_library", Arguments: `{"limit":9,"state":"watched","kind":"movie"}`}}}, nil
		case 2:
			third = req
			return llm.Answer{}, nil
		}
		return commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:2], noReason) })(n, req)
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnUpdate, recommendtest.Declared(1, 5)), true))
	var tools []llm.ChatMessage
	for _, m := range third.Messages {
		if m.Role == llm.RoleTool {
			tools = append(tools, m)
		}
	}
	require.Len(t, tools, 2)
	assert.Contains(t, tools[0].Content, "Calls left: 2")
	assert.Contains(t, tools[1].Content, "Calls left: 2", "the repeat did not spend a call")
	assert.Equal(t, strings.Split(tools[0].Content, "\nCalls left")[0], strings.Split(tools[1].Content, "\nCalls left")[0])
	assert.Equal(t, 1, r.memory(t, recommendtest.Account).Journal[0].Tools)
}

func TestThePicksTheModelNamedAreVerifiedWithNoModel(t *testing.T) {
	var shownOnly, notShown string
	var extrasOf []string
	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		if req.ToolChoice != "none" {
			return llm.Answer{}, nil
		}
		allowed := allowedIn(t, req)
		shownOnly = allowed[0]
		// A film on the server and a candidate for the shelf which neither a
		// tool nor the 60 lines of an update's window showed.
		for _, id := range extrasOf {
			if !slices.Contains(allowed, id) {
				notShown = id
				break
			}
		}
		long := strings.Repeat("word ", 40)
		return llm.Answer{Content: mustJSON(map[string]any{
			"top": []map[string]any{
				{"id": shownOnly, "reason": "A quiet, patient film.", "basis": []string{"p1", "bogus", "n2", recommendtest.ID("crime", 0)}},
				{"id": notShown, "reason": "Made up.", "basis": []string{}},
				{"id": allowed[1], "reason": "Starring Pacino in his prime.", "basis": []string{}},
				{"id": allowed[2], "reason": long, "basis": []string{}},
				{"id": shownOnly, "reason": "Twice.", "basis": []string{}},
				{"id": recommendtest.ID("crime", 0), "reason": "Already watched.", "basis": []string{}},
			},
			"notes": []any{}, "passed": []any{},
		})}, nil
	})
	extrasOf = r.moreFilms(t, 40)
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 10)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnUpdate, d), true))

	require.NotEmpty(t, notShown, "the library has more candidates than the window shows")
	require.False(t, slices.Contains(allowedInOrNil(r.m.requests[len(r.m.requests)-1]), notShown))
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.Len(t, picks.Picks, 10, "the places the answer left open are filled from the window")
	for _, pk := range picks.Picks[3:] {
		assert.Empty(t, pk.Reason, "the made-up title, the repeat and the watched one are refused: the model's picks are the first three")
	}
	got := titleNames(picks)
	t0, _ := recommendtest.Profile(false, nil).Title(shownOnly)
	assert.Equal(t, t0.Title, got[0])
	assert.NotContains(t, got, "crime 00")
	assert.Equal(t, "A quiet, patient film.", picks.Picks[0].Reason)
	assert.Empty(t, picks.Picks[1].Reason, "a reason naming a person no tool showed is blanked and the pick stays")
	assert.Len(t, strings.Fields(picks.Picks[2].Reason), harness.MaxReasonWords, "a long reason is cut")

	mem := r.memory(t, recommendtest.Account)
	basis := mem.Rows[d.UID]["top"][0].Basis
	assert.Equal(t, []string{"p1", "n2", recommendtest.ID("crime", 0)}, basis, "a basis keeps pool ids, notes and title ids")
	for _, c := range mem.Journal[0].Changed {
		assert.NotContains(t, c, notShown)
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestAReasonMayNameAPersonOnceGetTitlesGaveThem(t *testing.T) {
	target := recommendtest.ID("crime", 10)
	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		if n == 0 {
			return llm.Answer{ToolCalls: []llm.ToolCall{{ID: "g", Name: "get_titles", Arguments: fmt.Sprintf(`{"ids":[%q]}`, target)}}}, nil
		}
		if req.ToolChoice != "none" {
			return llm.Answer{}, nil
		}
		return llm.Answer{Content: mustJSON(map[string]any{
			"top": []map[string]any{{"id": target, "reason": "Pacino carries it.", "basis": []string{}}}, "notes": []any{}, "passed": []any{},
		})}, nil
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, _ := r.picksFor(t, d.UID)
	require.NotEmpty(t, picks.Picks)
	assert.Equal(t, recommend.TitleID(picks.Picks[0].Kind, picks.Picks[0].TmdbID), target)
	assert.Equal(t, "Pacino carries it.", picks.Picks[0].Reason)
}

func TestAnUnreachableModelRetriesThenTopsUpOnTheLastDelivery(t *testing.T) {
	unreachable := func(int, llm.Chat) (llm.Answer, error) {
		return llm.Answer{}, fmt.Errorf("%w: connection refused", llm.ErrUnavailable)
	}
	r := newRig(t, unreachable)
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 6)

	// Before the last delivery the task is tried again, and nothing is written.
	err := r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false)
	require.Error(t, err)
	require.ErrorIs(t, err, llm.ErrUnavailable)
	_, ok := r.picksFor(t, d.UID)
	assert.False(t, ok, "no shelf is invented while the task can still be retried")
	assert.Len(t, r.memory(t, recommendtest.Account).Journal, 1, "the memory still learns the turn")

	// On the last delivery an empty shelf is filled from the window, with no reasons.
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	assert.Len(t, picks.Picks, 6)
	assert.Empty(t, picks.Model, "no model chose them")
	for _, pk := range picks.Picks {
		assert.Empty(t, pk.Reason)
		assert.False(t, strings.HasSuffix(pk.Title, " 00"), "never a watched title: %s", pk.Title)
	}

	// A shelf with a place open, made a minute ago, stands when the model is down.
	before := picks
	r.clock.Advance(time.Minute)
	roomier := d
	roomier.Limit = 8
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnUpdate, roomier), true))
	after, _ := r.picksFor(t, d.UID)
	assert.Equal(t, titleNames(before), titleNames(after))
	assert.Equal(t, before.BuiltAt, after.BuiltAt)

	// A day later it is topped up from the window.
	r.clock.Advance(harness.TopUpAfter)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnUpdate, roomier), true))
	later, _ := r.picksFor(t, d.UID)
	assert.Len(t, later.Picks, 8)
	assert.True(t, later.BuiltAt.After(before.BuiltAt))
	assert.Equal(t, titleNames(before), titleNames(later)[:6], "what stood stays, in its place")
}

func TestARefusedRequestIsNotRetriedOnTheWayOut(t *testing.T) {
	r := newRig(t, func(int, llm.Chat) (llm.Answer, error) {
		return llm.Answer{}, fmt.Errorf("%w: unknown model", llm.ErrRefused)
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	err := r.h.Run(t.Context(), turn(recommend.TurnRebuild, recommendtest.Declared(1, 5)), false)
	require.ErrorIs(t, err, llm.ErrRefused)
	assert.Len(t, r.m.requests, 1, "one ask, no more")
}

func TestABadAnswerGetsOneRetryThenTheShelfStands(t *testing.T) {
	r := newRig(t, func(_ int, req llm.Chat) (llm.Answer, error) {
		if req.ToolChoice == "none" {
			return llm.Answer{Content: "not json at all"}, nil
		}
		return llm.Answer{}, nil
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	err := r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false)
	require.Error(t, err)
	commits := 0
	for _, q := range r.m.requests {
		if q.ToolChoice == "none" {
			commits++
		}
	}
	assert.Equal(t, 2, commits)
	_, ok := r.picksFor(t, d.UID)
	assert.False(t, ok)
}

func TestACollectionForSeveralPeopleIsTheLowestAccountsTurnAndLeavesOutWhatTheOthersTouched(t *testing.T) {
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:8], noReason) }))
	r.watch(t, 7, false, recommendtest.Loved()...)
	// The other person watched a crime film the first has not.
	theirs := recommendtest.ID("crime", 7)
	r.watch(t, 8, false, recommendtest.Watch{ID: theirs, DaysAgo: 2, Rating: 9})
	d := recommendtest.Declared(1, 8)
	d.Accounts = []int64{7, 8}

	// Their turn is the other's: nothing is asked.
	other := turn(recommend.TurnRebuild, d)
	other.Account = 8
	require.NoError(t, r.h.Run(t.Context(), other, true))
	assert.Empty(t, r.m.requests)
	_, ok := r.picksFor(t, d.UID)
	assert.False(t, ok)

	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.NotEmpty(t, picks.Picks)
	assert.Zero(t, picks.Account, "a shared shelf belongs to no one person")
	assert.Empty(t, picks.Rows)
	assert.NotContains(t, titleNames(picks), "crime 07", "what the other person watched is not offered")
	for _, q := range r.m.requests {
		assert.NotContains(t, allowedInOrNil(q), theirs)
	}
	mem := r.memory(t, 7)
	assert.Empty(t, mem.Notes, "a shared shelf revises no notes")
}

func allowedInOrNil(req llm.Chat) []string {
	if req.Schema == nil {
		return nil
	}
	props := req.Schema["properties"].(map[string]any)
	enum := props["top"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"]
	return enum.([]string)
}

func TestAPersonWithNoSignalsGetsTheLibrarysBestAndNewest(t *testing.T) {
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any {
		ids := allowedIn(t, req)
		return picksOf([]string{ids[0], ids[20], ids[40], ids[55], ids[30]}, noReason)
	}))
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	assert.Len(t, picks.Picks, 5)
	user := r.m.requests[0].Messages[1].Content
	assert.Contains(t, user, "me/window/recs")
}

func TestATurnOfUnknownKindIsDiscarded(t *testing.T) {
	r := newRig(t, nil)
	err := r.h.Run(t.Context(), turn("yearly"), false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown turn")
}

func TestACollectionOfItsOwnModelUsesIt(t *testing.T) {
	own := &model{script: commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:3], noReason) })}
	r := newRig(t, func(int, llm.Chat) (llm.Answer, error) {
		return llm.Answer{}, errors.New("the agent's model must not be asked")
	})
	var url, name string
	r.h.NewModel = func(u, n string) harness.Model { url, name = u, n; return own }
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 3)
	d.URL, d.Model = "http://other:8080", "gemma"
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	assert.Equal(t, "http://other:8080", url)
	assert.Equal(t, "gemma", name)
	picks, _ := r.picksFor(t, d.UID)
	assert.Equal(t, "gemma", picks.Model)
	assert.Empty(t, r.m.requests)
}

func TestNoMoreThanThreeTitlesOfOneFranchiseGoOnAShelf(t *testing.T) {
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any {
		var ids []string
		for i := range 4 {
			ids = append(ids, recommendtest.ID("scifi", 8+i)) // one franchise: The scifi Saga 2
		}
		return picksOf(ids, noReason)
	}))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, _ := r.picksFor(t, d.UID)
	require.Len(t, picks.Picks, 5, "the fourth of the franchise is refused and its place filled")
	franchises := map[string]int{}
	p := recommendtest.Profile(false, nil)
	for i, pk := range picks.Picks {
		title, ok := p.Title(recommend.TitleID(pk.Kind, pk.TmdbID))
		require.True(t, ok)
		franchises[title.Franchise]++
		if i < harness.MaxPerFranchise {
			assert.Equal(t, "The scifi Saga 2", title.Franchise, "the model's three come first")
		}
	}
	for f, n := range franchises {
		assert.LessOrEqual(t, n, harness.MaxPerFranchise, "%s: a place is not filled with a fourth either", f)
	}
}

// talos, 2026-12-16: asked for "up to 20", the model named one film for a
// person who had played nothing, and two shows and one anime for the
// owner, of windows of 120 candidates: rows of 20 places with one or two
// titles on them.
func TestARowTheModelLeavesShortIsFilledFromItsWindowInScoreOrder(t *testing.T) {
	const limit = 20
	named := recommendtest.ID("crime", 9)
	passed := ""
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any {
		allowed := allowedIn(t, req)
		for _, id := range allowed {
			if id != named {
				passed = id
				break
			}
		}
		return map[string]any{
			"top":    []map[string]any{{"id": named, "reason": "The one they named.", "basis": []string{}}},
			"notes":  []any{},
			"passed": []map[string]any{{"id": passed, "why": "Not for them."}},
		}
	}))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, limit)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))

	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.Len(t, picks.Picks, limit, "every place is filled")
	assert.Equal(t, "qwen", picks.Model, "the model answered: this is no top-up for a model that could not")
	first := picks.Picks[0]
	assert.Equal(t, named, recommend.TitleID(first.Kind, first.TmdbID), "what the model named stays first")
	assert.Equal(t, "The one they named.", first.Reason)

	// The rest are the window's, in its order, less the title this answer
	// passed over and the fourth of any franchise.
	p := recommendtest.Profile(false, nil, recommendtest.Loved()...)
	franchiseOf := func(id string) string {
		title, ok := p.Title(id)
		require.True(t, ok, id)
		return title.Franchise
	}
	franchises := map[string]int{franchiseOf(named): 1}
	var want, capped []string
	for _, e := range window.Top(p, d.Section, d.Kind, window.RebuildSize, nil).Entries {
		if e.ID == named || e.ID == passed || len(want) == limit-1 {
			continue
		}
		if franchises[franchiseOf(e.ID)] == harness.MaxPerFranchise {
			capped = append(capped, e.ID)
			continue
		}
		franchises[franchiseOf(e.ID)]++
		want = append(want, e.ID)
	}
	require.NotEmpty(t, capped, "the window offers a fourth of a franchise within the row's places")
	var got []string
	for _, pk := range picks.Picks[1:] {
		id := recommend.TitleID(pk.Kind, pk.TmdbID)
		got = append(got, id)
		assert.Empty(t, pk.Reason, "no model gave a reason for %s", id)
	}
	assert.Equal(t, want, got)
	assert.NotContains(t, got, passed, "a title this answer passed over is not put in")
	assert.NotContains(t, got, capped[0], "nor a fourth of a franchise")
	for _, wd := range recommendtest.Loved() {
		assert.NotContains(t, got, wd.ID, "nor a title they watched")
	}

	mem := r.memory(t, recommendtest.Account)
	fills := 0
	for _, c := range mem.Journal[0].Changed {
		if strings.HasSuffix(c, " via "+harness.SourceFill) {
			fills++
		}
	}
	assert.Equal(t, limit-1, fills, "the journal says which places no model chose")
	assert.Contains(t, mem.Journal[0].Changed, "+"+named+" via window")
}

func TestARowTheModelFillsIsLeftAsItChose(t *testing.T) {
	var chosen []string
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any {
		allowed := allowedIn(t, req)
		// Its own order, which is not the window's.
		chosen = []string{allowed[4], allowed[2], allowed[0], allowed[3], allowed[1]}
		return picksOf(chosen, noReason)
	}))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))
	picks, _ := r.picksFor(t, d.UID)
	var got []string
	for _, pk := range picks.Picks {
		got = append(got, recommend.TitleID(pk.Kind, pk.TmdbID))
	}
	assert.Equal(t, chosen, got)
}

// rowIDs are the ids of Top picks as the keeper reads them.
func rowIDs(p recommend.Picks) []string {
	var out []string
	for _, pk := range p.Picks {
		out = append(out, recommend.TitleID(pk.Kind, pk.TmdbID))
	}
	return out
}

func TestATitleAnAnswerPlacesIsNotPassedOverByIt(t *testing.T) {
	// The answer talos got: the row's own titles under passed as well, with
	// how they were ranked, beside a title that was left off.
	var placed []string
	var left string
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any {
		allowed := allowedIn(t, req)
		placed, left = slices.Clone(allowed[:4]), allowed[4]
		out := picksOf(placed, noReason)
		out["passed"] = []map[string]any{
			{"id": placed[0], "why": "Promoted to first."},
			{"id": placed[3], "why": "Relegated: the weakest of the four."},
			{"id": left, "why": "Not for them."},
		}
		return out
	}))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 4)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))

	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.Equal(t, placed, rowIDs(picks))
	mem := r.memory(t, recommendtest.Account)
	for _, id := range placed {
		assert.False(t, mem.IsPassed(id), "%s stands on the row: it is not passed over", id)
	}
	assert.True(t, mem.IsPassed(left), "a title left off the row is passed over as the answer said")

	// The next turn may name every title of the row again, and does.
	first := slices.Clone(placed)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))
	assert.Subset(t, allowedInOrNil(r.m.requests[len(r.m.requests)-1]), first)
	picks, _ = r.picksFor(t, d.UID)
	assert.ElementsMatch(t, first, rowIDs(picks))
}

func TestARowWhoseTitlesAreHeldPassedOverIsAnsweredAgain(t *testing.T) {
	// A record as talos held it on 2026-12-16: every title of the row
	// passed over as well, written before a row's titles were kept off the
	// list.
	var asked [][]string
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any {
		allowed := allowedIn(t, req)
		asked = append(asked, allowed)
		if len(asked) == 1 {
			return picksOf(allowed[:4], noReason)
		}
		// The second turn keeps the row, turned round.
		keep := slices.Clone(asked[0][:4])
		slices.Reverse(keep)
		return picksOf(keep, func(int, string) string { return "Still the one." })
	}))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 4)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))
	picks, _ := r.picksFor(t, d.UID)
	row := rowIDs(picks)
	require.Len(t, row, 4)
	_, err := memory.Store{KV: r.mem}.Update(t.Context(), recommendtest.Account, func(rec *memory.Record) error {
		for _, id := range row {
			rec.Pass(id, "Held, but ranked lower.", r.clock.Now())
		}
		return nil
	})
	require.NoError(t, err)
	held := r.memory(t, recommendtest.Account)
	for _, id := range row {
		require.True(t, held.IsPassed(id), "the record holds %s on the row and passed over", id)
	}

	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))
	require.Len(t, asked, 2, "the row is asked about: its titles may be named")
	assert.Subset(t, asked[1], row, "every title of the row may be named again")
	picks, _ = r.picksFor(t, d.UID)
	slices.Reverse(row)
	assert.Equal(t, row, rowIDs(picks), "the row is the model's answer, not what was left when its titles were refused")
	for _, pk := range picks.Picks {
		assert.Equal(t, "Still the one.", pk.Reason)
	}
	mem := r.memory(t, recommendtest.Account)
	for _, id := range row {
		assert.False(t, mem.IsPassed(id), "%s stands on the row: it is not passed over", id)
	}
}

func TestTheTurnIsCountedInTheMetrics(t *testing.T) {
	turns := func(outcome string) float64 {
		return value(metrics.RecommendTurnsTotal.WithLabelValues(recommend.TurnRebuild, outcome))
	}
	tokens := func(dir string) float64 { return value(metrics.RecommendTokensTotal.WithLabelValues(dir)) }
	calls := value(metrics.RecommendToolCallsTotal.WithLabelValues("watch_history", "ok"))
	done, failed, prompt := turns("done"), turns("failed"), tokens("prompt")
	picks := value(metrics.RecommendPicksTotal.WithLabelValues("window"))

	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		if n == 0 {
			return llm.Answer{ToolCalls: []llm.ToolCall{{ID: "h", Name: "watch_history", Arguments: `{}`}}, Usage: llm.Usage{PromptTokens: 7}}, nil
		}
		return commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:2], noReason) })(n, req)
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, recommendtest.Declared(1, 2)), true))
	assert.InDelta(t, done+1, turns("done"), 1e-9)
	assert.InDelta(t, calls+1, value(metrics.RecommendToolCallsTotal.WithLabelValues("watch_history", "ok")), 1e-9)
	assert.Greater(t, tokens("prompt"), prompt+6)
	assert.InDelta(t, picks+2, value(metrics.RecommendPicksTotal.WithLabelValues("window")), 1e-9, "each new pick by where the model first saw it")

	bad := newRig(t, func(int, llm.Chat) (llm.Answer, error) { return llm.Answer{}, llm.ErrUnavailable })
	bad.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	require.Error(t, bad.h.Run(t.Context(), turn(recommend.TurnRebuild, recommendtest.Declared(1, 2)), false))
	assert.InDelta(t, failed+1, turns("failed"), 1e-9)
}

// value is a counter's or a gauge's present value.
func value(m prometheus.Metric) float64 {
	var out dto.Metric
	if err := m.Write(&out); err != nil {
		panic(err)
	}
	if out.Counter != nil {
		return out.GetCounter().GetValue()
	}
	return out.GetGauge().GetValue()
}

// cutShort is an answer the token limit ended with nothing called, as
// llm.Client gives it (TestChatCutShortIsABadAnswerThatSaysSoAndKeepsItsUsage).
func cutShort(limit int) (llm.Answer, error) {
	return llm.Answer{FinishReason: "length", Usage: llm.Usage{PromptTokens: 100, CompletionTokens: limit}},
		fmt.Errorf("%w: %w", llm.ErrBadAnswer, llm.ErrCutShort)
}

func requestsOf(m *model, choice string) (out []llm.Chat) {
	for _, q := range m.requests {
		if q.ToolChoice == choice {
			out = append(out, q)
		}
	}
	return out
}

func TestAnAnswerCutShortIsAskedForAgainOnceThenTheShelfStands(t *testing.T) {
	r := newRig(t, func(_ int, req llm.Chat) (llm.Answer, error) {
		if req.ToolChoice == "none" {
			return cutShort(req.MaxTokens)
		}
		return llm.Answer{}, nil
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	err := r.h.Run(t.Context(), turn(recommend.TurnRebuild, recommendtest.Declared(1, 5)), false)
	require.ErrorIs(t, err, llm.ErrBadAnswer)
	commits := requestsOf(r.m, "none")
	require.Len(t, commits, 2)
	assert.Equal(t, llm.EffortHigh, commits[0].ReasoningEffort)
	assert.Equal(t, llm.EffortLow, commits[1].ReasoningEffort, "the second try reasons less, so the answer has the room")
}

// talos, 2026-12-16: a rebuild's commit reasoned through its 8,000 tokens
// and the second try, asked the same way, did the same; the shelf was not
// made and the whole turn came round again.
func TestAnAnswerCutShortThenWholeWithLowEffortIsTheShelf(t *testing.T) {
	r := newRig(t, func(_ int, req llm.Chat) (llm.Answer, error) {
		switch {
		case req.ToolChoice == "none" && req.ReasoningEffort == llm.EffortHigh:
			return cutShort(req.MaxTokens)
		case req.ToolChoice == "none":
			b, _ := json.Marshal(picksOf(allowedIn(t, req)[:5], noReason))
			return llm.Answer{Content: string(b), FinishReason: "stop"}, nil
		}
		return llm.Answer{FinishReason: "stop"}, nil
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	assert.Len(t, picks.Picks, 5)
	assert.Equal(t, "qwen", picks.Model, "the model chose them: this is no top-up")
}

// talos, 2026-12-16: three exploring requests ended at exactly their 4,000
// tokens with no tool called, and each was the end of its ask.
func TestAnExploringRequestCutShortIsAskedAgainWithLowEffort(t *testing.T) {
	crime5 := recommendtest.ID("crime", 5)
	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		switch {
		case n == 0:
			return cutShort(req.MaxTokens)
		case n == 1:
			return llm.Answer{ToolCalls: []llm.ToolCall{
				{ID: "a", Name: "similar_titles", Arguments: fmt.Sprintf(`{"id":%q}`, crime5)},
			}, FinishReason: "tool_calls"}, nil
		case req.ToolChoice == "none":
			b, _ := json.Marshal(picksOf(allowedIn(t, req)[:5], noReason))
			return llm.Answer{Content: string(b), FinishReason: "stop"}, nil
		}
		return llm.Answer{FinishReason: "stop"}, nil
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))

	explores := requestsOf(r.m, "auto")
	require.GreaterOrEqual(t, len(explores), 3)
	assert.Equal(t, llm.EffortHigh, explores[0].ReasoningEffort)
	assert.Equal(t, llm.EffortLow, explores[1].ReasoningEffort, "asked again, to reason less")
	assert.Equal(t, explores[0].Messages, explores[1].Messages, "nothing of the answer that was cut short is said back")
	assert.Equal(t, llm.EffortHigh, explores[2].ReasoningEffort, "the next round is the turn's own effort again")
	tools := 0
	for _, m := range explores[2].Messages {
		if m.Role == llm.RoleTool {
			tools++
		}
	}
	assert.Equal(t, 1, tools, "the call the second try made ran")
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	assert.Len(t, picks.Picks, 5)
}

func TestExploringCutShortTwiceGoesOnToTheAnswer(t *testing.T) {
	r := newRig(t, func(_ int, req llm.Chat) (llm.Answer, error) {
		if req.ToolChoice == "none" {
			b, _ := json.Marshal(picksOf(allowedIn(t, req)[:5], noReason))
			return llm.Answer{Content: string(b), FinishReason: "stop"}, nil
		}
		return cutShort(req.MaxTokens)
	})
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false), "the model chooses from what the session showed it")

	require.Len(t, requestsOf(r.m, "auto"), 2, "high effort, then low, and no third")
	require.Len(t, requestsOf(r.m, "none"), 1)
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	assert.Len(t, picks.Picks, 5)
	assert.Equal(t, "qwen", picks.Model)
}

// tokenizer is a server that makes a token of perToken characters and
// counts a request as llama.cpp does: the tools' definitions, every
// message's text and calls, and the chat template's few tokens a message.
type tokenizer struct{ perToken float64 }

func (k tokenizer) count(req llm.Chat) int {
	tools, _ := json.Marshal(req.Tools)
	chars := len(tools)
	for _, m := range req.Messages {
		chars += len(m.Content) + 12
		for _, tc := range m.ToolCalls {
			chars += len(tc.Name) + len(tc.Arguments) + 12
		}
	}
	return int(float64(chars)/k.perToken) + 1
}

// talos, 2026-12-16: the session was sized at four characters a token and
// left 5,000 tokens for an answer the commit was allowed 8,000 of; Qwen
// counted 2.4 characters a token, a commit's prompt was 32,298 tokens of
// 32,768, and the server ended both tries of the answer 469 tokens in. A
// turn is run here against a server that counts as that one does, in a
// context its session does not fit, and every request's prompt and token
// limit are within it.
func TestEveryRequestLeavesItsTokenLimitOfTheContextAsTheServerCounts(t *testing.T) {
	const context = 20000
	crime5 := recommendtest.ID("crime", 5)
	server := tokenizer{perToken: 2.4}
	var counts []int
	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		counted := server.count(req)
		counts = append(counts, counted)
		assert.LessOrEqual(t, counted+req.MaxTokens, context, "request %d: the prompt and its limit of %d", n, req.MaxTokens)
		usage := llm.Usage{PromptTokens: counted, CompletionTokens: 50}
		switch {
		case n == 0:
			return llm.Answer{ToolCalls: []llm.ToolCall{
				{ID: "a", Name: "similar_titles", Arguments: fmt.Sprintf(`{"id":%q}`, crime5)},
				{ID: "b", Name: "search_library", Arguments: `{"kind":"movie","state":"watched","limit":3}`},
			}, FinishReason: "tool_calls", Usage: usage}, nil
		case req.ToolChoice == "none":
			b, _ := json.Marshal(picksOf(allowedIn(t, req)[:5], noReason))
			return llm.Answer{Content: string(b), FinishReason: "stop", Usage: usage}, nil
		}
		return llm.Answer{FinishReason: "stop", Usage: usage}, nil
	})
	r.h.Context = context
	r.moreFilms(t, 60)
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))

	commits := requestsOf(r.m, "none")
	require.Len(t, commits, 1)
	assert.LessOrEqual(t, counts[len(counts)-1], context-harness.CommitTokens)
	// The test is of a session that had to give: the commit's larger limit
	// took more of the window than the exploring had.
	first := requestsOf(r.m, "auto")[0]
	assert.Contains(t, commits[0].Messages[1].Content, "## me/window/recs", "the window is trimmed, not dropped")
	assert.Less(t, len(commits[0].Messages[1].Content), len(first.Messages[1].Content))
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	assert.Len(t, picks.Picks, 5)
}
