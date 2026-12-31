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

package packet_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

const day = 24 * time.Hour

// built is a list and the packet's input for a person who rated films 1 to
// liked, over films whose every string is padded with fill.
func built(t *testing.T, liked, fill int, declared *recommend.PersonProfile) packet.Input {
	t.Helper()
	films := fixture.Films(60)
	pad := strings.Repeat("x", fill)
	for i := range films {
		f := &films[i]
		f.Title += " " + pad
		f.Genres = []string{"drama", "crime", "war", "genre " + pad}
		f.Directors = []string{"director one " + pad, "director two " + pad}
		f.Keywords = []string{"common", "3d", "imax", "heist " + pad, "cross " + pad, "twin " + pad, "train " + pad, fmt.Sprintf("only %02d %s", i, pad)}
	}
	table := fixture.Rows{}
	var entries []signals.Entry
	for n := 1; n <= liked; n++ {
		for q := liked + 1; q <= 60; q++ {
			table[n] = append(table[n], fixture.Weight{Film: q, Weight: float32(100-q) / 100})
		}
		entries = append(entries, fixture.Rated(n, 10, time.Duration(n)*day))
	}
	rec := fixture.Record(declared, entries...)
	taste := profile.Build(rec, films, nil, fixture.Now)
	lib, err := list.Library(fixture.Model(60, table), recommend.KindMovie, fixture.Library, films, fixture.LastDay)
	require.NoError(t, err)
	l := list.Build(list.Input{
		Taste: taste, Signals: rec, Library: fixture.Library, Source: lib, Encoder: "facts",
		Options: merge.DefaultOptions(), Now: fixture.Now,
	})
	require.GreaterOrEqual(t, len(l.Entries), packet.Head)
	return packet.Input{List: l, Signals: rec, Title: taste.Title, Library: films}
}

func longProfile() *recommend.PersonProfile {
	p := &recommend.PersonProfile{BirthYear: 1980, Sex: "female", Region: "north", Politics: "none", Notes: strings.Repeat("likes slow films. ", 80)}
	for i := range 32 {
		p.Likes = append(p.Likes, fmt.Sprintf("a liked topic number %02d of many", i))
		p.Avoids = append(p.Avoids, fmt.Sprintf("an avoided topic number %02d of many", i))
	}
	return p
}

func TestAPacketIsTheSameBytesAndNamesNobody(t *testing.T) {
	in := built(t, 9, 0, &recommend.PersonProfile{Likes: []string{"heist"}})
	a, b := packet.Build(in), packet.Build(in)
	assert.Equal(t, a.Bytes(), b.Bytes())
	sum := sha256.Sum256(a.Bytes())
	assert.Equal(t, hex.EncodeToString(sum[:]), a.Digest())

	var doc map[string]any
	require.NoError(t, json.Unmarshal(a.Bytes(), &doc))
	assert.Equal(t, "recommend.packet/v1", doc["packet"])
	text := string(a.Bytes())
	for _, never := range []string{`"account"`, `"tmdbID"`, `"id"`, "owner", "2026", "m1\"", "imax", `"3d"`} {
		assert.NotContains(t, text, never)
	}

	require.Len(t, a.Candidates, packet.Head)
	c := a.Candidates[0]
	assert.Equal(t, 1, c.N)
	assert.Equal(t, packet.FromCrowd, c.From)
	assert.Contains(t, []string{packet.High, packet.Some, packet.Low}, c.Confidence)
	assert.Len(t, c.Because, 3)
	assert.Len(t, c.Genres, 3)
	assert.Len(t, c.By, 2)
	// The rarest first: the film's own keyword, then those all carry, by
	// spelling.
	require.Len(t, c.Labels, 5)
	assert.True(t, strings.HasPrefix(c.Labels[0], "only "), c.Labels[0])
	assert.Equal(t, []string{"common", "cross", "heist", "train"}, []string{c.Labels[1], strings.TrimSpace(c.Labels[2]), strings.TrimSpace(c.Labels[3]), strings.TrimSpace(c.Labels[4])})
	assert.Len(t, a.Person.Recent, 8)
	assert.Equal(t, "rated 10 of 10", a.Person.Recent[0].Signal)
	assert.Equal(t, 9, a.Person.History.Rated)
	assert.NotEmpty(t, a.Person.Leans)
	assert.LessOrEqual(t, len(a.Person.Leans), 8)
}

