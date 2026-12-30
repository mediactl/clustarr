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
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/activity"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// The derived columns (typed_derived.go) are the SQL twins of pkg/data/activity's
// rules. These tests build MediaFile statuses through the API's own types,
// write them through the store, and hold every derived column to the Go
// function the data service applied to the same file: the column's list and
// time against the function's list and Since.

type derivedRng struct{ *rand.Rand }

// at is a time from a small pool (so that ties happen), or none.
func (r derivedRng) at() *metav1.Time {
	if r.Intn(4) == 0 {
		return nil
	}
	return &metav1.Time{Time: time.Date(2026, 11, 1, 0, 0, r.Intn(6)*7, 0, time.UTC)}
}

func pick[T any](r derivedRng, from ...T) T { return from[r.Intn(len(from))] }

// derivedFile is one random MediaFile covering the branches of every rule.
func derivedFile(r derivedRng, i int) *catalogv1.MediaFile {
	mf := &catalogv1.MediaFile{
		TypeMeta:   metav1.TypeMeta{APIVersion: catalogv1.GroupVersion.String(), Kind: "MediaFile"},
		ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("f%04d", i), Namespace: pick(r, "default", "other")},
	}
	if ts := r.at(); ts != nil {
		mf.CreationTimestamp = *ts
	}
	mf.Spec.Path = fmt.Sprintf("/data/f%04d.mkv", i)
	mf.Spec.MediaRef.Kind = pick(r, commonv1.MediaKindMovie, commonv1.MediaKindEpisode, commonv1.MediaKindMovie, commonv1.MediaKindEpisode,
		commonv1.MediaKindSeries, commonv1.MediaKindAlbum, commonv1.MediaKindBook)
	mf.Spec.MediaRef.Name = "item"
	mf.Status.ProbeHash = pick(r, "", "p1", "p1", "p2")

	if r.Intn(5) > 0 { // markers
		m := &catalogv1.FileMarkers{Result: pick(r, catalogv1.MarkersResult(""), catalogv1.MarkersFound, catalogv1.MarkersNotFound, catalogv1.MarkersError)}
		if ts := r.at(); ts != nil {
			m.FetchedAt = *ts
		}
		for range pick(r, 0, 0, 1, 3) {
			m.Segments = append(m.Segments, catalogv1.MarkerSegment{Kind: "intro", StartMs: 1000, EndMs: 9000})
		}
		if r.Intn(2) == 0 {
			m.Analysis = &catalogv1.SegmentAnalysis{Result: pick(r, catalogv1.MarkersFound, catalogv1.MarkersNotFound, catalogv1.MarkersError)}
			if ts := r.at(); ts != nil {
				m.Analysis.AnalyzedAt = *ts
			}
		}
		mf.Status.Markers = m
	}

	if r.Intn(5) > 0 { // subtitles
		st := &catalogv1.SubtitlesStatus{Phase: pick(r, catalogv1.SubtitlesPhase(""), "Wanted", "Wanted", "Searching", "Searching", "Satisfied", "Satisfied", "Blocked", "NotWanted", "Other")}
		for j := range pick(r, 0, 1, 2, 3, 5) {
			it := catalogv1.SubtitleItemStatus{
				LangKey: fmt.Sprintf("l%d", j),
				State:   pick(r, catalogv1.SubtitleState("pending"), "searching", "downloaded", "upgradable", "unavailable", catalogv1.SubtitleStateFailed),
			}
			it.DownloadedAt, it.NextSearchAt, it.Attempts.Latest = r.at(), r.at(), r.at()
			if r.Intn(2) == 0 {
				d := &catalogv1.Dispatch{}
				if ts := r.at(); ts != nil {
					d.DispatchedAt = *ts
				}
				it.Dispatch = d
			}
			st.Items = append(st.Items, it)
		}
		mf.Status.Subtitles = st
	}

	if r.Intn(5) > 0 { // transcode
		t := &catalogv1.TranscodeState{
			Phase: pick(r, catalogv1.TranscodePhase(""), catalogv1.TranscodePhasePending, catalogv1.TranscodePhasePlanned, catalogv1.TranscodePhaseQueued,
				catalogv1.TranscodePhaseRunning, catalogv1.TranscodePhaseSwapping, catalogv1.TranscodePhaseSucceeded, catalogv1.TranscodePhaseFailed,
				catalogv1.TranscodePhaseSkipped, "Other"),
			ProfileTag: pick(r, "", "tag"),
		}
		t.StartedAt, t.PlannedAt, t.FinishedAt = r.at(), r.at(), r.at()
		mf.Status.Transcode = t
	}
	return mf
}

