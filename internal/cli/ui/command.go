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

// Package uicli is cmd/ui's command tree (spec §3.6). It links no app/
// package, no pkg/k8s and no controller-runtime manager (§4.5.2). The
// package is named uicli so it never shadows ui.
package uicli

import (
	"context"
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mediactl/clustarr/internal/cli"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/trailers"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/prom"
)

// RunFunc serves the ui with built options. NewCommandWith takes one so
// cmd/ui's tests can record the options a command line produced without
// serving anything.
type RunFunc func(context.Context, ui.Options) error

// NewCommand is `ui`, running ui.Run.
func NewCommand() *cobra.Command { return NewCommandWith(ui.Run) }

// buildPlexOptions builds ui.Options.Plex from --plex-provider,
// --external-url, --plex-guids and --plex-music-provider. nil (feature off)
// exactly when --plex-provider is false; otherwise non-nil regardless of
// whether externalURL is set, since an empty one is a legal, if currently
// unusable, value (design spec §D.1: the roots answer 503 for it rather
// than the flag's absence silently turning the whole feature off) -- and
// ui.NewServer, not this func, is what logs the "no --external-url" warning
// once at startup. musicProvider also serves the music and audiobook roots
// (2026-11-10 design §7.1), off by default.
// parseFormerLibraries reads --plex-former-library's "<former>=<title>"
// pairs: the former title up to the first "=", the title after it, neither
// empty, and no former title twice.
func parseFormerLibraries(pairs []string) (map[string]string, error) {
	out := make(map[string]string, len(pairs))
	seen := map[string]bool{}
	for _, p := range pairs {
		former, now, ok := strings.Cut(p, "=")
		former, now = strings.TrimSpace(former), strings.TrimSpace(now)
		if !ok || former == "" || now == "" {
			return nil, fmt.Errorf("--plex-former-library %q: want \"<former title>=<title>\"", p)
		}
		key := strings.ToLower(former)
		if seen[key] {
			return nil, fmt.Errorf("--plex-former-library %q: %q is named twice", p, former)
		}
		seen[key] = true
		out[former] = now
	}
	return out, nil
}

func buildPlexOptions(enabled bool, externalURL string, plexGUIDs, musicProvider bool, pathMappings []trailers.PathMapping) *ui.PlexOptions {
	if !enabled {
		return nil
	}
	return &ui.PlexOptions{ExternalURL: externalURL, PlexGUIDs: plexGUIDs, MusicProvider: musicProvider, PathMappings: pathMappings}
}

