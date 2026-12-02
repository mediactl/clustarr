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

package uicli

import (
	"context"
	"os"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/mediactl/clustarr/internal/cli"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libview"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/projection"
)

// buildCluster attempts to build ui's two seams onto the cluster -- the
// informer-backed reader every page reads through, and the *actions.Actions
// every button writes through -- and reports whether it succeeded through
// the returned values themselves, never through an error: a cluster is
// optional for ui (Task D3-0's brief: "Do not make a cluster connection
// mandatory"), so the ordinary case for a developer running `ui` with no
// kubeconfig is not a failure at all. Any problem here is logged and
// swallowed; the nils it returns on that path are exactly what
// ui.Options.Reader, WaitForSync and Actions being unset already mean -- see
// ui.NewServer's defaulting, and actions.ErrNoWriter.
//
// The writer is a plain client.Client over the same config and ui's own
// scheme (ui.NewReaderScheme: corev1 plus the five Clustarr groups, which
// covers every kind ui/actions creates or patches). It goes straight into
// actions.New and is never handed to ui by any other route: ui.Options.Reader
// stays a client.Reader, and *actions.Actions holds its writer unexported, so
// the only writes ui can make are the actions ui/actions defines
// (ui/guard_test.go, ruling R2). It is uncached on purpose: ui/actions only
// creates and patches, and a create or a merge patch goes to the apiserver
// whatever client sends it.
//
// It uses controller-runtime's pkg/log rather than pkg/obs/logging: it runs
// before ui.Run's own obs.Bootstrap has installed a logger on ctx.
//
// The library store (ADR-0024) is the cluster's other half: the kinds a
// controller creates are read and written there. libraryDSN unset is
// treated as no cluster at all -- half a library would render every series
// without its episodes. The store is opened without connecting, as the
// cache is built without dialling the apiserver: a database that is not up
// when the ui starts (a fresh install, where the ui is ready a minute
// before Postgres) is read when it comes. The returned close releases the
// store's connections.
func buildCluster(ctx context.Context, libraryDSN string) (client.Reader, func(context.Context) bool, *actions.Actions, func()) {
	logger := log.FromContext(ctx).WithName("ui")
	none := func() {}

	cfg, err := config.GetConfig()
	if err != nil {
		logger.Info("no cluster reachable; ui will serve empty pages and refuse every action",
			"err", err.Error())
		return nil, nil, nil, none
	}

	scheme, err := ui.NewReaderScheme()
	if err != nil {
		logger.Error(err, "build ui reader scheme")
		return nil, nil, nil, none
	}

	if libraryDSN == "" {
		logger.Info("no library store address ($" + library.EnvDSN + "); ui will serve empty pages and refuse every action")
		return nil, nil, nil, none
	}
	store, err := library.Open(ctx, libraryDSN, library.Options{Lazy: true})
	if err != nil {
		logger.Error(err, "open the library store; ui will serve empty pages and refuse every action")
		return nil, nil, nil, none
	}
	closeStore := func() { _ = store.Close() }
	// The library kinds are held in memory from the store's change feeds
	// (libview): no informer of one (the owner's ruling of 2026-12-02). Its
	// first snapshot waits for the database, as the cache waits for the
	// apiserver.
	view, err := libview.New(libview.Options{Store: store, Scheme: scheme, Indexes: ui.ReaderIndexes(), Consumer: "ui"})
	if err != nil {
		logger.Error(err, "build ui library view")
		closeStore()
		return nil, nil, nil, none
	}
	go func() { _ = view.Run(ctx) }()

	reader, waitForSync, err := ui.NewClusterReader(ctx, cfg, scheme, view)
	if err != nil {
		logger.Error(err, "build ui cluster reader")
		closeStore()
		return nil, nil, nil, none
	}

	writer, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		logger.Error(err, "build ui action writer; ui will serve its pages and refuse every action")
		return reader, waitForSync, nil, closeStore
	}
	// A create or a patch of a library kind goes to the store, as the ui's
	// role there allows; every other kind goes to the apiserver.
	return reader, waitForSync, actions.New(seenWrites{Client: readwrite.NewClient(writer, store, false, actions.FieldManager), view: view}), closeStore
}

// seenWrites puts each library object the ui writes into its view at once
// (libview.View.Wrote), so a person who reloads a page sees their own
// write before the change feed brings it; the view keeps the newer of the
// two. A delete is left to the feed.
type seenWrites struct {
	client.Client
	view *libview.View
}

func (w seenWrites) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if err := w.Client.Create(ctx, obj, opts...); err != nil {
		return err
	}
	if w.view.Holds(obj) {
		w.view.Wrote(obj)
	}
	return nil
}

func (w seenWrites) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if err := w.Client.Patch(ctx, obj, patch, opts...); err != nil {
		return err
	}
	if w.view.Holds(obj) {
		w.view.Wrote(obj)
	}
	return nil
}

func (w seenWrites) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if err := w.Client.Update(ctx, obj, opts...); err != nil {
		return err
	}
	if w.view.Holds(obj) {
		w.view.Wrote(obj)
	}
	return nil
}

// buildProjection builds and starts Task D3-1's shared pipeline projection
// loop (ui/projection.Projection) over reader and returns it so the caller
// can wire every page's accessor and every stream's Subscribe* in
// ui.Options to the same instance -- one list round feeding the initial
// render of each page and every open SSE connection (design plan ruling R4).
//
// Starting it unconditionally, even over a nil reader, is safe: Projection
// already treats a nil reader as "project nothing"
// (ui/projection/projection.go), the same as ui.Options.Entries being unset
// ever meant.
func buildProjection(ctx context.Context, reader client.Reader, history int, opts ...projection.Option) *projection.Projection {
	proj := projection.New(reader, projection.DefaultInterval, append([]projection.Option{projection.WithPipelineHistory(history)}, opts...)...)
	go func() {
		if err := proj.Run(ctx); err != nil && ctx.Err() == nil {
			log.FromContext(ctx).WithName("ui").Error(err, "pipeline projection loop stopped")
		}
	}()
	return proj
}

// buildData is the ui's connection to the manager's data service (ADR-0028)
// at address, with the token of $CLUSTARR_DATA_TOKEN; nil, and a close that
// does nothing, for no address. It does not connect: the first call does,
// and a call made while the manager is away fails and may be made again.
func buildData(ctx context.Context, address string) (*dataclient.Client, func()) {
	logger := log.FromContext(ctx).WithName("ui")
	if address == "" {
		logger.Info("no data service address (--data-address, $" + cli.EnvDataAddress + "); the actions asked of it are refused")
		return nil, func() {}
	}
	c, err := dataclient.Dial(address, dataclient.Options{Token: os.Getenv(cli.EnvDataToken), Origin: "ui"})
	if err != nil {
		logger.Error(err, "the data service's address; the actions asked of it are refused", "address", address)
		return nil, func() {}
	}
	return c, func() { _ = c.Close() }
}
