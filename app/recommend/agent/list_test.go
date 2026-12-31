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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// newFilm is a title of the catalog with no crowd row and as many votes as any
// other; released after the dataset's last day unless a test says otherwise.
const newFilm = 25

// listedCatalog is rt.Catalog with one crime film released after the
// dataset's last day.
func listedCatalog() []recommend.Title { return catalogReleased(2025) }

// catalogReleased is listedCatalog with that film released in year.
func catalogReleased(year int32) []recommend.Title {
	titles := rt.Catalog()
	for i := range titles {
		if titles[i].ID == rt.ID("crime", newFilm) {
			titles[i].Year = year
		}
	}
	return titles
}

// seen are the three films the person finished and rated nothing of.
func seen() []rt.Watch {
	return []rt.Watch{{ID: rt.ID("crime", 0), DaysAgo: 4}, {ID: rt.ID("crime", 1), DaysAgo: 3}, {ID: rt.ID("crime", 2), DaysAgo: 2}}
}

// crowdFilms are the films the public liked beside the three.
func crowdFilms() []string {
	var out []string
	for i := 3; i < 20; i++ {
		out = append(out, rt.ID("crime", i))
	}
	return out
}

// listedModel is a model over the movies of titles: each of the three
// watched films leads to the crowd's films, and by content to the new one,
// which has no crowd row.
func listedModel(t *testing.T, titles []recommend.Title, built time.Time) *linear.Model {
	t.Helper()
	var ids []int32
	for _, ti := range titles {
		if ti.Kind == recommend.KindMovie {
			ids = append(ids, int32(ti.TmdbID))
		}
	}
	slices.Sort(ids)
	at := func(id string) uint32 {
		_, tmdb, ok := recommend.ParseTitleID(id)
		require.True(t, ok)
		i, ok := slices.BinarySearch(ids, int32(tmdb))
		require.True(t, ok)
		return uint32(i)
	}
	rows := make([][]linear.Neighbor, len(ids))
	for _, w := range seen() {
		for n, id := range crowdFilms() {
			rows[at(w.ID)] = append(rows[at(w.ID)], linear.Neighbor{Index: at(id), Weight: float32(30 - n)})
		}
		rows[at(w.ID)] = append(rows[at(w.ID)], linear.Neighbor{Index: at(rt.ID("crime", newFilm)), Weight: 1})
	}
	likes := make([]uint32, len(ids))
	for i := range likes {
		likes[i] = 100
	}
	likes[at(rt.ID("crime", newFilm))] = 0
	var tables []*linear.Table
	// By content, far more than twenty films are nearer than the new one.
	content := make([][]linear.Neighbor, len(ids))
	for _, w := range seen() {
		content[at(w.ID)] = slices.Clone(rows[at(w.ID)][:len(crowdFilms())])
		for i := range 20 {
			content[at(w.ID)] = append(content[at(w.ID)], linear.Neighbor{Index: at(rt.ID("scifi", i)), Weight: 5})
		}
		content[at(w.ID)] = append(content[at(w.ID)], linear.Neighbor{Index: at(rt.ID("crime", newFilm)), Weight: 1})
		rows[at(w.ID)] = rows[at(w.ID)][:len(crowdFilms())]
	}
	for _, name := range []string{linear.EASE, linear.Walk, linear.Content} {
		from := rows
		if name == linear.Content {
			from = content
		}
		table, err := linear.NewTable(name, len(crowdFilms())+21, from)
		require.NoError(t, err)
		tables = append(tables, table)
	}
	m, err := linear.New(built, ids, likes, tables...)
	require.NoError(t, err)
	return m
}

// putModel writes m as the train task does.
func putModel(t *testing.T, bus events.Bus, m *linear.Model) {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, m.Write(&b))
	meta := train.Meta{Library: rt.Section, Kind: string(recommend.KindMovie), Built: m.Built(), Encoder: "facts", LastDay: fixture.LastDay}
	_, err := bus.ObjectStore(events.BucketRecommendModels).Put(t.Context(), train.ModelObject(rt.Section), &b,
		events.ObjectMeta{Metadata: meta.Metadata("test")})
	require.NoError(t, err)
}