// TestAPacketOverTheBudgetIsCutInOrder: as the strings grow, a later cut is
// never made without every earlier one.
func TestAPacketOverTheBudgetIsCutInOrder(t *testing.T) {
	seen := map[int]bool{}
	for fill := 0; fill <= 90; fill += 2 {
		p := packet.Build(built(t, 9, fill, &recommend.PersonProfile{Likes: []string{"heist"}}))
		require.LessOrEqual(t, len(p.Bytes()), packet.Budget, "fill %d", fill)
		require.GreaterOrEqual(t, len(p.Candidates), packet.MinCandidates, "fill %d", fill)
		c := p.Candidates[0]
		cuts := []bool{
			len(p.Person.Recent) <= 4,
			len(c.Labels) <= 3,
			c.By == nil,
			len(c.Because) <= 2,
			len(p.Person.Leans) <= 4,
			len(p.Candidates) < packet.Head,
		}
		last := 0
		for i, made := range cuts {
			if made {
				last = i + 1
			}
		}
		for i := range last {
			assert.True(t, cuts[i], "fill %d: cut %d made without cut %d: %v", fill, last, i+1, cuts)
		}
		seen[last] = true
		assert.Equal(t, 1, c.N)
		for i, c := range p.Candidates {
			assert.Equal(t, i+1, c.N, "cut from the last")
		}
	}
	assert.True(t, seen[0], "a short packet is not cut")
	assert.True(t, seen[6], "and a long one loses candidates")
}

func TestALongDeclaredProfileStillFits(t *testing.T) {
	p := packet.Build(built(t, 9, 300, longProfile()))
	assert.LessOrEqual(t, len(p.Bytes()), packet.Budget)
	assert.GreaterOrEqual(t, len(p.Candidates), packet.MinCandidates)
}

// order is the ids of the head after moves, and where each stood.
func order(t *testing.T, in packet.Input, moves []packet.Move) (was map[string]int, got []merge.Entry, marks map[string]packet.Mark) {
	t.Helper()
	p := packet.Build(in)
	got, marks = packet.Apply(in.List.Entries, p.Changes(moves), nil)
	was = map[string]int{}
	for i, e := range in.List.Entries {
		was[e.ID] = i + 1
	}
	return was, got, marks
}