func unstructuredOf(t *testing.T, mf *catalogv1.MediaFile) *unstructured.Unstructured {
	t.Helper()
	raw, err := json.Marshal(mf)
	require.NoError(t, err)
	var obj map[string]any
	require.NoError(t, json.Unmarshal(raw, &obj))
	return &unstructured.Unstructured{Object: obj}
}

// stamp is a time as the column holds it: RFC 3339 in UTC, ” for none.
func stamp(ts *timestamppb.Timestamp) string {
	if ts == nil {
		return ""
	}
	return ts.AsTime().UTC().Format(time.RFC3339)
}

// derivedWant is what the Go rules say of a file: each column's value, nil
// for NULL.
type derivedWant struct {
	probed                        bool
	markersState, markersSince    *string
	subtitlesList, subtitlesSince *string
	transcodeSince                *string
}

func ptr(s string) *string { return &s }

var markersStates = map[pb.ActivityList]string{
	pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING: "pending", pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND: "found",
	pb.ActivityList_ACTIVITY_LIST_MARKERS_NOT_FOUND: "none", pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR: "error",
}

var subtitlesLists = map[pb.ActivityList]string{
	pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SEARCHING: "searching", pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED: "failed",
	pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED: "wanted", pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SATISFIED: "satisfied",
}

func goRules(mf *catalogv1.MediaFile) derivedWant {
	m := mapping.MediaFile(mf)
	w := derivedWant{probed: m.GetProbeHash() != ""}
	if row, list, ok := activity.Markers(m); ok {
		w.markersState, w.markersSince = ptr(markersStates[list]), ptr(stamp(row.GetSince()))
	}
	if row, list, ok := activity.Subtitles(m); ok {
		w.subtitlesList, w.subtitlesSince = ptr(subtitlesLists[list]), ptr(stamp(row.GetSince()))
	}
	if row, _, ok := activity.Transcode(m); ok {
		w.transcodeSince = ptr(stamp(row.GetSince()))
	}
	return w
}

func seedDerived(t *testing.T, st *library.Store, n int) []*catalogv1.MediaFile {
	t.Helper()
	sch := st.Schemas().Sorted()[0]
	for _, s := range st.Schemas().Sorted() {
		if s.GVK.Kind == "MediaFile" {
			sch = s
		}
	}
	r := derivedRng{rand.New(rand.NewSource(11))}
	var out []*catalogv1.MediaFile
	for i := range n {
		mf := derivedFile(r, i)
		wrote, err := st.CopyIn(t.Context(), sch, unstructuredOf(t, mf))
		require.NoError(t, err)
		require.True(t, wrote)
		out = append(out, mf)
	}
	return out
}

func derivedStore(t *testing.T) (*library.Store, *library.Schema) {
	st := librarytest.Start(t).Store(t, nil)
	for _, s := range st.Schemas().Sorted() {
		if s.GVK.Kind == "MediaFile" {
			return st, s
		}
	}
	t.Fatal("no MediaFile schema")
	return nil, nil
}

