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

package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/segments/worker"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/segments"
	"github.com/mediactl/clustarr/pkg/segments/decode"
)

const rate = decode.SampleRate

// fakeDecoder serves synthetic audio: noise unique to each file, with a
// shared 40 s "intro" at intro[path] seconds; and frames: credits-black for
// the last black[path] seconds, a busy picture before.
type fakeDecoder struct {
	mu        sync.Mutex
	introAt   map[string]float64
	black     map[string]int
	fail      map[string]bool
	audioHits int
	// short drops the last short[path] seconds of frames, as keyframe-only
	// decoding does when the last keyframe falls before the end.
	short map[string]int
	// blackFrom/blackTo blacks out [from, to) seconds of the window instead.
	blackSpan map[string][2]int
	// hang makes Frames block until its context ends.
	hang       bool
	frameCalls map[string]int
}

// melody is n samples of half-second tones at random pitches: audio with
// the pitch structure Chromaprint fingerprints, unlike white noise, whose
// flat chroma makes every clip look alike.
func melody(r *rand.Rand, n int) []int16 {
	out := make([]int16, n)
	freq := 0.0
	for i := range out {
		if i%(rate/2) == 0 {
			freq = 110 * math.Pow(2, float64(r.IntN(48))/12)
		}
		out[i] = int16(8000 * math.Sin(2*math.Pi*freq*float64(i)/rate))
	}
	return out
}

var theme = melody(rand.New(rand.NewPCG(42, 42)), 40*rate)

func (f *fakeDecoder) Audio(_ context.Context, path string, _ int, fromS, durS float64) ([]int16, error) {
	f.mu.Lock()
	f.audioHits++
	f.mu.Unlock()
	if f.fail[path] {
		return nil, errors.New("decode: ffmpeg: Invalid data found when processing input")
	}
	out := melody(rand.New(rand.NewPCG(seed(path), uint64(fromS))), int(durS*rate))
	if at, ok := f.introAt[path]; ok && fromS == 0 {
		copy(out[int(at*rate):], theme)
	}
	return out, nil
}

func seed(path string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(path))
	return h.Sum64()
}

func (f *fakeDecoder) Frames(ctx context.Context, path string, fromS float64) ([][]byte, error) {
	f.mu.Lock()
	if f.frameCalls == nil {
		f.frameCalls = map[string]int{}
	}
	f.frameCalls[path]++
	f.mu.Unlock()
	if f.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.fail[path] {
		return nil, errors.New("decode: ffmpeg: Invalid data found when processing input")
	}
	n := int(duration - fromS)
	out := make([][]byte, n-f.short[path])
	r := rand.New(rand.NewPCG(7, 7))
	span, spanned := f.blackSpan[path]
	for i := range out {
		fr := make([]byte, decode.GrayW*decode.GrayH)
		black := i >= n-f.black[path]
		if spanned {
			black = i >= span[0] && i < span[1]
		}
		if !black {
			for j := range fr {
				fr[j] = byte(r.IntN(256))
			}
		}
		out[i] = fr
	}
	return out, nil
}

func (f *fakeDecoder) Frame(context.Context, string, float64) ([]byte, error) {
	return make([]byte, decode.RGBW*decode.RGBH*3), nil
}

// duration is every fake file's length, in seconds: a 400 s file has a
// 100 s start window and a 60 s end window.
const duration = 400.0

type countingDetector struct{ calls int }

func (d *countingDetector) Density([]byte, int, int) (int32, error) {
	d.calls++
	return 0, nil
}

// written is the clustarr-segments bucket, noting every record the worker
// writes (F3.4: the worker answers by record, not by a published result).
type written struct {
	events.KV
	mu      sync.Mutex
	records []segments.Record
}

func (w *written) note(val []byte, err error) {
	var r segments.Record
	if err != nil || json.Unmarshal(val, &r) != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.records = append(w.records, r)
}

func (w *written) Create(ctx context.Context, key string, val []byte, opts ...events.KVOption) (uint64, error) {
	rev, err := w.KV.Create(ctx, key, val, opts...)
	w.note(val, err)
	return rev, err
}

func (w *written) Update(ctx context.Context, key string, val []byte, rev uint64) (uint64, error) {
	next, err := w.KV.Update(ctx, key, val, rev)
	w.note(val, err)
	return next, err
}

func (w *written) Put(ctx context.Context, key string, val []byte) (uint64, error) {
	rev, err := w.KV.Put(ctx, key, val)
	w.note(val, err)
	return rev, err
}

// byFile is the last record written for each MediaFile.
func (w *written) byFile() map[string]segments.Record {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]segments.Record{}
	for _, r := range w.records {
		out[r.File.Name] = r
	}
	return out
}

