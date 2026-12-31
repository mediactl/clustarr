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

package importlist

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/importlist/letterboxd"
	"github.com/mediactl/clustarr/pkg/importlist/plex"
	"github.com/mediactl/clustarr/pkg/inference/ask"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// defaultMetadataTimeout bounds one id-resolve RPC, matching
// app/import/worker/rescan's own default for the same call.
const defaultMetadataTimeout = 10 * time.Second

// heartbeatInterval is how often a running sync tells the broker it still
// holds its task. The consumer's Heartbeat asks only for the fetch's idle
// heartbeats, and it has no HandlerTimeout for the bus to beat by, so a
// sync past BackOff[0] (5 minutes) was handed out again while it ran: two
// syncs of one Letterboxd list side by side, each spending the other's
// requests (talos, 2026-12-15).
const heartbeatInterval = 20 * time.Second

// letterboxdInterval is the pace of every request to letterboxd.com, shared
// by every Letterboxd list this agent syncs. At one each 5 seconds its
// Cloudflare answered the tenth request with a five-minute 429 (talos,
// 2026-12-15); the reader slows further after each 429. A list's first
// sync reads one page per film, 250 films an hour or more; keepAlive keeps
// the task.
const letterboxdInterval = 15 * time.Second

// Worker handles clustarr.work.import.list.* messages: one message is one
// ImportList's sync, across every catalog kind its spec.kinds names. It
// fetches each kind's list, resolves the id each item's kind is keyed on
// through the metadata gateway, and reports the whole listed set as a
// snapshot (schema.ListSnapshot) in clustarr-importlist (ADR-0019 §7.6,
// ruling R17). It decides nothing and writes no Kubernetes object: the
// ImportList controller diffs the snapshot, applies, unmonitors or deletes
// items, recycles files and writes the list's status.
type Worker struct {
	// Client reads the ImportList.
	Client client.Reader

	// APIReader reads the provider credentials' Secret and ConfigMap and
	// the Trakt token Secret straight from the apiserver (Secrets are never
	// cached, spec 2026-10-06 §5.6). Nil means Client (a test's direct
	// client).
	APIReader client.Reader

	// Bus carries the snapshot (clustarr-importlist) and the id-resolve RPC.
	Bus events.Bus

	// HTTPClient is used by every provider that makes its own HTTP calls.
	// Nil means http.DefaultClient.
	HTTPClient *http.Client

	// TraktBaseURL, PlexBaseURL and PlexTVBaseURL override the Trakt API,
	// Plex Discover and plex.tv hosts (ProviderOptions). Empty means
	// production.
	TraktBaseURL  string
	PlexBaseURL   string
	PlexTVBaseURL string

	// MetadataTimeout bounds one id-resolve RPC. Zero means
	// defaultMetadataTimeout.
	MetadataTimeout time.Duration

	// LLMURL and LLMModel are an llm list's default model: an
	// OpenAI-compatible server's root, without /v1, and the model asked
	// there. A model with no URL, the list's or this one, is a Model
	// clustarr serves in Namespace (ADR-0035), woken for the question. A
	// list that names no model, with LLMModel empty, fails its sync.
	LLMURL, LLMModel string
	Namespace        string

	// HeartbeatEvery is how often a running sync sends InProgress; zero
	// means heartbeatInterval.
	HeartbeatEvery time.Duration

	// LetterboxdLimiter paces requests to letterboxd.com across every
	// sync. Nil means unpaced (tests).
	LetterboxdLimiter letterboxd.Limiter

	// Clock is the time source, injected so tests are deterministic.
	Clock func() time.Time

	// running holds a one-slot channel per list UID, full while a sync of
	// that list runs in this process.
	running sync.Map

	// identity names this process in the claim on the watch (claimWatch).
	identity string

	// served are the served models the llm lists ask, their holds shared
	// between syncs.
	served struct {
		once   sync.Once
		models *ask.Models
	}

	// plexTokens holds the Plex Home members' tokens, one store for the
	// syncs and the watch: a sync switches to nobody the watch has a token of.
	plexTokens plex.Tokens
}

// The import-list worker's RBAC: reads only (ADR-0019 §9.1). It reads the
// ImportList, the Secret and ConfigMap holding a provider's credentials or
// CSV content, and the owned Trakt token Secret; it writes nothing.
//
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=importlists,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets;configmaps,verbs=get

// NewWorker builds a Worker with the production clock, timeout and HTTP
// client.
func NewWorker(c client.Reader, bus events.Bus) *Worker {
	return &Worker{
		Client: c, Bus: bus, HTTPClient: http.DefaultClient, identity: rand.Text(),
		MetadataTimeout: defaultMetadataTimeout, Clock: time.Now,
		LetterboxdLimiter: rate.NewLimiter(rate.Every(letterboxdInterval), 1),
	}
}

func (w *Worker) now() time.Time {
	if w.Clock != nil {
		return w.Clock()
	}
	return time.Now()
}

// reader is what Secrets and ConfigMaps are read through: APIReader, or
// Client when there is none.
func (w *Worker) reader() client.Reader {
	if w.APIReader != nil {
		return w.APIReader
	}
	return w.Client
}

