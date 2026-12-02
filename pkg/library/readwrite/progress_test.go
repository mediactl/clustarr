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
package readwrite_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

func key(kind, name string) readwrite.Key {
	return readwrite.Key{Kind: kind, Namespace: "media", Name: name}
}

// TestProgressOutlivesTheManager: what a pass left -- when its key is next
// due, the keys it named, the planners that passed it -- is there for the
// next manager, the latest pass's; a key whose object is gone leaves
// nothing; the due keys come earliest first.
func TestProgressOutlivesTheManager(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	now := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	p := &readwrite.Progress{DB: st.DB(), Now: func() time.Time { return now }}
	heat, ronin, show := key("MediaFile", "heat"), key("MediaFile", "ronin"), key("Series", "show")

	p.Named(heat, []readwrite.Key{key("Movie", "heat")})
	p.Passed(heat, p.Begin(heat), readwrite.PassRecord{UID: "u-heat", NextDue: now.Add(time.Hour), PlannersVersion: "p1"})
	p.Named(heat, []readwrite.Key{key("Movie", "heat-1995")})
	p.Passed(heat, p.Begin(heat), readwrite.PassRecord{UID: "u-heat", NextDue: now.Add(2 * time.Hour), PlannersVersion: "p2"})
	p.Passed(ronin, p.Begin(ronin), readwrite.PassRecord{UID: "u-ronin", NextDue: now.Add(30 * time.Minute)})
	p.Passed(show, p.Begin(show), readwrite.PassRecord{UID: "u-show", Audited: true}) // no due time
	require.NoError(t, p.Flush(ctx))

	next := &readwrite.Progress{DB: st.DB()}
	keys, due, err := next.Due(ctx, now.Add(3*time.Hour), 10)
	require.NoError(t, err)
	assert.Equal(t, []readwrite.Key{ronin, heat}, keys, "the due keys, earliest first; a key with no due time is not due")
	assert.Equal(t, []time.Time{now.Add(30 * time.Minute), now.Add(2 * time.Hour)}, []time.Time{due[0].UTC(), due[1].UTC()})
	keys, _, err = next.Due(ctx, now.Add(time.Hour), 10)
	require.NoError(t, err)
	assert.Equal(t, []readwrite.Key{ronin}, keys)
	refs, err := next.Refs(ctx, heat)
	require.NoError(t, err)
	assert.Equal(t, []readwrite.Key{key("Movie", "heat-1995")}, refs, "the keys the object's last event woke")
	// A pass leaves the refs as they are: they are the events', not its.
	next.Passed(heat, next.Begin(heat), readwrite.PassRecord{UID: "u-heat", NextDue: now.Add(2 * time.Hour), PlannersVersion: "p2"})
	require.NoError(t, next.Flush(ctx))
	refs, err = next.Refs(ctx, heat)
	require.NoError(t, err)
	assert.Equal(t, []readwrite.Key{key("Movie", "heat-1995")}, refs, "a pass overwrote the keys its object's events wake")
	refs, err = next.Refs(ctx, key("MediaFile", "none"))
	require.NoError(t, err)
	assert.Empty(t, refs)

	var planners string
	var audited *time.Time
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT planners_version FROM library.progress WHERE name = 'heat'`).Scan(&planners))
	assert.Equal(t, "p2", planners)
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT audited_at FROM library.progress WHERE name = 'show'`).Scan(&audited))
	require.NotNil(t, audited)
	// A later pass that is not the pacer's leaves when the key was audited.
	next.Passed(show, next.Begin(show), readwrite.PassRecord{UID: "u-show"})
	require.NoError(t, next.Flush(ctx))
	audited = nil
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT audited_at FROM library.progress WHERE name = 'show'`).Scan(&audited))
	assert.NotNil(t, audited, "a pass that was not the pacer's forgot when the key was audited")

	next.Forget(heat)
	require.NoError(t, next.Flush(ctx))
	refs, err = next.Refs(ctx, heat)
	require.NoError(t, err)
	assert.Empty(t, refs, "a key whose object is gone kept its progress")
}

// TestAnOwedKeyStandsUntilAPassThatBeganAfterIt: a key asked for by
// something no floor replays is written down, and is settled only by a
// pass that began after the asking -- one that was already running may not
// have seen what asked. The next manager finds what still stands, and a
// pass of its settles that too.
func TestAnOwedKeyStandsUntilAPassThatBeganAfterIt(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	p := &readwrite.Progress{DB: st.DB()}
	a, b, c := key("Episode", "a"), key("Episode", "b"), key("Episode", "c")
	owed := func(w *readwrite.Progress) []readwrite.OwedKey {
		t.Helper()
		out, err := w.Owed(ctx)
		require.NoError(t, err)
		return out
	}

	// a: asked, then passed by a pass that began after: settled.
	p.Owe("own/Series", a)
	p.Passed(a, p.Begin(a), readwrite.PassRecord{})
	// b: a pass was running when it was asked for: it stands.
	began := p.Begin(b)
	p.Owe("own/Series", b)
	p.Passed(b, began, readwrite.PassRecord{})
	// c: asked, not passed.
	p.Owe("dubs", c)
	require.NoError(t, p.Flush(ctx))

	next := &readwrite.Progress{DB: st.DB()}
	got := owed(next)
	require.Len(t, got, 2)
	assert.ElementsMatch(t, []readwrite.OwedKey{{Key: b, Trigger: "own/Series"}, {Key: c, Trigger: "dubs"}}, got)

	// The next manager passes b: settled. c is asked for again while its
	// pass runs: it stands.
	next.Passed(b, next.Begin(b), readwrite.PassRecord{})
	began = next.Begin(c)
	next.Owe("backlog", c)
	next.Passed(c, began, readwrite.PassRecord{})
	require.NoError(t, next.Flush(ctx))
	got = owed(&readwrite.Progress{DB: st.DB()})
	require.Len(t, got, 1)
	assert.Equal(t, c, got[0].Key)
	assert.Equal(t, "dubs", got[0].Trigger, "the first asking is the one recorded")
}

// TestACursorIsWrittenWithWhatItStandsOn: one flush is one transaction, so
// a floor or a handled resourceVersion is never stored without the
// progress and owed rows told before it; a floor only moves forward within
// a source's incarnation, and another incarnation starts it over.
func TestACursorIsWrittenWithWhatItStandsOn(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	p := &readwrite.Progress{DB: st.DB()}
	show, ep := key("Series", "show"), key("Episode", "show-s01e01")
	count := func(table string) int {
		var n int
		require.NoError(t, st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM library.`+table).Scan(&n))
		return n
	}

	// The cursors' table refuses writes: nothing of the flush is stored,
	// and all of it is written once the table takes them again.
	_, err := st.DB().ExecContext(ctx, `ALTER TABLE library.cursor ADD CONSTRAINT refuse CHECK (floor < 0) NOT VALID`)
	require.NoError(t, err)
	p.Owe("own/Series", ep)
	p.Handled(show, "41")
	p.Passed(key("MediaFile", "heat"), p.Begin(key("MediaFile", "heat")), readwrite.PassRecord{})
	p.Floor("MediaFile", readwrite.Cursor{Floor: 7, Created: "a"})
	require.Error(t, p.Flush(ctx))
	assert.Zero(t, count("owed"), "an owed row was stored by a flush whose cursor was not")
	assert.Zero(t, count("progress"), "progress was stored by a flush whose cursor was not")
	_, err = st.DB().ExecContext(ctx, `ALTER TABLE library.cursor DROP CONSTRAINT refuse`)
	require.NoError(t, err)
	require.NoError(t, p.Flush(ctx))
	assert.Equal(t, 1, count("owed"))
	handled, err := p.HandledOf(ctx, "Series")
	require.NoError(t, err)
	assert.Equal(t, map[readwrite.Key]string{show: "41"}, handled)
	cursors, err := p.Cursors(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]readwrite.Cursor{"MediaFile": {Floor: 7, Created: "a"}}, cursors)

	// Forward only, whoever writes; another incarnation starts over.
	p.Floor("MediaFile", readwrite.Cursor{Floor: 5, Created: "a"})
	require.NoError(t, p.Flush(ctx))
	late := &readwrite.Progress{DB: st.DB()} // a writer that does not know the stored floor
	late.Floor("MediaFile", readwrite.Cursor{Floor: 6, Created: "a"})
	late.Floor("clustarr-probes", readwrite.Cursor{Floor: 100, Created: "x"})
	require.NoError(t, late.Flush(ctx))
	cursors, err = p.Cursors(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(7), cursors["MediaFile"].Floor, "a floor moved back")
	late.Floor("clustarr-probes", readwrite.Cursor{Floor: 3, Created: "y"})
	require.NoError(t, late.Flush(ctx))
	cursors, err = p.Cursors(ctx)
	require.NoError(t, err)
	assert.Equal(t, readwrite.Cursor{Floor: 3, Created: "y"}, cursors["clustarr-probes"], "a source made again kept its old floor")
}