type message struct{ env *events.Envelope }

func (m message) Envelope() *events.Envelope               { return m.env }
func (m message) Subject() string                          { return "" }
func (m message) Attempt() uint64                          { return 1 }
func (m message) Ack(context.Context) error                { return nil }
func (m message) Nak(context.Context, time.Duration) error { return nil }
func (m message) Term(context.Context, string) error       { return nil }
func (m message) InProgress(context.Context) error         { return nil }

// taskAsked is when the loop asked for every test task's analysis.
var taskAsked = time.Date(2026, 11, 29, 2, 26, 0, 0, time.UTC)

func taskOf(t *testing.T, kind string, files ...string) events.Message {
	t.Helper()
	task := schema.AnalyzeTask{Namespace: "media", Key: "show-s01", Kind: kind, RequestedAt: taskAsked}
	for _, f := range files {
		task.Files = append(task.Files, schema.AnalyzeFile{
			MediaFile: f, UID: "uid-" + f, Path: f, ProbeHash: "hash-" + f, DurationMs: duration * 1000, Due: true,
		})
	}
	s, data, err := schema.Encode(task)
	require.NoError(t, err)
	return message{&events.Envelope{Key: "media/show-s01", Schema: s, Data: data}}
}

func handler(t *testing.T, dec *fakeDecoder, det *countingDetector) (*worker.Handler, *written) {
	t.Helper()
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(context.Background(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	pub := &written{KV: bus.KV(events.BucketSegments)}
	h := &worker.Handler{Decoder: dec, Fingerprints: bus.ObjectStore(events.ObjectStoreFingerprints), Records: segments.NewStore(pub)}
	if det != nil {
		h.Detector = det
	}
	return h, pub
}

func kinds(r segments.Record) map[string]segments.Segment {
	out := map[string]segments.Segment{}
	for _, s := range r.Segments {
		out[string(s.Kind)] = s
	}
	return out
}

func TestASeasonGetsIntrosAndCredits(t *testing.T) {
	dec := &fakeDecoder{
		introAt: map[string]float64{"e1": 10, "e2": 30, "e3": 10, "e4": 50},
		black:   map[string]int{"e1": 30, "e2": 30, "e3": 30, "e4": 30},
	}
	h, pub := handler(t, dec, nil)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "episode", "e1", "e2", "e3", "e4")))
	got := pub.byFile()
	require.Len(t, got, 4)
	for f, at := range dec.introAt {
		r := got[f]
		assert.Equal(t, "Found", r.Result, f)
		in := kinds(r)["intro"]
		// Within the classifiers' 16-point (~2 s) window: a neighbouring tone
		// of the same pitch class blurs a region's edge by up to that much.
		assert.InDelta(t, at*1000, in.StartMs, 2000, "%s intro start", f)
		assert.InDelta(t, (at+40)*1000, in.EndMs, 2000, "%s intro end", f)
		cr := kinds(r)["credits"]
		assert.InDelta(t, (duration-30)*1000, cr.StartMs, 2000, "%s credits", f)
		assert.Equal(t, segments.SourceAnalysis, cr.Source)
		assert.Equal(t, taskAsked, r.RequestedAt, "%s: the record carries when the loop asked", f)
	}
}

func TestASingleFileSeasonGetsCreditsOnly(t *testing.T) {
	dec := &fakeDecoder{introAt: map[string]float64{"e1": 10}, black: map[string]int{"e1": 30}}
	h, pub := handler(t, dec, nil)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "episode", "e1")))
	k := kinds(pub.byFile()["e1"])
	assert.NotContains(t, k, "intro")
	assert.Contains(t, k, "credits")
}

func TestADecodeFailureIsThatFilesError(t *testing.T) {
	dec := &fakeDecoder{
		introAt: map[string]float64{"e1": 10, "e2": 10, "e3": 10},
		black:   map[string]int{"e1": 30, "e3": 30},
		fail:    map[string]bool{"e2": true},
	}
	h, pub := handler(t, dec, nil)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "episode", "e1", "e2", "e3")))
	got := pub.byFile()
	assert.Equal(t, "Error", got["e2"].Result)
	require.NotNil(t, got["e2"].LastError)
	assert.Contains(t, got["e2"].LastError.Message, "Invalid data")
	assert.Equal(t, taskAsked, got["e2"].RequestedAt, "an Error answers the request too")
	assert.Equal(t, "Found", got["e1"].Result, "its siblings go on")
	assert.Contains(t, kinds(got["e1"]), "intro", "two decodable files still share an intro")
}

