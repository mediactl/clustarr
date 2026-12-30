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

package library_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

type outbox struct {
	kind, name, event string
	old, new          sql.NullString
	version           int64
}

func readOutbox(t *testing.T, db *sql.DB) []outbox {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT kind, name, event, old, new, version FROM library.event ORDER BY seq`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []outbox
	for rows.Next() {
		var o outbox
		require.NoError(t, rows.Scan(&o.kind, &o.name, &o.event, &o.old, &o.new, &o.version))
		out = append(out, o)
	}
	require.NoError(t, rows.Err())
	return out
}

func mediaKind(t *testing.T, st *library.Store) *library.Schema {
	t.Helper()
	return st.Schemas().For(schema.GroupVersionKind{Group: catalogGroup, Version: "v1alpha1", Kind: "MediaFile"})
}

func patchStatus(t *testing.T, st *library.Store, name, status string) {
	t.Helper()
	_, err := st.Patch(t.Context(), mediaKind(t, st), "default", name, []byte(`{"status":`+status+`}`), "catalog", true)
	require.NoError(t, err)
}

// TestAWriteMovingAnEventedColumnMakesOneOutboxRow: a write that moves the
// column makes one row with the old and new value and the row's new version;
// one that moves none of them makes none, whether it changes the object or
// nothing at all; an insert that gives a value makes one, from NULL; a delete
// makes none. Falsify by dropping the IS DISTINCT FROM test from the
// generated function.
func TestAWriteMovingAnEventedColumnMakesOneOutboxRow(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	_, err := st.Create(ctx, mediaFile("f1", map[string]any{"path": "/data/f1.mkv", "mediaRef": map[string]any{"kind": "episode", "name": "e"}}, nil), "clustarr")
	require.NoError(t, err)
	assert.Empty(t, readOutbox(t, st.DB()), "a create with no value for an evented column makes none")

	patchStatus(t, st, "f1", `{"transcode":{"phase":"Running"}}`)
	got := readOutbox(t, st.DB())
	require.Len(t, got, 1)
	assert.Equal(t, "MediaFile", got[0].kind)
	assert.Equal(t, "f1", got[0].name)
	assert.Equal(t, "transcode-phase", got[0].event)
	assert.False(t, got[0].old.Valid, "old is NULL: there was no value")
	assert.Equal(t, "Running", got[0].new.String)
	var version int64
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT version FROM library.mediafile WHERE name = 'f1'`).Scan(&version))
	assert.Equal(t, version, got[0].version)

	// The same value again changes nothing; another field changes the object
	// and moves no evented column.
	patchStatus(t, st, "f1", `{"transcode":{"phase":"Running"}}`)
	patchStatus(t, st, "f1", `{"graft":{"phase":"Running"},"naming":{"current":true}}`)
	assert.Len(t, readOutbox(t, st.DB()), 1)

	// One write moving two columns makes two rows, at one version.
	patchStatus(t, st, "f1", `{"transcode":{"phase":"Succeeded"},"subtitles":{"phase":"Satisfied","cutoffMet":true}}`)
	got = readOutbox(t, st.DB())
	require.Len(t, got, 3)
	assert.Equal(t, "Running", got[1].old.String)
	assert.Equal(t, "Succeeded", got[1].new.String)
	assert.Equal(t, "subtitles-phase", got[2].event)
	assert.Equal(t, got[1].version, got[2].version)
	assert.Greater(t, got[1].version, got[0].version)

	// An insert that gives a value is a move from NULL.
	wrote, err := st.CopyIn(ctx, mediaKind(t, st), mediaFile("f2", map[string]any{"path": "/data/f2.mkv", "mediaRef": map[string]any{"kind": "episode", "name": "e"}},
		map[string]any{"transcode": map[string]any{"phase": "Failed"}}))
	require.NoError(t, err)
	require.True(t, wrote)
	got = readOutbox(t, st.DB())
	require.Len(t, got, 4)
	assert.Equal(t, outbox{kind: "MediaFile", name: "f2", event: "transcode-phase", new: sql.NullString{String: "Failed", Valid: true}, version: got[3].version}, got[3])

	// A delete makes none.
	require.NoError(t, st.Delete(ctx, mediaKind(t, st), "default", "f1", library.Preconditions{}))
	assert.Len(t, readOutbox(t, st.DB()), 4)
}