// TestProgressIsWrittenBehindThePasses: Run flushes what it is told, and
// once more as the manager stops.
func TestProgressIsWrittenBehindThePasses(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	p := &readwrite.Progress{DB: st.DB(), FlushEvery: 10 * time.Millisecond}
	stored := func(name string) bool {
		var n int
		require.NoError(t, st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM library.progress WHERE name = $1`, name).Scan(&n))
		return n == 1
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	p.Passed(key("MediaFile", "one"), 0, readwrite.PassRecord{})
	require.Eventually(t, func() bool { return stored("one") }, 5*time.Second, 5*time.Millisecond, "Run never wrote a pass")
	p.Passed(key("MediaFile", "two"), 0, readwrite.PassRecord{})
	stop()
	require.NoError(t, <-done)
	assert.True(t, stored("two"), "what was passed as the manager stopped was not written")
}

// TestAnOweMadeBeforeItsAddIsSettledByThePassTheAddCauses: the order Owe's
// documentation demands. The owe, then the add, then the pass the add
// causes beginning at once: that pass settles it. Made after the pass has
// begun, the same owe outlives the pass with nothing queued to settle it.
func TestAnOweMadeBeforeItsAddIsSettledByThePassTheAddCauses(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	p := &readwrite.Progress{DB: st.DB()}
	k, late := key("Episode", "in-order"), key("Episode", "add-first")
	queue := make(chan readwrite.Key, 2)

	// In order: owe, add; a worker takes the key at once.
	p.Owe("backlog", k)
	queue <- k
	got := <-queue
	p.Passed(got, p.Begin(got), readwrite.PassRecord{})

	// Out of order: add, the worker begins, then the owe lands.
	queue <- late
	got = <-queue
	began := p.Begin(got)
	p.Owe("backlog", late)
	p.Passed(got, began, readwrite.PassRecord{})

	require.NoError(t, p.Flush(ctx))
	owed, err := (&readwrite.Progress{DB: st.DB()}).Owed(ctx)
	require.NoError(t, err)
	require.Len(t, owed, 1, "an owe made before its add was not settled by the pass the add caused")
	assert.Equal(t, late, owed[0].Key, "the owe that outlives its pass is the one made after the add")
}

// What a start reads of the custom resources: each one's handled version,
// and which of them a pass was ever recorded for. A row an object's event
// alone made -- its refs, its handled version -- is no pass: it carries no
// uid, and its key reads as never passed.
func TestAStartReadsTheResourcesHandledAndPassed(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	p := &readwrite.Progress{DB: st.DB()}
	heat, ronin, profile := key("Movie", "heat"), key("Movie", "ronin"), key("SubtitleProfile", "english")

	p.Handled(heat, "41")
	p.Passed(heat, p.Begin(heat), readwrite.PassRecord{UID: "u-heat"})
	p.Handled(ronin, "7") // its event was dealt with; no pass of it yet
	p.Named(ronin, []readwrite.Key{key("MediaFile", "ronin-file")})
	p.Named(profile, []readwrite.Key{{Kind: "fan-out"}})
	p.Handled(profile, "3")
	require.NoError(t, p.Flush(ctx))

	next := &readwrite.Progress{DB: st.DB()}
	handled, err := next.HandledOf(ctx, "Movie")
	require.NoError(t, err)
	assert.Equal(t, map[readwrite.Key]string{heat: "41", ronin: "7"}, handled)
	passed, err := next.PassedOf(ctx, "Movie")
	require.NoError(t, err)
	assert.Equal(t, map[readwrite.Key]struct{}{heat: {}}, passed, "a key only an event recorded reads as passed")
	for k, want := range map[readwrite.Key]bool{heat: true, ronin: false, key("Movie", "never"): false} {
		known, err := next.Known(ctx, k)
		require.NoError(t, err)
		assert.Equal(t, want, known, k.Name)
	}
	refs, err := next.Refs(ctx, profile)
	require.NoError(t, err)
	assert.Equal(t, []readwrite.Key{{Kind: "fan-out"}}, refs, "the marker of a fan-out did not come back as it was stored")
	// A due time on record, whenever it falls: heat was passed with none.
	due := key("Movie", "due")
	next.Passed(due, next.Begin(due), readwrite.PassRecord{UID: "u-due", NextDue: time.Now().Add(40 * time.Hour)})
	require.NoError(t, next.Flush(ctx))
	for k, want := range map[readwrite.Key]bool{due: true, heat: false, key("Movie", "never"): false} {
		has, err := next.HasDue(ctx, k)
		require.NoError(t, err)
		assert.Equal(t, want, has, k.Name)
	}

	// A deleted resource is forgotten whole.
	next.Forget(profile)
	require.NoError(t, next.Flush(ctx))
	handled, err = (&readwrite.Progress{DB: st.DB()}).HandledOf(ctx, "SubtitleProfile")
	require.NoError(t, err)
	assert.Empty(t, handled)
}

// TestAPacerPassStampsAuditedAt (the ADR-0025 batch, C1): a pass in the
// pacer's lanes sets its key's audited_at to the flush's time; a later pass
// of another trigger leaves audited_at where it was and records the planners
// that passed it and the keys it wakes for the object (its parents, A1-2).
func TestAPacerPassStampsAuditedAt(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	first := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	now := first
	p := &readwrite.Progress{DB: st.DB(), Now: func() time.Time { return now }}
	ep := key("Episode", "s01e01")
	read := func() (audited time.Time, planners, parents string) {
		t.Helper()
		require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT audited_at, planners_version, array_to_string(parents, ',')
			FROM library.progress WHERE kind = $1 AND namespace = $2 AND name = $3`, ep.Kind, ep.Namespace, ep.Name).Scan(&audited, &planners, &parents))
		return audited.UTC(), planners, parents
	}

	p.Passed(ep, p.Begin(ep), readwrite.PassRecord{UID: "u", PlannersVersion: "p1", Audited: true, Parents: []string{"Series/media/dune"}})
	require.NoError(t, p.Flush(ctx))
	audited, planners, parents := read()
	assert.Equal(t, first, audited, "the pacer's pass stamps the flush's time")
	assert.Equal(t, "p1", planners)
	assert.Equal(t, "Series/media/dune", parents)

	now = first.Add(time.Hour)
	p.Passed(ep, p.Begin(ep), readwrite.PassRecord{UID: "u", PlannersVersion: "p2", Parents: []string{"Series/media/dune", "Series/media/dune-2021"}})
	require.NoError(t, p.Flush(ctx))
	audited, planners, parents = read()
	assert.Equal(t, first, audited, "another trigger's pass leaves audited_at alone")
	assert.Equal(t, "p2", planners, "and records the planners that passed it")
	assert.Equal(t, "Series/media/dune,Series/media/dune-2021", parents)
}

