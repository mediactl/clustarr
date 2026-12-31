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

package lead_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// model is a library of titles 10, 20 and 30; 30 has no crowd row.
func model(t *testing.T, built int64) *linear.Model {
	t.Helper()
	m, err := linear.New(time.UnixMilli(built), []int32{10, 20, 30}, []uint32{30, 40, 0})
	require.NoError(t, err)
	return m
}

type rows = [][]linear.Neighbor

func n(i uint32, w float32) linear.Neighbor { return linear.Neighbor{Index: i, Weight: w} }

// sample is four leads: 15 and 25, which both titles speak for, 35, which
// title 10 alone does, and 45, which nobody does.
func sample(t *testing.T, m *linear.Model) *lead.Leads {
	t.Helper()
	l, err := lead.New(m, []int32{15, 25, 35, 45}, []uint32{50, 60, 70, 0},
		lead.Table{Name: linear.EASE, K: 2, Rows: rows{{n(1, .5)}, {n(0, .4), n(1, .1)}, nil, nil}},
		lead.Table{Name: linear.Walk, K: 2, Rows: rows{{n(0, .5), n(1, .25)}, {n(1, .75)}, {n(0, .1)}, nil}})
	require.NoError(t, err)
	return l
}

func written(t *testing.T, l *lead.Leads) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, l.Write(&b))
	return b.Bytes()
}

func TestRoundTrip(t *testing.T) {
	m := model(t, 1798675200123)
	want := sample(t, m)
	b := written(t, want)
	// Header, ids and likes, and two tables of four rows of two.
	require.Len(t, b, 32+8*4+2*(24+8*4*2))
	assert.Equal(t, "CRLL", string(b[:4]))
	got, err := lead.Load(bytes.NewReader(b), int64(len(b)), m)
	require.NoError(t, err)
	assert.Equal(t, m.Built(), got.Built())
	require.Equal(t, 4, got.Len())
	for i := range 4 {
		assert.Equal(t, want.ID(i), got.ID(i))
		assert.Equal(t, want.Likes(i), got.Likes(i))
	}
	assert.Equal(t, b, written(t, got))
	p := source.Person{Positives: []int{0, 1}}
	assert.Equal(t, want.Score(source.DefaultOptions(), p), got.Score(source.DefaultOptions(), p))
}

// The offsets in sample's file.
const (
	offIDs      = 32
	offTable1   = 32 + 8*4
	offK1       = offTable1 + 16
	offIndices1 = offTable1 + 24
	offWeights1 = offIndices1 + 32
	offTable2   = offWeights1 + 32
)

func TestLoadRefuses(t *testing.T) {
	u32 := func(off int, v uint32) func([]byte) []byte {
		return func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[off:], v)
			return b
		}
	}
	f32 := func(off int, v float32) func([]byte) []byte { return u32(off, math.Float32bits(v)) }
	text := func(off int, s string) func([]byte) []byte {
		return func(b []byte) []byte {
			copy(b[off:], s)
			return b
		}
	}
	for _, tc := range []struct {
		name   string
		damage func([]byte) []byte
		want   error
	}{
		{"a model file's magic", text(0, "CRLM"), linear.ErrMagic},
		{"format version", u32(4, 2), linear.ErrVersion},
		{"empty", func([]byte) []byte { return nil }, linear.ErrLength},
		{"cut inside the header", func(b []byte) []byte { return b[:20] }, linear.ErrLength},
		{"cut inside the ids", func(b []byte) []byte { return b[:offIDs+4] }, linear.ErrLength},
		{"cut inside a table", func(b []byte) []byte { return b[:len(b)-1] }, linear.ErrLength},
		{"trailing byte", func(b []byte) []byte { return append(b, 0) }, linear.ErrLength},
		{"more leads than bytes", u32(8, math.MaxUint32), linear.ErrLength},
		{"a table too many", u32(12, 3), linear.ErrLength},
		{"a table too few", u32(12, 1), linear.ErrLength},
		{"absurd tables", u32(12, math.MaxUint32), linear.ErrTables},
		{"another build", u32(16, 7), lead.ErrModel},
		{"another library", u32(24, 4), lead.ErrModel},
		{"reserved header", u32(28, 1), linear.ErrReserved},
		{"reserved table", u32(offK1+4, 1), linear.ErrReserved},
		{"ids equal", u32(offIDs+4, 15), linear.ErrIDOrder},
		{"ids descend", u32(offIDs+8, 1), linear.ErrIDOrder},
		{"a lead of the library", u32(offIDs, 10), lead.ErrModel},
		{"index past the library", u32(offIndices1, 3), linear.ErrIndex},
		{"name empty", text(offTable1, "\x00\x00\x00\x00"), linear.ErrTableName},
		{"name unprintable", text(offTable1, "ea\x01e"), linear.ErrTableName},
		{"name not zero-padded", text(offTable1+10, "x"), linear.ErrTableName},
		{"duplicate name", text(offTable2, "ease\x00\x00\x00"), linear.ErrDuplicateTable},
		{"K zero", u32(offK1, 0), linear.ErrNeighbours},
		{"K absurd", u32(offK1, math.MaxUint32), linear.ErrNeighbours},
		{"K past the file", u32(offK1, linear.MaxK), linear.ErrLength},
		{"weight NaN", f32(offWeights1, float32(math.NaN())), linear.ErrWeight},
		{"weight +Inf", f32(offWeights1, float32(math.Inf(1))), linear.ErrWeight},
		{"weight negative", f32(offWeights1+4, -1), linear.ErrWeight},
		{"row ascends", f32(offWeights1+4, .75), linear.ErrRowOrder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := model(t, 1798675200123)
			b := tc.damage(written(t, sample(t, m)))
			l, err := lead.Load(bytes.NewReader(b), 1<<20, m)
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, l)
		})
	}
}

