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

// Command model serves one language model (ADR-0035, ADR-0036): the engine
// of a Model's pod. It makes the model's weights present, downloading an
// hf:// source to its claim, loads them with llama.cpp, which it calls
// through yzma with no cgo, and answers OpenAI's chat completions from its
// own loop over the loaded context: several requests in one batch, each
// keeping what of its prompt the context already holds.
//
// Weights that are an embedding model's (their file names a pooling) are
// asked for vectors instead, at OpenAI's embeddings route; a model answers
// one of the two.
//
// It reads and writes no Kubernetes object and holds no bus connection: the
// manager runs it and reads its readiness from the pod.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "github.com/KimMachineGun/automemlimit"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/spf13/pflag"
	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/inference/chat"
	"github.com/mediactl/clustarr/pkg/inference/embed"
	"github.com/mediactl/clustarr/pkg/inference/engine"
	"github.com/mediactl/clustarr/pkg/inference/hub"
	"github.com/mediactl/clustarr/pkg/inference/llama"
	"github.com/mediactl/clustarr/pkg/inference/server"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/obsflags"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/version"
)

// The exit codes are a contract with the StatefulSet, as the other
// binaries' are: misconfigured does not come back by itself, retriable
// does.
const (
	exitDrained       = 0
	exitRetriable     = 2
	exitMisconfigured = 3
)

const (
	// DefaultLibrary is where the model image keeps llama.cpp's libraries.
	DefaultLibrary = "/usr/lib/llama"
	// EnvLibrary names another directory, for a run outside the image.
	EnvLibrary = "CLUSTARR_LLAMA_LIB"
	// EnvToken is a gated repository's token.
	EnvToken = "HF_TOKEN"
	// EnvEndpoint names another hub than huggingface.co: a mirror, or the
	// one an air-gapped cluster keeps. It is the name Hugging Face's own
	// tools read.
	EnvEndpoint = "HF_ENDPOINT"

	// hubRate is the hub requests a second: a handful resolve a source,
	// and one a file downloads it.
	hubRate = 4
	// progressEvery is how often a download says how far it is.
	progressEvery = 15 * time.Second
	// shutdownBudget is what requests being answered get to end after
	// SIGTERM.
	shutdownBudget = 10 * time.Second
	tracingBudget  = 5 * time.Second
)

func main() { os.Exit(run(os.Args[1:], os.Getenv)) }

type flags struct {
	fs       *pflag.FlagSet
	bind     *string
	name     *string
	source   *string
	cache    *string
	file     *string
	template *string
	library  *string
	context  *int
	slots    *int
	threads  *int
	layers   *int
	experts  *int
	tensors  *[]string
	lazy     *string
	version  *bool
	lo       *logging.Options
	to       *tracing.Options
}

func newFlags() flags {
	fs := pflag.NewFlagSet("model", pflag.ContinueOnError)
	f := flags{fs: fs}
	f.bind = fs.String("bind-address", ":8080", "Where the model is served: /v1/chat/completions or, for an embedding model, /v1/embeddings; /v1/models, /health, and /metrics, /healthz and /readyz.")
	f.name = fs.String("name", "", "The model's name, as /v1/models gives it. Empty is the weights file's name.")
	f.source = fs.String("source", "", "The weights as hf://<owner>/<repository>[:<quant>], downloaded under --cache. This or --file.")
	f.cache = fs.String("cache", "/models", "The directory an hf:// source is kept in.")
	f.file = fs.String("file", "", "The weights as a GGUF file; the first, when they are split. This or --source.")
	f.template = fs.String("template-file", "", "A Jinja chat template to use in place of the one the weights carry.")
	f.library = fs.String("library", "", "The directory of llama.cpp's shared libraries. Empty is $"+EnvLibrary+", else "+DefaultLibrary+".")
	f.context = fs.Int("context-tokens", 0, "The context each slot gets, in tokens; for an embedding model the longest text it takes, and no more than it was trained to. 0 is the engine's default.")
	f.slots = fs.Int("slots", 1, "Requests answered at once, each with its own context; for an embedding model, the texts one batch takes.")
	f.threads = fs.Int("threads", 0, "CPU threads. 0 leaves it to llama.cpp.")
	f.layers = fs.Int("gpu-layers", -1, "How many of the model's layers go to the GPU. Negative is all of them.")
	f.experts = fs.Int("cpu-expert-layers", 0, "For a mixture-of-experts model, the expert tensors of that many first layers stay in host memory.")
	f.tensors = fs.StringArray("cpu-tensor", nil, "A pattern of tensor names kept in host memory. Repeatable.")
	f.lazy = fs.String("lazy", "", "How tensors an architecture marks for it are read: off (whole, at load), on (rows on demand) or auto. Empty is llama.cpp's default.")
	f.version = fs.Bool("version", false, "Print the version and exit.")
	f.lo, f.to = obsflags.Bind(fs)
	return f
}

