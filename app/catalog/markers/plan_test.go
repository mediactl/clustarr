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

package markers_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/markers"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/segments"
)

// smokeFileMs is the smoke test's fixture runtime (status.mediaInfo.
// runtimeMillis): a 10 s clip of a real title, for which TheIntroDB answers
// the real title's timings.
const smokeFileMs = 10_031

// theIntroDBAnswer is the metadata gateway's clustarr-markers record for
// hash-1, answered Found with segs, as its TheIntroDB worker writes it.
func theIntroDBAnswer(now time.Time, segs ...schema.SegmentJSON) *schema.MarkersRecord {
	at := now.Add(-time.Minute)
	rec := &schema.MarkersRecord{
		Inputs: schema.MarkersInputs{ProbeHash: "hash-1", DurationMs: smokeFileMs},
		Answer: &schema.MarkersAnswer{Result: string(catalogv1alpha1.MarkersFound), Segments: segs, FetchedAt: at},
	}
	rec.Schema, rec.Seq, rec.State, rec.AnsweredAt = schema.MarkersRecordSchema, 1, records.StateAnswered, &at
	return rec
}

func probedInput(kind commonv1.MediaKind, now time.Time) markers.Input {
	return markers.Input{
		Kind: kind, File: schema.Ref{Namespace: "media", Name: "file", UID: "uid-file"},
		ProbeHash: "hash-1", Probed: true, DurationMs: smokeFileMs, Now: now,
		Query: markers.Query{Ask: &schema.MarkersQuery{IDs: map[string]string{"tmdb": "27205"}}},
	}
}

// TestTheIntroDBSegmentsPastTheEndAreNotStored is smoke finding 6:
// TheIntroDB's intro at 0-38 s on Inception's 10 s file and at 437-538 s on
// GoT S01E01's reached status.markers and, from there, Plex. Incorporating
// the answer clamps an end past the probe's runtime and drops a segment
// starting past it; a stored block that holds one is merged again, though
// nothing else changed.
func TestTheIntroDBSegmentsPastTheEndAreNotStored(t *testing.T) {
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	intro := func(start, end int64) schema.SegmentJSON {
		return schema.SegmentJSON{Kind: "intro", StartMs: start, EndMs: end, Source: "theintrodb", Confidence: 100}
	}
	stored := func(start, end int64) catalogv1alpha1.MarkerSegment {
		return catalogv1alpha1.MarkerSegment{
			Kind: catalogv1alpha1.MarkerIntro, StartMs: start, EndMs: end,
			Source: catalogv1alpha1.SegmentSourceTheIntroDB, Confidence: 100,
		}
	}

	t.Run("an answer's end past the runtime is clamped", func(t *testing.T) {
		in := probedInput(commonv1.MediaKindMovie, now)
		in.Record, in.RecordOK, in.RecordRead = theIntroDBAnswer(now, intro(0, 38_000)), true, true
		d := markers.Plan(in)
		require.NotNil(t, d.Markers)
		require.Equal(t, catalogv1alpha1.MarkersFound, d.Markers.Result)
		require.Equal(t, []catalogv1alpha1.MarkerSegment{stored(0, smokeFileMs)}, d.Markers.Segments)
	})
	t.Run("an answer's segment past the end is dropped", func(t *testing.T) {
		in := probedInput(commonv1.MediaKindEpisode, now)
		in.Record, in.RecordOK, in.RecordRead = theIntroDBAnswer(now, intro(437_388, 537_777)), true, true
		d := markers.Plan(in)
		require.NotNil(t, d.Markers)
		require.Equal(t, catalogv1alpha1.MarkersFound, d.Markers.Result)
		require.Empty(t, d.Markers.Segments)
	})
	t.Run("a stored block past the end is merged again", func(t *testing.T) {
		in := probedInput(commonv1.MediaKindMovie, now)
		in.Prev = &catalogv1alpha1.FileMarkers{
			Result: catalogv1alpha1.MarkersFound, ForProbeHash: "hash-1", DurationMs: smokeFileMs,
			FetchedAt: metav1.NewTime(now.Add(-time.Hour)),
			Segments:  []catalogv1alpha1.MarkerSegment{stored(0, 38_000), stored(437_388, 537_777)},
		}
		d := markers.Plan(in)
		require.Nil(t, d.Request, "not due: TheIntroDB is not asked again")
		require.NotNil(t, d.Markers)
		require.Equal(t, []catalogv1alpha1.MarkerSegment{stored(0, smokeFileMs)}, d.Markers.Segments)
		require.Equal(t, in.Prev.FetchedAt, d.Markers.FetchedAt, "TheIntroDB's outcome is kept")
	})
	t.Run("a stored block within the runtime is carried verbatim", func(t *testing.T) {
		in := probedInput(commonv1.MediaKindMovie, now)
		in.Prev = &catalogv1alpha1.FileMarkers{
			Result: catalogv1alpha1.MarkersFound, ForProbeHash: "hash-1", DurationMs: smokeFileMs,
			FetchedAt: metav1.NewTime(now.Add(-time.Hour)),
			Segments:  []catalogv1alpha1.MarkerSegment{{Kind: catalogv1alpha1.MarkerIntro, StartMs: 0, EndMs: 5_000}},
		}
		require.Same(t, in.Prev, markers.Plan(in).Markers, "an untagged legacy block is never rewritten for nothing")
	})
}

