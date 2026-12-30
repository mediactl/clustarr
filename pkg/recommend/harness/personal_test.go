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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// personRecord is the signals of a person who did watches and has the wanted
// titles on a watchlist, built by signals.Build as the feed builds them.
func personRecord(titles []recommend.Title, pr *recommend.PersonProfile, wanted []string, watches ...recommendtest.Watch) signals.Record {
	byID := map[string]recommend.Title{}
	for _, t := range titles {
		byID[t.ID] = t
	}
	item := func(id string) signals.Item {
		t := byID[id]
		return signals.Item{Kind: t.Kind, Name: t.Name, TmdbID: t.TmdbID, TvdbID: t.TvdbID, Title: t.Title, Year: t.Year}
	}
	ago := func(days float64) time.Time {
		return recommendtest.Now.Add(-time.Duration(days * float64(recommendtest.Day)))
	}
	in := signals.Input{Items: map[string]signals.Item{}, Wanted: map[string]time.Time{}}
	for _, w := range watches {
		in.Items[w.ID] = item(w.ID)
		in.Plays = append(in.Plays, signals.Play{ID: w.ID, At: ago(w.DaysAgo)})
		st := signals.Standing{ID: w.ID, Count: 1, LastAt: ago(w.DaysAgo)}
		if w.Rating > 0 {
			st.Rated, st.Rating, st.RatedAt = true, w.Rating, ago(w.DaysAgo)
		}
		in.Standings = append(in.Standings, st)
	}
	for _, id := range wanted {
		in.Items[id] = item(id)
		in.Wanted[id] = ago(3)
	}
	rec := signals.Build(signals.Record{Account: recommendtest.Account, Username: "owner"}, in, recommendtest.Now)
	rec.Profile = pr
	return rec
}

// put writes rec as account's signals.
func (r *rig) put(t *testing.T, rec signals.Record) {
	t.Helper()
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	_, err = r.sig.Put(t.Context(), signals.Key(rec.Account), b)
	require.NoError(t, err)
}

func (r *rig) profileOf(t *testing.T, rec signals.Record) *profile.Profile {
	t.Helper()
	return profile.Build(rec, recommendtest.Catalog(), nil, recommendtest.Now)
}

// TestAShortAnswerIsFilledOnlyWithTitlesThePersonHasAReasonFor: the model
// names two films; the rest of the shelf is the window, which holds no title
// that has no reason in the person, so the shelf stays short of its limit
// rather than hold the library's best rated.
func TestAShortAnswerIsFilledOnlyWithTitlesThePersonHasAReasonFor(t *testing.T) {
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:2], noReason) }))
	rec := personRecord(recommendtest.Catalog(), nil, nil, recommendtest.Loved()...)
	r.put(t, rec)
	p := r.profileOf(t, rec)
	var unreasoned int
	for _, id := range p.Candidates(recommendtest.Section, recommend.KindMovie) {
		if !p.Reasoned(id) {
			unreasoned++
		}
	}
	require.Positive(t, unreasoned, "the fixture has titles the record does not speak for")

	d := recommendtest.Declared(1, 60)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.NotEmpty(t, picks.Picks)
	assert.Less(t, len(picks.Picks), 60, "not topped up to the limit")
	for _, pk := range picks.Picks {
		assert.True(t, p.Reasoned(recommend.TitleID(pk.Kind, pk.TmdbID)), "%s has no reason in the person", pk.Title)
	}
}

// TestATitleWithNoReasonIsRefusedWhenTheModelNamesIt: the model reads a
// comedy with get_titles, which shows it to the turn, and names it for a
// person whose record speaks for crime films; Top picks refuses it.
func TestATitleWithNoReasonIsRefusedWhenTheModelNamesIt(t *testing.T) {
	odd := recommendtest.ID("comedy", 5)
	fine := recommendtest.ID("crime", 10)
	r := newRig(t, func(n int, req llm.Chat) (llm.Answer, error) {
		if n == 0 {
			return llm.Answer{ToolCalls: []llm.ToolCall{{ID: "g", Name: "get_titles", Arguments: fmt.Sprintf(`{"ids":[%q]}`, odd)}}}, nil
		}
		if req.ToolChoice != "none" {
			return llm.Answer{}, nil
		}
		return llm.Answer{Content: mustJSON(map[string]any{
			"top":   []map[string]any{{"id": odd, "reason": "Funny.", "basis": []string{}}, {"id": fine, "reason": "", "basis": []string{}}},
			"notes": []any{}, "passed": []any{},
		})}, nil
	})
	rec := personRecord(recommendtest.Catalog(), nil, nil, recommendtest.Loved()...)
	r.put(t, rec)
	p := r.profileOf(t, rec)
	require.False(t, p.Reasoned(odd))
	require.True(t, p.Reasoned(fine))
	require.Contains(t, p.Candidates(recommendtest.Section, recommend.KindMovie), odd)

	d := recommendtest.Declared(1, 5)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, _ := r.picksFor(t, d.UID)
	var got []string
	for _, pk := range picks.Picks {
		got = append(got, recommend.TitleID(pk.Kind, pk.TmdbID))
	}
	assert.NotContains(t, got, odd)
	assert.Contains(t, got, fine)
}

// TestAThinPersonWithALikeIsGivenWhatTheyLike: no model request, a shelf of
// the liked topic only, and an avoided title on none.
func TestAThinPersonWithALikeIsGivenWhatTheyLike(t *testing.T) {
	r := newRig(t, func(int, llm.Chat) (llm.Answer, error) {
		return llm.Answer{}, fmt.Errorf("a thin person must not be asked about")
	})
	rec := personRecord(recommendtest.Catalog(), &recommend.PersonProfile{Likes: []string{"comedy"}, Avoids: []string{"comedy-theme-3"}}, nil)
	r.put(t, rec)
	d := recommendtest.Declared(1, 20)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	assert.Len(t, picks.Picks, 11, "the comedies, less the avoided one, three to a franchise")
	for _, pk := range picks.Picks {
		id := recommend.TitleID(pk.Kind, pk.TmdbID)
		assert.Contains(t, id, "m3", id)
		assert.NotEqual(t, recommendtest.ID("comedy", 3), id)
	}
	assert.Empty(t, r.m.requests)
}