func run(args []string, getenv func(string) string) int {
	began := time.Now()
	f := newFlags()
	if err := f.fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "model:", err)
		return exitMisconfigured
	}
	if *f.version {
		_, _ = fmt.Fprintf(os.Stdout, "model %s\n", version.String())
		return exitDrained
	}
	if (*f.source == "") == (*f.file == "") {
		fmt.Fprintln(os.Stderr, "model: one of --source and --file is required")
		return exitMisconfigured
	}
	lib := *f.library
	if lib == "" {
		if lib = getenv(EnvLibrary); lib == "" {
			lib = DefaultLibrary
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	f.to.ServiceName = "model"
	ctx, _, err := logging.Root(ctx, *f.lo, logging.ServiceFor(f.to.ServiceName))
	if err != nil {
		fmt.Fprintln(os.Stderr, "model:", err)
		return exitMisconfigured
	}
	ctx = logging.Subsystem(ctx, "model")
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
	registry := prometheus.NewRegistry()
	if err := registerMetrics(registry); err != nil {
		log.ErrorContext(ctx, "metrics", "err", err)
		return exitMisconfigured
	}

	// The listener is up before the weights are: a probe is answered
	// "loading" for as long as a download and a load take.
	front := &server.Front{}
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if front.Ready() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.Handle("/", front)
	// A request's context carries the process's logger, and outlives the
	// signal: a request being answered ends when the engine gives it what
	// it has, not at the first SIGTERM.
	base := context.WithoutCancel(ctx)
	srv := &http.Server{
		Addr: *f.bind, Handler: mux, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return base },
	}
	failed := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	defer func() { _ = srv.Close() }()

	path, code := weights(ctx, f, getenv(EnvEndpoint), getenv(EnvToken))
	if code != exitDrained {
		return code
	}
	name := *f.name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), ".gguf")
	}

	loading := time.Now()
	m, err := llama.Load(llama.Options{
		Library: lib, Path: path,
		ContextTokens: *f.context, Sequences: *f.slots, Threads: *f.threads,
		GPULayers: *f.layers, CPUExpertLayers: *f.experts, CPUTensors: *f.tensors, Lazy: *f.lazy,
		Log: relay(ctx, log),
	})
	if err != nil {
		log.ErrorContext(ctx, "model: the weights did not load", "path", path, "err", err)
		// A file that is there and does not load will not load next time.
		return exitMisconfigured
	}
	defer m.Close()

	info := m.Info()
	if info.GPU && *f.layers != 0 {
		warming := time.Now()
		if err := m.Warm(); err != nil {
			// The first request will say what is wrong, or be slow.
			log.WarnContext(ctx, "model: not warmed", "err", err)
		} else {
			log.InfoContext(ctx, "model: warmed", "took", time.Since(warming).Round(time.Millisecond).String())
		}
	}
	stopped := make(chan struct{})
	if m.Embeddings() {
		// Stopped before the context it calls is freed: a request being
		// answered ends at its next batch.
		em := embed.New(m, embed.Options{})
		go func() { defer close(stopped); <-ctx.Done(); em.Stop() }()
		front.Serve(&server.Server{Name: name, Tokens: m, Embedder: em, Dimensions: info.Dimensions})
		log.InfoContext(ctx, "model: serving embeddings", "name", name, "model", info.Description, "architecture", info.Architecture,
			"parameters", info.Parameters, "bytes", info.Bytes, "contextTokens", info.ContextTokens, "slots", info.Sequences,
			"trainedContext", info.TrainedContext, "gpu", info.GPU, "pooling", info.Pooling, "dimensions", info.Dimensions,
			"loaded", time.Since(loading).Round(time.Millisecond).String(), "after", time.Since(began).Round(time.Millisecond).String())
	} else {
		tpl, code := template(ctx, m, *f.template, path)
		if code != exitDrained {
			return code
		}
		e := engine.New(m, engine.Options{})
		go func() { defer close(stopped); _ = e.Run(ctx) }()
		front.Serve(&server.Server{Name: name, Engine: e, Tokens: m, Template: tpl, Defaults: m.Defaults()})
		log.InfoContext(ctx, "model: serving", "name", name, "model", info.Description, "architecture", info.Architecture,
			"parameters", info.Parameters, "bytes", info.Bytes, "contextTokens", info.ContextTokens, "slots", info.Sequences,
			"trainedContext", info.TrainedContext, "recurrent", info.Recurrent, "gpu", info.GPU, "toolCalls", tpl.Format().String(),
			"loaded", time.Since(loading).Round(time.Millisecond).String(), "after", time.Since(began).Round(time.Millisecond).String())
	}

	select {
	case err := <-failed:
		log.ErrorContext(ctx, "model: the listener", "address", *f.bind, "err", err)
		stop()
		<-stopped
		return exitRetriable
	case <-ctx.Done():
	}
	// Requests being answered end with their callers: the engine stops
	// when the context does, and gives each what it has.
	sctx, cancel := context.WithTimeout(context.Background(), shutdownBudget)
	defer cancel()
	_ = srv.Shutdown(sctx)
	<-stopped
	return exitDrained
}