// TestStoredImplausibleCreditsAreMergedAgain is To LOVE-Ru S01E06
// (2026-11-09): TheIntroDB's credits {0, null} were stored as the whole
// episode before the merge learned to drop them. A stored block holding
// such credits is merged again though nothing else changed, its credits
// taken from the file's ED chapter in the segments record.
func TestStoredImplausibleCreditsAreMergedAgain(t *testing.T) {
	const dur = 1_450_746
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	tidb := func(k catalogv1alpha1.MarkerKind, start, end int64) catalogv1alpha1.MarkerSegment {
		return catalogv1alpha1.MarkerSegment{Kind: k, StartMs: start, EndMs: end, Source: catalogv1alpha1.SegmentSourceTheIntroDB, Confidence: 100}
	}
	chap := func(k catalogv1alpha1.MarkerKind, start, end int64) catalogv1alpha1.MarkerSegment {
		return catalogv1alpha1.MarkerSegment{Kind: k, StartMs: start, EndMs: end, Source: catalogv1alpha1.SegmentSourceChapters, Confidence: 90}
	}
	in := probedInput(commonv1.MediaKindEpisode, now)
	in.DurationMs = dur
	in.Segments, in.SegmentsOK = segments.Record{ProbeHash: "hash-1", Version: 3, Result: "Found", Segments: []segments.Segment{
		{Kind: segments.KindCredits, StartMs: 1_329_657, EndMs: 1_419_500, Source: segments.SourceChapters, Confidence: 90},
		{Kind: segments.KindPreview, StartMs: 1_419_500, EndMs: 1_450_741, Source: segments.SourceChapters, Confidence: 90},
	}}, true
	in.Prev = &catalogv1alpha1.FileMarkers{
		Result: catalogv1alpha1.MarkersFound, ForProbeHash: "hash-1", DurationMs: dur,
		FetchedAt: metav1.NewTime(now.Add(-time.Hour)),
		Analysis:  &catalogv1alpha1.SegmentAnalysis{Result: catalogv1alpha1.MarkersFound, ForProbeHash: "hash-1", Version: 3},
		Segments: []catalogv1alpha1.MarkerSegment{
			tidb(catalogv1alpha1.MarkerIntro, 0, 89_858),
			tidb(catalogv1alpha1.MarkerCredits, 0, dur),
			chap(catalogv1alpha1.MarkerPreview, 1_419_500, 1_450_741),
		},
	}
	d := markers.Plan(in)
	require.Nil(t, d.Request, "not due: TheIntroDB is not asked again")
	require.NotNil(t, d.Markers)
	require.Equal(t, []catalogv1alpha1.MarkerSegment{
		tidb(catalogv1alpha1.MarkerIntro, 0, 89_858),
		chap(catalogv1alpha1.MarkerCredits, 1_329_657, 1_419_500),
		chap(catalogv1alpha1.MarkerPreview, 1_419_500, 1_450_741),
	}, d.Markers.Segments)
	require.Equal(t, in.Prev.FetchedAt, d.Markers.FetchedAt, "TheIntroDB's outcome is kept")

	again := in
	again.Prev = d.Markers
	require.Same(t, again.Prev, markers.Plan(again).Markers, "the merged block is carried verbatim from then on")
}

