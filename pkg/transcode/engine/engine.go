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

// Package engine runs a standard plan (pkg/transcode/standard) in-process
// on FFmpeg 9 through the ffgo fork: no ffmpeg subprocess. One goroutine
// demuxes; each encoded stream has its own (video: decoder, filter graph,
// encoder; audio: decoder, resampler, AAC); copied streams go straight to
// the muxer, which runs on Run's goroutine. Channels between them are
// bounded, so a slow stage slows the demuxer instead of filling memory, and
// the first error from any stage cancels the rest (spec §3).
package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/obinnaokechukwu/ffgo"
	"github.com/obinnaokechukwu/ffgo/avcodec"
	"github.com/obinnaokechukwu/ffgo/avutil"

	"github.com/mediactl/clustarr/pkg/ffruntime"
	"github.com/mediactl/clustarr/pkg/fsops"
	"github.com/mediactl/clustarr/pkg/mediainfo"
	"github.com/mediactl/clustarr/pkg/mediainfo/native"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/transcode"
	"github.com/mediactl/clustarr/pkg/transcode/standard"
)

// Options tune a Run; the zero value works.
type Options struct {
	// Progress is called from the muxer at most every ProgressEvery, and
	// once more at 100% when the output is complete.
	Progress      func(transcode.Progress)
	ProgressEvery time.Duration // default 1s
	// HWDevice is the GPU the plan's decode and filter run on (nil: CPU).
	HWDevice *ffgo.HWDevice
	// DecodeDevice is the VA-API device a "vaapi" decode runs on, beside
	// the QSV HWDevice the encode runs on: FFmpeg's own decoders reach an
	// Intel GPU through VA-API, and the plan's hwmap maps their frames to
	// QSV. Nil fails such a plan.
	DecodeDevice *ffgo.HWDevice
	// LogTail is how many bytes of FFmpeg's warnings and errors are kept
	// for the error and Result (default 4096).
	LogTail int
	// QueueDepth is each stage channel's capacity in packets (default 16).
	QueueDepth int
	// VideoOptions override the plan's encoder options (tests use a fast
	// libx265 preset); nil uses the plan's.
	VideoOptions map[string]string
	// Graft adds a donor's track after the plan's audio (graft.go): a
	// second input, demuxed on its own goroutine into its own stage.
	Graft *GraftAudio
	// InputFormat and InputOptions open the input as a demuxer of that
	// name with those options, for an input FFmpeg would not probe as one:
	// Join's concat list ("concat", "safe": "0").
	InputFormat  string
	InputOptions map[string]string
}

func (o Options) withDefaults() Options {
	if o.ProgressEvery <= 0 {
		o.ProgressEvery = time.Second
	}
	if o.LogTail <= 0 {
		o.LogTail = 4096
	}
	if o.QueueDepth <= 0 {
		o.QueueDepth = 16
	}
	return o
}

// Result describes a finished run.
type Result struct {
	Frames         int64 // video packets written
	DurationMillis int64 // the output's last timestamp
	LogTail        string
	// SourceEndMillis is where the source's video and kept audio end, as
	// demuxed (transcode.EncodeResult.SourceEndMillis); 0 for a graft's
	// copy of a donor, which demux measures nothing of.
	SourceEndMillis int64
}

// Error is a run's first failure, with the stage that failed and the tail
// of FFmpeg's log.
type Error struct {
	Stage   string // "demux", "mux", "video", "audio:<n>"
	Err     error
	LogTail string
}

