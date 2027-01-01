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

package librarytest

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/cacheguard"
	"github.com/mediactl/clustarr/pkg/library/ctrlwire"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/libview"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/library/ownership/observe"
	"github.com/mediactl/clustarr/pkg/library/queried"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
)

// shared is the test binary's one Postgres, and the stores on it: one
// database per control plane a test reaches it from.
var shared struct {
	once sync.Once
	err  error
	port uint32

	mu     sync.Mutex
	stores map[string]*library.Store
	dsns   map[string]string
}

// PollInterval is the feed's fallback read in a test's store: short, so a
// test never waits on a notification the server coalesced.
const PollInterval = 250 * time.Millisecond

// controlPlane names the control plane cfg reaches: its address and its own
// certificate authority. The address alone is not one: a port is given out
// again once an envtest has stopped, and the next to get it was handed the
// library of the one before, its rows and all (CI, 2027-01-01).
func controlPlane(cfg *rest.Config) string { return cfg.Host + "\x00" + string(cfg.CAData) }

// storeFor is the store of the control plane cfg names: an empty database
// of its own, made at the first call for that control plane. A suite that
// starts an envtest per test gets an empty library per test, as it gets an
// empty apiserver; one that shares an envtest shares a library. Reaching it
// without the Postgres binaries (an envtest suite run by hand with
// KUBEBUILDER_ASSETS alone) is an error that says what to set.
func storeFor(cfg *rest.Config) (*library.Store, string, error) {
	assets := os.Getenv(AssetsEnv)
	if assets == "" {
		return nil, "", fmt.Errorf("the library kinds are rows in Postgres (ADR-0024): set %s to the directory `make pg-assets` fills, as `make test` does", AssetsEnv)
	}
	shared.once.Do(func() { shared.err = startShared(assets) })
	if shared.err != nil {
		return nil, "", fmt.Errorf("start the shared library database server: %w", shared.err)
	}
	shared.mu.Lock()
	defer shared.mu.Unlock()
	plane := controlPlane(cfg)
	if st, ok := shared.stores[plane]; ok {
		return st, shared.dsns[plane], nil
	}
	name := fmt.Sprintf("library_%d", databases.Add(1))
	admin, err := sql.Open("pgx", fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%d/postgres?sslmode=disable", shared.port))
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = admin.Close() }()
	if _, err := admin.ExecContext(context.Background(), `CREATE DATABASE `+name); err != nil {
		return nil, "", fmt.Errorf("create a library database: %w", err)
	}
	dsn := fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%d/%s?sslmode=disable", shared.port, name)
	// Every test store observes ownership: under
	// CLUSTARR_OWNERSHIP_FINDINGS each write outside its writer's share in
	// the ownership table goes to that file, which a test run's gate reads.
	o := library.Options{Migrate: true, Observer: observe.New(ownership.Default())}
	st, err := library.Open(context.Background(), dsn, o)
	if err != nil {
		return nil, "", err
	}
	st.PollInterval = PollInterval
	// A binary holds a store per control plane it started and never closes
	// one: idle connections go back promptly.
	st.DB().SetMaxIdleConns(2)
	st.DB().SetConnMaxIdleTime(5 * time.Second)
	shared.stores[plane], shared.dsns[plane] = st, dsn
	return st, dsn, nil
}

// For is the library store of the control plane cfg names, migrated. It
// skips the test when the Postgres binaries are not cached
// (CLUSTARR_PG_ASSETS), and fails it under CLUSTARR_REQUIRE_TOOLS.
func For(t testing.TB, cfg *rest.Config) *library.Store {
	t.Helper()
	requireAssets(t)
	st, _, err := storeFor(cfg)
	require.NoError(t, err)
	return st
}

// StoreFor is For with no test at hand: a rig handed only a manager
// (itemtest.Start) reads the store of the manager's control plane.
func StoreFor(cfg *rest.Config) (*library.Store, error) {
	st, _, err := storeFor(cfg)
	return st, err
}