func TestLoadBesideAnotherModel(t *testing.T) {
	b := written(t, sample(t, model(t, 1000)))
	_, err := lead.Load(bytes.NewReader(b), 1<<20, model(t, 1001))
	require.ErrorIs(t, err, lead.ErrModel)
}

func TestLoadCap(t *testing.T) {
	m := model(t, 1)
	b := written(t, sample(t, m))
	_, err := lead.Load(bytes.NewReader(b), int64(len(b))-1, m)
	require.ErrorIs(t, err, linear.ErrTooLarge)
	_, err = lead.Load(bytes.NewReader(b), math.MaxInt64, m)
	require.NoError(t, err)
}

func TestNewRefuses(t *testing.T) {
	m := model(t, 1)
	one := func(ids []int32, likes []uint32, ts ...lead.Table) error {
		_, err := lead.New(m, ids, likes, ts...)
		return err
	}
	ids, likes := []int32{15}, []uint32{1}
	require.ErrorIs(t, one(ids, nil), linear.ErrLength)
	require.ErrorIs(t, one(ids, likes, lead.Table{Name: "ease", K: 1}), linear.ErrLength)
	require.ErrorIs(t, one(ids, likes, lead.Table{Name: "ease", K: 0, Rows: rows{nil}}), linear.ErrNeighbours)
	require.ErrorIs(t, one(ids, likes, lead.Table{Name: "ease", K: 1, Rows: rows{{n(0, 2), n(1, 1)}}}), linear.ErrNeighbours)
	require.ErrorIs(t, one(ids, likes, lead.Table{Name: "ease", K: 1, Rows: rows{{n(3, 1)}}}), linear.ErrIndex)
	require.ErrorIs(t, one([]int32{20}, likes), lead.ErrModel)
}

func TestScore(t *testing.T) {
	l := sample(t, model(t, 1))
	// Title 10 weighs 1 and title 20 weighs 2. Title 30 has no row: it adds
	// nothing, and not to EASE's share either.
	p := source.Person{Positives: []int{1, 0, 2}, Weights: []float32{2, 1, 2}}
	got := l.Score(source.DefaultOptions(), p)
	require.Len(t, got, 3, "45 has no positive to speak for it")

	// EASE: 15 = 2x.5 = 1, 25 = .4 + 2x.1 = .6. Walk: 25 = 2x.75 = 1.5,
	// 15 = .5 + 2x.25 = 1, 35 = .1. Two positives with a row: EASE's share is
	// 2/12.
	ease, walk := 2.0/12, 10.0/12
	f25 := ease/62 + walk/61
	f15 := ease/61 + walk/62
	f35 := walk / 63
	for i, want := range []struct {
		id           int32
		value, crowd float64
		evidence     int
		because      []lead.Because
	}{
		{25, f25, 1, 2, []lead.Because{{Position: 0, Share: 2.0 / 3}, {Position: 1, Share: 1.0 / 3}}},
		{15, f15, (f15 - f35) / (f25 - f35), 2, []lead.Because{{Position: 1, Share: 1}}},
		// EASE has no term: the walk's.
		{35, f35, 0, 1, []lead.Because{{Position: 0, Share: 1}}},
	} {
		x := got[i]
		assert.Equal(t, want.id, x.ID)
		assert.InDelta(t, want.value, x.Value, 1e-7)
		assert.InDelta(t, want.crowd, x.Crowd, 1e-4)
		assert.Equal(t, want.evidence, x.Evidence, "lead %d", x.ID)
		require.Len(t, x.Because, len(want.because), "lead %d", x.ID)
		for k, b := range want.because {
			assert.Equal(t, b.Position, x.Because[k].Position)
			assert.InDelta(t, b.Share, x.Because[k].Share, 1e-6)
		}
	}
	for range 20 {
		require.Equal(t, got, l.Score(source.DefaultOptions(), p))
	}
}

