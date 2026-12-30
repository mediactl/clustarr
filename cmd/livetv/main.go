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

// Command livetv is the Live TV executor (ADR-0025 part 8): the tuner, its
// relay and its renders, out of the manager's process. It follows the plan
// records the manager's IPTVProvider controller writes, reads the Secrets a
// plan names -- its only use of the Kubernetes API, a get by name -- serves
// each provider's devices, guides and streams to Plex, and publishes each
// provider's status record, from which the manager writes the IPTVProvider
// and IPTVChannel status. It writes no Kubernetes object, holds no lease and
// watches nothing in the cluster: one replica, replaced by Recreate, since
// one process holds a provider's upstream connections.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/KimMachineGun/automemlimit"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/spf13/pflag"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/mediactl/clustarr/app/livetv/executor"
	"github.com/mediactl/clustarr/app/livetv/tuner"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/natsbus"
	"github.com/mediactl/clustarr/pkg/events/s3blobs"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/obsflags"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/postgres"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/version"
)

// The exit codes are a contract with the Deployment, as the other
// credential-light binaries' are: misconfigured does not come back by
// itself, retriable does.
const (
	exitDrained       = 0
	exitRetriable     = 2
	exitMisconfigured = 3
)

const (
	// streamHeaderTimeout is how long a stream's upstream may take to answer.
	streamHeaderTimeout = 10 * time.Second
	// fetchHeaderTimeout is how long a playlist's or guide's may take: a
	// panel builds the whole file before it answers (iptv.example took 13 s to
	// start its 588 MB m3u_plus on 2026-10-20). The tuner's own fetch
	// timeout bounds the whole fetch.
	fetchHeaderTimeout = 2 * time.Minute
	// shutdownBudget is what the bus and the connection may take to drain
	// after SIGTERM.
	shutdownBudget = 10 * time.Second
	tracingBudget  = 5 * time.Second
)

func main() { os.Exit(run(os.Args[1:], os.Getenv)) }

type flags struct {
	fs          *pflag.FlagSet
	bind        *string
	metricsAddr *string
	version     *bool
	lo          *logging.Options
	to          *tracing.Options
}

func newFlags() flags {
	fs := pflag.NewFlagSet("livetv", pflag.ContinueOnError)
	f := flags{fs: fs}
	f.bind = fs.String("livetv-bind-address", ":5004", "Where the tuner serves Plex: each block's HDHomeRun device, its guide and its streams.")
	f.metricsAddr = fs.String("metrics-bind-address", ":8080", "Where /metrics, /healthz and /readyz are served; empty serves none.")
	f.version = fs.Bool("version", false, "Print the version and exit.")
	f.lo, f.to = obsflags.Bind(fs)
	return f
}