// TestTheDueReadIsAnIndexRange (the ADR-0025 batch, A1-7): the due
// loader's read costs the keys that are due, not the library -- a range of
// the partial index progress_next_due that reads no more rows than its
// limit, over 20,000 progress rows of which 10 are due (a key with no due
// time, NULL, is not in the index at all).
func TestTheDueReadIsAnIndexRange(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	_, err := st.DB().ExecContext(ctx, `INSERT INTO library.progress (kind, namespace, name, uid, next_due)
		SELECT 'Episode', 'media', 'e' || g, 'u' || g,
			CASE WHEN g <= 10 THEN $1::timestamptz - make_interval(mins => g)
			     WHEN g % 3 = 0 THEN NULL
			     ELSE $1::timestamptz + make_interval(hours => g) END
		FROM generate_series(1, 20000) g`, now)
	require.NoError(t, err)
	_, err = st.DB().ExecContext(ctx, `ANALYZE library.progress`)
	require.NoError(t, err)

	var plan string
	require.NoError(t, st.DB().QueryRowContext(ctx, `EXPLAIN (ANALYZE, FORMAT JSON) `+readwrite.DueQuery, now, 1500).Scan(&plan))
	assert.Contains(t, plan, `"Index Name": "progress_next_due"`, "the read is a range of the due index")
	assert.NotContains(t, plan, `"Seq Scan"`, "never a scan of every key")
	var nodes []struct {
		Plan struct {
			ActualRows float64 `json:"Actual Rows"`
		} `json:"Plan"`
	}
	require.NoError(t, json.Unmarshal([]byte(plan), &nodes))
	assert.Equal(t, 10.0, nodes[0].Plan.ActualRows, "the due keys and no others")

	keys, _, err := (&readwrite.Progress{DB: st.DB()}).Due(ctx, now, 1500)
	require.NoError(t, err)
	assert.Len(t, keys, 10)
}

