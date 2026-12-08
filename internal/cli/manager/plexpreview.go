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
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"

	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary/preview"
	seriesctl "github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/internal/cli/ctrlflags"
	"github.com/mediactl/clustarr/internal/cli/librarycli"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ctrlwire"
	"github.com/mediactl/clustarr/pkg/obs/logging"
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
	var explain []string
	cmd.Flags().StringSliceVar(&explain, "explain", nil,
		"File ids (the report's alarm examples) whose full dry-run plan is printed, one JSON line each before the report, "+
			"with the chain's types, numbers and guids from the poster's document: no title, overview or path.")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		o.Options = *common
		return runPlexPreview(cmd.Context(), cmd.OutOrStdout(), o, concurrency, explain...)
	}
	return cmd
}

// runPlexPreview builds the poster's reader the way an agent builds its own
// (no lease, no controller, a client that refuses every write, the library
// store opened with no migration) and runs the preview against it.
func runPlexPreview(ctx context.Context, out io.Writer, o Options, concurrency int, explain ...string) error {
	// Its own lines reach stderr: stdout is the report.
	ctx = logging.NewContext(ctx, logging.New(logging.Options{Output: os.Stderr, Format: "text"}))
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
	store, err := librarycli.Open(ctx, o.Options, library.Options{Name: "clustarr-plexpreview"})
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
	log := logging.FromContext(ctx)
	started := make(chan error, 1)
	go func() { started <- mgr.Start(ctx) }()
	defer func() { stop(); err := <-started; _ = err }()
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		return errors.New("plex preview: the caches did not sync")
	}

	receiver := &plexpush.Client{BaseURL: o.PlexLibraryURL, Token: plexToken(mgr, o), DryRun: true}
	reader, err := newPreviewReader(mgr.GetClient(), o.Namespace, previewIndexBound)
	if err != nil {
		return err
	}
	poster := plexlibrary.NewPoster(reader, nil, o.Namespace, time.Now)
	poster.Progress = func(built int) {
		if built%1000 == 0 {
			log.Info("plex preview: files built", "built", built)
		}
	}
	rep, err := preview.Run(ctx, poster, receiver, preview.Options{Concurrency: concurrency, Explain: explain})
	if rep != nil {
		// One line each, before the report: guids and plans only.
		for _, e := range rep.Explained {
			line, mErr := json.Marshal(e)
			if mErr != nil {
				return mErr
			}
			if _, wErr := fmt.Fprintf(out, "%s\n", line); wErr != nil {
				return wErr
			}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if encErr := enc.Encode(rep); encErr != nil {
			return encErr
		}
	}
	return err
}

// previewIndexBound bounds each read the preview makes, so a library-kind
// index nothing has built (waitIndex waits for the leader's indexer, for as
// long as it takes) fails the preview rather than hanging it.
var previewIndexBound = 3 * time.Minute

// previewReader is the poster's reader in the preview. The plexID indexes
// the poster reads (plexlibrary.Indexes: Movie, Series and Episode, all
// library kinds since ADR-0030) are built by the leader's indexer, and the
// leader builds them only while it posts to Plex (--plex-library-url,
// newPlexPoster): before the cutover, or with no leader, a read by one
// would wait for ever. The preview answers those reads from an in-memory
// index of each kind, made once with the poster's own extractors, and
// bounds every other read. The indexes the poster reads besides -- the
// MediaFile item index and the Episode seriesRef index -- are the
// remediation loop's, which the manager registers unconditionally
// (app/remediation/manager, remediation.RegisterIndexes), so the leader has
// always built them; a read of one that is not built fails at the bound,
// naming it.
type previewReader struct {
	inner client.Reader
	ns    string
	bound time.Duration
	// byList is each indexed kind's in-memory plexID index, by its list's
	// Go type.
	byList map[reflect.Type]*plexIDIndex
}

// plexIDIndex is one kind's objects by the Plex ids they record.
type plexIDIndex struct {
	newList func() client.ObjectList
	extract client.IndexerFunc

	once sync.Once
	byID map[string][]runtime.Object
	err  error
}

func newPreviewReader(inner client.Reader, namespace string, bound time.Duration) (*previewReader, error) {
	r := &previewReader{inner: inner, ns: namespace, bound: bound, byList: map[reflect.Type]*plexIDIndex{}}
	for _, fi := range plexlibrary.Indexes() {
		if fi.Name != plexlibrary.PlexIDIndex {
			continue
		}
		var newList func() client.ObjectList
		switch fi.Object.(type) {
		case *catalogv1.Movie:
			newList = func() client.ObjectList { return &catalogv1.MovieList{} }
		case *catalogv1.Series:
			newList = func() client.ObjectList { return &catalogv1.SeriesList{} }
		case *catalogv1.Episode:
			newList = func() client.ObjectList { return &catalogv1.EpisodeList{} }
		default:
			return nil, fmt.Errorf("plex preview: the poster indexes %T by Plex id, which the preview does not know", fi.Object)
		}
		r.byList[reflect.TypeOf(newList())] = &plexIDIndex{newList: newList, extract: fi.Extract}
	}
	if r.byList[reflect.TypeFor[*catalogv1.EpisodeList]()] == nil {
		return nil, errors.New("plex preview: the poster has no Episode plexID index")
	}
	return r, nil
}

func (r *previewReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	ctx, cancel := context.WithTimeout(ctx, r.bound)
	defer cancel()
	return r.bounded(ctx, r.inner.Get(ctx, key, obj, opts...))
}

func (r *previewReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	var lo client.ListOptions
	lo.ApplyOptions(opts)
	if idx := r.byList[reflect.TypeOf(list)]; idx != nil && lo.FieldSelector != nil {
		if reqs := lo.FieldSelector.Requirements(); len(reqs) == 1 && reqs[0].Field == plexlibrary.PlexIDIndex {
			items, err := r.recording(ctx, idx, reqs[0].Value)
			if err != nil {
				return err
			}
			if lo.Namespace != "" && lo.Namespace != r.ns {
				items = nil
			}
			if lo.Limit > 0 && int64(len(items)) > lo.Limit {
				items = items[:lo.Limit]
			}
			out := make([]runtime.Object, len(items))
			for i, o := range items {
				out[i] = o.DeepCopyObject()
			}
			return meta.SetList(list, out)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, r.bound)
	defer cancel()
	return r.bounded(ctx, r.inner.List(ctx, list, opts...))
}

// recording lists the objects of idx's kind recording a Plex id, from an
// index made once of every object of the kind in the namespace.
func (r *previewReader) recording(ctx context.Context, idx *plexIDIndex, id string) ([]runtime.Object, error) {
	idx.once.Do(func() {
		ctx, cancel := context.WithTimeout(ctx, r.bound)
		defer cancel()
		all := idx.newList()
		if err := r.inner.List(ctx, all, client.InNamespace(r.ns)); err != nil {
			idx.err = r.bounded(ctx, err)
			return
		}
		objs, err := meta.ExtractList(all)
		if err != nil {
			idx.err = err
			return
		}
		idx.byID = map[string][]runtime.Object{}
		for _, o := range objs {
			co, ok := o.(client.Object)
			if !ok {
				continue
			}
			for _, v := range idx.extract(co) {
				idx.byID[v] = append(idx.byID[v], o)
			}
		}
	})
	return idx.byID[id], idx.err
}

// bounded says a read that ran out of its bound waited on an index.
func (r *previewReader) bounded(ctx context.Context, err error) error {
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("plex preview: a read did not finish in %s; a library index nothing has built waits for the manager's indexer: %w", r.bound, err)
	}
	return err
}