func run(args []string, getenv func(string) string) int {
	began := time.Now()
	f := newFlags()
	if err := f.fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "livetv:", err)
		return exitMisconfigured
	}
	if *f.version {
		fmt.Fprintf(os.Stdout, "livetv %s\n", version.String())
		return exitDrained
	}
	need := map[string]string{}
	// The object store's bytes are in S3 (ADR-0029): its endpoint is
	// required, its credentials read with it (busconn.BlobsFromEnv).
	for _, k := range []string{"NATS_URL", "POD_NAME", s3blobs.EnvEndpoint} {
		if need[k] = getenv(k); need[k] == "" {
			fmt.Fprintf(os.Stderr, "livetv: $%s is required\n", k)
			return exitMisconfigured
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	f.to.ServiceName = "livetv"
	ctx, _, err := logging.Root(ctx, *f.lo, logging.ServiceFor(f.to.ServiceName))
	if err != nil {
		fmt.Fprintln(os.Stderr, "livetv:", err)
		return exitMisconfigured
	}
	ctx = logging.Subsystem(ctx, "livetv")
	log := logging.FromContext(ctx)
	shutdown, err := tracing.Setup(ctx, *f.to)
	if err != nil {
		log.ErrorContext(ctx, "tracing", "err", err)
		return exitMisconfigured
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), tracingBudget)
		defer cancel()
		_ = shutdown(sctx)
	}()
	if err := metrics.Register(ctrlmetrics.Registry); err != nil {
		log.ErrorContext(ctx, "metrics", "err", err)
		return exitMisconfigured
	}
	if err := registerRuntimeMetrics(ctrlmetrics.Registry); err != nil {
		log.ErrorContext(ctx, "metrics", "err", err)
		return exitMisconfigured
	}

	secrets, err := clusterSecrets()
	if err != nil {
		log.ErrorContext(ctx, "the Kubernetes API client, which reads the Secrets a plan names", "err", err)
		return exitMisconfigured
	}
	if err := busconn.ValidateURL(need["NATS_URL"]); err != nil {
		log.ErrorContext(ctx, "$NATS_URL", "err", err)
		return exitMisconfigured
	}
	nc, err := nats.Connect(need["NATS_URL"],
		append([]nats.Option{nats.Name("livetv/" + need["POD_NAME"])}, busconn.ReconnectOptions()...)...)
	if err != nil {
		log.ErrorContext(ctx, "nats connect", "err", err)
		return exitRetriable
	}
	// Equivalent to obs.BusHooks(), inlined: pkg/obs pulls in the
	// controller-runtime manager, which this binary does not link.
	blobs, err := busconn.BlobsFromEnv(getenv)
	if err != nil {
		log.ErrorContext(ctx, "object storage", "err", err)
		nc.Close()
		return exitMisconfigured
	}
	bus, err := natsbus.New(nc, natsbus.WithBlobs(blobs),
		natsbus.WithHooks(events.Hooks{BeforePublish: tracing.Inject, AfterReceive: tracing.Extract}))
	if err != nil {
		log.ErrorContext(ctx, "bus", "err", err)
		busconn.ShutdownAfter(ctx, shutdownBudget, nil, nc)()
		return exitRetriable
	}
	defer busconn.ShutdownAfter(ctx, shutdownBudget, bus, nc)()

	// The playlists' and guides' rows (the Live TV rows design,
	// 2026-12-03), when the executor has a database: written as it stores
	// the objects, read by the data service a page at a time.
	var rows *tables.Writer
	if at := postgres.From(getenv(tables.EnvDSN), getenv(tables.EnvDSNFile)); at != nil {
		db, err := postgres.OpenAt(at, postgres.Options{Name: "clustarr-livetv", MaxConns: 4})
		if err != nil {
			log.ErrorContext(ctx, "the Live TV database", "err", err)
			return exitMisconfigured
		}
		defer func() { _ = db.Close() }()
		rows = tables.NewWriter(db)
	}
	tn, runner := wire(bus, secrets, rows, *f.bind, need["POD_NAME"])

	// /readyz is green once the tuner listens and serves every plan that was
	// on record: from then Plex is answered with what the manager last
	// decided, and never a 404 for a device a provider's status names.
	if *f.metricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("/metrics", promhttp.HandlerFor(ctrlmetrics.Registry, promhttp.HandlerOpts{}))
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
			if ready(tn, runner) && nc.IsConnected() {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		srv := &http.Server{Addr: *f.metricsAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.ErrorContext(ctx, "metrics", "err", err)
			}
		}()
		defer func() { _ = srv.Close() }()
	}

	// Said once: how long after the process began Plex could be answered
	// with what the manager last decided (ADR-0025's bar is ten seconds
	// with the plans on record and the render stored).
	go func() {
		select {
		case <-ctx.Done():
		case <-runner.Started():
			log.InfoContext(ctx, "livetv: serving every plan that was on record", "after", time.Since(began).Round(time.Millisecond).String())
		}
	}()

	if err := serve(ctx, tn, runner); err != nil {
		log.ErrorContext(ctx, "livetv: the executor stopped", "err", err)
		return exitRetriable
	}
	return exitDrained
}