// TestABooleanEventCarriesItsValueAsText: has_file on an Episode.
func TestABooleanEventCarriesItsValueAsText(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	sch := st.Schemas().For(schema.GroupVersionKind{Group: catalogGroup, Version: "v1alpha1", Kind: "Episode"})
	ep := mediaFile("e1", map[string]any{"seriesRef": "show", "seasonNumber": int64(1), "episodeNumber": int64(1)}, nil)
	ep.Object["kind"] = "Episode"
	_, err := st.Create(ctx, ep, "clustarr")
	require.NoError(t, err)
	_, err = st.Patch(ctx, sch, "default", "e1", []byte(`{"status":{"hasFile":true}}`), "catalog", true)
	require.NoError(t, err)
	_, err = st.Patch(ctx, sch, "default", "e1", []byte(`{"status":{"hasFile":false}}`), "catalog", true)
	require.NoError(t, err)
	got := readOutbox(t, st.DB())
	require.Len(t, got, 2)
	assert.Equal(t, "has-file", got[0].event)
	assert.Equal(t, "true", got[0].new.String)
	assert.Equal(t, "true", got[1].old.String)
	assert.Equal(t, "false", got[1].new.String)
}

func eventsFunction(t *testing.T, db *sql.DB, table string) (comment string, xmin string, found bool) {
	t.Helper()
	err := db.QueryRowContext(t.Context(), `
		SELECT COALESCE(d.description, ''), p.xmin::text FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace AND n.nspname = 'library'
		LEFT JOIN pg_description d ON d.objoid = p.oid AND d.objsubid = 0
		WHERE p.proname = 'events_' || $1`, table).Scan(&comment, &xmin)
	if err == sql.ErrNoRows {
		return "", "", false
	}
	require.NoError(t, err)
	return comment, xmin, true
}