// NewCommandWith is `ui` with run in place of ui.Run.
func NewCommandWith(run RunFunc) *cobra.Command {
	root, lo, to := cli.NewRoot("ui", "Server-rendered web UI",
		"ui is the server-rendered web UI (templ + htmx + SSE): it never writes status and\n"+
			"owns no CRD of its own. Its authentication mode is chosen explicitly with\n"+
			"--auth-mode and it refuses to serve without one; the only mode, anonymous,\n"+
			"serves every request without a login and must sit behind ingress\n"+
			"authentication (design amendment §A3.5).")
	root.Args = cobra.NoArgs
	// The ui registers no Prometheus collectors and serves no /metrics
	// (§3.2): its process setup is the umask alone.
	root.PersistentPreRunE = cli.ApplyUmask

	var bindAddress string
	var namespace string
	var authMode string
	var natsURL, libraryDSN, dataAddress string
	var plexProvider bool
	var plexGUIDs bool
	var plexMusicProvider bool
	var plexPathMaps []string
	var plexFormerLibraries []string
	var externalURL string
	var pipelineHistory int
	var artCacheBytes int64
	var serviceWorker bool
	var metricsURL string
	var metricsBindAddress string
	var pprofBindAddress string

	fs := root.Flags()
	fs.StringVar(&bindAddress, "bind-address", ui.DefaultBindAddress,
		"Address the HTTP server listens on. Serves /healthz, /readyz, the pages and their "+
			"SSE streams on this one address.")
	fs.StringVar(&metricsBindAddress, "metrics-bind-address", ui.DefaultMetricsBindAddress,
		"Address /metrics is served on, plain HTTP, apart from --bind-address: the ui's request "+
			"series (clustarr_ui_http_*) with the Go runtime's and the process's. Empty serves none.")
	fs.StringVar(&pprofBindAddress, "pprof-bind-address", ui.DefaultPprofBindAddress,
		"Address net/http/pprof is served on, apart from --bind-address: loopback by default, "+
			"reached through kubectl port-forward. Empty serves none.")
	fs.StringVar(&authMode, "auth-mode", "",
		"Authentication mode, chosen explicitly: ui refuses to serve without one. The only mode is "+
			"anonymous, which serves every request without a login and must sit behind ingress "+
			"authentication (design amendment §A3.5).")
	fs.StringVar(&natsURL, "nats-url", cli.EnvOr(cli.EnvNATSURL, busconn.DefaultNATSURL),
		"JetStream endpoint ui reads artwork from (GET /art): one NATS URL or a comma-separated pool. "+
			"Defaults to $"+cli.EnvNATSURL+". ui never "+
			"writes to it, so an unreachable endpoint degrades every page to placeholder art rather "+
			"than failing the process.")
	fs.StringVar(&dataAddress, "data-address", cli.EnvOr(cli.EnvDataAddress, ""),
		"Address (host:port) of the manager's data service (ADR-0028), which the ui reads and writes the library through; "+
			"its token is $"+cli.EnvDataToken+". Empty: the pages are empty and every action is refused.")
	fs.StringVar(&libraryDSN, "library-dsn", "", "Ignored: the ui reads the library through the data service.")
	_ = fs.MarkDeprecated("library-dsn", "the ui reads the library through the data service (ADR-0028); the flag does nothing")
	fs.BoolVar(&plexProvider, "plex-provider", true,
		"Serve the Plex Custom Metadata Provider at /plex/movies and /plex/tv (design spec §D). "+
			"Unauthenticated by protocol: it must not sit behind a public ingress.")
	fs.BoolVar(&plexGUIDs, "plex-guids", true,
		"Answer the movies, shows, seasons and episodes Plex knows with their plex:// GUIDs instead of "+
			"clustarr's own, so Plex Web offers Watchlist; ids come from a plex MetadataProvider. False "+
			"goes back to clustarr's GUIDs for new matches.")
	fs.StringArrayVar(&plexPathMaps, "plex-path-map", nil,
		"Where Plex mounts a directory of the media volume, as \"<clustarr path>=<plex path>\" "+
			"(for example /data/media/movies=/media/movies); repeat for each. With it the Plex provider "+
			"answers an item's own trailer, which the trailers agent fetched, by its file.")
	fs.StringArrayVar(&plexFormerLibraries, "plex-former-library", nil,
		"A Plex library's former title and the title it became, as \"<former>=<title>\" (for example "+
			"\"Clustarr Movies=Movies\"); repeat for each. The chart renders them from "+
			"cluster-plex.plex.libraries[].formerNames. A collection naming a former title is shown and "+
			"laid out under the library it became, and no hub layout is made for a former title.")
	fs.BoolVar(&plexMusicProvider, "plex-music-provider", false,
		"Also serve the Plex provider's music and audiobook roots, /plex/music and /plex/audiobooks "+
			"(types 8, 9 and 10; 2026-11-10 design §7). Off by default: PMS through 1.43.5.11079 refuses "+
			"a custom provider declaring those types, so the roots stay off until a build accepts them.")
	fs.StringVar(&namespace, "namespace", cli.EnvOr(cli.EnvNamespace, ""),
		"Namespace the Settings page creates namespaced objects in by default. Defaults to $"+cli.EnvNamespace+".")
	fs.StringVar(&externalURL, "external-url", cli.EnvOr(cli.EnvExternalURL, ""),
		"Absolute base every thumb, art and Image[].url the Plex provider hands Plex is built on, "+
			"e.g. https://clustarr.example.com. Defaults to $"+cli.EnvExternalURL+". Required for "+
			"--plex-provider to serve anything but 503.")
	fs.IntVar(&pipelineHistory, "pipeline-history", 0,
		"Ignored: the pipeline page is gone. Accepted until the chart stops passing it.")
	_ = fs.MarkDeprecated("pipeline-history", "the pipeline page is gone; the flag does nothing")
	fs.BoolVar(&serviceWorker, "service-worker", true,
		"Serve the web app's service worker at /sw.js and register it from every page: static files and artwork from its cache, "+
			"and a page's last copy when the ui cannot be reached. false serves a worker that unregisters itself and deletes its caches.")
	fs.Int64Var(&artCacheBytes, "art-cache-bytes", ui.DefaultArtCacheBytes,
		"Bytes of artwork the ui keeps in memory, by digest, to serve GET /art without a NATS read; "+
			"0 disables the cache (artwork design §B.8 as amended 2026-10-07).")
	fs.StringVar(&metricsURL, "metrics-url", cli.EnvOr(cli.EnvMetricsURL, ""),
		"Prometheus-compatible API the dashboard charts clustarr's and Plex's metrics from, without "+
			"/api/v1, e.g. Mimir's http://mimir.observability.svc:8080/prometheus. Defaults to $"+cli.EnvMetricsURL+
			"; empty shows the charts as not configured. The ui only reads it, and the browser never does.")

	root.RunE = func(cmd *cobra.Command, _ []string) error {
		// What the command logs before ui.Run's bootstrap installs the root
		// logger is logged by the same options.
		ctx := logging.Subsystem(logging.NewContext(cmd.Context(), logging.New(*lo)), "ui")
		signingKey, err := artSigningKey()
		if err != nil {
			return err
		}
		pathMappings := make([]trailers.PathMapping, 0, len(plexPathMaps))
		for _, s := range plexPathMaps {
			m, err := trailers.ParsePathMapping(s)
			if err != nil {
				return fmt.Errorf("--plex-path-map: %w", err)
			}
			pathMappings = append(pathMappings, m)
		}
		formerLibraries, err := parseFormerLibraries(plexFormerLibraries)
		if err != nil {
			return err
		}
		// The manager's data service (ADR-0028): everything the ui reads and
		// every change it asks for. The ui holds no client of the cluster or
		// of the database.
		data, closeData := buildData(ctx, dataAddress)
		defer closeData()
		acts := actions.New(actions.DataOf(data)).WithFormerLibraries(formerLibraries)
		b := buildBus(ctx, natsURL)
		defer b.close()
		// The start lists and decodes the whole library: once the first
		// round has it, what the decoding left behind goes back to the OS
		// rather than wait for the scavenger (2026-12-03: 381 MiB of the
		// ui's heap sat idle after the start, 142 MiB of it released).
		proj := buildProjection(ctx, data, namespace, projection.WithTranscodeProgress(b.transcode),
			projection.WithFirstRound(debug.FreeOSMemory))
		tracing := *to
		tracing.ServiceName = "ui"
		// Every cluster-derived field; cmd/ui's wiring test executes the
		// command and fails on any func, pointer or interface field of
		// ui.Options left nil.
		return run(ctx, ui.Options{
			BindAddress:          bindAddress,
			MetricsBindAddress:   metricsBindAddress,
			PprofBindAddress:     pprofBindAddress,
			AuthMode:             ui.AuthMode(authMode),
			Projected:            proj.Projected,
			Actions:              acts,
			Data:                 data,
			Namespace:            namespace,
			Artwork:              b.artwork,
			LiveTV:               b.liveTV,
			ArtCacheBytes:        artCacheBytes,
			ServiceWorker:        serviceWorker,
			MetadataSearch:       b.search,
			MetadataLookup:       b.lookup,
			PlexExtended:         b.extended,
			PlexExtras:           b.extras,
			PlexTrailer:          b.trailer,
			ArtSigningKey:        signingKey,
			Plex:                 buildPlexOptions(plexProvider, externalURL, plexGUIDs, plexMusicProvider, pathMappings),
			Dashboard:            proj.Dashboard,
			Downloads:            proj.Downloads,
			Mirror:               proj.Mirror(),
			Metrics:              prom.New(metricsURL),
			TransferProgress:     b.progress,
			ImportDetail:         b.imports,
			Library:              proj.Library,
			SubscribeLibrary:     proj.SubscribeLibrary,
			Unmatched:            proj.Unmatched,
			SubscribeUnmatched:   proj.SubscribeUnmatched,
			ImportLists:          proj.ImportLists,
			SubscribeImportLists: proj.SubscribeImportLists,
			Logging:              *lo,
			Tracing:              tracing,
		})
	}
	return root
}

// buildProjection builds and starts the ui's projection loop
// (ui/projection.Projection) over the data service, its rounds computed
// from a mirror of the service's messages, and returns it so the caller
// can wire every page's accessor and every stream's Subscribe* in
// ui.Options to the same instance -- one round feeding the initial render
// of each page and every open SSE connection (design plan ruling R4). A
// nil data service projects nothing.
func buildProjection(ctx context.Context, data *dataclient.Client, namespace string, opts ...projection.Option) *projection.Projection {
	proj := projection.New(data, namespace, projection.DefaultInterval, opts...)
	go func() {
		if err := proj.Run(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).Error("the projection loop stopped", "err", err)
		}
	}()
	return proj
}