// listRig is the recommend domain as Register wires it on an in-memory bus,
// with no model server answering.
type listRig struct {
	bus    *membus.Bus
	titles []recommend.Title
	n      int
}

// listOf is the recommend domain over titles, with the model server at
// llmURL.
func listOf(t *testing.T, titles []recommend.Title, llmURL string, model, managed bool, watches ...rt.Watch) *listRig {
	t.Helper()
	bus := membus.New(clockwork.NewRealClock())
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	r := &listRig{bus: bus, titles: titles}
	for _, ti := range r.titles {
		b, err := json.Marshal(ti)
		require.NoError(t, err)
		_, err = bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(ti.Kind, ti.TmdbID), b)
		require.NoError(t, err)
	}
	r.watched(t, managed, watches...)
	if model {
		putModel(t, bus, listedModel(t, r.titles, fixture.Built))
	}
	mgr := &registerMgr{}
	_, err := agent.Register(t.Context(), mgr, bus, agent.Options{LLMURL: llmURL, LLMModel: "qwen"})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, run := range mgr.runnables {
		wg.Go(func() { _ = run.Start(ctx) })
	}
	t.Cleanup(func() { cancel(); wg.Wait() })
	return r
}

// watched writes the person's signals record, as the manager's feed does.
func (r *listRig) watched(t *testing.T, managed bool, watches ...rt.Watch) {
	t.Helper()
	b, err := json.Marshal(rt.Record(managed, r.titles, watches...))
	require.NoError(t, err)
	_, err = r.bus.KV(events.BucketRecommendSignals).Put(t.Context(), signals.Key(rt.Account), b)
	require.NoError(t, err)
}

func (r *listRig) publish(t *testing.T, subject string, p schema.Payload) {
	t.Helper()
	name, data, err := schema.Encode(p)
	require.NoError(t, err)
	r.n++
	_, err = r.bus.Publish(t.Context(), subject, &events.Envelope{
		ID: "t" + strconv.Itoa(r.n), Type: "test", Schema: name, Source: "test", Key: "k", Time: time.Now(), Data: data,
	})
	require.NoError(t, err)
}

func (r *listRig) settle(t *testing.T) {
	t.Helper()
	r.publish(t, events.WorkRecommendSettleSubject(fmt.Sprint(rt.Account)), schema.RecommendSettleTask{Settle: settleTask(6, rt.Account)})
}

// list waits for the person's list to hold what ok says.
func (r *listRig) list(t *testing.T, ok func(list.Record) bool) list.Record {
	t.Helper()
	var rec list.Record
	require.Eventually(t, func() bool {
		got, found, err := list.Read(context.Background(), r.bus.KV(events.BucketRecommendLists), rt.Account, rt.Section)
		if err != nil || !found || !ok(got) {
			return false
		}
		rec = got
		return true
	}, 10*time.Second, 10*time.Millisecond)
	return rec
}

// picks waits for the collection's answer.
func (r *listRig) picks(t *testing.T, ok func(recommend.Picks) bool) recommend.Picks {
	t.Helper()
	var p recommend.Picks
	require.Eventually(t, func() bool {
		e, err := r.bus.KV(events.BucketRecommend).Get(context.Background(), "uid-top")
		if err != nil {
			return false
		}
		var got recommend.Picks
		if json.Unmarshal(e.Value, &got) != nil || !ok(got) {
			return false
		}
		p = got
		return true
	}, 10*time.Second, 10*time.Millisecond)
	return p
}

func entryIDs(rec list.Record) []string {
	var out []string
	for _, e := range rec.Entries {
		out = append(out, e.ID)
	}
	return out
}

func anyList(list.Record) bool       { return true }
func written(p recommend.Picks) bool { return len(p.Picks) > 0 }

// fromList is an answer the list task wrote: a turn that ran before the first
// list may have answered already.
func fromList(p recommend.Picks) bool { return written(p) && p.Picks[0].Parts != nil }