func hasEventsTrigger(t *testing.T, db *sql.DB, table string) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM pg_trigger WHERE tgrelid = ('library.' || $1)::regclass AND tgname = 'events' AND NOT tgisinternal`, table).Scan(&n))
	return n == 1
}

// TestTheEventsFunctionFollowsTheRegistry: a second migration leaves the
// function alone; a changed set of evented columns replaces it and the new
// set is what is recorded; a kind with none has neither function nor trigger,
// and the registry's set brings them back. Falsify by comparing no hash.
func TestTheEventsFunctionFollowsTheRegistry(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	st := migrate(t, dsn, nil)
	ctx := t.Context()
	c0, x0, ok := eventsFunction(t, st.DB(), "mediafile")
	require.True(t, ok)
	require.NotEmpty(t, c0)
	require.True(t, hasEventsTrigger(t, st.DB(), "mediafile"))
	_, _, ok = eventsFunction(t, st.DB(), "episode")
	assert.True(t, ok)

	migrate(t, dsn, nil)
	c1, x1, _ := eventsFunction(t, st.DB(), "mediafile")
	assert.Equal(t, c0, c1)
	assert.Equal(t, x0, x1, "an unchanged registry does not replace the function")

	media := mediaKind(t, st)
	without := func(drop string) []library.TypedColumn {
		var out []library.TypedColumn
		for _, c := range media.TypedColumns() {
			if c.Name == drop {
				c.Event = ""
			}
			out = append(out, c)
		}
		return out
	}
	alt, err := media.WithTypedForTest(without("subtitles_phase"))
	require.NoError(t, err)
	st2 := migrate(t, dsn, schemasWith(t, alt))
	c2, x2, _ := eventsFunction(t, st.DB(), "mediafile")
	assert.NotEqual(t, c0, c2)
	assert.NotEqual(t, x0, x2)
	_, err = st2.Create(ctx, mediaFile("f1", map[string]any{"path": "/data/f1.mkv", "mediaRef": map[string]any{"kind": "episode", "name": "e"}}, nil), "clustarr")
	require.NoError(t, err)
	patchStatus(t, st2, "f1", `{"transcode":{"phase":"Running"},"subtitles":{"phase":"Satisfied","cutoffMet":true}}`)
	got := readOutbox(t, st.DB())
	require.Len(t, got, 1, "the dropped event is no longer recorded")
	assert.Equal(t, "transcode-phase", got[0].event)

	// None evented: the trigger and its function are dropped.
	var none []library.TypedColumn
	for _, c := range media.TypedColumns() {
		c.Event = ""
		none = append(none, c)
	}
	alt, err = media.WithTypedForTest(none)
	require.NoError(t, err)
	migrate(t, dsn, schemasWith(t, alt))
	_, _, ok = eventsFunction(t, st.DB(), "mediafile")
	assert.False(t, ok)
	assert.False(t, hasEventsTrigger(t, st.DB(), "mediafile"))
	patchStatus(t, st2, "f1", `{"transcode":{"phase":"Succeeded"}}`)
	assert.Len(t, readOutbox(t, st.DB()), 1)

	// And back.
	migrate(t, dsn, nil)
	c3, _, ok := eventsFunction(t, st.DB(), "mediafile")
	require.True(t, ok)
	assert.Equal(t, c0, c3)
	assert.True(t, hasEventsTrigger(t, st.DB(), "mediafile"))
}

// TestAnEventNameThatIsNoSubjectTokenDoesNotBuild: an event is lowercase
// kebab-case, and a kind names each once.
func TestAnEventNameThatIsNoSubjectTokenDoesNotBuild(t *testing.T) {
	all, err := library.Embedded()
	require.NoError(t, err)
	sch := all[schema.GroupKind{Group: catalogGroup, Kind: "MediaFile"}]
	col := func(name, path, event string) library.TypedColumn {
		return library.TypedColumn{Name: name, Path: path, Type: library.TypeText, Index: library.IndexBtree, Event: event}
	}
	for name, c := range map[string]struct {
		cols []library.TypedColumn
		want string
	}{
		"upper":  {[]library.TypedColumn{col("a", "status.transcode.phase", "Phase")}, "kebab"},
		"dotted": {[]library.TypedColumn{col("a", "status.transcode.phase", "a.b")}, "kebab"},
		"edge":   {[]library.TypedColumn{col("a", "status.transcode.phase", "a-")}, "kebab"},
		"twice": {[]library.TypedColumn{
			col("a", "status.transcode.phase", "phase"),
			col("b", "status.subtitles.phase", "phase"),
		}, "another column"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := sch.WithTypedForTest(c.cols)
			require.ErrorContains(t, err, c.want)
		})
	}
	_, err = sch.WithTypedForTest([]library.TypedColumn{col("a", "status.transcode.phase", "transcode-phase")})
	require.NoError(t, err)
}

// TestTheOutboxIsTrimmedWithTheFeedAndWakesItsListeners.
func TestTheOutboxIsTrimmedWithTheFeedAndWakesItsListeners(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	wake, stop := st.SubscribeEvents("MediaFile")
	defer stop()
	other, stopOther := st.SubscribeEvents("Episode")
	defer stopOther()
	require.Eventually(t, func() bool { // the listener's first signal: connected
		select {
		case <-wake:
			return true
		default:
			return false
		}
	}, 5*time.Second, 10*time.Millisecond)
	for len(other) > 0 {
		<-other
	}
	time.Sleep(200 * time.Millisecond)
	for len(wake) > 0 {
		<-wake
	}
	for len(other) > 0 {
		<-other
	}
	_, err := st.Create(ctx, mediaFile("f1", map[string]any{"path": "/data/f1.mkv", "mediaRef": map[string]any{"kind": "episode", "name": "e"}}, nil), "clustarr")
	require.NoError(t, err)
	patchStatus(t, st, "f1", `{"transcode":{"phase":"Running"}}`)
	select {
	case <-wake:
	case <-time.After(5 * time.Second):
		t.Fatal("an outbox row's commit did not wake its kind's listener")
	}
	assert.Empty(t, other, "another kind's listener is not woken by it")

	evs, err := st.Events(ctx, "MediaFile", 0, 10)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	head, err := st.EventHead(ctx, "MediaFile")
	require.NoError(t, err)
	assert.Equal(t, evs[0].Seq, head)
	more, err := st.Events(ctx, "MediaFile", head, 10)
	require.NoError(t, err)
	assert.Empty(t, more)

	require.NoError(t, st.Trim(context.WithoutCancel(ctx), 0))
	assert.Empty(t, readOutbox(t, st.DB()))
}