func (e *Error) Error() string { return "engine: " + e.Stage + ": " + e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// EngineStage is the stage that failed, for a caller that does not link
// the engine (app/transcode/worker reads it through an interface).
func (e *Error) EngineStage() string { return e.Stage }

// slot is one output stream, in output order.
type slot struct {
	src    *ffgo.StreamInfo
	copy   bool
	stage  stageFunc // encoded streams
	name   string    // for errors: "video", "audio:N", "subtitle:N"
	isVid  bool
	stream *ffgo.MuxerStream
	tb     ffgo.Rational
	donor  bool                // the graft's stage, reading the donor
	opts   *ffgo.StreamOptions // overrides the stream's own tags and flags
	// fed is an output another slot's stage encodes: the first earlier
	// encoded slot of the same source (src.Index and donor), whose stage
	// encodes every such output from one decode (an AC-3 and its AAC
	// companion).
	fed bool
	// sidecar is a subtitle written beside the output, not muxed into it:
	// its packets go to sink, made with the header.
	sidecar *standard.SidecarPlan
	sink    sidecarSink
	// guard holds the stream's decode timestamps moving forward.
	guard *dtsGuard
}

// guardStreams gives every stream the muxer writes a DTS guard, as
// FFmpeg's mux_fixup_ts fixes every output stream's timestamps: a copied
// one's (49 Up's and 63 Up's repeated timestamps, 2026-10-15) and an
// encoded one's -- hevc_qsv carries a repeated presentation time through
// to a repeated decode time, which failed every attempt at Black Mirror
// S05E01-03 in the MP4 muxer (2026-10-16). A sidecar is written by its own
// muxer and has no stream here.
func guardStreams(slots []slot) {
	for i := range slots {
		if s := &slots[i]; s.stream != nil {
			g := newDTSGuard(s.tb, s.stream.OutputTimeBase())
			s.guard = &g
		}
	}
}

// stageFunc runs one encoded source: it reads its packets from in, reports
// one encoder per output with setup before its first packet, and writes
// each output's packets with that output's emit (which takes its own
// reference).
type stageFunc func(ctx context.Context, sc *stageContext) error

type stageContext struct {
	in   <-chan *ffgo.Packet
	dec  *ffgo.Decoder
	src  *ffgo.StreamInfo
	opts Options
	// setup hands the muxer each output's encoder, in output order, and
	// returns: the stage reads on meanwhile, since the header waits for
	// every stage's encoder and a stage that stopped reading would stall
	// the demuxer before a later stream (a video that starts after the
	// audio) set up.
	setup func(...ffgo.EncodedStreamSource) error
	// release, deferred once setup has succeeded, holds the stage's
	// encoders open until the muxer has done with their parameters -- the
	// header written, or the run given up. A failing stage (err) fails the
	// run first, so the muxer gives up instead of waiting for it.
	release func(err error)
	emits   []func(*ffgo.Packet) error // one per output
	emit    func(*ffgo.Packet) error   // emits[0]
}

type muxItem struct {
	slot int
	pkt  *ffgo.Packet
}

type setupItem struct {
	slot int
	src  ffgo.EncodedStreamSource
}

// firstErr records the first error and cancels the run.
type firstErr struct {
	once   sync.Once
	err    error
	cancel context.CancelFunc
}

func (f *firstErr) set(err error) {
	if err == nil {
		return
	}
	f.once.Do(func() { f.err = err; f.cancel() })
}

// closeMuxer closes a run's muxer; a variable so a test can make the close
// fail.
var closeMuxer = (*ffgo.Muxer).Close

// Run executes plan on input, writing output (the caller's .part path;
// removed on any failure). The plan must not be a skip.
func Run(ctx context.Context, plan standard.Result, input, output string, o Options) (res Result, err error) {
	defer ffruntime.Busy()()
	o = o.withDefaults()
	if plan.Decision == standard.DecisionSkip {
		return res, errors.New("engine: the plan skips this file")
	}
	if err := ffgo.Init(); err != nil {
		return res, &Error{Stage: "demux", Err: err}
	}
	tail := newLogTail(o.LogTail)
	restore := tail.install()
	defer restore()
	defer func() {
		res.LogTail = tail.String()
		var e *Error
		if errors.As(err, &e) && e.LogTail == "" {
			e.LogTail = res.LogTail
		}
		if err != nil {
			_ = os.Remove(output)
			for _, sp := range plan.Sidecars {
				_ = os.Remove(fsops.SidecarPath(output, sp.Suffix))
			}
		}
	}()

	var dopts []ffgo.DecoderOption
	if o.InputFormat != "" {
		dopts = append(dopts, ffgo.WithFormat(o.InputFormat))
	}
	if len(o.InputOptions) > 0 {
		dopts = append(dopts, ffgo.WithAVOptions(o.InputOptions))
	}
	d, err := ffgo.NewDecoder(input, dopts...)
	if err != nil {
		return res, &Error{Stage: "demux", Err: err}
	}
	defer func() { _ = d.Close() }()
	slots, err := planSlots(plan, d.Streams())
	if err != nil {
		return res, &Error{Stage: "demux", Err: err}
	}
	// Runs before the removal above (defers are last in, first out): a
	// failed run's sidecars are closed, then removed. A finished run's are
	// closed already, after the trailer.
	defer func() {
		for i := range slots {
			if s := slots[i].sink; s != nil {
				_ = s.close()
			}
		}
	}()
	var dd *ffgo.Decoder // the graft's donor
	var pace *graftPace  // holds the target's demuxer to the graft's output
	if g := o.Graft; g != nil {
		pace = newGraftPace()
		if dd, err = ffgo.NewDecoder(g.Donor); err != nil {
			return res, &Error{Stage: "graft", Err: err}
		}
		defer func() { _ = dd.Close() }()
		if slots, err = graftSlots(slots, *g, dd, d.Duration(), pace); err != nil {
			return res, &Error{Stage: "graft", Err: err}
		}
	}

	m, err := ffgo.NewMuxer(output, muxFormat(plan.Container))
	if err != nil {
		return res, &Error{Stage: "mux", Err: err}
	}
	// Closing the output can be where a write fails (the final flush to a
	// full disk or a lost NFS server): a run whose close fails has failed,
	// and the deferred removal above deletes its output. It never replaces
	// an earlier failure, which explains more. ffgo's Muxer.Close does not
	// yet return avio_closep's own error, so the worker fsyncs the output
	// before it swaps it in as well (fsops.SyncFile).
	defer func() {
		if cerr := closeMuxer(m); cerr != nil && err == nil {
			err = &Error{Stage: "mux", Err: fmt.Errorf("close the output: %w", cerr)}
		}
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fe := &firstErr{cancel: cancel}

	muxCh := make(chan muxItem, o.QueueDepth*max(len(slots), 1))
	setupCh := make(chan setupItem, len(slots))
	// headerDone closes once the muxer is done with the encoders'
	// parameters -- the header written, or mux returned without it: a
	// stage's release waits for it, so a stage that reaches the end of a
	// tiny input cannot close its encoder while the muxer still reads it (a
	// freed codec context, and SIGSEGV).
	headerDone := make(chan struct{})
	routes := map[int]chan *ffgo.Packet{} // source stream index → encode stage
	copies := map[int]int{}               // source stream index → copy slot
	donorRoutes := map[int]chan *ffgo.Packet{}
	var producers sync.WaitGroup
	for i := range slots {
		s := &slots[i]
		if s.copy {
			copies[s.src.Index] = i
			continue
		}
		if s.fed {
			continue // its source's first encoded slot encodes it
		}
		outs := []int{i}
		for j := i + 1; j < len(slots); j++ {
			if f := slots[j]; f.fed && f.donor == s.donor && f.src.Index == s.src.Index {
				outs = append(outs, j)
			}
		}
		in := make(chan *ffgo.Packet, o.QueueDepth)
		dec := d
		if s.donor {
			donorRoutes[s.src.Index] = in
			dec = dd
		} else {
			routes[s.src.Index] = in
		}
		emits := make([]func(*ffgo.Packet) error, len(outs))
		for k, slot := range outs {
			emits[k] = func(p *ffgo.Packet) error {
				c, err := p.Clone()
				if err != nil {
					return err
				}
				select {
				case muxCh <- muxItem{slot: slot, pkt: c}:
					return nil
				case <-ctx.Done():
					_ = c.Free()
					return ctx.Err()
				}
			}
		}
		name := s.name
		sc := &stageContext{
			in: in, dec: dec, src: s.src, opts: o, emits: emits, emit: emits[0],
			setup: func(srcs ...ffgo.EncodedStreamSource) error {
				if len(srcs) != len(outs) {
					return fmt.Errorf("%s: %d encoders for %d outputs", name, len(srcs), len(outs))
				}
				for k, src := range srcs {
					select {
					case setupCh <- setupItem{slot: outs[k], src: src}:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			},
			release: func(err error) {
				if err != nil {
					fe.set(&Error{Stage: name, Err: err})
				}
				<-headerDone
			},
		}
		producers.Add(1)
		go func() {
			defer producers.Done()
			if err := s.stage(ctx, sc); err != nil {
				fe.set(&Error{Stage: s.name, Err: err})
			}
			for p := range in { // drain what the demuxer still sends after a failure
				_ = p.Free()
			}
		}()
	}

	var srcEnd int64 // written by the demuxer, read after producers.Wait
	producers.Add(1)
	go func() {
		defer producers.Done()
		defer func() {
			for _, in := range routes {
				close(in)
			}
		}()
		if err := demuxPaced(ctx, d, startShifts(d), routes, copies, muxCh, pace, &srcEnd); err != nil {
			fe.set(err)
		}
	}()
	if dd != nil {
		producers.Add(1)
		go func() {
			defer producers.Done()
			defer func() {
				for _, in := range donorRoutes {
					close(in)
				}
			}()
			if err := demux(ctx, dd, startShifts(dd), donorRoutes, nil, muxCh); err != nil {
				fe.set(&Error{Stage: "graft", Err: err})
			}
		}()
	}
	go func() {
		producers.Wait()
		close(muxCh)
	}()

	res, muxErr := mux(ctx, m, d, plan, slots, muxCh, setupCh, o, output, headerDone)
	if muxErr != nil {
		fe.set(muxErr)
	}
	for it := range muxCh { // the producers finish on the cancelled context
		_ = it.pkt.Free()
	}
	producers.Wait()
	res.SourceEndMillis = srcEnd
	if fe.err != nil {
		if errors.Is(fe.err, context.Canceled) || errors.Is(fe.err, context.DeadlineExceeded) {
			if cerr := ctx.Err(); cerr != nil && !errors.Is(fe.err, cerr) {
				return res, cerr
			}
		}
		return res, fe.err
	}
	return res, nil
}

// demux reads every packet and hands a reference to its stream's stage or,
// for a copied stream, straight to the muxer; streams the plan does not
// keep are dropped.
func demux(ctx context.Context, d *ffgo.Decoder, shift map[int]int64, routes map[int]chan *ffgo.Packet, copies map[int]int, muxCh chan<- muxItem) error {
	return demuxPaced(ctx, d, shift, routes, copies, muxCh, nil, nil)
}

// demuxPaced is demux held, when pace is set, to within paceSlack of a
// graft's output (graft.go): the target's own encoded streams pace its
// demuxer through their bounded channels, but a graft reads another file,
// and unheld the copied streams ran so far ahead that the muxer wrote the
// whole dub after them. When end is set it receives where the kept video
// and audio end (Result.SourceEndMillis): the latest shifted timestamp plus
// duration of a packet the plan keeps, which is the output's own timeline.
func demuxPaced(ctx context.Context, d *ffgo.Decoder, shift map[int]int64, routes map[int]chan *ffgo.Packet, copies map[int]int,
	muxCh chan<- muxItem, pace *graftPace, end *int64,
) error {
	tbs := map[int]ffgo.Rational{}
	kinds := map[int]ffgo.MediaType{}
	if pace != nil || end != nil {
		for _, s := range d.Streams() {
			tbs[s.Index], kinds[s.Index] = s.TimeBase, s.Type
		}
	}
	// The source's own health, from the packets this run reads anyway
	// (mediainfo.Tracker): a file with stretches gone from every stream is
	// not encoded as if it were whole. A graft's target is paced, and is
	// not judged: it is a file this standard already made.
	var health *mediainfo.Tracker
	if pace == nil {
		health = native.Track(d)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		p, err := d.ReadPacket()
		if err != nil {
			return &Error{Stage: "demux", Err: err}
		}
		if p == nil {
			if err := health.Health().Err(); err != nil {
				return &Error{Stage: "demux", Err: err}
			}
			return nil
		}
		native.Follow(health, p)
		idx := p.StreamIndex()
		in, encoded := routes[idx]
		slot, copied := copies[idx]
		if !encoded && !copied {
			continue
		}
		c, err := p.Clone()
		if err != nil {
			return &Error{Stage: "demux", Err: err}
		}
		if off := shift[idx]; off != 0 {
			if ts := c.PTS(); ts != avutil.AV_NOPTS_VALUE {
				avcodec.SetPacketPTS(c.Raw(), ts-off)
			}
			if ts := c.DTS(); ts != avutil.AV_NOPTS_VALUE {
				avcodec.SetPacketDTS(c.Raw(), ts-off)
			}
		}
		if end != nil && (kinds[idx] == ffgo.MediaTypeVideo || kinds[idx] == ffgo.MediaTypeAudio) {
			*end = max(*end, packetEndMillis(c, tbs[idx]))
		}
		if pace != nil {
			if tb := tbs[idx]; tb.Den > 0 {
				if ts := c.DTS(); ts != avutil.AV_NOPTS_VALUE {
					if err := pace.wait(ctx, ts*1000*int64(tb.Num)/int64(tb.Den)); err != nil {
						_ = c.Free()
						return err
					}
				}
			}
		}
		if encoded {
			// A stream both copied and encoded (an E-AC-3 copied beside
			// its AAC companion) sends the stage its own reference.
			sent := c
			if copied {
				if sent, err = c.Clone(); err != nil {
					_ = c.Free()
					return &Error{Stage: "demux", Err: err}
				}
			}
			select {
			case in <- sent:
			case <-ctx.Done():
				_ = sent.Free()
				if sent != c {
					_ = c.Free()
				}
				return ctx.Err()
			}
			if !copied {
				continue
			}
		}
		select {
		case muxCh <- muxItem{slot: slot, pkt: c}:
		case <-ctx.Done():
			_ = c.Free()
			return ctx.Err()
		}
	}
}

// packetEndMillis is where packet p ends in milliseconds: its presentation
// timestamp (else its decoding one) plus its duration, in tb; 0 when it
// carries no timestamp.
func packetEndMillis(p *ffgo.Packet, tb ffgo.Rational) int64 {
	ts := p.PTS()
	if ts == avutil.AV_NOPTS_VALUE {
		ts = p.DTS()
	}
	if ts == avutil.AV_NOPTS_VALUE || tb.Den <= 0 {
		return 0
	}
	if dur := avcodec.GetPacketDuration(p.Raw()); dur > 0 {
		ts += dur
	}
	return ts * 1000 * int64(tb.Num) / int64(tb.Den)
}

// startShifts is each stream's share of the input's start time, in the
// stream's time base: what demux subtracts from every timestamp, so the
// output starts at 0 as ffmpeg(1)'s does (an MPEG-TS starts near 1.4 s,
// which would otherwise lengthen the output by as much).
func startShifts(d *ffgo.Decoder) map[int]int64 {
	start := d.StartTime()
	shift := map[int]int64{}
	if start <= 0 {
		return shift
	}
	us := start.Microseconds()
	for _, s := range d.Streams() {
		if s.TimeBase.Num > 0 && s.TimeBase.Den > 0 {
			den := int64(s.TimeBase.Num) * 1_000_000
			shift[s.Index] = (us*int64(s.TimeBase.Den) + den/2) / den
		}
	}
	return shift
}

// mux waits for every encoded stream's encoder (holding packets that
// arrive meanwhile), writes the header, then writes packets as they come.
func mux(ctx context.Context, m *ffgo.Muxer, d *ffgo.Decoder, plan standard.Result, slots []slot,
	muxCh <-chan muxItem, setupCh <-chan setupItem, o Options, output string, headerDone chan<- struct{},
) (Result, error) {
	var res Result
	closeHeader := sync.OnceFunc(func() { close(headerDone) })
	defer closeHeader() // however mux ends, no stage waits on it
	waiting := 0
	for _, s := range slots {
		if !s.copy {
			waiting++
		}
	}
	encoders := waiting
	srcs := make([]ffgo.EncodedStreamSource, len(slots))
	var pending []muxItem
	for waiting > 0 {
		select {
		case su := <-setupCh:
			srcs[su.slot] = su.src
			waiting--
		case it, ok := <-muxCh:
			if !ok {
				return res, &Error{Stage: "mux", Err: errors.New("the input ended before every encoder started")}
			}
			pending = append(pending, it)
		case <-ctx.Done():
			return res, ctx.Err()
		}
	}
	// The header reads every encoder's parameters, and an encoder holds its
	// lock while it hands this muxer a packet (ffgo's AudioEncoder.Encode):
	// a stage blocked in that hand-off would keep the lock Parameters()
	// needs. So packets are still taken, into pending, until the header is
	// written (Beetlejuice Beetlejuice's 17 audio stages hung here,
	// 2026-10-15).
	added := make(chan error, 1)
	go func() { added <- addStreams(m, d, plan, slots, srcs, output) }()
	in, done, cancelled := muxCh, ctx.Done(), false
	if encoders == 0 {
		// With no encoder there is no such lock, and nothing holds the
		// demuxer back but this muxer: taking its packets here read the file
		// into memory for as long as the header took (211 MB of a 250 MB
		// file on a busy CI machine, 2027-01-01).
		in = nil
	}
header:
	for {
		select {
		case err := <-added:
			if cancelled {
				return res, ctx.Err()
			}
			if err != nil {
				return res, &Error{Stage: "mux", Err: err}
			}
			break header
		case it, ok := <-in:
			if !ok {
				in = nil // every stage is done; the header still finishes
				continue
			}
			pending = append(pending, it)
		case <-done:
			// Packets are still taken until addStreams returns, so no stage
			// holds a lock it waits on; then the run ends.
			done, cancelled = nil, true
		}
	}
	guardStreams(slots)
	closeHeader()

	durMillis := d.Duration().Milliseconds()
	start := time.Now()
	lastReport := start
	var outMillis int64
	report := func(final bool) {
		if o.Progress == nil {
			return
		}
		p := transcode.Progress{Frame: res.Frames, OutTimeMillis: outMillis}
		// What the muxer has written so far (the file grows as it writes),
		// and the output's bit rate over the time it covers.
		if st, err := os.Stat(output); err == nil {
			p.OutputBytes = st.Size()
			if outMillis > 0 {
				p.BitrateKbps = int32(st.Size() * 8 / outMillis)
			}
		}
		if el := time.Since(start).Seconds(); el > 0 {
			p.SpeedMilli = int32(float64(outMillis) / el)
			p.FPSMilli = int32(float64(res.Frames) * 1000 / el)
		}
		switch {
		case final:
			p.Percent = 100
		case durMillis > 0:
			p.Percent = int32(min(99, outMillis*100/durMillis))
		}
		o.Progress(p)
	}
	write := func(it muxItem) error {
		s := &slots[it.slot]
		defer func() { _ = it.pkt.Free() }()
		if s.sink != nil {
			return s.sink.write(it.pkt, s.src.TimeBase)
		}
		if ts := it.pkt.DTS(); ts != avutil.AV_NOPTS_VALUE && s.tb.Den > 0 {
			outMillis = max(outMillis, ts*1000*int64(s.tb.Num)/int64(s.tb.Den))
		}
		if s.isVid {
			res.Frames++
		}
		if g := s.guard; g != nil {
			pts, dts := g.fix(it.pkt.PTS(), it.pkt.DTS())
			avcodec.SetPacketPTS(it.pkt.Raw(), pts)
			avcodec.SetPacketDTS(it.pkt.Raw(), dts)
		}
		// WritePacket takes the packet's data: read what it needs first.
		return m.WritePacket(s.stream, it.pkt)
	}
	progress := func() {
		if time.Since(lastReport) >= o.ProgressEvery {
			lastReport = time.Now()
			report(false)
		}
	}
	for _, it := range pending {
		if err := write(it); err != nil {
			return res, &Error{Stage: "mux", Err: err}
		}
		progress()
	}
	for {
		select {
		case it, ok := <-muxCh:
			if !ok {
				// A cancelled run never ends well, however near its end it was.
				if err := ctx.Err(); err != nil {
					return res, err
				}
				for i := range slots {
					if g := slots[i].guard; g != nil && g.repaired > 0 {
						logging.FromContext(ctx).WarnContext(ctx, "engine: moved packets whose decode timestamps did not move forward (a damaged source)",
							"stream", slots[i].name, "copied", slots[i].copy, "packets", g.repaired)
					}
				}
				if err := m.WriteTrailer(); err != nil {
					return res, &Error{Stage: "mux", Err: err}
				}
				for i := range slots {
					if sk := slots[i].sink; sk != nil {
						if err := sk.close(); err != nil {
							return res, &Error{Stage: "mux", Err: fmt.Errorf("%s: %w", slots[i].name, err)}
						}
					}
				}
				res.DurationMillis = outMillis
				report(true)
				return res, nil
			}
			if err := write(it); err != nil {
				_ = it.pkt.Free()
				return res, &Error{Stage: "mux", Err: err}
			}
			progress()
		case <-ctx.Done():
			return res, ctx.Err()
		}
	}
}

// addStreams adds every output stream in slot order, then the attachments,
// chapters and container tags, and writes the header.
func addStreams(m *ffgo.Muxer, d *ffgo.Decoder, plan standard.Result, slots []slot, srcs []ffgo.EncodedStreamSource, output string) error {
	for i := range slots {
		s := &slots[i]
		var err error
		if s.sidecar != nil {
			sink, serr := newSidecar(*s.sidecar, s.src, output)
			if serr != nil {
				return fmt.Errorf("%s: %w", s.name, serr)
			}
			s.sink = sink
			continue
		}
		if s.copy {
			s.tb = s.src.TimeBase
			src := s.src.CodecParameters()
			par, perr := outputParameters(src, copyTag(s.src.Codec, plan.Container, avcodec.GetCodecParExtradata(src)))
			if perr != nil {
				return fmt.Errorf("%s: %w", s.name, perr)
			}
			opts := streamOptions(s.src, true)
			if s.opts != nil {
				opts = *s.opts
			}
			opts = mp4Title(opts, plan.Container)
			s.stream, err = m.AddCopyStream(&ffgo.CopyStreamConfig{
				CodecParameters: par, TimeBase: s.src.TimeBase, Options: opts,
			})
			avcodec.ParametersFree(&par)
		} else {
			s.tb = srcs[i].TimeBase()
			opts := streamOptions(s.src, false)
			if s.opts != nil {
				opts = *s.opts
			}
			opts = mp4Title(opts, plan.Container)
			if sd, ok := srcs[i].(interface {
				StreamSideData() map[ffgo.PacketSideDataType][]byte
			}); ok {
				opts.SideData = sd.StreamSideData()
			}
			codec := "aac"
			if s.isVid {
				codec = "hevc"
			}
			s.stream, err = m.AddEncoderStream(taggedSource{srcs[i], outputTag(codec, plan.Container)}, opts)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	if plan.Attachments {
		for _, a := range d.GetAttachments() {
			if err := m.AddAttachment(a); err != nil {
				return fmt.Errorf("attachment %s: %w", a.Filename, err)
			}
		}
	}
	if plan.Chapters {
		if err := m.SetChapters(d.GetChapters()); err != nil {
			return fmt.Errorf("chapters: %w", err)
		}
	}
	md := ffgo.Metadata{}
	for k, v := range d.GetMetadata() {
		if !strings.EqualFold(k, "encoder") {
			md[k] = v
		}
	}
	for k, v := range plan.Tags {
		md[k] = v
	}
	if err := m.SetMetadata(md); err != nil {
		return fmt.Errorf("metadata: %w", err)
	}
	if plan.Container == transcode.ContainerMP4 {
		// The index first, so a player starts before reading the whole
		// file; and the container tags (CLUSTARR_PROFILE among them),
		// which the MP4 muxer otherwise drops.
		return m.WriteHeaderWithOptions(map[string]string{"movflags": "+faststart+use_metadata_tags"})
	}
	return m.WriteHeader()
}

// hvc1 is the HEVC sample entry Apple's players take: parameter sets in the
// sample description, not in the stream (hev1, FFmpeg's default).
var hvc1 = uint32('h') | uint32('v')<<8 | uint32('c')<<16 | uint32('1')<<24

// outputParameters copies a stream's codec parameters for container: the
// source container's codec tag is dropped, as FFmpeg's stream copy drops a
// tag the output format does not know (an MP4 source's "mp4a" or "hvc1" is
// refused by Matroska), so the muxer picks its own -- except HEVC in MP4,
// which is tagged hvc1. The caller frees the copy.
func outputParameters(src avcodec.Parameters, tag uint32) (avcodec.Parameters, error) {
	par := avcodec.ParametersAlloc()
	if par == nil {
		return nil, errors.New("allocate codec parameters")
	}
	if err := avcodec.ParametersCopy(par, src); err != nil {
		avcodec.ParametersFree(&par)
		return nil, err
	}
	avcodec.SetCodecParTag(par, tag)
	return par, nil
}

// outputTag is the codec tag a stream of codec is written with in c.
func outputTag(codec string, c transcode.Container) uint32 {
	if c == transcode.ContainerMP4 && codec == "hevc" {
		return hvc1
	}
	return 0
}

// hev1 is the HEVC sample entry whose parameter sets may travel in the
// stream as well as in the configuration record.
var hev1 = uint32('h') | uint32('e')<<8 | uint32('v')<<16 | uint32('1')<<24

// copyTag is outputTag for a copied stream whose source configuration
// record is extradata: hev1 for HEVC in MP4 whose record carries no
// parameter sets -- an hvcC whose numOfArrays is 0, or none at all -- since
// an hvc1 file of such a source is one FFmpeg cannot open (Black Mirror
// S05's NF encodes, 2026-10-16: a 23-byte hvcC, every VPS, SPS and PPS
// in-band; ffmpeg's own remux makes the same unreadable file). Annex B
// extradata is converted by the muxer, so it keeps hvc1. An encoder's
// record always carries them.
func copyTag(codec string, c transcode.Container, extradata []byte) uint32 {
	tag := outputTag(codec, c)
	if tag != hvc1 {
		return tag
	}
	annexB := len(extradata) >= 3 && extradata[0] == 0 && extradata[1] == 0 && (extradata[2] == 1 || extradata[2] == 0)
	if len(extradata) == 0 || (!annexB && len(extradata) >= 23 && extradata[22] == 0) {
		return hev1
	}
	return tag
}

// taggedSource is an encoder whose stream parameters carry the output
// container's tag (hvc1 for HEVC in MP4).
type taggedSource struct {
	ffgo.EncodedStreamSource
	tag uint32
}

func (t taggedSource) Parameters() (avcodec.Parameters, error) {
	par, err := t.EncodedStreamSource.Parameters()
	if err != nil {
		return par, err
	}
	avcodec.SetCodecParTag(par, t.tag)
	return par, nil
}

// statsTags are Matroska statistics (mkvmerge's) that describe the source
// stream's bytes; an encoded stream's would be wrong, so they are dropped.
var statsTags = []string{
	"BPS", "DURATION", "NUMBER_OF_FRAMES", "NUMBER_OF_BYTES", "_STATISTICS_TAGS",
	"_STATISTICS_WRITING_APP", "_STATISTICS_WRITING_DATE_UTC", "ENCODER", "ENCODER-SETTINGS",
}

func streamOptions(s *ffgo.StreamInfo, copied bool) ffgo.StreamOptions {
	md := ffgo.Metadata{}
	for k, v := range s.Metadata {
		drop := false
		if !copied {
			for _, t := range statsTags {
				if strings.EqualFold(k, t) || strings.HasPrefix(strings.ToUpper(k), t+"-") {
					drop = true
				}
			}
		}
		if !drop {
			md[k] = v
		}
	}
	return ffgo.StreamOptions{Language: s.Language, Title: s.Title, Disposition: s.Disposition, Metadata: md}
}

// planSlots maps the plan's type-relative streams to the input's, in output
// order: the video, the kept audio, every subtitle.
func planSlots(plan standard.Result, streams []*ffgo.StreamInfo) ([]slot, error) {
	var vids, auds, subs []*ffgo.StreamInfo
	for _, s := range streams {
		switch s.Type {
		case ffgo.MediaTypeVideo:
			vids = append(vids, s)
		case ffgo.MediaTypeAudio:
			auds = append(auds, s)
		case ffgo.MediaTypeSubtitle:
			subs = append(subs, s)
		}
	}
	pick := func(list []*ffgo.StreamInfo, i int32, kind string) (*ffgo.StreamInfo, error) {
		if i < 0 || int(i) >= len(list) {
			return nil, fmt.Errorf("the plan names %s stream %d; the input has %d", kind, i, len(list))
		}
		return list[i], nil
	}
	var slots []slot
	v, err := pick(vids, plan.Video.SourceIndex, "video")
	if err != nil {
		return nil, err
	}
	vs := slot{src: v, name: "video", isVid: true, copy: plan.Video.Action == "copy"}
	if !vs.copy {
		vs.stage = videoStage(plan.Video)
	}
	slots = append(slots, vs)
	// Every encoded output of a source is one stage's (fed), so the source
	// is decoded once.
	encodes := map[int32][]standard.AudioPlan{}
	for _, a := range plan.Audio {
		if a.Action != standard.AudioCopy {
			encodes[a.SourceIndex] = append(encodes[a.SourceIndex], a)
		}
	}
	started := map[int32]bool{}
	for _, a := range plan.Audio {
		s, err := pick(auds, a.SourceIndex, "audio")
		if err != nil {
			return nil, err
		}
		copied := a.Action == standard.AudioCopy
		opts := audioOptions(s, a, copied)
		as := slot{src: s, name: fmt.Sprintf("audio:%d", a.SourceIndex), copy: copied, opts: &opts}
		switch {
		case copied:
		case started[a.SourceIndex]:
			as.fed = true
		default:
			started[a.SourceIndex] = true
			as.stage = audioStage(encodes[a.SourceIndex])
		}
		slots = append(slots, as)
	}
	for _, sp := range plan.Subtitles {
		s, err := pick(subs, sp.SourceIndex, "subtitle")
		if err != nil {
			return nil, err
		}
		slots = append(slots, slot{src: s, name: fmt.Sprintf("subtitle:%d", sp.SourceIndex), copy: true})
	}
	for i := range plan.Sidecars {
		sp := &plan.Sidecars[i]
		s, err := pick(subs, sp.SourceIndex, "subtitle")
		if err != nil {
			return nil, err
		}
		slots = append(slots, slot{src: s, name: "sidecar:" + sp.Suffix, copy: true, sidecar: sp})
	}
	return slots, nil
}

// mp4Title names an MP4 track by its title: FFmpeg's MP4 muxer writes no
// track title box, only the handler name (hdlr), which players read as
// the track's name. A copy of o's metadata carries it.
func mp4Title(o ffgo.StreamOptions, c transcode.Container) ffgo.StreamOptions {
	if c != transcode.ContainerMP4 || o.Title == "" {
		return o
	}
	md := ffgo.Metadata{}
	for k, v := range o.Metadata {
		md[k] = v
	}
	md["handler_name"] = o.Title
	o.Metadata = md
	return o
}

// audioOptions are an output audio track's tags: the source's language and
// metadata, the plan's title when it names one or the track is encoded
// (ruling R5), and the plan's default and comment flags in place of the
// source's. The plan's language is written when it is not the source's:
// the standard named an untagged track (standard.nameUntagged).
func audioOptions(src *ffgo.StreamInfo, a standard.AudioPlan, copied bool) ffgo.StreamOptions {
	o := streamOptions(src, copied)
	if a.Language != "" && a.Language != o.Language {
		o.Language = a.Language
		// The source's own "language" tag (und) would be written after it.
		for k := range o.Metadata {
			if strings.EqualFold(k, "language") {
				delete(o.Metadata, k)
			}
		}
	}
	if a.Title != "" || !copied {
		o.Title = a.Title
	}
	o.Disposition &^= ffgo.DispositionDefault | ffgo.DispositionComment
	if a.Default {
		o.Disposition |= ffgo.DispositionDefault
	}
	if a.Comment {
		o.Disposition |= ffgo.DispositionComment
	}
	return o
}

func muxFormat(c transcode.Container) string {
	if c == transcode.ContainerMP4 {
		return "mp4"
	}
	return "matroska"
}