func TestScoreTiesAndDepth(t *testing.T) {
	m := model(t, 1)
	l, err := lead.New(m, []int32{15, 25, 35}, []uint32{50, 60, 70},
		lead.Table{Name: linear.EASE, K: 1, Rows: rows{{n(0, .5)}, {n(0, .5)}, {n(0, .5)}}})
	require.NoError(t, err)
	o := source.DefaultOptions()
	got := l.Score(o, source.Person{Positives: []int{0}})
	require.Len(t, got, 3)
	assert.Equal(t, []int32{15, 25, 35}, []int32{got[0].ID, got[1].ID, got[2].ID}, "ties by id")
	o.Depth = 1
	got = l.Score(o, source.Person{Positives: []int{0}})
	require.Len(t, got, 1, "past the depth of every table")
	assert.InDelta(t, 1, got[0].Crowd, 0, "one alone is the best")
}

// TestScoreScalesToTheTwoHundredth: 300 leads of one title's EASE row and
// 100 more the walk alone holds, so more than 200 are answered.
func TestScoreScalesToTheTwoHundredth(t *testing.T) {
	m := model(t, 1)
	var ids []int32
	var likes []uint32
	var ease, walk rows
	for i := range 300 {
		ids, likes = append(ids, int32(100+i)), append(likes, 30)
		var e, w []linear.Neighbor
		if i < 200 {
			e = []linear.Neighbor{n(0, float32(1000-i))}
		} else {
			w = []linear.Neighbor{n(0, float32(1000-i))}
		}
		ease, walk = append(ease, e), append(walk, w)
	}
	l, err := lead.New(m, ids, likes,
		lead.Table{Name: linear.EASE, K: 1, Rows: ease}, lead.Table{Name: linear.Walk, K: 1, Rows: walk})
	require.NoError(t, err)
	got := l.Score(source.DefaultOptions(), source.Person{Positives: []int{0}})
	require.Len(t, got, 300)
	assert.InDelta(t, 1, got[0].Crowd, 0)
	assert.Positive(t, got[198].Crowd)
	for _, x := range got[199:] {
		assert.InDelta(t, 0, x.Crowd, 0, "lead %d", x.ID)
	}
}

func TestScoreBecauseFloor(t *testing.T) {
	m := model(t, 1)
	l, err := lead.New(m, []int32{15}, []uint32{50},
		lead.Table{Name: linear.EASE, K: 2, Rows: rows{{n(0, .95), n(1, .05)}}})
	require.NoError(t, err)
	got := l.Score(source.DefaultOptions(), source.Person{Positives: []int{0, 1}})
	require.Len(t, got, 1)
	assert.Equal(t, 2, got[0].Evidence, "a small share still speaks")
	require.Len(t, got[0].Because, 1, "but is not named")
	assert.Equal(t, 0, got[0].Because[0].Position)
}

func TestScoreNothing(t *testing.T) {
	l := sample(t, model(t, 1))
	assert.Empty(t, l.Score(source.DefaultOptions(), source.Person{}))
	assert.Empty(t, l.Score(source.DefaultOptions(), source.Person{Positives: []int{2}}), "no positive with a row")
	assert.Panics(t, func() {
		l.Score(source.DefaultOptions(), source.Person{Positives: []int{0}, Weights: []float32{1, 1}})
	})
}

// TestATasteOfTheLeadsIsNotTheMostLiked holds the discount and the weight of a
// well-known positive over films the library lacks (source.TasteOptions).
func TestATasteOfTheLeadsIsNotTheMostLiked(t *testing.T) {
	m, err := linear.New(time.UnixMilli(1), []int32{10, 20, 30}, []uint32{80_000, 1_000, 900})
	require.NoError(t, err)
	// 15 is a hit both speak for; 25 is a small film title 20 speaks for.
	l, err := lead.New(m, []int32{15, 25}, []uint32{64_000, 1_000},
		lead.Table{Name: linear.EASE, K: 2, Rows: rows{{n(0, .5), n(1, .2)}, {n(1, .3)}}},
		lead.Table{Name: linear.Walk, K: 2, Rows: rows{{n(0, .5), n(1, .2)}, {n(1, .3)}}})
	require.NoError(t, err)
	p := source.Person{Positives: []int{0, 1}}
	assert.Equal(t, int32(15), l.Score(source.DefaultOptions(), p)[0].ID)
	assert.Equal(t, int32(25), l.Score(source.TasteOptions(), p)[0].ID)
}