func TestAPersonWithThreePlaysGetsAListTheCrowdLeadsWithTheModelServerStopped(t *testing.T) {
	// Two plays more than the three: with fewer than five titles a turn asks
	// no model at all.
	five := append(seen(), rt.Watch{ID: rt.ID("scifi", 22), DaysAgo: 5}, rt.Watch{ID: rt.ID("scifi", 23), DaysAgo: 6})
	// The model server answers every request with a failure, and counts them.
	var asked atomic.Int32
	llmStopped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.Error(w, "stopped", http.StatusServiceUnavailable)
	}))
	t.Cleanup(llmStopped.Close)
	r := listOf(t, listedCatalog(), llmStopped.URL, true, true, five...)
	// A turn whose model cannot be reached changes none of it.
	r.publish(t, events.WorkRecommendTurnSubject(fmt.Sprint(rt.Account)), schema.RecommendTurnTask{
		Account: rt.Account, Kind: recommend.TurnRebuild, Collections: settleTask(6, rt.Account).Collections,
	})
	require.Eventually(t, func() bool { return asked.Load() > 0 }, 10*time.Second, 10*time.Millisecond, "the turn asked the model")
	r.settle(t)
	rec := r.list(t, anyList)
	assert.Equal(t, list.SourceJoin, rec.Source)
	assert.Equal(t, strconv.FormatInt(fixture.Built.UnixMilli(), 10), rec.Model)
	assert.Equal(t, "facts", rec.Encoder)
	assert.NotZero(t, rec.Signals, "the revision of the signals it was made from")
	ids := entryIDs(rec)
	for _, id := range ids[:5] {
		assert.Contains(t, crowdFilms(), id, "the crowd leads")
	}
	assert.Contains(t, ids[:20], rt.ID("crime", newFilm), "a title with no row, newer than the dataset, stands in the first twenty")
	for _, w := range seen() {
		assert.NotContains(t, ids, w.ID)
	}

	p := r.picks(t, fromList)
	assertInListOrder(t, rec, pickIDs(p.Picks))
	assert.Equal(t, ids[:5], pickIDs(p.Picks)[:5])
	for i, pk := range p.Picks {
		require.NotNil(t, pk.Parts)
		if i < 5 {
			assert.Positive(t, pk.Score)
			assert.Positive(t, pk.Parts.Crowd)
			assert.Contains(t, pk.Reason, "Like crime 0")
		}
	}
	require.NotEmpty(t, p.Rows, "rows are formed from the list")
	for _, row := range p.Rows {
		if row.Key != "next" {
			assertInListOrder(t, rec, pickIDs(row.Picks))
		}
	}

	// A play changes the list.
	first := ids[0]
	r.watched(t, true, append(five, rt.Watch{ID: first, DaysAgo: 0.01})...)
	r.settle(t)
	next := r.list(t, func(l list.Record) bool { return l.Signals > rec.Signals })
	assert.NotContains(t, entryIDs(next), first)
	got := r.picks(t, func(p recommend.Picks) bool { return len(p.Picks) > 0 && !slices.Contains(pickIDs(p.Picks), first) })
	assertInListOrder(t, next, pickIDs(got.Picks))
}

func TestAFilmNoNewerThanTheDatasetTakesNoReservedPlace(t *testing.T) {
	r := listOf(t, catalogReleased(2000), "http://127.0.0.1:1", true, true, seen()...)
	r.settle(t)
	ids := entryIDs(r.list(t, anyList))
	assert.NotContains(t, ids[:20], rt.ID("crime", newFilm))
}

// answers is a model that names the titles of want it may, in that order.
type answers struct{ want []string }