// Floors are the heads of every library kind's feed in st, by kind: where
// a rig with no start plan follows each from, read before the test writes
// anything it must see (remediation.Reconciler.FeedFloors).
func Floors(ctx context.Context, st *library.Store) (map[string]int64, error) {
	out := map[string]int64{}
	for _, sch := range st.Schemas().Sorted() {
		head, err := st.Head(ctx, sch)
		if err != nil {
			return nil, err
		}
		out[sch.GVK.Kind] = head
	}
	return out, nil
}

// View runs a view of cfg's library store (libview) over scheme, with
// indexes, until the test ends: what a test reads the library kinds through
// as the ui does.
func View(t testing.TB, cfg *rest.Config, scheme *runtime.Scheme, indexes []libview.Index) *libview.View {
	t.Helper()
	v, err := libview.New(libview.Options{Store: For(t, cfg), Scheme: scheme, Indexes: indexes, Consumer: "test-view"})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = v.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return v
}

// Use puts the address of cfg's library store in the process environment,
// where a binary run in this process (a start test's manager.Run, an
// agent's, the ui's command) reads it, as it does in a pod.
func Use(t testing.TB, cfg *rest.Config) {
	t.Helper()
	requireAssets(t)
	_, dsn, err := storeFor(cfg)
	require.NoError(t, err)
	require.NoError(t, os.Setenv(library.EnvDSN, dsn))
}

func requireAssets(t testing.TB) {
	t.Helper()
	if os.Getenv(AssetsEnv) != "" {
		return
	}
	if os.Getenv("CLUSTARR_REQUIRE_TOOLS") == "1" {
		t.Fatalf("%s is unset and CLUSTARR_REQUIRE_TOOLS=1", AssetsEnv)
	}
	t.Skipf("%s unset; run make pg-assets", AssetsEnv)
}

// startShared starts the test binary's Postgres. It outlives every test
// and no TestMain stops it: a watchdog process stops it and removes its
// files once the test binary is gone.
func startShared(assets string) error {
	runtime, err := os.MkdirTemp("", "clustarr-library-test-")
	if err != nil {
		return err
	}
	// A feed's listener and every pool hold connections, and a suite starts a
	// store per control plane.
	_, port, err := StartPostgres(embeddedpostgres.DefaultConfig().
		CachePath(assets).
		RuntimePath(runtime).
		Logger(io.Discard).
		Database("library"), map[string]string{"max_connections": "600"})
	if err != nil {
		_ = os.RemoveAll(runtime)
		return err
	}
	watchdog(runtime)
	shared.port = port
	shared.stores, shared.dsns = map[string]*library.Store{}, map[string]string{}
	return nil
}