// TestAStoredColdOpenIsMergedAgain is To LOVE-Ru S01E01 (2026-11-10): its
// stored block carried two chapter intros, the cold open and the OP, from
// before the merge told them apart by the chapter titles. A stored block
// holding a chapter intro the probe's chapters now call the cold open is
// merged again though nothing else changed; one whose chapters name no
// opening is carried verbatim.
func TestAStoredColdOpenIsMergedAgain(t *testing.T) {
	const dur = 1_450_794
	now := time.Date(2026, 11, 10, 20, 0, 0, 0, time.UTC)
	chap := func(k catalogv1alpha1.MarkerKind, start, end int64, conf int32) catalogv1alpha1.MarkerSegment {
		return catalogv1alpha1.MarkerSegment{Kind: k, StartMs: start, EndMs: end, Source: catalogv1alpha1.SegmentSourceChapters, Confidence: conf}
	}
	rec := func(k segments.Kind, start, end int64, conf int32) segments.Segment {
		return segments.Segment{Kind: k, StartMs: start, EndMs: end, Source: segments.SourceChapters, Confidence: conf}
	}
	in := probedInput(commonv1.MediaKindEpisode, now)
	in.DurationMs = dur
	in.Chapters = []commonv1.Chapter{
		{Title: "Intro", StartMillis: 0, EndMillis: 89_022},
		{Title: "OP", StartMillis: 89_022, EndMillis: 178_878},
		{Title: "Part A", StartMillis: 178_878, EndMillis: 608_000},
		{Title: "ED", StartMillis: 1_329_895, EndMillis: 1_419_500},
		{Title: "Preview", StartMillis: 1_419_500, EndMillis: 1_450_793},
	}
	in.Segments, in.SegmentsOK = segments.Record{ProbeHash: "hash-1", Version: 4, Result: "Found", Segments: []segments.Segment{
		rec(segments.KindIntro, 0, 89_022, 90), rec(segments.KindIntro, 89_022, 178_878, 90),
		rec(segments.KindCredits, 1_329_895, 1_419_500, 100), rec(segments.KindPreview, 1_419_500, 1_450_793, 90),
	}}, true
	in.Prev = &catalogv1alpha1.FileMarkers{
		Result: catalogv1alpha1.MarkersNotFound, ForProbeHash: "hash-1", DurationMs: dur,
		FetchedAt: metav1.NewTime(now.Add(-time.Hour)),
		Analysis:  &catalogv1alpha1.SegmentAnalysis{Result: catalogv1alpha1.MarkersFound, ForProbeHash: "hash-1", Version: 4},
		Segments: []catalogv1alpha1.MarkerSegment{
			chap(catalogv1alpha1.MarkerIntro, 0, 89_022, 90),
			chap(catalogv1alpha1.MarkerIntro, 89_022, 178_878, 90),
			chap(catalogv1alpha1.MarkerCredits, 1_329_895, 1_419_500, 100),
			chap(catalogv1alpha1.MarkerPreview, 1_419_500, 1_450_793, 90),
		},
	}
	d := markers.Plan(in)
	require.Nil(t, d.Request, "not due: TheIntroDB is not asked again")
	require.NotNil(t, d.Markers)
	require.Equal(t, []catalogv1alpha1.MarkerSegment{
		chap(catalogv1alpha1.MarkerIntro, 89_022, 178_878, 90),
		chap(catalogv1alpha1.MarkerCredits, 1_329_895, 1_419_500, 100),
		chap(catalogv1alpha1.MarkerPreview, 1_419_500, 1_450_793, 90),
	}, d.Markers.Segments, "the OP chapter is the intro; the cold open is left out")
	require.Equal(t, in.Prev.FetchedAt, d.Markers.FetchedAt, "TheIntroDB's outcome is kept")

	again := in
	again.Prev = d.Markers
	require.Same(t, again.Prev, markers.Plan(again).Markers, "the merged block is carried verbatim from then on")

	// S01E06: one "OP" chapter and TheIntroDB's intro over it; nothing to
	// judge, so the stored block is carried verbatim.
	six := probedInput(commonv1.MediaKindEpisode, now)
	six.DurationMs = dur
	six.Chapters = []commonv1.Chapter{{Title: "OP", StartMillis: 0, EndMillis: 89_856}, {Title: "ED", StartMillis: 1_329_657, EndMillis: 1_419_500}}
	six.Segments, six.SegmentsOK = segments.Record{ProbeHash: "hash-1", Version: 4, Result: "Found", Segments: []segments.Segment{
		rec(segments.KindIntro, 0, 89_856, 90), rec(segments.KindCredits, 1_329_657, 1_419_500, 100),
	}}, true
	six.Prev = &catalogv1alpha1.FileMarkers{
		Result: catalogv1alpha1.MarkersFound, ForProbeHash: "hash-1", DurationMs: dur,
		FetchedAt: metav1.NewTime(now.Add(-time.Hour)),
		Analysis:  &catalogv1alpha1.SegmentAnalysis{Result: catalogv1alpha1.MarkersFound, ForProbeHash: "hash-1", Version: 4},
		Segments: []catalogv1alpha1.MarkerSegment{
			{Kind: catalogv1alpha1.MarkerIntro, StartMs: 0, EndMs: 89_858, Source: catalogv1alpha1.SegmentSourceTheIntroDB, Confidence: 100},
			chap(catalogv1alpha1.MarkerCredits, 1_329_657, 1_419_500, 100),
		},
	}
	require.Same(t, six.Prev, markers.Plan(six).Markers)
}

// The pass that takes TheIntroDB's answer in names when it is due again --
// FoundTTL from the answer -- and every pass after it names the same moment
// (the stranded-due audit's F2, 2026-12-01: the TTL was read over the block
// the pass began with, so the answer's own pass named none, and only a
// later pass, if any came, did).
func TestTheIntroDBsAnswerNamesItsTTL(t *testing.T) {
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	in := probedInput(commonv1.MediaKindMovie, now)
	in.Record, in.RecordOK, in.RecordRead = theIntroDBAnswer(now), true, true
	took := markers.Plan(in)
	require.NotNil(t, took.Markers)
	require.Equal(t, catalogv1alpha1.MarkersFound, took.Markers.Result)
	want := took.Markers.FetchedAt.Add(markers.FoundTTL)
	assert.Equal(t, want, took.Due, "the answer's own pass names its TTL")
	for _, after := range []time.Duration{time.Second, time.Hour, 24 * time.Hour, markers.FoundTTL - 2*time.Minute} {
		later := in
		later.Now, later.Prev = now.Add(after), took.Markers
		d := markers.Plan(later)
		assert.Same(t, took.Markers, d.Markers, "%s on: nothing to write", after)
		assert.Equal(t, want, d.Due, "%s on", after)
	}
}
