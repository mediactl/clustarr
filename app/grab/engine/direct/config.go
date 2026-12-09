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

package direct

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/time/rate"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	directclient "github.com/mediactl/clustarr/pkg/download/direct"
)

// LoadDownloadClient fetches the DownloadClient this engine belongs to and
// refuses one that does not describe a direct engine.
func LoadDownloadClient(ctx context.Context, c client.Client, namespace, name string) (*downloadv1alpha1.DownloadClient, error) {
	var dc downloadv1alpha1.DownloadClient
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &dc); err != nil {
		return nil, fmt.Errorf("directengine: get DownloadClient %s/%s: %w", namespace, name, err)
	}
	if dc.Spec.Protocol != commonv1alpha1.ProtocolDirect {
		return nil, fmt.Errorf("directengine: DownloadClient %s/%s is protocol %q, not direct", namespace, name, dc.Spec.Protocol)
	}
	if dc.Spec.Direct == nil {
		return nil, fmt.Errorf("directengine: DownloadClient %s/%s has protocol direct but spec.direct is unset", namespace, name)
	}
	return &dc, nil
}

// HostInterval is the least time between two requests to one host: a
// library site's mirrors turn away a client that asks faster.
const HostInterval = 2 * time.Second

// hostBurst is how many requests to one host may go at once: a download
// page and its file.
const hostBurst = 2

// HostPacer is the engine's rate limit, one limiter a host
// (directclient.Config.Pace).
type HostPacer struct {
	// Interval and Burst override HostInterval and hostBurst.
	Interval time.Duration
	Burst    int

	mu    sync.Mutex
	hosts map[string]*rate.Limiter
}

// Wait returns when a request to host may go.
func (p *HostPacer) Wait(ctx context.Context, host string) error {
	p.mu.Lock()
	l, ok := p.hosts[host]
	if !ok {
		interval, burst := p.Interval, p.Burst
		if interval <= 0 {
			interval = HostInterval
		}
		if burst <= 0 {
			burst = hostBurst
		}
		l = rate.NewLimiter(rate.Every(interval), burst)
		if p.hosts == nil {
			p.hosts = map[string]*rate.Limiter{}
		}
		p.hosts[host] = l
	}
	p.mu.Unlock()
	return l.Wait(ctx)
}

// BuildConfig resolves dc's DirectSpec into the client's settings: its
// pointers unset are the client's defaults. dc must be LoadDownloadClient's.
func BuildConfig(ctx context.Context, dc *downloadv1alpha1.DownloadClient, scratchDir, publishDir string) directclient.Config {
	d := dc.Spec.Direct
	cfg := directclient.Config{
		ScratchDir:  scratchDir,
		PublishDir:  publishDir,
		Pace:        (&HostPacer{}).Wait,
		BaseContext: ctx,
	}
	if d.MaxActive != nil {
		cfg.MaxActive = int(*d.MaxActive)
	}
	if d.MaxFileSize != nil && !d.MaxFileSize.IsZero() {
		cfg.MaxFileBytes = d.MaxFileSize.Value()
	}
	if d.SourceTimeout != nil && d.SourceTimeout.Duration > 0 {
		cfg.SourceTimeout = d.SourceTimeout.Duration
	}
	// spec.direct.stallTimeout and downloadTimeout are the manager's
	// judgement, on the transfer record's lastProgressAt and startedAt
	// (ADR-0019 §3.5 P111): the client runs with neither.
	return cfg
}

// BuildClient loads the DownloadClient and builds its client, which
// re-attaches every transfer its working area holds before it returns: an
// engine is ready only once it knows what it already runs.
func BuildClient(ctx context.Context, c client.Client, namespace, name, scratchDir, publishDir string) (*directclient.Client, *downloadv1alpha1.DownloadClient, error) {
	dc, err := LoadDownloadClient(ctx, c, namespace, name)
	if err != nil {
		return nil, nil, err
	}
	cl, err := directclient.New(BuildConfig(ctx, dc, scratchDir, publishDir))
	if err != nil {
		return nil, nil, fmt.Errorf("directengine: build client: %w", err)
	}
	return cl, dc, nil
}
