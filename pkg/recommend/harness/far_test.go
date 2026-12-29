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
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// farModel answers the top ask with its first titles, the near ask with
// nothing, and the far ask by naming each source's ethos and the first of
// its candidates, with one title no schema offered and one with nothing to
// say it shares.
type farModel struct {
	asked   []string
	far     llm.Chat
	failFar bool
	// bare says the model names the complements with no shares.
	bare bool
}

func (m *farModel) script(t *testing.T) func(int, llm.Chat) (llm.Answer, error) {
	t.Helper()
	return func(_ int, req llm.Chat) (llm.Answer, error) {
		if req.ToolChoice != "none" {
			return llm.Answer{FinishReason: "stop"}, nil
		}
		m.asked = append(m.asked, req.SchemaName)
		var body map[string]any
		switch req.SchemaName {
		case "shelf_top":
			body = picksOf(allowedIn(t, req)[:5], noReason)
		case "shelf_near":
			body = map[string]any{"next": []any{}, "panels": []any{}, "notes": []any{}, "passed": []any{}}
		case "shelf_far":
			if m.failFar {
				return llm.Answer{}, fmt.Errorf("%w: connection refused", llm.ErrUnavailable)
			}
			m.far = req
			props := req.Schema["properties"].(map[string]any)
			srcKeys := props["sources"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["source"].(map[string]any)["enum"].([]string)
			ids := props["far"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"].([]string)
			var sources, far []any
			for _, k := range srcKeys {
				sources = append(sources, map[string]any{"source": k, "ethos": "Men who bet everything on one clean job and lose it to each other", "keywords": []string{"heist", "betrayal", "not-a-keyword-of-theirs"}})
			}
			for _, id := range ids[:6] {
				shares := "the same nerve"
				if m.bare {
					shares = ""
				}
				far = append(far, map[string]any{"id": id, "source": srcKeys[0], "shares": shares, "differs": "a French documentary of the fifties", "reason": ""})
			}
			far = append(far, map[string]any{"id": "m999999", "source": srcKeys[0], "shares": "x", "differs": "y", "reason": "invented"})
			body = map[string]any{"sources": sources, "far": far, "notes": []any{}, "passed": []any{}}
		}
		b, _ := json.Marshal(body)
		return llm.Answer{Content: string(b), FinishReason: "stop"}, nil
	}
}

// farRig is a rig whose library also holds the complements.
func farRig(t *testing.T, m *farModel) *rig {
	t.Helper()
	r := newRig(t, m.script(t))
	for _, title := range recommendtest.Complements() {
		b, err := json.Marshal(title)
		require.NoError(t, err)
		_, err = r.cat.Put(t.Context(), recommend.CatalogKey(title.Kind, title.TmdbID), b)
		require.NoError(t, err)
	}
	r.watch(t, recommendtest.Account, true, recommendtest.Loved()...)
	return r
}

func TestARebuildAsksForSomethingDifferentLastAndStoresTheEthosAndTheRow(t *testing.T) {
	m := &farModel{}
	r := farRig(t, m)
	d := recommendtest.Declared(5, 12)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	assert.Equal(t, []string{"shelf_top", "shelf_near", "shelf_far"}, m.asked, "far comes after the others")

	props := m.far.Schema["properties"].(map[string]any)
	far := props["far"].(map[string]any)
	assert.EqualValues(t, rows.FarSize, far["maxItems"])
	shownIDs := far["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"].([]string)
	for _, id := range shownIDs {
		assert.True(t, strings.HasPrefix(id, "m8"), "only the band's titles may be named, not %s", id)
	}

	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.NotNil(t, picks.Far, "the row is stored")
	assert.Equal(t, recommend.RowFar, picks.Far.Kind)
	assert.Equal(t, "far", picks.Far.Key)
	assert.Equal(t, "Something different", picks.Far.Title)
	assert.Len(t, picks.Far.Picks, 6, "the invented title is dropped")
	for _, pk := range picks.Far.Picks {
		assert.NotEqual(t, int64(999999), pk.TmdbID)
		assert.Contains(t, pk.Reason, "Shares: the same nerve Differs: a French documentary", "a blank reason is built from the two")
	}

	mem := r.memory(t, recommendtest.Account)
	stored := mem.Rows[d.UID]["far"]
	require.Len(t, stored, 6)
	assert.Equal(t, "the same nerve", stored[0].Shares)
	assert.Equal(t, "a French documentary of the fifties", stored[0].Differs)
	var named []memory.Pool
	for _, p := range mem.Pools {
		if p.Ethos != "" {
			named = append(named, p)
		}
	}
	require.NotEmpty(t, named, "the far ask is the one that first names an ethos")
	assert.Equal(t, []string{"heist", "betrayal"}, named[0].EthosKeywords, "a keyword no seed holds is dropped")
	assert.False(t, named[0].NamedAt.IsZero())
	assert.NotEmpty(t, mem.Rows[d.UID][harness.FarSeenKey])
}

func TestSomethingDifferentIsNotAskedBelowFiveRows(t *testing.T) {
	m := &farModel{}
	r := farRig(t, m)
	d := recommendtest.Declared(4, 12)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	assert.NotContains(t, m.asked, "shelf_far")
	picks, _ := r.picksFor(t, d.UID)
	assert.Nil(t, picks.Far)
}

func TestAComplementWithNothingItSharesIsLeftOut(t *testing.T) {
	m := &farModel{bare: true}
	r := farRig(t, m)
	d := recommendtest.Declared(5, 12)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, _ := r.picksFor(t, d.UID)
	assert.Nil(t, picks.Far, "a complement with no word on what it shares is a worse pick: no row")
	assert.Empty(t, r.memory(t, recommendtest.Account).Rows[d.UID]["far"])
	var ethos bool
	for _, p := range r.memory(t, recommendtest.Account).Pools {
		ethos = ethos || p.Ethos != ""
	}
	assert.True(t, ethos, "the ethos it wrote is still kept")
}

func TestAModelThatCannotBeReachedLeavesTheRowAsItStandsAndMakesNone(t *testing.T) {
	m := &farModel{}
	r := farRig(t, m)
	d := recommendtest.Declared(5, 12)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	first, _ := r.picksFor(t, d.UID)
	require.NotNil(t, first.Far)

	m.failFar = true
	r.clock.Advance(recommendtest.Day)
	err := r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true)
	require.NoError(t, err, "on the last delivery the shelf stands")
	again, _ := r.picksFor(t, d.UID)
	require.NotNil(t, again.Far)
	assert.Equal(t, first.Far.Picks, again.Far.Picks, "the row stands as it was")

	// With no row yet there is none.
	m2 := &farModel{failFar: true}
	r2 := farRig(t, m2)
	d2 := recommendtest.Declared(5, 12)
	require.NoError(t, r2.h.Run(t.Context(), turn(recommend.TurnRebuild, d2), true))
	p2, _ := r2.picksFor(t, d2.UID)
	assert.Nil(t, p2.Far)
	assert.Empty(t, r2.memory(t, recommendtest.Account).Rows[d2.UID]["far"], "nothing fills a complements row with no model")
}

func TestAnUpdateAsksForSomethingDifferentOnlyWhenASourcesSeedsChanged(t *testing.T) {
	m := &farModel{}
	r := farRig(t, m)
	d := recommendtest.Declared(5, 12)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))

	m.asked = nil
	r.clock.Advance(recommendtest.Day)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnUpdate, d), true))
	assert.NotContains(t, m.asked, "shelf_far", "the seeds are the ones the row was made from")

	// A new seed changes the crime pool's seeds.
	r.watch(t, recommendtest.Account, true, append(recommendtest.Loved(), recommendtest.Watch{ID: recommendtest.ID("crime", 5), DaysAgo: 0.5, Rating: 10})...)
	m.asked = nil
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnUpdate, d), true))
	assert.True(t, slices.Contains(m.asked, "shelf_far"), "asked: %v", m.asked)
}