// TestThePacersLanesReadInTheirOrder (the ADR-0025 batch, C3): the version
// lane pages, in key order after a cursor, the passed keys whose version is
// not their own kind's (a row only an event made has no pass to redo); the
// audit lane reads the never-audited first, then the oldest audit; the
// stats answer the oldest audit and the progress rows' size.
func TestThePacersLanesReadInTheirOrder(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	_, err := st.DB().ExecContext(ctx, `INSERT INTO library.progress (kind, namespace, name, uid, planners_version, audited_at) VALUES
		('Episode', 'media', 'a', 'u', 'old', $1),
		('Episode', 'media', 'b', 'u', 'ep2', NULL),
		('Episode', 'media', 'c', 'u', 'old', $2),
		('Episode', 'media', 'd', '', 'old', NULL),
		('MediaFile', 'media', 'f', 'u', 'old', $3),
		('Album', 'media', 'z', 'u', 'old', $3)`, at.Add(-2*time.Hour), at.Add(-time.Hour), at.Add(-30*time.Minute))
	require.NoError(t, err)
	p := &readwrite.Progress{DB: st.DB()}
	versions := map[string]string{"Episode": "ep2", "MediaFile": "mf2"}

	behind, err := p.VersionBehind(ctx, versions, readwrite.Key{}, 10)
	require.NoError(t, err)
	assert.Equal(t, []readwrite.Key{key("Episode", "a"), key("Episode", "c"), key("MediaFile", "f")}, behind,
		"behind their own kind's version, in key order; d only an event made, b current, Album not asked")
	page, err := p.VersionBehind(ctx, versions, key("Episode", "a"), 1)
	require.NoError(t, err)
	assert.Equal(t, []readwrite.Key{key("Episode", "c")}, page, "a page after the cursor")

	next, err := p.AuditNext(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, []readwrite.Key{key("Episode", "b"), key("Episode", "a"), key("Episode", "c")}, next[:3], "never audited first, then the oldest")
	assert.Len(t, next, 5, "every passed key; d had no pass")

	oldest, keys, err := p.AuditStats(ctx)
	require.NoError(t, err)
	assert.Equal(t, at.Add(-2*time.Hour), oldest.UTC())
	assert.Equal(t, 6, keys, "an unanalysed table is counted once")
}

