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

package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary/preview"
	seriesctl "github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/internal/cli/ctrlflags"
	"github.com/mediactl/clustarr/internal/cli/librarycli"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ctrlwire"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// newPlexCommand is `manager plex`: one-off requests to the Plex deployment
// the poster posts the library to, run in a pod on the manager's image with
// its ServiceAccount.
func newPlexCommand() *cobra.Command {
	plex := &cobra.Command{
		Use:   "plex",
		Short: "One-off requests to the Plex deployment the library is posted to",
		Args:  cobra.NoArgs,
	}
	plex.AddCommand(newPlexPreviewCommand())
	return plex
}

// newPlexPreviewCommand is `manager plex preview` (ADR-0027's cutover): it
// sends cluster-plex what the poster would send at its first start in push
// mode, as dry runs, and prints a JSON summary of the answers. It is not
// the manager: it takes no lease, starts no controller, and holds a
// read-only client, so it writes no Kubernetes object, library row or
// record.
func newPlexPreviewCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "preview",
		Short: "Dry-run the library post cluster-plex would get at the poster's first start",
		Long: "preview builds the library as the Plex poster does (the sync's list, each file's\n" +
			"document, each Movie's and Series' item) and sends it to cluster-plex with\n" +
			"?dryRun=true: the sync, then a PutFile for every file the sync says is needed,\n" +
			"and a PutItems for every Movie and Series. Nothing is written anywhere. It\n" +
			"prints one JSON summary to stdout: counts, the receiver's plans as a histogram\n" +
			"with example ids, and the requests that failed, by HTTP status. It prints ids\n" +
			"alone: no title, path or token.\n\n" +
			"Run it in a pod on the manager's image, as the manager's ServiceAccount:\n" +
			"docs/runbooks/plex-push-preview.md",
		Args: cobra.NoArgs,
	}
	common := ctrlflags.BindAgent(cmd.Flags())
	o := Options{PlexTokenSecret: DefaultPlexTokenSecret}
	concurrency := preview.DefaultConcurrency
	cmd.Flags().StringVar(&o.PlexLibraryURL, "plex-library-url", "",
		"cluster-plex's API, as the poster posts to it (the workers Service, port 8080). Required.")
	cmd.Flags().StringVar(&o.PlexTokenSecret, "plex-token-secret", o.PlexTokenSecret,
		"The Secret in --namespace holding the Plex token under the key \"token\".")
	cmd.Flags().IntVar(&concurrency, "concurrency", concurrency, "Dry-run posts in flight at once.")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		o.Options = *common
		return runPlexPreview(cmd.Context(), cmd.OutOrStdout(), o, concurrency)
	}
	return cmd
}

// runPlexPreview builds the poster's reader the way an agent builds its own
// (no lease, no controller, a client that refuses every write, the library
// store opened with no migration) and runs the preview against it.
func runPlexPreview(ctx context.Context, out io.Writer, o Options, concurrency int) error {
	if o.PlexLibraryURL == "" {
		return errors.New("plex preview: --plex-library-url is required")
	}
	if o.PlexTokenSecret == "" {
		return errors.New("plex preview: --plex-token-secret is required")
	}
	if o.Namespace == "" {
		return errors.New("plex preview: --namespace is required")
	}
	// No server: this is not a process anything scrapes or probes.
	o.MetricsBindAddress, o.HealthProbeBindAddress, o.PprofBindAddress = k8s.DisabledBindAddress, k8s.DisabledBindAddress, ""
	cfg := o.RESTConfig
	if cfg == nil {
		var err error
		if cfg, err = ctrl.GetConfig(); err != nil {
			return fmt.Errorf("plex preview: kubeconfig: %w", err)
		}
	}
	store, err := librarycli.Open(ctx, o.Options, library.Options{})
	if err != nil {
		return fmt.Errorf("plex preview: %w", err)
	}
	defer func() { _ = store.Close() }()
	opts := o.AgentManagerOptions()
	if _, err := librarycli.WireReadOnly(&opts, store); err != nil {
		return fmt.Errorf("plex preview: %w", err)
	}
	built, err := ctrl.NewManager(cfg, k8s.WithBaseContext(opts, ctx))
	if err != nil {
		return fmt.Errorf("plex preview: %w", err)
	}
	mgr := ctrlwire.Manager(built, store)

	// The indexes the poster reads by, as the manager registers them: a
	// library kind's only names the index, whose rows the leader keeps.
	idx := mgr.GetFieldIndexer()
	for _, fi := range append(plexlibrary.Indexes(), mfindex.Index) {
		if err := idx.IndexField(ctx, fi.Object, fi.Name, fi.Extract); err != nil {
			return fmt.Errorf("plex preview: index %s: %w", fi.Name, err)
		}
	}
	if err := seriesctl.RegisterIndexes(ctx, idx); err != nil {
		return fmt.Errorf("plex preview: %w", err)
	}

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	started := make(chan error, 1)
	go func() { started <- mgr.Start(ctx) }()
	defer func() { stop(); err := <-started; _ = err }()
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		return errors.New("plex preview: the caches did not sync")
	}

	receiver := &plexpush.Client{BaseURL: o.PlexLibraryURL, Token: plexToken(mgr, o), DryRun: true}
	poster := plexlibrary.NewPoster(mgr.GetClient(), nil, o.Namespace, time.Now)
	rep, err := preview.Run(ctx, poster, receiver, preview.Options{Concurrency: concurrency})
	if rep != nil {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if encErr := enc.Encode(rep); encErr != nil {
			return encErr
		}
	}
	return err
}
