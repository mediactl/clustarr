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
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// nearEnum reads the ids a schema node allows.
func nearEnum(node any) []string {
	return node.(map[string]any)["enum"].([]string)
}

// nearItems is the properties of an array property's items.
func nearItems(schema map[string]any, prop string) map[string]any {
	props := schema["properties"].(map[string]any)
	return props[prop].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
}

// nearModel answers the top ask with its first titles and the near ask by
// reversing Up next and the first panel, giving every pick a reason, and
// naming the panel's pool when it is one.
type nearModel struct {
	topN   int
	drop   string
	rename string
	asked  []string
	near   llm.Chat
}

func (m *nearModel) script(t *testing.T) func(int, llm.Chat) (llm.Answer, error) {
	t.Helper()
	return func(_ int, req llm.Chat) (llm.Answer, error) {
		if req.ToolChoice != "none" {
			return llm.Answer{FinishReason: "stop"}, nil
		}
		m.asked = append(m.asked, req.SchemaName)
		var body map[string]any
		switch req.SchemaName {
		case "shelf_top":
			body = picksOf(allowedIn(t, req)[:m.topN], noReason)
		case "shelf_near":
			m.near = req
			body = map[string]any{"next": []any{}, "panels": []any{}, "notes": []any{}, "passed": []any{}}
			next := slices.Clone(nearEnum(nearItems(req.Schema, "next")["id"]))
			slices.Reverse(next)
			var picks []map[string]any
			for _, id := range next {
				if id == m.drop {
					continue
				}
				picks = append(picks, map[string]any{"id": id, "after": "", "reason": "Model: " + id})
			}
			picks = append(picks, map[string]any{"id": "m999999", "after": "", "reason": "invented"})
			body["next"] = picks
			panel := nearItems(req.Schema, "panels")
			var ps []map[string]any
			for _, id := range nearEnum(panel["picks"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["id"]) {
				if len(ps) < 6 {
					ps = append(ps, map[string]any{"id": id, "reason": "Panel: " + id})
				}
			}
			p := map[string]any{"picks": ps, "name": m.rename}
			if seeds, ok := panel["seed"]; ok {
				p["seed"] = nearEnum(seeds)[0]
			}
			if pools, ok := panel["pool"]; ok {
				p["pool"] = nearEnum(pools)[0]
			}
			body["panels"] = []any{p}
		}
		b, _ := json.Marshal(body)
		return llm.Answer{Content: string(b), FinishReason: "stop"}, nil
	}
}

func nearRun(t *testing.T, kind string, managed bool, rowsN int, m *nearModel) (*rig, recommend.Declared) {
	t.Helper()
	r := newRig(t, m.script(t))
	r.watch(t, recommendtest.Account, managed, recommendtest.Loved()...)
	d := recommendtest.Declared(rowsN, 12)
	require.NoError(t, r.h.Run(t.Context(), turn(kind, d), true))
	return r, d
}

func nearRowOf(p recommend.Picks, key string) (recommend.Row, bool) {
	for _, r := range p.Rows {
		if r.Key == key {
			return r, true
		}
	}
	return recommend.Row{}, false
}

func nearIDs(r recommend.Row) []string {
	var out []string
	for _, p := range r.Picks {
		out = append(out, recommend.TitleID(p.Kind, p.TmdbID))
	}
	return out
}

func TestARebuildAsksTopPicksThenTheRowsAndStoresTheModelsOrderAndReasons(t *testing.T) {
	m := &nearModel{topN: 5}
	r, d := nearRun(t, recommend.TurnRebuild, true, 3, m)
	assert.Equal(t, []string{"shelf_top", "shelf_near"}, m.asked, "a rebuild asks for Top picks first")

	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.Len(t, picks.Picks, 12, "the model named five and the row's other places are filled")
	assert.Equal(t, recommendtest.Account, picks.Account)
	next, ok := nearRowOf(picks, rows.NextKey)
	require.True(t, ok, "Up next is stored")
	assert.GreaterOrEqual(t, len(next.Picks), recommend.MinRowPicks)
	assert.LessOrEqual(t, len(next.Picks), 6)
	for _, p := range next.Picks {
		assert.True(t, strings.HasPrefix(p.Reason, "Model: "), "its reasons are the model's: %q", p.Reason)
		assert.NotEqual(t, "invented", p.Reason)
		assert.NotEqual(t, int64(999999), p.TmdbID, "a title the schema did not offer is refused")
	}
	allowed := nearEnum(nearItems(m.near.Schema, "next")["id"])
	for i := 1; i < len(next.Picks); i++ {
		a := slices.Index(allowed, nearIDs(next)[i-1])
		b := slices.Index(allowed, nearIDs(next)[i])
		assert.Greater(t, a, b, "the model reversed the order it was shown")
	}
	for _, tp := range picks.Picks {
		assert.NotContains(t, allowed, recommend.TitleID(tp.Kind, tp.TmdbID), "Top picks' titles are left out of the rows")
		assert.NotContains(t, nearIDs(next), recommend.TitleID(tp.Kind, tp.TmdbID))
	}
	assert.EqualValues(t, d.Limit, m.near.Schema["properties"].(map[string]any)["next"].(map[string]any)["maxItems"])

	// What the model ordered is kept as the model's.
	mem := r.memory(t, recommendtest.Account)
	for _, mp := range mem.Rows[d.UID]["next"] {
		assert.Contains(t, mp.Basis, rows.ModelBasis)
	}
	assert.Len(t, mem.Rows[d.UID]["next"], len(next.Picks))
}

func TestATitleTheModelDroppedStaysOffItsRowForTheRest(t *testing.T) {
	probe := &nearModel{topN: 5}
	pr, pd := nearRun(t, recommend.TurnRebuild, true, 3, probe)
	first, _ := pr.picksFor(t, pd.UID)
	probed, _ := nearRowOf(first, rows.NextKey)
	// The model leaves out the title it would have put first.
	drop := nearIDs(probed)[0]

	m := &nearModel{topN: 5, drop: drop}
	r, d := nearRun(t, recommend.TurnRebuild, true, 3, m)
	picks, _ := r.picksFor(t, d.UID)
	next, ok := nearRowOf(picks, rows.NextKey)
	require.True(t, ok)
	assert.NotContains(t, nearIDs(next), drop)
	mem := r.memory(t, recommendtest.Account)
	var left []string
	for _, p := range mem.Rows[d.UID][rows.LeftKey] {
		left = append(left, p.ID)
	}
	assert.Contains(t, left, "next/"+drop, "what the model dropped is remembered, so a settling does not put it back")
}

func TestAPoolsOwnPanelTakesTheModelsNameClippedToFiveWords(t *testing.T) {
	m := &nearModel{topN: 5, rename: "Slow burning crime dramas about family and loyalty"}
	r, d := nearRun(t, recommend.TurnRebuild, true, 3, m)
	picks, _ := r.picksFor(t, d.UID)
	var pool recommend.Row
	for _, row := range picks.Rows {
		if strings.HasPrefix(row.Key, "pool-") {
			pool = row
		}
	}
	require.NotEmpty(t, pool.Key, "the crime seeds make a pool with a panel of its own")
	assert.Equal(t, "Slow burning crime dramas about", pool.Title)
}

func TestAnUpdateAsksTheRowsBeforeTopPicks(t *testing.T) {
	m := &nearModel{topN: 5}
	nearRun(t, recommend.TurnUpdate, true, 3, m)
	assert.Equal(t, []string{"shelf_near", "shelf_top"}, m.asked)
}

func TestNoRowsAreAskedOrStoredForAPersonWhoIsNotManagedOrAsksForTopPicksAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		managed bool
		rows    int
	}{"not managed": {false, 3}, "one row": {true, 1}} {
		t.Run(name, func(t *testing.T) {
			m := &nearModel{topN: 5}
			r, d := nearRun(t, recommend.TurnRebuild, tc.managed, tc.rows, m)
			assert.Equal(t, []string{"shelf_top"}, m.asked)
			picks, ok := r.picksFor(t, d.UID)
			require.True(t, ok)
			assert.Empty(t, picks.Rows)
			assert.Empty(t, r.memory(t, recommendtest.Account).Rows[d.UID]["next"])
		})
	}
}