// TestAnAuditRequestRunsOnce (C9): `manager library audit` writes a
// request the pacer finds pending until it records it as run; a newer
// request made while one ran stays pending after the older is recorded,
// and the walk is every passed key in key order, page by page.
func TestAnAuditRequestRunsOnce(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	p := &readwrite.Progress{DB: st.DB(), Now: time.Now}

	_, pending, err := p.AuditRequested(ctx)
	require.NoError(t, err)
	assert.False(t, pending, "none requested")

	require.NoError(t, p.RequestAudit(ctx))
	first, pending, err := p.AuditRequested(ctx)
	require.NoError(t, err)
	assert.True(t, pending, "requested")
	require.NoError(t, p.AuditFinished(ctx, first))
	_, pending, err = p.AuditRequested(ctx)
	require.NoError(t, err)
	assert.False(t, pending, "run: never run again")

	require.NoError(t, p.RequestAudit(ctx))
	second, _, err := p.AuditRequested(ctx)
	require.NoError(t, err)
	require.True(t, second.After(first))
	require.NoError(t, p.AuditFinished(ctx, first))
	_, pending, err = p.AuditRequested(ctx)
	require.NoError(t, err)
	assert.True(t, pending, "an older run's end leaves the newer request pending")

	// The walk's position: stored for its request, read back by a
	// restarted pacer, ignored for an older one, reset by a newer request.
	mark := key("MediaFile", "m")
	require.NoError(t, p.AuditMark(ctx, second, mark))
	got, err := p.AuditResumeAt(ctx, second)
	require.NoError(t, err)
	assert.Equal(t, mark, got, "a restart resumes where the walk stood")
	require.NoError(t, p.AuditMark(ctx, first, key("Series", "z")))
	got, err = p.AuditResumeAt(ctx, second)
	require.NoError(t, err)
	assert.Equal(t, mark, got, "an older walk's mark leaves the newer request's")
	require.NoError(t, p.RequestAudit(ctx))
	third, _, err := p.AuditRequested(ctx)
	require.NoError(t, err)
	got, err = p.AuditResumeAt(ctx, third)
	require.NoError(t, err)
	assert.Zero(t, got, "a new request walks from the start")

	keys := []readwrite.Key{key("Episode", "b"), key("MediaFile", "a"), key("Episode", "a"), key("Series", "s")}
	for _, k := range keys {
		p.Passed(k, p.Begin(k), readwrite.PassRecord{UID: "u-" + k.Name})
	}
	gone := key("MediaFile", "never")
	p.Passed(gone, p.Begin(gone), readwrite.PassRecord{}) // not found: no uid, not walked
	require.NoError(t, p.Flush(ctx))
	var walked []readwrite.Key
	after := readwrite.Key{}
	for {
		page, err := p.KeysAfter(ctx, after, 2)
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		walked = append(walked, page...)
		after = page[len(page)-1]
	}
	assert.Equal(t, []readwrite.Key{key("Episode", "a"), key("Episode", "b"), key("MediaFile", "a"), key("Series", "s")}, walked,
		"every passed key once, in key order")
}