func TestNoReplyMovesATitlePastTheLimit(t *testing.T) {
	in := built(t, 3, 0, nil)
	every := func(nudge string) []packet.Move {
		var out []packet.Move
		for n := 1; n <= packet.Head; n++ {
			out = append(out, packet.Move{N: n, Nudge: nudge})
		}
		return out
	}
	tenDrops := every(packet.Up2)
	for i := range 10 {
		tenDrops[i*2].Nudge, tenDrops[i*2].Why = packet.Drop, packet.OffProfile
	}
	split := every(packet.Up2)
	split[9].Nudge = packet.Down2
	odd := []packet.Move{
		{N: 99, Nudge: packet.Up2},
		{N: 3, Nudge: packet.Down2},
		{N: 3, Nudge: packet.Down2},
		{N: 0, Nudge: packet.Drop},
		{N: -1, Nudge: packet.Drop},
		{N: 20, Nudge: packet.Up2},
	}
	cases := map[string][]packet.Move{
		"everything up2": every(packet.Up2), "everything down2": every(packet.Down2),
		"ten drops": tenDrops, "one down2 among up2s": split, "unknown and repeated": odd,
	}
	rng := rand.New(rand.NewPCG(1, 2))
	nudges := []string{packet.Up2, packet.Up1, packet.Keep, packet.Down1, packet.Down2, packet.Drop}
	for i := range 300 {
		var moves []packet.Move
		for n := 1; n <= packet.Head; n++ {
			moves = append(moves, packet.Move{N: n, Nudge: nudges[rng.IntN(len(nudges))]})
		}
		cases[fmt.Sprintf("random %d", i)] = moves
	}
	for name, moves := range cases {
		was, got, marks := order(t, in, moves)
		dropped := len(in.List.Entries) - len(got)
		assert.LessOrEqual(t, dropped, packet.MaxDrop, name)
		seen := map[string]bool{}
		for i, e := range got {
			require.False(t, seen[e.ID], name)
			seen[e.ID] = true
			if i >= packet.Head-dropped {
				assert.Equal(t, in.List.Entries[i+dropped].ID, e.ID, "%s: past the head nothing changes", name)
				continue
			}
			moved := was[e.ID] - (i + 1)
			assert.LessOrEqual(t, max(moved, -moved), packet.MaxMove, "%s: %s", name, e.ID)
			assert.Equal(t, moved, marks[e.ID].Moved, name)
		}
	}
	// Ten drops: the lowest-ranked five are honoured.
	was, got, _ := order(t, in, tenDrops)
	gone := map[int]bool{}
	for _, e := range in.List.Entries {
		if !slices.ContainsFunc(got, func(g merge.Entry) bool { return g.ID == e.ID }) {
			gone[was[e.ID]] = true
		}
	}
	assert.Equal(t, map[int]bool{11: true, 13: true, 15: true, 17: true, 19: true}, gone)
	// An n the packet lacks, or named twice, is skipped.
	was, got, _ = order(t, in, odd)
	assert.Len(t, got, len(in.List.Entries))
	at := func(n int) int {
		return slices.IndexFunc(got, func(e merge.Entry) bool { return was[e.ID] == n }) + 1
	}
	assert.Less(t, at(20), 20, "the one good move is made")
	assert.LessOrEqual(t, at(3), 4, "the repeated n did not move it down")
}

func TestAMoveGoesHalfTheLimitForEachStep(t *testing.T) {
	in := built(t, 3, 0, nil)
	was, got, marks := order(t, in, []packet.Move{{N: 12, Nudge: packet.Up2, Reason: "  because\nof  this "}, {N: 2, Nudge: packet.Down1}})
	at := func(n int) int {
		return slices.IndexFunc(got, func(e merge.Entry) bool { return was[e.ID] == n }) + 1
	}
	// Wanted: 1, 3, 4, 12 at 4 (a tie goes by rank), 5, 2 at 6, then 6.
	assert.Equal(t, 4, at(12))
	assert.Equal(t, 6, at(2))
	assert.Equal(t, "because of this", marks[in.List.Entries[11].ID].Reason)
}

func TestABrokenReplyLeavesTheEnginesOrder(t *testing.T) {
	for name, raw := range map[string]string{
		"not JSON":        `the best one is 3`,
		"cut short":       `{"moves":[{"n":1,"nudge":"up2"`,
		"no moves":        `{}`,
		"null moves":      `{"moves":null}`,
		"another field":   `{"moves":[],"top":[]}`,
		"a move's field":  `{"moves":[{"n":1,"nudge":"up1","title":"x"}]}`,
		"a nudge unknown": `{"moves":[{"n":1,"nudge":"up9"}]}`,
		"a why unknown":   `{"moves":[{"n":1,"nudge":"drop","why":"dull"}]}`,
		"no n":            `{"moves":[{"nudge":"up1"}]}`,
		"a second value":  `{"moves":[]}{}`,
	} {
		_, err := packet.Parse([]byte(raw))
		require.ErrorIs(t, err, packet.ErrReply, name)
	}
	moves, err := packet.Parse([]byte(`{"moves":[{"n":99,"nudge":"keep","reason":""}]}` + "\n"))
	require.NoError(t, err, "an n the packet lacks fits the schema")
	assert.Len(t, moves, 1)

	in := built(t, 3, 0, nil)
	got, marks := packet.Apply(in.List.Entries, nil, nil)
	assert.Equal(t, in.List.Entries, got)
	assert.Empty(t, marks)
}

func TestATemplateReasonNamesTheFirstBecause(t *testing.T) {
	assert.Equal(t, "Like Film 1", packet.Template([]string{"Film 1", "Film 2"}))
	assert.Empty(t, packet.Template(nil))
}