func (m answers) Chat(_ context.Context, req llm.Chat) (llm.Answer, error) {
	if req.ToolChoice != "none" {
		return llm.Answer{}, nil
	}
	enum := req.Schema["properties"].(map[string]any)["top"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"].([]string)
	var top []map[string]any
	for _, id := range m.want {
		if slices.Contains(enum, id) {
			top = append(top, map[string]any{"id": id, "reason": "A patient one.", "basis": []string{}})
		}
	}
	b, _ := json.Marshal(map[string]any{"top": top, "notes": []any{}, "passed": []any{}})
	return llm.Answer{Content: string(b)}, nil
}

func TestATurnsAnswerAfterAListAddsReasonsAndOrdersNothing(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(1, rt.Account)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	before, _ := r.read(t, "uid-top")
	require.Greater(t, len(before.Picks), 3)

	// The model names two of the list's picks, last first, and titles that
	// are not on the shelf.
	ids := pickIDs(before.Picks)
	named := []string{ids[len(ids)-1], ids[2]}
	want := slices.Clone(named)
	for i := range 26 {
		if id := rt.ID("scifi", i); !slices.Contains(ids, id) {
			want = append(want, id)
		}
	}
	h := &harness.Harness{
		Model: answers{want}, ModelName: "qwen", Profiles: r.settler.Profiles, Memory: r.memory,
		Signals: r.settler.Signals, Picks: r.picks, Lists: r.settler.Lists, Clock: r.settler.Clock.Now,
	}
	require.NoError(t, h.Run(t.Context(), recommend.Turn{Account: rt.Account, Kind: recommend.TurnRebuild, Collections: task.Collections}, false))

	after, _ := r.read(t, "uid-top")
	assert.Equal(t, ids, pickIDs(after.Picks), "nothing moved, came or went")
	assert.Equal(t, "qwen", after.Model)
	for _, p := range after.Picks {
		if slices.Contains(named, recommend.TitleID(p.Kind, p.TmdbID)) {
			assert.Equal(t, "A patient one.", p.Reason)
		} else {
			assert.NotEqual(t, "A patient one.", p.Reason)
		}
	}
	mem, _, err := r.memory.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	var kept []string
	for _, p := range mem.Rows["uid-top"]["top"] {
		kept = append(kept, p.ID)
	}
	assert.Equal(t, ids, kept)

	// And the next list keeps what the model said.
	require.NoError(t, r.settler.Settle(t.Context(), task))
	again, _ := r.read(t, "uid-top")
	for _, p := range again.Picks {
		if slices.Contains(named, recommend.TitleID(p.Kind, p.TmdbID)) {
			assert.Equal(t, "A patient one.", p.Reason)
		}
	}
}

// TestSettlesRunWhileTheModelIsSwapped is for -race: the list task reads the
// holder while a training's object swaps it, and builds the library again.
func TestSettlesRunWhileTheModelIsSwapped(t *testing.T) {
	bus := membus.New(clockwork.NewRealClock())
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	titles := listedCatalog()
	holders := running(t, bus)
	s := &agent.Settler{
		Picks: bus.KV(events.BucketRecommend), Memory: memory.Store{KV: bus.KV(events.BucketRecommendMemory)},
		Lists: bus.KV(events.BucketRecommendLists), Signals: bus.KV(events.BucketRecommendSignals),
		Models: holders, Catalog: settleTitles(titles), Clock: clockwork.NewRealClock(),
		Profiles: settleProfiles{rt.Profile(true, nil, seen()...)},
	}
	versions := []time.Time{fixture.Built, fixture.Built.Add(time.Hour), fixture.Built.Add(2 * time.Hour)}
	read := func() string {
		rec, _, err := list.Read(context.Background(), s.Lists, rt.Account, rt.Section)
		require.NoError(t, err)
		return rec.Model
	}
	for _, v := range versions {
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range 20 {
				assert.NoError(t, s.Settle(context.Background(), settleTask(6, rt.Account)))
			}
		}()
		putModel(t, bus, listedModel(t, titles, v))
		<-done
		// The swap is taken up by the next list.
		require.Eventually(t, func() bool {
			return holders.Model(rt.Section) != nil && holders.Model(rt.Section).Built().Equal(v)
		}, 5*time.Second, 5*time.Millisecond)
		require.NoError(t, s.Settle(context.Background(), settleTask(6, rt.Account)))
		require.Equal(t, strconv.FormatInt(v.UnixMilli(), 10), read())
	}
}