// TestAPassIsRecordedWithWhenItWasPassed (the architect's condition B,
// 2026-12-02): a pass's flush records when it passed, which an audit pass
// that writes reads to tell a key the latest start should have woken from
// one an event mapping missed; an event's row (refs alone) and a key never
// passed have none. Falsify by leaving passed_at out of the pass's upsert.
func TestAPassIsRecordedWithWhenItWasPassed(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	p := &readwrite.Progress{DB: st.DB(), Now: func() time.Time { return now }}
	heat, named, never := key("Episode", "heat"), key("Episode", "named"), key("Episode", "never")
	p.Passed(heat, p.Begin(heat), readwrite.PassRecord{UID: "u-heat"})
	p.Named(named, []readwrite.Key{key("Series", "show")})
	require.NoError(t, p.Flush(ctx))

	at, err := p.PassedAt(ctx, heat)
	require.NoError(t, err)
	assert.True(t, now.Equal(at), "passed at the flush: %v", at)
	for _, k := range []readwrite.Key{named, never} {
		at, err := p.PassedAt(ctx, k)
		require.NoError(t, err)
		assert.True(t, at.IsZero(), "%s was never passed: %v", k.Name, at)
	}

	// A later pass moves it.
	now = now.Add(time.Hour)
	p.Passed(heat, p.Begin(heat), readwrite.PassRecord{UID: "u-heat"})
	require.NoError(t, p.Flush(ctx))
	at, err = p.PassedAt(ctx, heat)
	require.NoError(t, err)
	assert.True(t, now.Equal(at), "the later pass: %v", at)
}