func TestCachedFingerprintsAreNotDecodedAgain(t *testing.T) {
	dec := &fakeDecoder{introAt: map[string]float64{"e1": 10, "e2": 10}, black: map[string]int{"e1": 30, "e2": 30}}
	h, _ := handler(t, dec, nil)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "episode", "e1", "e2")))
	first := dec.audioHits
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "episode", "e1", "e2")))
	assert.Equal(t, first, dec.audioHits, "the second pass reads every fingerprint from the store")
}

func TestTheDNNRunsOnlyWhenSignalsAreWeak(t *testing.T) {
	det := &countingDetector{}
	h, _ := handler(t, &fakeDecoder{black: map[string]int{"m": 60}}, det)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "movie", "m")))
	assert.Zero(t, det.calls, "black credits stand on their own")

	h, pub := handler(t, &fakeDecoder{}, det)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "movie", "m")))
	assert.Positive(t, det.calls, "nothing else found: the DNN is asked")
	assert.Equal(t, "NotFound", pub.byFile()["m"].Result)
}

func TestWithoutADetectorTheStageIsSkipped(t *testing.T) {
	h, pub := handler(t, &fakeDecoder{}, nil)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "movie", "m")))
	assert.Equal(t, "NotFound", pub.byFile()["m"].Result)
}

func TestAFileNotDueIsFingerprintedButNotReported(t *testing.T) {
	dec := &fakeDecoder{introAt: map[string]float64{"e1": 10, "e2": 10}, black: map[string]int{"e1": 30, "e2": 30}}
	h, pub := handler(t, dec, nil)
	m := taskOf(t, "episode", "e1", "e2")
	var task schema.AnalyzeTask
	require.NoError(t, schema.Decode(m.Envelope().Schema, m.Envelope().Data, &task))
	task.Files[1].Due = false
	s, data, err := schema.Encode(task)
	require.NoError(t, err)
	require.NoError(t, h.Handle(context.Background(), message{&events.Envelope{Key: "media/show-s01", Schema: s, Data: data}}))
	got := pub.byFile()
	assert.Len(t, got, 1)
	assert.Contains(t, kinds(got["e1"]), "intro", "the file not due still served as e1's comparison")
}

// Keyframe-only decoding stops at the last keyframe, up to a GOP before the
// end; credits that run to the end still reach it.
func TestCreditsReachTheEndWhenTheLastKeyframeIsEarly(t *testing.T) {
	dec := &fakeDecoder{black: map[string]int{"m": 40}, short: map[string]int{"m": 8}}
	h, pub := handler(t, dec, nil)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "movie", "m")))
	cr, ok := kinds(pub.byFile()["m"])["credits"]
	require.True(t, ok, "credits found")
	assert.EqualValues(t, duration*1000, cr.EndMs)
}

// A candidate the credit rules reject (black that stops 30 s before the
// end) is no reason to skip the text detector.
func TestTheDNNIsAskedWhenNoCandidateHolds(t *testing.T) {
	det := &countingDetector{}
	h, _ := handler(t, &fakeDecoder{blackSpan: map[string][2]int{"m": {10, 30}}}, det)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "movie", "m")))
	assert.Positive(t, det.calls)
}

// record seeds uid's record in the bucket, unnoted by w.
func record(t *testing.T, w *written, uid string, rec segments.Record) {
	t.Helper()
	rec.Schema = segments.RecordSchema
	rec.File = schema.Ref{Namespace: "media", Name: strings.TrimPrefix(uid, "uid-"), UID: uid}
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	_, err = w.KV.Put(context.Background(), events.RecordKey(uid), b)
	require.NoError(t, err)
}

// A season task queued twice -- the queue an hour behind, its plan
// published again -- does not analyze a file twice: a file the bucket
// already records for this probe and version is skipped.
func TestAFileAlreadyAnalyzedIsSkipped(t *testing.T) {
	dec := &fakeDecoder{introAt: map[string]float64{"e1": 10, "e2": 10}, black: map[string]int{"e1": 30, "e2": 30}}
	h, pub := handler(t, dec, nil)
	intro := segments.Segment{Kind: segments.KindIntro, StartMs: 10_000, EndMs: 50_000, Source: segments.SourceAnalysis, Confidence: 70}
	record(t, pub, "uid-e1", segments.Record{ProbeHash: "hash-e1", Version: segments.AnalyzerVersion, Result: "Found", Segments: []segments.Segment{intro}})
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "episode", "e1", "e2")))
	assert.NotContains(t, pub.byFile(), "e1")
	assert.Contains(t, pub.byFile(), "e2")
	assert.Zero(t, dec.frameCalls["e1"], "no frames decoded for it")
}