// TestATitleWatchedOffTheListsPicksIsStillCountedByTheNextTurnOnce: the list
// task takes it off the shelf at once and leaves the turn to read what became
// of it.
func TestATitleWatchedOffTheListsPicksIsStillCountedByTheNextTurnOnce(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(1, rt.Account)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	before, _ := r.read(t, "uid-top")
	watched := pickIDs(before.Picks)[0]
	counter := metrics.RecommendPicksWatchedTotal.WithLabelValues("top", list.SourceJoin)
	counted := counterValue(t, counter)

	ws := append(rt.Loved(), rt.Watch{ID: watched, DaysAgo: 0.1, Rating: 9})
	r.settler.Profiles = settleProfiles{rt.Profile(true, nil, ws...)}
	require.NoError(t, r.settler.Settle(t.Context(), task))
	require.NoError(t, r.settler.Settle(t.Context(), task))
	after, _ := r.read(t, "uid-top")
	assert.NotContains(t, pickIDs(after.Picks), watched)
	assert.InDelta(t, counted, counterValue(t, counter), 1e-9, "the turn counts Top picks")

	h := &harness.Harness{
		Model: answers{}, ModelName: "qwen", Profiles: r.settler.Profiles, Memory: r.memory,
		Signals: r.settler.Signals, Picks: r.picks, Lists: r.settler.Lists, Clock: r.settler.Clock.Now,
	}
	turn := recommend.Turn{Account: rt.Account, Kind: recommend.TurnRebuild, Collections: task.Collections}
	require.NoError(t, h.Run(t.Context(), turn, false))
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.InDelta(t, counted+1, counterValue(t, counter), 1e-9)
	mem, _, err := r.memory.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	for _, p := range mem.Rows["uid-top"]["top"] {
		assert.NotEqual(t, watched, p.ID)
	}
	final, _ := r.read(t, "uid-top")
	assert.Equal(t, pickIDs(after.Picks), pickIDs(final.Picks))
}

// listedUnder is the picks bucket with the list task running between a turn's
// read and its write.
type listedUnder struct {
	events.KV
	once   sync.Once
	settle func()
}

func (k *listedUnder) Create(ctx context.Context, key string, v []byte, opts ...events.KVOption) (uint64, error) {
	k.once.Do(k.settle)
	return k.KV.Create(ctx, key, v, opts...)
}

func (k *listedUnder) Update(ctx context.Context, key string, v []byte, rev uint64) (uint64, error) {
	k.once.Do(k.settle)
	return k.KV.Update(ctx, key, v, rev)
}

// TestATurnOpenedBeforeTheFirstListWritesNothingOverIt: the list task writes
// while the turn is writing; its picks and rows stand.
func TestATurnOpenedBeforeTheFirstListWritesNothingOverIt(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(1, rt.Account)
	var want recommend.Picks
	under := &listedUnder{KV: r.picks, settle: func() {
		require.NoError(t, r.settler.Settle(t.Context(), task))
		want, _ = r.read(t, "uid-top")
	}}
	h := &harness.Harness{
		Model: answers{}, ModelName: "qwen", Profiles: r.settler.Profiles, Memory: r.memory,
		Signals: r.settler.Signals, Picks: under, Lists: r.settler.Lists, Clock: r.settler.Clock.Now,
	}
	turn := recommend.Turn{Account: rt.Account, Kind: recommend.TurnRebuild, Collections: task.Collections}
	require.NoError(t, h.Run(t.Context(), turn, true))
	require.NotEmpty(t, want.Picks, "the list task ran inside the turn's write")
	got, _ := r.read(t, "uid-top")
	assert.Equal(t, pickIDs(want.Picks), pickIDs(got.Picks))
	assert.Equal(t, want.Rows, got.Rows)
	require.NotNil(t, got.Picks[0].Parts)
}

// recorded is answers keeping what it was shown.
type recorded struct {
	answers
	mu   sync.Mutex
	seen strings.Builder
}

