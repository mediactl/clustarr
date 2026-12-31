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
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	torrentagent "github.com/mediactl/clustarr/app/grab/agent/torrent"
	"github.com/mediactl/clustarr/internal/cli"
	"github.com/mediactl/clustarr/internal/cli/ctrlflags"
)

// RunFunc starts the agent with parsed options. NewCommandWith takes one so
// cmd/agent's tests can record the options a command line produced without
// starting anything.
type RunFunc func(context.Context, Options) error

// NewCommand is `agent`, running Run.
func NewCommand() *cobra.Command { return NewCommandWith(Run) }

// NewCommandWith is `agent` with run in place of Run.
func NewCommandWith(run RunFunc) *cobra.Command {
	root, lo, to := cli.NewRoot("agent",
		"One Clustarr worker domain per process",
		"agent runs exactly one worker domain: "+strings.Join(domainNames, ", ")+".\n\n"+
			"It never takes a lease and never creates the JetStream topology: it waits for the\n"+
			"manager to create it. The download engines are agents too, rendered by the manager's\n"+
			"DownloadClient controller with --domain torrent-engine, usenet-engine or direct-engine.")
	root.Args = cobra.NoArgs
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := cli.ApplyUmask(cmd, args); err != nil {
			return err
		}
		if err := ctrlflags.RegisterMetrics(); err != nil {
			return fmt.Errorf("metrics: %w", err)
		}
		return nil
	}

	fs := root.Flags()
	common := ctrlflags.BindAgent(fs)
	d := DefaultOptions()
	var selfCheck bool

	fs.StringVar(&d.Domain, "domain", "",
		"The one domain this process runs: "+strings.Join(domainNames, ", ")+". Required.")
	fs.DurationVar(&d.DrainTimeout, "drain-timeout", 0,
		"How long running handlers keep their context once shutdown begins. Defaults to the longest "+
			"declared AckWait among the domain's durables; --graceful-shutdown-timeout then defaults to it plus 15s.")
	fs.DurationVar(&d.TopologyWait, "topology-wait", d.TopologyWait,
		"How long to wait at start for the manager to have created every stream, bucket and durable.")
	fs.BoolVar(&selfCheck, "self-check", false,
		"Check what this build links (the torrent piece completion), print a JSON report and exit. "+
			"Needs no domain, no cluster and no NATS.")

	fs.IntVar(&d.LiveSearches, "live-searches", d.LiveSearches,
		"How many live searches (the ones that ask the indexers, not the release index) run at once; "+
			"the rest wait, a person's search first. Every live search queues on each indexer's "+
			"requestDelay, so this is about what the slowest indexer answers within a search's budget. "+
			"0 is no cap. Domain catalog.")
	fs.StringVar(&d.DataDir, "data-dir", d.DataDir,
		"RWX media volume. Domains import, caption, trailers and the three engines.")
	fs.Int64Var(&d.SampleMaxBytes, "sample-max-bytes", d.SampleMaxBytes,
		"Video size floor, in bytes: a video file smaller than this whose name does not mark it a "+
			"sample is a suspected sample, listed as unmatched by a rescan and rejected by a "+
			"completed-download import unless the import is manual. 0 disables the size rule. Domain import.")
	fs.StringVar(&d.TraktBaseURL, "trakt-base-url", cli.EnvOr(cli.EnvTraktBaseURL, ""),
		"Trakt API the import lists' syncs reach; the manager's device-code flow must name the same host. "+
			"Empty is https://api.trakt.tv. Defaults to $"+cli.EnvTraktBaseURL+". Domain import.")
	fs.StringVar(&d.PlexBaseURL, "plex-base-url", cli.EnvOr(cli.EnvPlexBaseURL, ""),
		"Plex Discover API the import lists' Plex watchlist syncs reach. Empty is Plex's own. "+
			"Defaults to $"+cli.EnvPlexBaseURL+". Domain import.")
	fs.StringVar(&d.PlexTVBaseURL, "plex-tv-base-url", cli.EnvOr(cli.EnvPlexTVBaseURL, ""),
		"plex.tv, which a Plex import list of a Home's managed members asks for the members and their tokens. "+
			"Empty is https://plex.tv. Defaults to $"+cli.EnvPlexTVBaseURL+". Domain import.")
	fs.StringVar(&d.LLMURL, "llm-url", cli.EnvOr(cli.EnvLLMURL, ""),
		"OpenAI-compatible server (llama-swap) a recommended collection or an llm list asks by default: its root, without /v1. "+
			"Defaults to $"+cli.EnvLLMURL+". Domains recommend and import.")
	fs.StringVar(&d.LLMModel, "llm-model", cli.EnvOr(cli.EnvLLMModel, ""),
		"Model a recommended collection or an llm list asks by default. With no --llm-url, domain import takes it for a Model clustarr serves. Defaults to $"+cli.EnvLLMModel+". Domains recommend and import.")
	fs.IntVar(&d.LLMContext, "llm-context", d.LLMContext,
		"Context of the model a person's turn is held in, in tokens: what the server gives the model (llama-swap's -c). "+
			"0 is 32768. Domain recommend.")
	fs.StringVar(&d.RatingsDataset, "ratings-dataset", d.RatingsDataset,
		"Public ratings dataset the operator switched on (movielens-32m), fetched into --scratch-dir when the manager "+
			"asks; its terms bind whoever sets this. Empty fetches nothing. Domain recommend.")
	fs.StringVar(&d.ContentEmbedURL, "content-embed-url", d.ContentEmbedURL,
		"OpenAI-compatible embeddings server the cards content encoder asks: its root, without /v1. Empty is none. "+
			"Goes with --content-embed-model. Domain recommend.")
	fs.StringVar(&d.ContentEmbedModel, "content-embed-model", d.ContentEmbedModel,
		"Embedding model --content-embed-url is asked for; the manager's --recommend-content-embed-model names the same. "+
			"Domain recommend.")
	fs.StringVar(&d.ContentSearch, "content-search", d.ContentSearch,
		"What answers the library search's descriptions of films and series: off; words, the words a title's card shares; "+
			"or vectors, those and --content-embed-model, which reads every title's overview. Domain recommend.")
	fs.StringVar(&d.IndexPath, "index-path", cli.EnvOr(cli.EnvIndexPath, d.IndexPath),
		"SQLite release index file, on the RWO volume. Defaults to $"+cli.EnvIndexPath+". Domain index.")
	fs.StringVar(&d.IndexDSN, "index-dsn", cli.EnvOr(cli.EnvIndexDSN, d.IndexDSN),
		"Postgres DSN for the release index. Non-empty selects Postgres and ignores --index-path. "+
			"Defaults to $"+cli.EnvIndexDSN+". Domain index.")
	fs.StringVar(&d.IndexDSNFile, "index-dsn-file", cli.EnvOr(cli.EnvIndexDSNFile, d.IndexDSNFile),
		"A file holding the release index's Postgres DSN, read for every connection so a rotated password is followed "+
			"with no restart; --index-dsn stands while the file holds none. Non-empty selects Postgres. "+
			"Defaults to $"+cli.EnvIndexDSNFile+". Domain index.")
	fs.StringVar(&d.FacadeBindAddress, "facade-bind-address", cli.EnvOr(cli.EnvFacadeBindAddress, d.FacadeBindAddress),
		`Address the Torznab facade binds to. "0" disables it. Defaults to $`+cli.EnvFacadeBindAddress+". Domain index.")
	fs.StringVar(&d.FacadeAPIKeySecret, "facade-api-key-secret",
		cli.EnvOr(cli.EnvFacadeAPIKeySecret, d.FacadeAPIKeySecret),
		"Secret in --namespace whose every non-blank entry is an API key the Torznab facade accepts; "+
			"the manager creates it with one random key when absent, and the facade answers 503 until it "+
			"exists, re-reading it every 30s. The facade never serves without a key. "+
			"Defaults to $"+cli.EnvFacadeAPIKeySecret+". Domain index.")
	fs.StringVar(&d.DownloadClient, "download-client", d.DownloadClient,
		"The DownloadClient this engine replica serves; its \"<client>-<ordinal>\" identity comes "+
			"from $POD_NAME (else the hostname), which must be \"<client>-engine-<N>\". Domains torrent-engine, usenet-engine and direct-engine.")
	fs.StringVar(&d.Engine, "engine", d.Engine,
		"This engine's identity, \"<client>-<ordinal>\". Domains torrent-engine, usenet-engine and direct-engine (or --download-client).")
	fs.StringVar(&d.ScratchDir, "scratch-dir", d.ScratchDir,
		"Working area: the usenet engine's yEnc assembly, PAR2 repair and extraction, a torrent "+
			"engine's downloads before publish, a direct engine's partial files, or the public ratings as they are "+
			"fetched and compacted. Domains torrent-engine, usenet-engine, direct-engine and recommend.")
	fs.StringVar(&d.PublishDir, "publish-dir", d.PublishDir,
		"Where the usenet or direct engine publishes finished content, as <dir>/<category>/<name>; "+
			"empty means --data-dir. Under --data-dir, on the same filesystem as --scratch-dir. "+
			"Domains usenet-engine and direct-engine.")

	root.RunE = func(cmd *cobra.Command, _ []string) error {
		if selfCheck {
			return runSelfCheck(cmd.OutOrStdout())
		}
		o := d
		o.Options = *common
		o.Logging, o.Tracing = *lo, *to
		if _, ok := domains[o.Domain]; !ok {
			return errDomain
		}
		// A domain flag set for a domain that does not read it is a
		// mistake, not a no-op. An environment default is not "set".
		for _, f := range slices.Sorted(maps.Keys(domainFlags)) {
			if cmd.Flags().Changed(f) && !slices.Contains(domainFlags[f], o.Domain) {
				return fmt.Errorf("--%s is only meaningful with --domain %s", f, orList(domainFlags[f]))
			}
		}
		if o.Domain == "torrent-engine" || o.Domain == "usenet-engine" || o.Domain == "direct-engine" {
			if (o.Engine == "") == (o.DownloadClient == "") {
				return fmt.Errorf("--domain %s needs exactly one of --engine or --download-client", o.Domain)
			}
			if o.DownloadClient != "" {
				pod, err := torrentagent.PodName(os.Getenv, os.Hostname)
				if err != nil {
					return err
				}
				if o.Engine, err = torrentagent.EngineIdentity(o.DownloadClient, pod); err != nil {
					return err
				}
			}
		}
		if !cmd.Flags().Changed("drain-timeout") {
			o.DrainTimeout = drainFor(o.Domain)
		}
		if !cmd.Flags().Changed("graceful-shutdown-timeout") && o.DrainTimeout > 0 {
			o.GracefulShutdownTimeout = o.DrainTimeout + 15*time.Second
		}
		if err := o.Validate(); err != nil {
			return err
		}
		return run(cmd.Context(), o)
	}
	root.AddCommand(newConvertASSCommand())
	return root
}