// registerRuntimeMetrics adds the Go runtime's and the process's series
// (go_memstats_*, go_goroutines, process_cpu_seconds_total,
// process_resident_memory_bytes) to r. The registry this binary serves is
// controller-runtime's, which a manager fills with them and this binary,
// running none, did not: the executor's first roll on talos (rev 345) left
// its heap out of the metrics store, and its resources are to be set from
// exactly those series. One already there is left alone.
func registerRuntimeMetrics(r prometheus.Registerer) error {
	for _, c := range []prometheus.Collector{
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	} {
		var already prometheus.AlreadyRegisteredError
		if err := r.Register(c); err != nil && !errors.As(err, &already) {
			return err
		}
	}
	return nil
}

// wire builds the executor as it runs: the tuner over the bus's Live TV
// store, and the runner that gives it the plans and publishes what it says.
func wire(bus events.Bus, secrets tunerconfig.SecretGetter, rows *tables.Writer, bind, pod string) (*tuner.Tuner, *executor.Runner) {
	runner := &executor.Runner{
		Plans:   bus.KV(events.BucketLiveTVPlans),
		Secrets: secrets,
		Status:  &livetvstatus.Publisher{W: records.NewWriter(bus.KV(events.BucketLiveTVStatus), livetvstatus.Spec(), pod, version.String())},
	}
	tn := tuner.New(tuner.Options{
		BindAddress: bind,
		Store:       bus.ObjectStore(events.BucketLiveTV),
		Tables:      rows,
		// No overall timeout: streams are long. A stream's headers must come
		// within streamHeaderTimeout, a playlist's or guide's within
		// fetchHeaderTimeout.
		HTTP:     &http.Client{Transport: transport(streamHeaderTimeout)},
		Fetch:    &http.Client{Transport: transport(fetchHeaderTimeout)},
		Now:      time.Now,
		Debounce: 2 * time.Second,
		// Every change the tuner says is a status record written, if it
		// moved; the manager's status source tells a snapshot from a count.
		Notify:        runner.Changed,
		NotifyTuners:  runner.Changed,
		OnAuthFailure: runner.AuthFailed,
		// The guide's programme artwork is looked up through the metadata
		// gateway's search (tuner/artwork.go).
		Search: func(ctx context.Context, req schema.MetadataRequest) (schema.MetadataResponse, error) {
			var resp schema.MetadataResponse
			err := bus.Request(ctx, events.RPCMetadataSearch, req, &resp)
			return resp, events.DescribeRequestError(events.RPCMetadataSearch, err)
		},
	})
	runner.Tuner = tn
	return tn, runner
}

// serve runs the tuner and the runner until ctx ends, or one of them stops
// by itself (its error, or one saying it stopped).
func serve(ctx context.Context, tn *tuner.Tuner, runner *executor.Runner) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan error, 2)
	go func() { stopped <- named("the tuner", tn.Start(ctx)) }()
	go func() { stopped <- named("the plans' follower", runner.Start(ctx)) }()
	err := <-stopped
	ended := ctx.Err() != nil
	cancel()
	<-stopped
	if ended {
		return nil
	}
	return err
}

func named(what string, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return errors.New(what + " stopped")
}

// ready reports whether the tuner listens and serves every plan that was on
// record at the start.
func ready(tn *tuner.Tuner, runner *executor.Runner) bool {
	for _, ch := range []<-chan struct{}{tn.Listening(), runner.Started()} {
		select {
		case <-ch:
		default:
			return false
		}
	}
	return true
}

func transport(headers time.Duration) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = headers
	return t
}

// clusterSecrets reads a Secret's data by name through the pod's service
// account: the executor's one use of the Kubernetes API.
func clusterSecrets() (tunerconfig.SecretGetter, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, namespace, name string) (map[string][]byte, error) {
		s, err := cs.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return nil, tunerconfig.ErrSecretNotFound
		case err != nil:
			return nil, err
		}
		return s.Data, nil
	}, nil
}
