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

package native

import (
	"context"
	"errors"
	"fmt"
	"os"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/ffruntime"
	"github.com/mediactl/clustarr/pkg/mediainfo"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// Needs names the demuxers the library's files use (spec §6.2).
var Needs = ffruntime.Needs{Demuxers: []string{"matroska", "mov", "mpegts", "avi", "flac", "mp3", "ogg", "wav"}}

// Prober probes in-process. New is the only way to get one: Disposition and
// ChannelLayout need the shim, so a Prober never exists without it.
type Prober struct{ _ [0]func() }

var _ mediainfo.Prober = (*Prober)(nil)

// How many probes of a kind run at once in a process, whoever asks; the rest
// wait. A probe of a 4K HEVC file holds ~115 MiB of C heap while its first
// frames decode, one of a FLAC file its embedded artwork several times over,
// and the import agent has four imports, two probe lanes and a scan that
// probe: four 4K probes at once took a process to 500 MiB, and the agent was
// OOM-killed at 390 MiB four times on 2026-12-31, once 5 s after it started.
// A probe answers in 0.07 s at the median and 5 s at the 99th percentile
// (talos, a week), so a wait lies well within its callers' 15 s.
var (
	videoProbes = make(chan struct{}, 1)
	audioProbes = make(chan struct{}, 2)
)

// enter takes a place in slots, waiting for one until ctx ends. leave gives
// it back once what the probe freed is the kernel's again: the C heap is
// else trimmed only when no FFmpeg work runs for a while (ffruntime.Busy),
// which an end-to-end read of a film beside it puts off for minutes.
func enter(ctx context.Context, slots chan struct{}) (leave func(), err error) {
	select {
	case slots <- struct{}{}:
		return func() { ffruntime.TrimHeap(); <-slots }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for another probe to end: %w", ctx.Err())
	}
}

// New loads FFmpeg 9 and the shim (ffruntime.Load) and requires Needs.
func New() (*Prober, error) {
	if err := ffruntime.Require(Needs); err != nil {
		return nil, err
	}
	return &Prober{}, nil
}

// Probe reads path: the container, its streams and chapters, and the first
// frame of v:0. It runs under ffruntime.Do, and FFmpeg's I/O under the
// context (ffgo.WithInterrupt).
func (p *Prober) Probe(ctx context.Context, path string) (*commonv1.MediaInfo, *mediainfo.Raw, error) {
	ctx, span := tracing.Start(ctx, "mediainfo.native.Probe")
	defer span.End()
	var raw *mediainfo.Raw
	leave, err := enter(ctx, videoProbes)
	if err == nil {
		err = ffruntime.DoOn(ctx, path, func(ctx context.Context) (err error) { raw, err = probeRaw(ctx, path, true); return err })
		leave()
	}
	if err != nil {
		err = probeErr(path, err)
		tracing.RecordError(span, err)
		return nil, nil, err
	}
	return mediainfo.FromRaw(raw), raw, nil
}

// ProbeAudio reads path's first audio stream: the header only, no frame.
func (p *Prober) ProbeAudio(ctx context.Context, path string) (mediainfo.AudioProbe, error) {
	ctx, span := tracing.Start(ctx, "mediainfo.native.ProbeAudio")
	defer span.End()
	var ap mediainfo.AudioProbe
	leave, err := enter(ctx, audioProbes)
	if err == nil {
		err = ffruntime.DoOn(ctx, path, func(ctx context.Context) error {
			raw, err := probeRaw(ctx, path, false)
			if err == nil {
				ap, err = mediainfo.AudioProbeFromRaw(raw)
			}
			return err
		})
		leave()
	}
	if err == nil && ap.Codec == "mp3" {
		ap.Rate, err = mp3Rate(path)
	}
	if err != nil {
		err = probeErr(path, err)
		tracing.RecordError(span, err)
		return mediainfo.AudioProbe{}, err
	}
	return ap, nil
}

func probeErr(path string, err error) error {
	if errors.Is(err, ffruntime.ErrAbandoned) {
		return fmt.Errorf("mediainfo: probe %s: %w: %w", path, mediainfo.ErrProbeAbandoned, err)
	}
	return fmt.Errorf("mediainfo: probe %s: %w", path, err)
}

// mp3Rate reads the VBR header of the MP3 at path.
func mp3Rate(path string) (mediainfo.MP3Rate, error) {
	f, err := os.Open(path) //nolint:gosec // a library file the probe was asked to read
	if err != nil {
		return mediainfo.MP3Rate{}, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return mediainfo.MP3Rate{}, err
	}
	return mediainfo.ReadMP3Rate(f, st.Size())
}
