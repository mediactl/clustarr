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

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jonboulle/clockwork"
	ctrl "sigs.k8s.io/controller-runtime"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	catalogagent "github.com/mediactl/clustarr/app/catalog/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/ffruntime"
	"github.com/mediactl/clustarr/pkg/fsops"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/mediainfo/native"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/trailers"
	"github.com/mediactl/clustarr/pkg/transcode/engine"
	"github.com/mediactl/clustarr/pkg/ytfetch"
)

// rpcTimeout bounds one request to the metadata gateway; a miss there is a
// request to Plex or TMDB behind its limiter.
const rpcTimeout = 60 * time.Second

// Options is what the trailers domain's Register takes.
type Options struct {
	k8s.Options
	// DataDir is where the RWX media volume is mounted; trailers are
	// placed under the root folders on it, and trailers.data proves it
	// writable.
	DataDir string
	// Language is the language a trailer is preferred in; English when
	// empty.
	Language string
}

// Register binds the looker to the domain's consumer on every replica --
// the domain runs one -- and adds the domain's checks: trailers.data, and the process's
// ffgo liveness, since the join and the probe run FFmpeg in process. The
// domain does not start without FFmpeg 9's MP4 muxer or the media volume.
// The fetch runs in process too (pkg/ytfetch, ADR-0026): the domain runs
// in the native image, like the others.
func Register(_ context.Context, mgr ctrl.Manager, bus events.Bus, o Options) (catalogagent.Registration, error) {
	if bus == nil {
		return catalogagent.Registration{}, errors.New("trailers domain: Register needs the bus")
	}
	if o.DataDir == "" {
		return catalogagent.Registration{}, errors.New("trailers domain: a data directory is required")
	}
	if err := ffruntime.Require(ffruntime.Needs{Demuxers: []string{"mov"}, Muxers: []string{"mp4"}}); err != nil {
		return catalogagent.Registration{}, fmt.Errorf("trailers domain: joining a trailer is unavailable: %w", err)
	}
	prober, err := native.New()
	if err != nil {
		return catalogagent.Registration{}, fmt.Errorf("trailers domain: %w", err)
	}
	var live, ready k8s.Checks
	if err := live.Add("ffgo", ffruntime.Healthz); err != nil {
		return catalogagent.Registration{}, err
	}
	if err := ready.Add("trailers.data", k8s.DataReadyChecker(o.DataDir)); err != nil {
		return catalogagent.Registration{}, err
	}

	fetcher := &ytfetch.Fetcher{}
	language := o.Language
	if language == "" {
		language = "en"
	}
	// The domain reads no custom resource (ADR-0028, the data service
	// design §7.2): the manager hands it one look at a time, each carrying
	// what the look reads of its item.
	s := &Looker{
		KV: bus.KV(events.BucketTrailers), DataDir: o.DataDir,
		PlexExtras: func(ctx context.Context, plexID string) ([]json.RawMessage, error) {
			ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
			defer cancel()
			var resp schema.PlexExtrasResponse
			if err := bus.Request(ctx, events.RPCMetadataExtras, schema.PlexExtrasRequest{PlexID: plexID}, &resp); err != nil {
				return nil, err
			}
			if resp.Error != "" {
				return nil, errors.New(resp.Error)
			}
			return resp.Extras, nil
		},
		Videos: func(ctx context.Context, kind commonv1.MediaKind, ids map[string]string) ([]trailers.Video, error) {
			ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
			defer cancel()
			var resp schema.TrailersResponse
			if err := bus.Request(ctx, events.RPCMetadataTrailers, schema.TrailersRequest{Kind: kind, IDs: ids}, &resp); err != nil {
				return nil, err
			}
			if resp.Error != "" {
				return nil, errors.New(resp.Error)
			}
			return resp.Videos, nil
		},
		Fetch:      fetcher.Fetch,
		Mux:        engine.MuxPair,
		Probe:      probeWith(prober),
		Place:      fsops.MoveAtomic,
		ScratchDir: os.TempDir(),
		Language:   language,
		Clock:      clockwork.NewRealClock(),
	}
	spec, ok := o.BusTopology().Consumer(events.ConsumerTrailers)
	if !ok {
		return catalogagent.Registration{}, fmt.Errorf("trailers domain: consumer %s missing from topology", events.ConsumerTrailers)
	}
	sub := spec.Subscription()
	if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
		stop, err := bus.Subscribe(logging.Subsystem(ctx, "trailers.agent"), sub, s.Handle)
		if err != nil {
			return fmt.Errorf("trailers domain: subscribe %s: %w", sub.Durable, err)
		}
		defer stop()
		<-ctx.Done()
		return nil
	})); err != nil {
		return catalogagent.Registration{}, fmt.Errorf("trailers domain: add %s consumer: %w", sub.Durable, err)
	}
	return catalogagent.Registration{Ready: &ready, Live: &live}, nil
}

// probeWith reads a fetched trailer with the in-process prober: how long
// it runs, its picture's size and codec, its first sound's codec, and the
// file's size.
func probeWith(prober *native.Prober) func(ctx context.Context, path string) (Facts, error) {
	return func(ctx context.Context, path string) (Facts, error) {
		mi, _, err := prober.Probe(ctx, path)
		if err != nil {
			return Facts{}, err
		}
		f := Facts{DurationMillis: mi.RuntimeMillis, Width: int(mi.Width), Height: int(mi.Height), VideoCodec: mi.VideoCodec}
		if len(mi.Audio) > 0 {
			f.AudioCodec = mi.Audio[0].Codec
		}
		if fi, err := os.Stat(path); err == nil {
			f.SizeBytes = fi.Size()
		}
		return f, nil
	}
}
