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

// Package direct is the agent's direct-engine domain (ADR-0031): the engine
// pod's embedded HTTP client (pkg/download/direct), its command handler,
// its transfer and engine records, and its progress publisher (ADR-0019
// §6.7). It reads its DownloadClient at start and writes no Kubernetes
// object.
package direct

import (
	"context"
	"errors"
	"fmt"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	catalogagent "github.com/mediactl/clustarr/app/catalog/agent"
	"github.com/mediactl/clustarr/app/grab/engine"
	directengine "github.com/mediactl/clustarr/app/grab/engine/direct"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// Options is what the direct engine's Register takes.
type Options struct {
	k8s.Options

	// Client is the DownloadClient's name, read from Namespace.
	Client string

	// Engine is this pod's "<client>-<ordinal>".
	Engine string

	// DataDir is the RWX media volume.
	DataDir string

	// ScratchDir is the engine's working area: a directory a transfer, its
	// part and its state document.
	ScratchDir string

	// PublishDir is where finished content is published, as
	// <PublishDir>/<category>/<name>; "" means DataDir.
	PublishDir string
}

// Register builds the embedded client -- which re-attaches synchronously
// from its state documents, journals included -- and registers the engine
// runtime: the reporter, the command handler bound to the engine's durable,
// and the progress publisher. It returns the direct-engine.reattach
// readiness check (the reporter's) and the client's Close.
func Register(ctx context.Context, mgr ctrl.Manager, bus events.Bus, o Options) (catalogagent.Registration, error) {
	if bus == nil {
		return catalogagent.Registration{}, errors.New("direct engine: Register needs the bus")
	}
	if o.Client == "" || o.Engine == "" || o.DataDir == "" || o.ScratchDir == "" {
		return catalogagent.Registration{}, errors.New("direct engine: Client, Engine, DataDir and ScratchDir are required")
	}
	publish := o.PublishDir
	if publish == "" {
		publish = o.DataDir
	}

	// The DownloadClient is read before mgr.Start, so through a client that
	// talks to the apiserver and not the manager's cache; it only reads.
	apiReader, err := directClient(mgr)
	if err != nil {
		return catalogagent.Registration{}, err
	}
	cl, dc, err := directengine.BuildClient(ctx, apiReader, o.Namespace, o.Client, o.ScratchDir, publish)
	if err != nil {
		return catalogagent.Registration{}, fmt.Errorf("grab: build direct client: %w", err)
	}

	rt, err := engine.NewRuntime(bus, &directengine.Transfers{
		Client: cl, Resolver: &directengine.Resolver{RPC: bus},
	}, engine.RuntimeOptions{
		Client: schema.Ref{Namespace: dc.Namespace, Name: dc.Name, UID: string(dc.UID)},
		Engine: o.Engine, Pod: os.Getenv("POD_NAME"),
		ScratchDir: o.ScratchDir, PublishDir: publish,
		Node:     os.Getenv("NODE_NAME"),
		Protocol: string(commonv1alpha1.ProtocolDirect),
		// The engine record's rate and clustarr_download_bytes_total.
		WireBytes: cl.WireBytes,
	})
	if err != nil {
		_ = cl.Close()
		return catalogagent.Registration{}, err
	}
	if err := rt.Add(mgr, bus); err != nil {
		_ = cl.Close()
		return catalogagent.Registration{}, err
	}

	var ready k8s.Checks
	if err := ready.Add("direct-engine.reattach", rt.Reporter.HealthzCheck); err != nil {
		_ = cl.Close()
		return catalogagent.Registration{}, err
	}
	return catalogagent.Registration{Ready: &ready, Close: cl.Close}, nil
}

// directClient builds a read-only client that talks to the apiserver
// directly, for the engine's one read before mgr.Start (the usenet engine's
// directClient says why the manager's cache-backed client cannot serve it).
func directClient(mgr ctrl.Manager) (client.Client, error) {
	c, err := client.New(mgr.GetConfig(), client.Options{Scheme: mgr.GetScheme(), Mapper: mgr.GetRESTMapper()})
	if err != nil {
		return nil, fmt.Errorf("grab: build direct apiserver client: %w", err)
	}
	return k8s.ReadOnly(c), nil
}