func (m *recorded) Chat(ctx context.Context, req llm.Chat) (llm.Answer, error) {
	m.mu.Lock()
	for _, msg := range req.Messages {
		m.seen.WriteString(msg.Content)
	}
	m.mu.Unlock()
	if props, ok := req.Schema["properties"].(map[string]any); ok && props["top"] == nil {
		return llm.Answer{Content: `{"next":[],"panels":[],"notes":[],"passed":[]}`}, nil
	}
	return m.answers.Chat(ctx, req)
}

// TestACollectionWithAPromptKeepsTheTurnsPicksBesideOneThatTakesTheList: the
// same person and library, one settle and one turn. The list knows nothing of
// a person's words about a collection, so the turn chooses and orders it.
func TestACollectionWithAPromptKeepsTheTurnsPicksBesideOneThatTakesTheList(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(6, rt.Account)
	asked := task.Collections[0]
	asked.UID, asked.Name, asked.Prompt = "uid-asked", "asked", "lighter things for a weeknight"
	task.Collections = append(task.Collections, asked)

	require.NoError(t, r.settler.Settle(t.Context(), task))
	listed, _ := r.read(t, "uid-top")
	require.Greater(t, len(listed.Picks), 4)
	_, err := r.picks.Get(t.Context(), "uid-asked")
	require.ErrorIs(t, err, events.ErrKeyNotFound, "a prompted collection waits on the model")
	rec, ok := r.listOf(t)
	require.True(t, ok)

	// The model names the list's picks from last to first, for both.
	want := pickIDs(listed.Picks)
	slices.Reverse(want)
	model := &recorded{answers: answers{want}}
	h := &harness.Harness{
		Model: model, ModelName: "qwen", Profiles: r.settler.Profiles, Memory: r.memory,
		Signals: r.settler.Signals, Picks: r.picks, Lists: r.settler.Lists, Clock: r.settler.Clock.Now,
	}
	turn := recommend.Turn{Account: rt.Account, Kind: recommend.TurnRebuild, Collections: task.Collections}
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.Contains(t, model.seen.String(), "The shelf's owner asks: "+asked.Prompt)
	answered, _ := r.read(t, "uid-asked")
	require.GreaterOrEqual(t, len(answered.Picks), len(want))
	assert.Equal(t, want, pickIDs(answered.Picks)[:len(want)], "the turn's titles in the turn's order")

	require.NoError(t, r.settler.Settle(t.Context(), task))
	plain, _ := r.read(t, "uid-top")
	assert.Equal(t, pickIDs(listed.Picks), pickIDs(plain.Picks), "in list order")
	assertInListOrder(t, rec, pickIDs(plain.Picks))
	require.NotNil(t, plain.Picks[0].Parts)
	assert.Equal(t, "A patient one.", plain.Picks[0].Reason, "with the turn's reasons attached")

	got, _ := r.read(t, "uid-asked")
	assert.Equal(t, pickIDs(answered.Picks), pickIDs(got.Picks), "the settle leaves the turn's picks")
	assert.Nil(t, got.Picks[0].Parts)
	require.NotEmpty(t, got.Rows, "and forms its rows beside them")
	mem, _, err := r.memory.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	for key, ps := range mem.Rows["uid-asked"] {
		if key == "left" {
			continue
		}
		for _, p := range ps {
			assert.Equal(t, rows.SourceTurn, p.Source, "%s on %s", p.ID, key)
		}
	}
	for _, p := range mem.Rows["uid-top"]["top"] {
		assert.Equal(t, rec.Source, p.Source, p.ID)
	}

	// A watched pick of it is counted as the turn's.
	counter := metrics.RecommendPicksWatchedTotal.WithLabelValues("top", rows.SourceTurn)
	counted := counterValue(t, counter)
	watched := pickIDs(got.Picks)[0]
	r.settler.Profiles = settleProfiles{rt.Profile(true, nil, append(rt.Loved(), rt.Watch{ID: watched, DaysAgo: 0.1, Rating: 9})...)}
	h.Profiles = r.settler.Profiles
	require.NoError(t, r.settler.Settle(t.Context(), task))
	turn.Collections = []recommend.Declared{asked}
	require.NoError(t, h.Run(t.Context(), turn, false))
	assert.InDelta(t, counted+1, counterValue(t, counter), 1e-9)
}