// TestANotesHitsAreCountedOnceATurn: every ask of a turn stores, and a note
// behind a pick they watched and loved gains one hit from the turn, not one
// from each ask (two would make it firm in a single turn).
func TestANotesHitsAreCountedOnceATurn(t *testing.T) {
	m := &nearModel{topN: 5}
	r := newRig(t, m.script(t))
	r.watch(t, recommendtest.Account, true, recommendtest.Loved()...)
	d := recommendtest.Declared(3, 12)
	_, err := memory.Store{KV: r.mem}.Update(t.Context(), recommendtest.Account, func(rec *memory.Record) error {
		rec.Notes = []memory.Note{{N: 1, Text: "Loves slow burn crime dramas", Strength: memory.Tentative, Since: recommendtest.Now}}
		rec.SetRow(d.UID, "top", []memory.Pick{{ID: recommendtest.ID("crime", 0), Basis: []string{"n1"}, AddedAt: recommendtest.Now.Add(-40 * recommendtest.Day)}})
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	require.Equal(t, []string{"shelf_top", "shelf_near"}, m.asked, "two asks, each of which stores")
	notes := r.memory(t, recommendtest.Account).Notes
	require.Len(t, notes, 1)
	assert.Equal(t, 1, notes[0].Hits)
	assert.Equal(t, memory.Tentative, notes[0].Strength, "one watched pick is one hit")
}
