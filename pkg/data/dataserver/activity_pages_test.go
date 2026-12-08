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

package dataserver_test

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/activity"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// A transcode, subtitles or markers list is a page of SQL over MediaFile's
// activity columns: the service reads only the files a page shows. What it
// answers is held here to what pkg/data/activity's rules make of every
// file -- the list each is in, ordered by activity.Order, its window and
// its length -- over files in every state, written through the store.

type pageRng struct{ *rand.Rand }

// at is a time from a small pool, so that ties happen, or none.
func (r pageRng) at() *metav1.Time {
	if r.Intn(4) == 0 {
		return nil
	}
	return &metav1.Time{Time: time.Date(2026, 11, 1, 0, 0, r.Intn(6)*7, 0, time.UTC)}
}

// some is a time from the pool.
func (r pageRng) some() metav1.Time {
	return metav1.Time{Time: time.Date(2026, 11, 1, 0, 0, r.Intn(6)*7, 0, time.UTC)}
}

func one[T any](r pageRng, from ...T) T { return from[r.Intn(len(from))] }

// activityState sets a file's markers, subtitles and transcode at random,
// each absent a fifth of the time.
func activityState(r pageRng, mf *catalogv1.MediaFile) {
	mf.Status.ProbeHash = one(r, "", "p1", "p1", "p2")
	if r.Intn(5) > 0 {
		m := &catalogv1.FileMarkers{Result: one(r, catalogv1.MarkersResult(""), catalogv1.MarkersFound, catalogv1.MarkersNotFound, catalogv1.MarkersError)}
		if ts := r.at(); ts != nil {
			m.FetchedAt = *ts
		}
		for range one(r, 0, 0, 1, 2) {
			m.Segments = append(m.Segments, catalogv1.MarkerSegment{Kind: "intro", StartMs: 1000, EndMs: 9000})
		}
		if r.Intn(2) == 0 {
			// An analysis is always dated (the CRD requires it).
			m.Analysis = &catalogv1.SegmentAnalysis{Result: one(r, catalogv1.MarkersFound, catalogv1.MarkersNotFound, catalogv1.MarkersError), AnalyzedAt: r.some()}
		}
		mf.Status.Markers = m
	}
	if r.Intn(5) > 0 {
		st := &catalogv1.SubtitlesStatus{Phase: one(r, catalogv1.SubtitlesPhase("Wanted"), "Wanted", "Searching", "Satisfied", "Blocked")}
		for j := range one(r, 0, 1, 2, 3) {
			it := catalogv1.SubtitleItemStatus{
				LangKey: fmt.Sprintf("l%d", j),
				State:   one(r, catalogv1.SubtitleState("pending"), "searching", "downloaded", "upgradable", "unavailable", catalogv1.SubtitleStateFailed),
			}
			it.DownloadedAt, it.NextSearchAt, it.Attempts.Latest = r.at(), r.at(), r.at()
			if r.Intn(2) == 0 {
				it.Dispatch = &catalogv1.Dispatch{Seq: 1, DispatchedAt: r.some()}
			}
			st.Items = append(st.Items, it)
		}
		mf.Status.Subtitles = st
	}
	if r.Intn(5) > 0 {
		t := &catalogv1.TranscodeState{Phase: one(r, catalogv1.TranscodePhasePending, catalogv1.TranscodePhasePlanned, catalogv1.TranscodePhaseQueued,
			catalogv1.TranscodePhaseRunning, catalogv1.TranscodePhaseSwapping, catalogv1.TranscodePhaseSucceeded, catalogv1.TranscodePhaseFailed,
			catalogv1.TranscodePhaseSkipped)}
		t.StartedAt, t.PlannedAt, t.FinishedAt = r.at(), r.at(), r.at()
		mf.Status.Transcode = t
	}
}

