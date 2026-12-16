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

package memory_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

func store(t *testing.T) memory.Store {
	t.Helper()
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(context.Background(), events.Default()))
	return memory.Store{KV: bus.KV(events.BucketRecommendMemory)}
}

func TestReadAbsentThenCreate(t *testing.T) {
	ctx := context.Background()
	s := store(t)
	_, ok, err := s.Read(ctx, 42)
	require.NoError(t, err)
	assert.False(t, ok)

	rec, err := s.Update(ctx, 42, func(r *memory.Record) error {
		assert.Equal(t, int64(42), r.Account, "a created record carries its account")
		r.Ledger = "loved m603"
		return nil
	})
	require.NoError(t, err)
	assert.False(t, rec.UpdatedAt.IsZero())

	got, ok, err := s.Read(ctx, 42)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "loved m603", got.Ledger)
	assert.Equal(t, int64(42), got.Account)

	// The key is the account as a decimal.
	e, err := s.KV.Get(ctx, "42")
	require.NoError(t, err)
	assert.Contains(t, string(e.Value), `"account":42`)
}

func TestUpdateErrorWritesNothing(t *testing.T) {
	ctx := context.Background()
	s := store(t)
	_, err := s.Update(ctx, 1, func(r *memory.Record) error { r.Ledger = "x"; return fmt.Errorf("no") })
	require.Error(t, err)
	_, ok, _ := s.Read(ctx, 1)
	assert.False(t, ok)
}