// An airing season: episode 1, analyzed alone, had no intro; when episode
// 2 lands, the intro the two share is added to episode 1 too.
func TestAnIntroFoundLaterIsAddedToAnAnalyzedEpisode(t *testing.T) {
	dec := &fakeDecoder{introAt: map[string]float64{"e1": 10, "e2": 30}, black: map[string]int{"e1": 30, "e2": 30}}
	h, pub := handler(t, dec, nil)
	creditsSeg := segments.Segment{Kind: segments.KindCredits, StartMs: 370_000, EndMs: 400_000, Source: segments.SourceAnalysis, Confidence: 80}
	record(t, pub, "uid-e1", segments.Record{ProbeHash: "hash-e1", Version: segments.AnalyzerVersion, Result: "Found", Segments: []segments.Segment{creditsSeg}})
	m := taskOf(t, "episode", "e1", "e2")
	var task schema.AnalyzeTask
	require.NoError(t, schema.Decode(m.Envelope().Schema, m.Envelope().Data, &task))
	task.Files[0].Due = false
	s, data, err := schema.Encode(task)
	require.NoError(t, err)
	require.NoError(t, h.Handle(context.Background(), message{&events.Envelope{Key: "media/show-s01", Schema: s, Data: data}}))
	e1 := pub.byFile()["e1"]
	require.Equal(t, "Found", e1.Result, "e1 is updated")
	k := kinds(e1)
	assert.InDelta(t, 10_000, k["intro"].StartMs, 2000)
	assert.Contains(t, k, "credits", "its earlier segments are kept")
	assert.Zero(t, dec.frameCalls["e1"], "only the intro is new: nothing re-analyzed")
}

// One stuck read does not hold the worker: the file's analysis is cut off
// and recorded as an Error.
func TestAStuckDecodeIsCutOff(t *testing.T) {
	h, pub := handler(t, &fakeDecoder{hang: true}, nil)
	h.FileTimeout = 100 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- h.Handle(context.Background(), taskOf(t, "movie", "m")) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the worker is stuck")
	}
	assert.Equal(t, "Error", pub.byFile()["m"].Result)
}

// A season moved with its series to another root folder, or renamed, is the
// same bytes under new probe hashes (the hash names the path). Its
// fingerprints are cached under the hashes it had, which the task carries
// (MediaFile status.formerProbeHashes): they are read from there and stored
// again under the new ones, so when a new episode makes the season due only
// that episode is decoded -- and nothing is on the pass after, the former
// hashes forgotten or not.
func TestAMovedSeasonsFingerprintsAreFoundUnderTheHashTheyHad(t *testing.T) {
	dec := &fakeDecoder{
		introAt: map[string]float64{"e1": 10, "e2": 10, "e3": 10},
		black:   map[string]int{"e1": 30, "e2": 30, "e3": 30},
	}
	h, pub := handler(t, dec, nil)
	require.NoError(t, h.Handle(context.Background(), taskOf(t, "episode", "e1", "e2")))
	perFile := dec.audioHits / 2
	require.Positive(t, perFile, "setup: a fingerprinted file is decoded")
	analysed := pub.byFile()
	require.Len(t, analysed, 2)

	moved := func(former bool, files ...string) events.Message {
		task := schema.AnalyzeTask{Namespace: "media", Key: "show-s01", Kind: "episode"}
		for _, f := range files {
			af := schema.AnalyzeFile{MediaFile: f, UID: "uid-" + f, Path: f, ProbeHash: "moved-" + f, DurationMs: duration * 1000}
			if _, was := analysed[f]; was {
				if former {
					af.FormerProbeHashes = []string{"renamed-once-" + f, "hash-" + f}
				}
			} else {
				af.Due = true // the new episode
			}
			task.Files = append(task.Files, af)
		}
		s, data, err := schema.Encode(task)
		require.NoError(t, err)
		return message{&events.Envelope{Key: "media/show-s01", Schema: s, Data: data}}
	}

	before := dec.audioHits
	require.NoError(t, h.Handle(context.Background(), moved(true, "e1", "e2", "e3")))
	assert.Equal(t, perFile, dec.audioHits-before, "only the new episode is decoded; its moved siblings' fingerprints are read")
	assert.Contains(t, kinds(pub.byFile()["e3"]), "intro", "and they served as its comparison")

	before = dec.audioHits
	require.NoError(t, h.Handle(context.Background(), moved(false, "e1", "e2", "e3")))
	assert.Zero(t, dec.audioHits-before, "found again under the hash the files have now")
}