func TestAnActivityPageIsWhatTheRulesMakeOfEveryFile(t *testing.T) {
	r := newRig(t, true, "", "")
	rng := pageRng{rand.New(rand.NewSource(7))}
	for i := range 80 {
		kind := one(rng, commonv1.MediaKindMovie, commonv1.MediaKindEpisode, commonv1.MediaKindEpisode, commonv1.MediaKindAlbum)
		r.file(fmt.Sprintf("f%03d", i), kind, "item", func(mf *catalogv1.MediaFile) { activityState(rng, mf) })
	}

	// What the rules make of every file, as the service read them before.
	var all catalogv1.MediaFileList
	require.NoError(t, r.api.List(t.Context(), &all, client.InNamespace(ns)))
	require.Len(t, all.Items, 80)
	slices.SortFunc(all.Items, func(a, b catalogv1.MediaFile) int { return strings.Compare(a.Name, b.Name) })
	type listed[R any] struct {
		list pb.ActivityList
		row  R
	}
	var transcodes []listed[*pb.TranscodeActivity]
	var files []listed[*pb.FileActivity]
	succeeded := 0
	for i := range all.Items {
		mf := mapping.MediaFile(&all.Items[i])
		if row, list, ok := activity.Transcode(mf); ok {
			transcodes = append(transcodes, listed[*pb.TranscodeActivity]{list, row})
		}
		if mf.GetTranscode().GetPhase() == pb.TranscodePhase_TRANSCODE_PHASE_SUCCEEDED {
			succeeded++
		}
		for _, rule := range []func(*pb.MediaFile) (*pb.FileActivity, pb.ActivityList, bool){activity.Subtitles, activity.Markers} {
			if row, list, ok := rule(mf); ok {
				files = append(files, listed[*pb.FileActivity]{list, row})
			}
		}
	}
	want := map[pb.ActivityList][]string{}
	for list := range fileListsAsked() {
		names := []string{}
		var trows []*pb.TranscodeActivity
		for _, l := range transcodes {
			if l.list == list {
				trows = append(trows, l.row)
			}
		}
		activity.Order(list, trows, (*pb.TranscodeActivity).GetSince)
		for _, row := range trows {
			names = append(names, row.GetFile())
		}
		var frows []*pb.FileActivity
		for _, l := range files {
			if l.list == list {
				frows = append(frows, l.row)
			}
		}
		activity.Order(list, frows, (*pb.FileActivity).GetSince)
		want[list] = append(names, fileNames(frows)...)
	}

	// Every list, whole and a page at a time, with its length.
	nonEmpty := 0
	for list := range fileListsAsked() {
		whole := r.activity(page(list, 0, 1000))
		got := whole.GetLists()[0]
		assert.EqualValues(t, len(want[list]), got.GetTotal(), list)
		assert.Equal(t, want[list], pageNames(got), "%s, whole", list)
		if len(want[list]) > 0 {
			nonEmpty++
		}
		for _, w := range [][2]int32{{0, 3}, {3, 3}, {int32(len(want[list])) - 1, 5}, {int32(len(want[list])) + 2, 5}} {
			if w[0] < 0 {
				continue
			}
			p := r.activity(page(list, w[0], w[1])).GetLists()[0]
			assert.Equal(t, window(want[list], int(w[0]), int(w[1])), pageNames(p), "%s, from %d", list, w[0])
			assert.EqualValues(t, len(want[list]), p.GetTotal(), list)
		}
		if list <= pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED {
			assert.EqualValues(t, succeeded, whole.GetTranscodesSucceeded())
		}
	}
	assert.GreaterOrEqual(t, nonEmpty, 10, "the files fill most lists")
}

// fileListsAsked are the transcode, subtitles and markers lists.
func fileListsAsked() map[pb.ActivityList]bool {
	out := map[pb.ActivityList]bool{}
	for l := pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING; l <= pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR; l++ {
		if l < pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE || l > pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_COMPLETED {
			out[l] = true
		}
	}
	return out
}

// pageNames are a page's files, in its order.
func pageNames(p *pb.ActivityPage) []string {
	out := fileNames(p.GetFiles())
	for _, row := range p.GetTranscodes() {
		out = append(out, row.GetFile())
	}
	return out
}

// window is names[from:from+limit], within names.
func window(names []string, from, limit int) []string {
	from = min(from, len(names))
	return append([]string{}, names[from:min(from+limit, len(names))]...)
}