// Handle implements events.Handler.
func (w *Worker) Handle(ctx context.Context, m events.Message) error {
	env := m.Envelope()
	ctx = tracing.Extract(ctx, env)
	ctx, span := tracing.Start(ctx, "importlist.Worker.Handle")
	defer span.End()

	if env == nil {
		return events.Discard("import-list task has no envelope", errors.New("importlist: nil envelope"))
	}

	var task schema.ListTask
	if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
		return events.Discard("importlist: undecodable ListTask", err)
	}

	ns, name, ok := strings.Cut(env.Key, "/")
	if !ok || ns == "" {
		ns, name = task.ListRef.Namespace, task.ListRef.Name
	}
	if name == "" {
		return events.Discard("importlist: no list name in envelope key or task",
			fmt.Errorf("key=%q listRef=%+v", env.Key, task.ListRef))
	}

	log := logging.FromContext(ctx).With("namespace", ns, "importList", name)
	ctx = logging.NewContext(ctx, log)

	var il catalogv1alpha1.ImportList
	key := types.NamespacedName{Namespace: ns, Name: name}
	err := w.Client.Get(ctx, key, &il)
	if apierrors.IsNotFound(err) && w.APIReader != nil {
		// The cache has not always seen a list made a moment ago: the
		// manager publishes a new list's first task as soon as it sees the
		// list, and that task can arrive before the agent's own watch
		// does. A discard here would cost the list its first sync and
		// leave it waiting a whole interval, so the apiserver says whether
		// the list is gone.
		err = w.APIReader.Get(ctx, key, &il)
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			return events.Discard("importlist: list no longer exists", err)
		}
		return fmt.Errorf("importlist: get list %s/%s: %w", ns, name, err)
	}
	if task.ListRef.UID != "" && string(il.UID) != task.ListRef.UID {
		return events.Discard("importlist: list was replaced", fmt.Errorf(
			"importlist: list %s/%s has uid %s, task was published for %s",
			ns, name, il.UID, task.ListRef.UID))
	}
	if k8s.IsDeleting(&il) {
		log.Debug("importlist: list is being deleted; skipping")
		return nil
	}
	if il.Spec.Enabled != nil && !*il.Spec.Enabled {
		log.Debug("importlist: list is disabled; skipping")
		return nil
	}

	_, err = w.sync(ctx, m, &il)
	return err
}

// sync reads il's list and reports it as a snapshot, once no other sync of
// it runs in this process. m is the task it runs for, nil for the watch's
// own. A list that could not be read is reported too: the snapshot's Error,
// not sync's.
func (w *Worker) sync(ctx context.Context, m events.Message, il *catalogv1alpha1.ImportList) (schema.ListSnapshot, error) {
	log := logging.FromContext(ctx)
	var snap schema.ListSnapshot
	if err := w.runSync(ctx, m, il.UID, func() { snap = w.snapshot(ctx, il) }); err != nil {
		return snap, fmt.Errorf("importlist: wait for the list's running sync: %w", err)
	}
	if err := writeSnapshot(ctx, w.Bus.KV(events.BucketImportList), snap); err != nil {
		return snap, fmt.Errorf("importlist: write snapshot: %w", err)
	}

	listed := 0
	for _, k := range snap.Kinds {
		listed += len(k.Items)
	}
	if snap.Error != "" {
		log.Warn("importlist: sync reported with errors", "err", snap.Error,
			"kinds", len(snap.Kinds), "listed", listed, "needsToken", snap.NeedsToken)
	} else {
		log.Info("importlist: sync reported", "kinds", len(snap.Kinds), "listed", listed)
	}
	return snap, nil
}

// runSync runs step, a sync of the list uid, once no other sync of that
// list runs in this process, keeping the task alive while it waits and
// while it runs. Two copies of one list's sync side by side each read
// every film's page and both draw Letterboxd's 429 (talos, 2026-12-15: a
// redelivery and the manager's restart each started one); the second now
// waits and reads from what the first kept. It fails only when ctx ends
// first.
func (w *Worker) runSync(ctx context.Context, m events.Message, uid types.UID, step func()) error {
	v, _ := w.running.LoadOrStore(uid, make(chan struct{}, 1))
	slot := v.(chan struct{})
	var err error
	w.keepAlive(ctx, m, func() {
		select {
		case slot <- struct{}{}:
		default:
			logging.FromContext(ctx).InfoContext(ctx, "importlist: a sync of this list is running; this one waits for it")
			select {
			case slot <- struct{}{}:
			case <-ctx.Done():
				err = ctx.Err()
				return
			}
		}
		defer func() { <-slot }()
		step()
	})
	return err
}

// keepAlive runs step, sending InProgress every HeartbeatEvery (or
// heartbeatInterval) until it returns. A failed beat is logged: the sync's
// own outcome decides. With no task there is nothing to keep.
func (w *Worker) keepAlive(ctx context.Context, m events.Message, step func()) {
	if m == nil {
		step()
		return
	}
	every := w.HeartbeatEvery
	if every <= 0 {
		every = heartbeatInterval
	}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				if err := m.InProgress(ctx); err != nil {
					logging.FromContext(ctx).WarnContext(ctx, "importlist: a heartbeat during a sync failed", "err", err)
				}
			}
		}
	}()
	step()
	close(done)
	<-stopped
}