// template is the chat template of a model that writes text: the file
// named, else the weights' own, else ChatML.
func template(ctx context.Context, m *llama.Model, file, path string) (*chat.Template, int) {
	log := logging.FromContext(ctx)
	src := chat.Source{Template: m.Template(), BOS: m.BOS(), EOS: m.EOS(), AddsBOS: m.AddsBOS()}
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			log.ErrorContext(ctx, "model: --template-file", "err", err)
			return nil, exitMisconfigured
		}
		src.Template = string(raw)
	}
	if strings.TrimSpace(src.Template) == "" {
		log.WarnContext(ctx, "model: the weights carry no chat template; using ChatML, which knows no tools", "path", path)
		src.Template = chat.ChatML
	}
	tpl, err := chat.New(src)
	if err != nil {
		log.ErrorContext(ctx, "model: the chat template", "err", err)
		return nil, exitMisconfigured
	}
	return tpl, exitDrained
}

// weights is the path of the model's first file, made present.
func weights(ctx context.Context, f flags, endpoint, token string) (string, int) {
	log := logging.FromContext(ctx)
	if *f.file != "" {
		if _, err := os.Stat(*f.file); err != nil {
			log.ErrorContext(ctx, "model: --file", "err", err)
			return "", exitMisconfigured
		}
		return *f.file, exitDrained
	}
	repo, tag, err := hub.ParseSource(*f.source)
	if err != nil {
		log.ErrorContext(ctx, "model: --source", "err", err)
		return "", exitMisconfigured
	}
	client := &hub.Client{Base: endpoint, Token: token, Limiter: rate.NewLimiter(hubRate, hubRate)}
	began, last := time.Now(), time.Time{}
	path, stale, err := client.Ensure(ctx, *f.cache, repo, tag, func(done, total int64) {
		if now := time.Now(); now.Sub(last) >= progressEvery || done == total {
			last = now
			log.InfoContext(ctx, "model: downloading the weights", "source", *f.source, "done", done, "total", total)
		}
	})
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return "", exitDrained
	case errors.Is(err, hub.ErrAuth), errors.Is(err, hub.ErrNotFound), errors.Is(err, hub.ErrNoGGUF), errors.Is(err, hub.ErrUnsafePath):
		log.ErrorContext(ctx, "model: the source", "source", *f.source, "err", err)
		return "", exitMisconfigured
	default:
		log.ErrorContext(ctx, "model: the weights could not be downloaded", "source", *f.source, "err", err)
		return "", exitRetriable
	}
	if stale {
		log.WarnContext(ctx, "model: the hub did not answer; serving the weights an earlier start downloaded", "source", *f.source, "path", path)
	} else {
		log.InfoContext(ctx, "model: the weights are present", "source", *f.source, "path", path, "after", time.Since(began).Round(time.Millisecond).String())
	}
	return path, exitDrained
}

// relay gives llama.cpp's log to this process's: what it warns of and
// fails on as that, and the rest, which is every tensor and every key of a
// load, at debug.
func relay(ctx context.Context, log *slog.Logger) func(llama.Level, string) {
	return func(level llama.Level, line string) {
		switch level {
		case llama.LevelError:
			log.ErrorContext(ctx, "llama.cpp", "line", line)
		case llama.LevelWarn:
			log.WarnContext(ctx, "llama.cpp", "line", line)
		default:
			log.DebugContext(ctx, "llama.cpp", "line", line)
		}
	}
}

func registerMetrics(r prometheus.Registerer) error {
	if err := metrics.Register(r); err != nil {
		return err
	}
	for _, c := range []prometheus.Collector{
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	} {
		if err := r.Register(c); err != nil {
			return err
		}
	}
	return nil
}