// TestDerivedColumnsAreWhatPkgDataActivityDerives: for every branch of the
// markers, subtitles and transcode rules, each column equals what the Go rule
// answers for the same file -- the list it is in, and its Since to the
// second, ” for a listed file with no time and NULL for a file in no list.
func TestDerivedColumnsAreWhatPkgDataActivityDerives(t *testing.T) {
	st, sch := derivedStore(t)
	files := seedDerived(t, st, 2500)
	rows, err := st.DB().QueryContext(t.Context(), `SELECT namespace, name, probed, markers_state, markers_since, subtitles_list, subtitles_since, transcode_since
		FROM library.`+sch.Table)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	got := map[string][6]any{}
	for rows.Next() {
		var ns, name string
		var probed bool
		var ms, mse, sl, ss, ts *string
		require.NoError(t, rows.Scan(&ns, &name, &probed, &ms, &mse, &sl, &ss, &ts))
		got[ns+"/"+name] = [6]any{probed, ms, mse, sl, ss, ts}
	}
	require.NoError(t, rows.Err())
	require.Len(t, got, len(files))

	branches := map[string]int{}
	for _, mf := range files {
		want := goRules(mf)
		key := mf.Namespace + "/" + mf.Name
		g := got[key]
		desc := fmt.Sprintf("%s: %s", key, derivedJSON(mf.Status))
		assert.Equal(t, want.probed, g[0], "probed of "+desc)
		assert.Equal(t, want.markersState, g[1], "markers_state of "+desc)
		assert.Equal(t, want.markersSince, g[2], "markers_since of "+desc)
		assert.Equal(t, want.subtitlesList, g[3], "subtitles_list of "+desc)
		assert.Equal(t, want.subtitlesSince, g[4], "subtitles_since of "+desc)
		assert.Equal(t, want.transcodeSince, g[5], "transcode_since of "+desc)
		if want.markersState != nil {
			branches["markers/"+*want.markersState]++
		}
		if want.subtitlesList != nil {
			branches["subtitles/"+*want.subtitlesList]++
		}
		if want.transcodeSince != nil {
			branches["transcode/listed"]++
		}
	}
	// The seed reaches every list: a rule left unexercised would pass vacuously.
	for _, b := range []string{
		"markers/pending", "markers/found", "markers/none", "markers/error", "subtitles/searching",
		"subtitles/failed", "subtitles/wanted", "subtitles/satisfied", "transcode/listed",
	} {
		assert.Greater(t, branches[b], 20, b)
	}
}

func derivedJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// TestDerivedColumnsOrderAsPkgDataActivityOrders: a list read by the column
// and ordered by its time comes in the order activity.Order gives the Go
// rows, newest first or longest-waiting first as the list says.
func TestDerivedColumnsOrderAsPkgDataActivityOrders(t *testing.T) {
	st, sch := derivedStore(t)
	files := seedDerived(t, st, 1500)
	rc := library.NewReadClient(nil, st, false)

	type listCase struct {
		list      pb.ActivityList
		listPath  string
		value     string
		sincePath string
		rowsOf    func(*pb.MediaFile) (since *timestamppb.Timestamp, ok bool)
	}
	var cases []listCase
	for l, v := range markersStates {
		cases = append(cases, listCase{l, "derived.markersState", v, "derived.markersSince", func(m *pb.MediaFile) (*timestamppb.Timestamp, bool) {
			row, got, ok := activity.Markers(m)
			return row.GetSince(), ok && got == l
		}})
	}
	for l, v := range subtitlesLists {
		cases = append(cases, listCase{l, "derived.subtitlesList", v, "derived.subtitlesSince", func(m *pb.MediaFile) (*timestamppb.Timestamp, bool) {
			row, got, ok := activity.Subtitles(m)
			return row.GetSince(), ok && got == l
		}})
	}
	transcodeLists := map[pb.ActivityList][]string{
		pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING: {"Running", "Swapping"},
		pb.ActivityList_ACTIVITY_LIST_TRANSCODES_PENDING: {"Pending", "Planned", "Queued"},
		pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED:  {"Failed"},
		pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED: {"Skipped"},
	}
	for _, c := range cases {
		t.Run(c.list.String(), func(t *testing.T) {
			var rows []*catalogv1.MediaFile
			for _, mf := range files { // in the store's order: namespace, name
				if _, ok := c.rowsOf(mapping.MediaFile(mf)); ok {
					rows = append(rows, mf)
				}
			}
			slices.SortStableFunc(rows, func(a, b *catalogv1.MediaFile) int {
				if a.Namespace != b.Namespace {
					return compareStr(a.Namespace, b.Namespace)
				}
				return compareStr(a.Name, b.Name)
			})
			require.NotEmpty(t, rows)
			activity.Order(c.list, rows, func(mf *catalogv1.MediaFile) *timestamppb.Timestamp {
				s, _ := c.rowsOf(mapping.MediaFile(mf))
				return s
			})
			want := make([]string, len(rows))
			for i, mf := range rows {
				want[i] = mf.Namespace + "/" + mf.Name
			}
			got, err := namesOf(t.Context(), rc, sch, library.RowQuery{
				Where:   []library.RowMatch{{Path: c.listPath, Values: []string{c.value}}},
				OrderBy: []library.RowOrder{{Path: c.sincePath, Descending: activity.NewestFirst(c.list)}},
			})
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
	for list, phases := range transcodeLists {
		t.Run(list.String(), func(t *testing.T) {
			var rows []*catalogv1.MediaFile
			for _, mf := range files {
				if _, got, ok := activity.Transcode(mapping.MediaFile(mf)); ok && got == list {
					rows = append(rows, mf)
				}
			}
			slices.SortStableFunc(rows, func(a, b *catalogv1.MediaFile) int {
				if a.Namespace != b.Namespace {
					return compareStr(a.Namespace, b.Namespace)
				}
				return compareStr(a.Name, b.Name)
			})
			require.NotEmpty(t, rows)
			activity.Order(list, rows, func(mf *catalogv1.MediaFile) *timestamppb.Timestamp {
				row, _, _ := activity.Transcode(mapping.MediaFile(mf))
				return row.GetSince()
			})
			want := make([]string, len(rows))
			for i, mf := range rows {
				want[i] = mf.Namespace + "/" + mf.Name
			}
			got, err := namesOf(t.Context(), rc, sch, library.RowQuery{
				Where:   []library.RowMatch{{Path: "status.transcode.phase", Values: phases}},
				OrderBy: []library.RowOrder{{Path: "derived.transcodeSince", Descending: activity.NewestFirst(list)}},
			})
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func compareStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// TestAnActivityPageReadsItsCompositeIndex: a list's page (rows of one state
// by their time, namespace and name) and its count are served by the
// composite index, with no sort step of the whole kind.
func TestAnActivityPageReadsItsCompositeIndex(t *testing.T) {
	st, sch := derivedStore(t)
	for _, c := range []struct{ state, since, index string }{
		{"markers_state", "markers_since", "markers_page"},
		{"subtitles_list", "subtitles_since", "subtitles_page"},
	} {
		plan := explain(t, st, `SELECT name FROM library.`+sch.Table+` WHERE `+c.state+` = 'pending' ORDER BY `+c.since+`, namespace, name LIMIT 50`)
		assert.Contains(t, plan, sch.TypedIndexName(c.index), plan)
		assert.NotContains(t, plan, "Sort", plan)
		count := explain(t, st, `SELECT count(*) FROM library.`+sch.Table+` WHERE `+c.state+` = 'pending'`)
		assert.Contains(t, count, sch.TypedIndexName(c.index), count)
	}
}

// TestTheDerivedHelperFunctionIsMadeOnceAndAStaleOneDropped: the function the
// subtitles' time calls is named by its body, a second start keeps it, and an
// older one no column calls is dropped by the next migration.
func TestTheDerivedHelperFunctionIsMadeOnceAndAStaleOneDropped(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	st := migrate(t, dsn, nil)
	names := func() []string {
		rows, err := st.DB().QueryContext(t.Context(), `SELECT p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = 'library' AND p.proname LIKE 'items\_extreme\_%' ORDER BY 1`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var n string
			require.NoError(t, rows.Scan(&n))
			out = append(out, n)
		}
		require.NoError(t, rows.Err())
		return out
	}
	require.Len(t, names(), 1)
	_, err := st.DB().ExecContext(t.Context(), `CREATE FUNCTION library.items_extreme_00000000(items jsonb, state text, path text[], want_max boolean) RETURNS text LANGUAGE sql IMMUTABLE AS 'SELECT NULL::text'`)
	require.NoError(t, err)
	require.Len(t, names(), 2)
	migrate(t, dsn, nil)
	assert.Len(t, names(), 1, "an older body's function stays")
}