// TestUpdateIsCompareAndSwap: writers that race lose nothing.
func TestUpdateIsCompareAndSwap(t *testing.T) {
	ctx := context.Background()
	s := store(t)
	const writers = 4
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Go(func() {
			_, err := s.Update(ctx, 7, func(r *memory.Record) error {
				r.Pass(fmt.Sprintf("m%d", i), "test", now)
				return nil
			})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	got, _, err := s.Read(ctx, 7)
	require.NoError(t, err)
	assert.Len(t, got.Passed, writers, "every writer's change is in the record")
}

// TestUpdateAppliesTheCaps: what a writer leaves over a cap is cut as it is
// written.
func TestUpdateAppliesTheCaps(t *testing.T) {
	ctx := context.Background()
	s := store(t)
	rec, err := s.Update(ctx, 9, func(r *memory.Record) error {
		for i := range 30 {
			r.Notes = append(r.Notes, memory.Note{N: i + 1, Text: strings.Repeat("é", 300), Strength: memory.Tentative, Since: now})
		}
		for i := range 25 {
			r.Journal = append(r.Journal, memory.Turn{At: now.Add(time.Duration(i) * time.Minute), Kind: "update"})
		}
		r.Passed = append(r.Passed, memory.Passed{ID: "m1", At: time.Now().Add(-200 * day)})
		return nil
	})
	require.NoError(t, err)
	assert.Len(t, rec.Notes, memory.MaxNotes)
	assert.Len(t, rec.Journal, memory.MaxJournal)
	for _, n := range rec.Notes {
		assert.LessOrEqual(t, len([]rune(n.Text)), memory.MaxNoteText)
	}
	assert.Empty(t, rec.Passed, "an entry of 200 days has lapsed")
	// The last 20 turns are kept, the oldest 5 dropped.
	assert.Equal(t, now.Add(5*time.Minute), rec.Journal[0].At)
}

func TestNotes(t *testing.T) {
	var r memory.Record
	for i := range 24 {
		r.AddNote(memory.Note{Text: fmt.Sprintf("tentative %d", i), Strength: memory.Tentative, Since: now.Add(time.Duration(i) * time.Hour)}, now)
	}
	firm := r.AddNote(memory.Note{Text: "firm one", Strength: memory.Firm, Hits: 0}, now)
	assert.Len(t, r.Notes, memory.MaxNotes)
	assert.Equal(t, 25, firm.N, "numbers are not reused")
	// The oldest tentative note went, the firm one stayed.
	texts := map[string]bool{}
	for _, n := range r.Notes {
		texts[n.Text] = true
	}
	assert.False(t, texts["tentative 0"])
	assert.True(t, texts["tentative 1"])
	assert.True(t, texts["firm one"])

	// A note with hits outlives one without, at the same strength.
	var q memory.Record
	for i := range 24 {
		hits := 1
		if i == 5 {
			hits = 0
		}
		q.Notes = append(q.Notes, memory.Note{N: i + 1, Text: fmt.Sprintf("n%d", i), Strength: memory.Tentative, Since: now.Add(-time.Duration(i) * day), Hits: hits})
	}
	q.AddNote(memory.Note{Text: "new", Strength: memory.Tentative, Hits: 1}, now)
	for _, n := range q.Notes {
		assert.NotEqual(t, "n5", n.Text, "the note nobody hit goes first")
	}

	long := (&memory.Record{}).AddNote(memory.Note{Text: strings.Repeat("x", 500)}, now)
	assert.Len(t, long.Text, memory.MaxNoteText)
	assert.Equal(t, memory.Tentative, long.Strength, "a note is tentative until the model says firm")
}

func TestPassed(t *testing.T) {
	var r memory.Record
	for i := range 65 {
		r.Pass(fmt.Sprintf("m%d", i), "why", now.Add(time.Duration(i)*time.Minute))
	}
	assert.Len(t, r.Passed, memory.MaxPassed)
	assert.False(t, r.IsPassed("m0"), "the oldest are dropped")
	assert.True(t, r.IsPassed("m64"))

	r.Pass("m64", "again", now.Add(day))
	assert.Len(t, r.Passed, memory.MaxPassed, "passing a title twice keeps one entry")

	r.Unpass("m64")
	assert.False(t, r.IsPassed("m64"))

	// 179 days stays, 181 lapses.
	var l memory.Record
	l.Pass("keep", "", now.Add(-179*day))
	l.Pass("lapse", "", now.Add(-181*day))
	l.Lapse(now)
	assert.True(t, l.IsPassed("keep"))
	assert.False(t, l.IsPassed("lapse"))
}

func TestPoolIDsAreNeverReused(t *testing.T) {
	var r memory.Record
	assert.Equal(t, "p1", r.NewPoolID())
	assert.Equal(t, "p2", r.NewPoolID())
	r.Pools = []memory.Pool{{ID: "p2", Kind: recommend.KindMovie}}
	assert.Equal(t, "p3", r.NewPoolID(), "p1 was dissolved and is not given again")
	p, ok := r.Pool("p2")
	require.True(t, ok)
	assert.Equal(t, "p2", p.ID)
	_, ok = r.Pool("p1")
	assert.False(t, ok)
}

func TestRowsAndPins(t *testing.T) {
	var r memory.Record
	picks := []memory.Pick{{ID: "m1", AddedAt: now}, {ID: "m2", AddedAt: now}}
	r.SetRow("uid-1", "top", picks)
	r.SetRow("uid-1", "seed-m603", picks[:1])
	assert.Len(t, r.Rows["uid-1"], 2)
	r.SetRow("uid-1", "top", nil)
	assert.Len(t, r.Rows["uid-1"], 1)
	r.SetRow("uid-1", "seed-m603", nil)
	assert.Empty(t, r.Rows, "the last row removed takes the collection with it")

	big := make([]memory.Pick, memory.MaxRowPicks+10)
	r.SetRow("u", "top", big)
	assert.Len(t, r.Rows["u"]["top"], memory.MaxRowPicks)

	for i := range memory.MaxPins + 5 {
		r.AddPin(memory.Pin{Op: memory.PinMove, Title: fmt.Sprintf("m%d", i), At: now})
	}
	assert.Len(t, r.Pins, memory.MaxPins)
	assert.Equal(t, "m5", r.Pins[0].Title, "the oldest pins go")
}