// watchdog starts a process that waits for this one to end, then stops the
// server and removes its directory. It is its own session, so the signal
// that ends a test run does not reach it first.
func watchdog(runtime string) {
	script := fmt.Sprintf(`while kill -0 %d 2>/dev/null; do sleep 0.5; done
%q stop -D %q -m immediate >/dev/null 2>&1
rm -rf %q`, os.Getpid(), filepath.Join(runtime, "bin", "pg_ctl"), filepath.Join(runtime, "data"), runtime)
	cmd := exec.Command("sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// NewManager is ctrl.NewManager for a test on an envtest config: the same
// manager, with the library kinds read and written in that control plane's
// library database, as the binaries wire their own -- the manager's queried
// reads (the ADR-0025 batch, E4-E6): a Get through the byte cache its
// feeds keep, a MatchingFields on a library kind through the index tables
// its indexer keeps from every index registered on the manager. Its cache
// is not guarded: a test's manager stands in for an agent's and the ui's
// too, whose informers stand, and for controllers watching a kind the way
// the manager no longer does.
func NewManager(cfg *rest.Config, opts ctrl.Options) (ctrl.Manager, error) {
	st, _, err := storeFor(cfg)
	if err != nil {
		return nil, err
	}
	if opts.Scheme == nil {
		opts.Scheme = clientgoscheme.Scheme
	}
	// A write that names no manager is the default owner's, as the
	// manager's client has it in production (managerOptions): with none, the
	// strict observer found ~44% of its findings in writes by no share
	// (2026-12-01).
	if opts.Client.FieldOwner == "" {
		opts.Client.FieldOwner = ownership.DefaultOwner
	}
	wiring := readwrite.Wiring(st, opts.Scheme)
	query := queried.New(64 << 20)
	wiring.Query = query
	if err := ctrlwire.Apply(wiring, &opts); err != nil {
		return nil, err
	}
	// The cache as production's (internal/cli/manager queriedOptions): it
	// refuses every informer, index and read of a library kind, whose
	// watches follow the change feeds (E5).
	schemas := st.Schemas()
	opts.NewCache = libindex.NewCache(cacheguard.Guarded(opts.NewCache, schemas, opts.Scheme), opts.Scheme,
		func(gvk schema.GroupVersionKind) bool { return schemas.For(gvk) != nil }, libindex.Default)
	built, err := ctrl.NewManager(cfg, opts)
	if err != nil {
		return nil, err
	}
	mgr := ctrlwire.Manager(built, st)
	if err := queried.Add(mgr, st, query); err != nil {
		return nil, err
	}
	return mgr, nil
}

// NewClient is client.New for a test on an envtest config: the same client,
// with the library kinds read and written in that control plane's library
// database. A client handed a cache reads the library kinds from it too:
// build that cache with NewCache, so the store feeds it.
func NewClient(cfg *rest.Config, opts client.Options) (client.Client, error) {
	st, _, err := storeFor(cfg)
	if err != nil {
		return nil, err
	}
	c, err := client.New(cfg, opts)
	if err != nil {
		return nil, err
	}
	return readwrite.NewClient(c, st, opts.Cache != nil && opts.Cache.Reader != nil, ownerOf(opts)), nil
}

// ownerOf is the field manager of a write that names none: the options,
// else the default owner, as a manager's client has it in production
// (pkg/k8s.DefaultFieldOwner) -- a write by no manager is no share's.
func ownerOf(opts client.Options) string {
	if opts.FieldOwner != "" {
		return opts.FieldOwner
	}
	return ownership.DefaultOwner
}

// Changes delivers each object of obj's kind in namespace that cfg's
// library store writes from now on, as the kind's change feed has it --
// at most one change of an object per window, in version order -- until
// the test ends: a test's observer of the stored states a poll could miss.
// A delete is not delivered.
func Changes[T client.Object](t testing.TB, cfg *rest.Config, scheme *runtime.Scheme, obj T, namespace string) <-chan T {
	t.Helper()
	st := For(t, cfg)
	gvk, err := apiutil.GVKForObject(obj, scheme)
	require.NoError(t, err)
	sch := st.Schemas().For(gvk)
	require.NotNil(t, sch, "%s is no library kind", gvk.Kind)
	ctx, cancel := context.WithCancel(context.Background())
	head, err := st.Head(ctx, sch)
	require.NoError(t, err)
	out := make(chan T, 1024)
	f := &libfeed.Follower{
		Store: st, Schema: sch, Consumer: "test-changes", Poll: 50 * time.Millisecond,
		Handle: func(ctx context.Context, changes []library.Change, _ int64) error {
			for _, c := range changes {
				if c.Op == 'D' || (namespace != "" && c.Namespace != namespace) {
					continue
				}
				o, err := scheme.New(gvk)
				if err != nil {
					return err
				}
				typed, ok := o.(T)
				if !ok {
					return fmt.Errorf("librarytest: %s is not a %T", gvk.Kind, obj)
				}
				if err := library.Decode(c.Raw, typed); err != nil {
					return err
				}
				select {
				case out <- typed:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		},
		Expired: func(context.Context) (int64, error) {
			return 0, fmt.Errorf("librarytest: the %s feed was trimmed under a test's observer", gvk.Kind)
		},
	}
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx, head) }()
	t.Cleanup(func() { cancel(); <-done })
	return out
}
