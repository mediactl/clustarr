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

package plexlibrary

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	seriesctl "github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// The kinds the poster is told of, as the remediation loop names its keys.
const (
	KindMediaFile = "MediaFile"
	KindMovie     = "Movie"
	KindSeries    = "Series"
	KindEpisode   = "Episode"
	// kindSync is the poster's own: the whole library is compared with what
	// the receiver holds.
	kindSync = "sync"
)

// PlexIDIndex is the field index of Movies, Series and Episodes by the Plex
// ids they record: a Movie's and an Episode's own, a Series' and each of
// its seasons'. Whether an id names one thing or several is asked of it.
const PlexIDIndex = "plexlibrary.plexID"

// Indexes are the field indexes the poster reads beside the loop's own
// (the files of an item, the episodes of a series).
func Indexes() []k8s.FieldIndex {
	return []k8s.FieldIndex{
		{Object: &catalogv1.Movie{}, Name: PlexIDIndex, Extract: func(o client.Object) []string {
			m, ok := o.(*catalogv1.Movie)
			if !ok || m.Status.Metadata == nil {
				return nil
			}
			return valid(m.Status.Metadata.ExternalIDs[plexKey])
		}},
		{Object: &catalogv1.Series{}, Name: PlexIDIndex, Extract: func(o client.Object) []string {
			s, ok := o.(*catalogv1.Series)
			if !ok || s.Status.Metadata == nil {
				return nil
			}
			out := valid(s.Status.Metadata.ExternalIDs[plexKey])
			for _, ps := range s.Status.Metadata.PlexSeasons {
				if plexID.MatchString(ps.ID) && !slices.Contains(out, ps.ID) {
					out = append(out, ps.ID)
				}
			}
			return out
		}},
		{Object: &catalogv1.Episode{}, Name: PlexIDIndex, Extract: func(o client.Object) []string {
			e, ok := o.(*catalogv1.Episode)
			if !ok {
				return nil
			}
			return valid(e.Status.PlexID)
		}},
	}
}

func valid(id string) []string {
	if plexID.MatchString(id) {
		return []string{id}
	}
	return nil
}

// What the poster reads of the apiserver: the Movies and Series (the
// Episodes and MediaFiles are rows of the library store, ADR-0024, read
// through the manager's client with no rule here), and the Plex token the
// receiver checks, from its Secret at each post (internal/cli/manager's
// newPlexPoster).
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Receiver is what the poster needs of plexpush.Client.
type Receiver interface {
	PutFile(ctx context.Context, id string, f plexpush.File) (plexpush.FileResult, error)
	DeleteFile(ctx context.Context, id string) (removed int, syncWanted bool, err error)
	PutItems(ctx context.Context, items []plexpush.Item) (plexpush.ItemsResult, error)
	Sync(ctx context.Context, files []plexpush.SyncFile, force bool) (plexpush.SyncResult, error)
}

// Pauses: how long posting stops after the receiver did not take a post,
// doubling from the first to the most; and how soon after a sync another
// may run.
const (
	pauseFirst = 5 * time.Second
	pauseMost  = 5 * time.Minute
	syncApart  = 10 * time.Minute
)

type ref struct {
	Kind, Namespace, Name string
}

// fileMemo is what the poster remembers of a MediaFile: its uid, so a file
// that is gone can still be deleted there, and the version of the document
// the receiver last took (or refused for good).
type fileMemo struct {
	uid     types.UID
	version string
}

// itemMemo is what it remembers of a Movie, a Series or an Episode: the
// digest of what a file's chain reads of it, the digest of what Plex shows
// of it, and its two sortable ratings.
type itemMemo struct {
	chain, shown     string
	critic, audience plexpush.Rating
	ids              []string
}

// Poster posts the library to Plex as it changes (ADR-0027). It is told of
// each pass of the remediation loop that ended well over a MediaFile, a
// Movie, a Series or an Episode (Passed): the loop is where their metadata
// is written, so a pass is when what Plex should hold may have moved. A
// worker reads the object, builds what Plex is told of it, and posts only
// what differs from what it last posted:
//
//   - a MediaFile's document, when its version moved; a MediaFile that is
//     gone is deleted there;
//   - a Movie's or a Series' ratings when they moved, a refresh of any item
//     whose displayed metadata moved, and the files of an item whose chain
//     moved (its Plex id, a season's, its title, its labels), and of the
//     other items recording a Plex id it began or stopped recording.
//
// Its memory is the process's. An object seen for the first time since a
// start is posted if it is a file -- the receiver finds its row stamped
// with that version and writes nothing -- and only remembered if it is an
// item, so a start asks Plex for no refresh. The loop's pacer passes every
// key about once a day, which is also how a post lost with the process is
// made again. Rows of files clustarr no longer has are removed by a sync,
// which runs when the receiver asks for one and when a file is found gone
// that this process never posted.
//
// It writes no Kubernetes object and no library row.
type Poster struct {
	// Reader is the manager's client: the Movie and Series caches, and the
	// library store for MediaFiles and Episodes.
	Reader    client.Reader
	Receiver  Receiver
	Namespace string
	// Now is the clock that times the pauses; required.
	Now func() time.Time

	// Progress, when set, is told how many files List has built so far,
	// after each; the cutover preview logs from it. The poster sets none.
	Progress func(built int)

	queue workqueue.TypedRateLimitingInterface[ref]

	mu    sync.Mutex
	files map[ref]fileMemo
	items map[ref]itemMemo
	// inputs is, for each ref a worker finished without error, the
	// fingerprint of what that work read (see fingerprint): 8 bytes a ref
	// beside its key. A pass whose fingerprint is the same is not queued.
	inputs map[ref]uint64
	// pausedUntil holds every post off after the receiver did not take
	// one; pause is the wait the next failure takes.
	pausedUntil time.Time
	pause       time.Duration
	lastSync    time.Time
}

// NewPoster is a Poster ready to be told of passes.
func NewPoster(reader client.Reader, receiver Receiver, namespace string, now func() time.Time) *Poster {
	return &Poster{
		Reader: reader, Receiver: receiver, Namespace: namespace, Now: now,
		queue: workqueue.NewTypedRateLimitingQueueWithConfig(workqueue.DefaultTypedControllerRateLimiter[ref](),
			// Unnamed: a named queue keeps a map of the time each ref was
			// added and one of when each began, which grow with the deepest
			// backlog and are never given back (66,102 refs, 2026-12-08).
			// The depth is the poster's own gauge instead (setDepth).
			workqueue.TypedRateLimitingQueueConfig[ref]{}),
		files: map[ref]fileMemo{}, items: map[ref]itemMemo{}, inputs: map[ref]uint64{},
	}
}

// setDepth exports the queue's length: clustarr_plex_library_queue_depth.
func (p *Poster) setDepth() {
	metrics.PlexLibraryQueueDepth.WithLabelValues().Set(float64(p.queue.Len()))
}

// fingerprint hashes the versions of everything a ref's work reads by name:
// the object itself and, for a MediaFile, its Movie, or its Episodes and
// the Series of the first (an Episode a file names that is not there counts
// as such, so its arrival changes the hash); for an Episode, its Series. The
// lists a document's sharing reads are not in it: a change there reaches the
// poster through queueSharers, which queues files and not passes. ok is false
// for an object that is gone or a read that failed: such a ref is always
// queued.
func (p *Poster) fingerprint(ctx context.Context, r ref) (sum uint64, ok bool) {
	h := fnv.New64a()
	add := func(kind string, name string, obj client.Object, mustExist bool) bool {
		err := p.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespace, Name: name}, obj)
		rv := "-"
		switch {
		case err == nil:
			rv = obj.GetResourceVersion()
			if rv == "" {
				return false
			}
		case apierrors.IsNotFound(err) && !mustExist:
		default:
			return false
		}
		_, _ = fmt.Fprintf(h, "%s/%s=%s\n", kind, name, rv)
		return true
	}
	switch r.Kind {
	case KindMovie:
		if !add(r.Kind, r.Name, &catalogv1.Movie{}, true) {
			return 0, false
		}
	case KindSeries:
		if !add(r.Kind, r.Name, &catalogv1.Series{}, true) {
			return 0, false
		}
	case KindEpisode:
		var e catalogv1.Episode
		if !add(r.Kind, r.Name, &e, true) || !add(KindSeries, e.Spec.SeriesRef, &catalogv1.Series{}, false) {
			return 0, false
		}
	case KindMediaFile:
		var mf catalogv1.MediaFile
		if !add(r.Kind, r.Name, &mf, true) {
			return 0, false
		}
		switch mf.Spec.MediaRef.Kind {
		case commonv1.MediaKindMovie:
			if !add(KindMovie, mf.Spec.MediaRef.Name, &catalogv1.Movie{}, false) {
				return 0, false
			}
		case commonv1.MediaKindEpisode:
			names := []string{mf.Spec.MediaRef.Name}
			for _, k := range mf.Spec.MediaRef.Keys {
				if k != "" && !slices.Contains(names, k) {
					names = append(names, k)
				}
			}
			series := ""
			for i, name := range names {
				var e catalogv1.Episode
				if !add(KindEpisode, name, &e, false) {
					return 0, false
				}
				if i == 0 {
					series = e.Spec.SeriesRef
				}
			}
			if series != "" && !add(KindSeries, series, &catalogv1.Series{}, false) {
				return 0, false
			}
		}
	default:
		return 0, false
	}
	return h.Sum64(), true
}

// current reports whether a pass of r read the same things as the last work
// of r that ended without error did, so that work would find nothing new.
func (p *Poster) current(r ref) bool {
	p.mu.Lock()
	was, known := p.inputs[r]
	p.mu.Unlock()
	if !known {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now, ok := p.fingerprint(ctx, r)
	return ok && now == was
}

// Passed tells the poster that a pass over kind namespace/name ended well.
// It only queues: the loop is never held by Plex. A pass that found every
// object the ref's work reads at the version that work last read, and that
// work ended without error, is not queued: after a start the loop passes
// every key, and nearly none of those passes moved anything Plex shows.
// Every other way a post is owed (queueFiles, queueSharers, a sync, a retry)
// queues directly, and the work itself always runs in full.
func (p *Poster) Passed(kind, namespace, name string) {
	if namespace != p.Namespace {
		return
	}
	switch kind {
	case KindMediaFile, KindMovie, KindSeries, KindEpisode:
		r := ref{kind, namespace, name}
		if p.current(r) {
			return
		}
		p.queue.Add(r)
		p.setDepth()
	}
}

// NeedLeaderElection implements manager.LeaderElectionRunnable: the loop
// that tells it runs under the lease.
func (p *Poster) NeedLeaderElection() bool { return true }

// Start works the queue until ctx ends.
func (p *Poster) Start(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "catalog.plexlibrary")
	go func() {
		<-ctx.Done()
		p.queue.ShutDown()
	}()
	for {
		r, shutdown := p.queue.Get()
		if shutdown {
			return nil
		}
		p.setDepth()
		p.work(ctx, r)
		p.setDepth()
	}
}

func (p *Poster) work(ctx context.Context, r ref) {
	defer p.queue.Done(r)
	if wait := p.paused(); wait > 0 {
		p.queue.Forget(r)
		p.queue.AddAfter(r, wait)
		return
	}
	ctx, span := tracing.Start(ctx, "plexlibrary.Post")
	defer span.End()
	// Read before the work, so an object that moves while it runs differs at
	// the next pass.
	fp, fpOK := p.fingerprint(ctx, r)
	err := p.process(ctx, r)
	p.mu.Lock()
	if err == nil && fpOK {
		p.inputs[r] = fp
	} else {
		delete(p.inputs, r)
	}
	p.mu.Unlock()
	switch {
	case err == nil:
		p.queue.Forget(r)
	case ctx.Err() != nil:
	case notTaken(err):
		// The receiver is down, refuses the token or takes no pushed
		// library: nothing is posted until the pause is over, so a
		// receiver that is away costs one request a step.
		wait := p.hold()
		logging.FromContext(ctx).Warn("Plex did not take a post; posting again after a pause", "kind", r.Kind, "name", r.Name, "in", wait, "err", err)
		p.queue.Forget(r)
		p.queue.AddAfter(r, wait)
	default:
		logging.FromContext(ctx).Warn("posting to Plex failed; trying again", "kind", r.Kind, "name", r.Name, "err", err)
		p.queue.AddRateLimited(r)
	}
}

// notTaken reports an error that says the receiver, not the document, is
// why a post failed.
func notTaken(err error) bool {
	return errors.Is(err, plexpush.ErrUnavailable) || errors.Is(err, plexpush.ErrUnauthorized) || errors.Is(err, plexpush.ErrNotTaken)
}

func (p *Poster) paused() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pausedUntil.Sub(p.Now())
}

func (p *Poster) hold() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pause = min(max(2*p.pause, pauseFirst), pauseMost)
	p.pausedUntil = p.Now().Add(p.pause)
	return p.pause
}

// took records a post the receiver answered: the pause is over, and a sync
// is queued if it asked for one.
func (p *Poster) took(scope string, syncWanted bool) {
	metrics.PlexLibraryPostsTotal.WithLabelValues(scope, "ok").Inc()
	p.mu.Lock()
	p.pause, p.pausedUntil = 0, time.Time{}
	p.mu.Unlock()
	if syncWanted {
		p.queue.Add(ref{Kind: kindSync})
	}
}

func (p *Poster) failed(scope string, err error) error {
	outcome := "error"
	switch {
	case errors.Is(err, plexpush.ErrRejected):
		outcome = "rejected"
	case errors.Is(err, plexpush.ErrUnauthorized):
		outcome = "unauthorized"
	case errors.Is(err, plexpush.ErrNotTaken):
		outcome = "notTaken"
	}
	metrics.PlexLibraryPostsTotal.WithLabelValues(scope, outcome).Inc()
	return err
}

func (p *Poster) process(ctx context.Context, r ref) error {
	key := types.NamespacedName{Namespace: r.Namespace, Name: r.Name}
	switch r.Kind {
	case KindMediaFile:
		return p.postFile(ctx, r, key)
	case KindMovie:
		var m catalogv1.Movie
		if gone, err := p.get(ctx, r, key, &m); gone || err != nil {
			return err
		}
		return p.postMovie(ctx, r, &m)
	case KindSeries:
		var s catalogv1.Series
		if gone, err := p.get(ctx, r, key, &s); gone || err != nil {
			return err
		}
		return p.postSeries(ctx, r, &s)
	case KindEpisode:
		var e catalogv1.Episode
		if gone, err := p.get(ctx, r, key, &e); gone || err != nil {
			return err
		}
		return p.postEpisode(ctx, r, &e)
	case kindSync:
		return p.sync(ctx)
	}
	return nil
}

// get reads an item; one that is gone is forgotten.
func (p *Poster) get(ctx context.Context, r ref, key types.NamespacedName, obj client.Object) (gone bool, err error) {
	if err := p.Reader.Get(ctx, key, obj); err != nil {
		if apierrors.IsNotFound(err) {
			p.mu.Lock()
			delete(p.items, r)
			p.mu.Unlock()
			return true, nil
		}
		return false, err
	}
	return false, nil
}

// sharing answers whether a Plex id is recorded by more than one thing,
// for the building of one document: each id is asked once, and the first
// read that fails is kept, since a document built on a guess is not posted.
type sharing struct {
	p    *Poster
	ctx  context.Context
	seen map[string]bool
	err  error
}

func (p *Poster) sharing(ctx context.Context) *sharing {
	return &sharing{p: p, ctx: ctx, seen: map[string]bool{}}
}

func (s *sharing) shared(id string) bool {
	if v, ok := s.seen[id]; ok {
		return v
	}
	n, err := s.p.claims(s.ctx, id)
	if err != nil && s.err == nil {
		s.err = err
	}
	s.seen[id] = n > 1
	return n > 1
}

// claims counts the things recording a Plex id: Movies, Series (a Series
// whose own id and a season's, or two seasons', are the same claims it
// that many times) and Episodes.
func (p *Poster) claims(ctx context.Context, id string) (int, error) {
	in := []client.ListOption{client.InNamespace(p.Namespace), client.MatchingFields{PlexIDIndex: id}}
	var movies catalogv1.MovieList
	if err := p.Reader.List(ctx, &movies, in...); err != nil {
		return 0, fmt.Errorf("plexlibrary: movies recording %s: %w", id, err)
	}
	n := len(movies.Items)
	var series catalogv1.SeriesList
	if err := p.Reader.List(ctx, &series, in...); err != nil {
		return 0, fmt.Errorf("plexlibrary: series recording %s: %w", id, err)
	}
	for i := range series.Items {
		md := series.Items[i].Status.Metadata
		if md == nil {
			continue
		}
		if md.ExternalIDs[plexKey] == id {
			n++
		}
		numbers := map[int32]bool{}
		for _, ps := range md.PlexSeasons {
			if ps.ID == id && !numbers[ps.Number] {
				numbers[ps.Number] = true
				n++
			}
		}
	}
	if n > 1 {
		return n, nil
	}
	var episodes catalogv1.EpisodeList
	if err := p.Reader.List(ctx, &episodes, append(in, client.Limit(2))...); err != nil {
		return 0, fmt.Errorf("plexlibrary: episodes recording %s: %w", id, err)
	}
	return n + len(episodes.Items), nil
}

// Unbuilt is why a MediaFile has no document: Plex is told nothing of it.
// "" is a file that has one.
type Unbuilt string

// The reasons a file has no document. None names a title or a path.
const (
	// UnbuiltOtherKind is a file of another kind's item.
	UnbuiltOtherKind Unbuilt = "otherKind"
	// UnbuiltNoMovie is a movie file whose Movie is not there.
	UnbuiltNoMovie Unbuilt = "movieMissing"
	// UnbuiltNoEpisode is an episode file whose first Episode is not there.
	UnbuiltNoEpisode Unbuilt = "episodeMissing"
	// UnbuiltNoSeries is an episode file whose Series is not there.
	UnbuiltNoSeries Unbuilt = "seriesMissing"
	// UnbuiltError is a file whose document could not be built for a read
	// that failed: only a listing that keeps going reports it.
	UnbuiltError Unbuilt = "error"
	// UnbuiltGone is a file that is not there.
	UnbuiltGone Unbuilt = "fileMissing"
)

// document builds a MediaFile's document; ok is false for a file Plex is
// told nothing of: one of another kind's item, or whose item is not there.
func (p *Poster) document(ctx context.Context, mf *catalogv1.MediaFile) (doc plexpush.File, ok bool, err error) {
	doc, why, err := p.buildFile(ctx, mf)
	return doc, why == "", err
}

// buildFile builds a MediaFile's document, and says why there is none for a
// file Plex is told nothing of.
func (p *Poster) buildFile(ctx context.Context, mf *catalogv1.MediaFile) (doc plexpush.File, why Unbuilt, err error) {
	sh := p.sharing(ctx)
	ns := mf.Namespace
	switch mf.Spec.MediaRef.Kind {
	case commonv1.MediaKindMovie:
		var m catalogv1.Movie
		if err := p.Reader.Get(ctx, types.NamespacedName{Namespace: ns, Name: mf.Spec.MediaRef.Name}, &m); err != nil {
			if apierrors.IsNotFound(err) {
				return doc, UnbuiltNoMovie, nil
			}
			return doc, "", err
		}
		doc = MovieFile(mf, &m, sh.shared)
	case commonv1.MediaKindEpisode:
		names := []string{mf.Spec.MediaRef.Name}
		for _, k := range mf.Spec.MediaRef.Keys {
			if k != "" && !slices.Contains(names, k) {
				names = append(names, k)
			}
		}
		var covered []Covered
		for i, name := range names {
			e := &catalogv1.Episode{}
			if err := p.Reader.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, e); err != nil {
				if !apierrors.IsNotFound(err) {
					return doc, "", err
				}
				if i == 0 {
					return doc, UnbuiltNoEpisode, nil
				}
				// An Episode a file lists and clustarr has not made yet: the
				// file is on the ones there are, and is posted again, at
				// another version, when the other arrives.
				continue
			}
			c := Covered{Episode: e}
			if i > 0 {
				c.Key = name
			}
			covered = append(covered, c)
		}
		var s catalogv1.Series
		if err := p.Reader.Get(ctx, types.NamespacedName{Namespace: ns, Name: covered[0].Episode.Spec.SeriesRef}, &s); err != nil {
			if apierrors.IsNotFound(err) {
				return doc, UnbuiltNoSeries, nil
			}
			return doc, "", err
		}
		doc = EpisodeFile(mf, &s, covered, sh.shared)
	default:
		return doc, UnbuiltOtherKind, nil
	}
	return doc, "", sh.err
}

func (p *Poster) postFile(ctx context.Context, r ref, key types.NamespacedName) error {
	var mf catalogv1.MediaFile
	if err := p.Reader.Get(ctx, key, &mf); err != nil {
		if !apierrors.IsNotFound(err) {
			return err
		}
		p.mu.Lock()
		memo, known := p.files[r]
		p.mu.Unlock()
		if !known {
			// Gone before this process ever posted it: its id is not
			// known, so its rows go at the next sync.
			p.queue.Add(ref{Kind: kindSync})
			return nil
		}
		_, wanted, err := p.Receiver.DeleteFile(ctx, string(memo.uid))
		if err != nil && !errors.Is(err, plexpush.ErrRejected) {
			return p.failed("delete", err)
		}
		p.took("delete", wanted)
		p.mu.Lock()
		delete(p.files, r)
		p.mu.Unlock()
		return nil
	}
	doc, ok, err := p.document(ctx, &mf)
	if err != nil || !ok {
		return err
	}
	p.mu.Lock()
	memo := p.files[r]
	p.mu.Unlock()
	if memo.uid == mf.UID && memo.version == doc.Version {
		return nil
	}
	res, err := p.Receiver.PutFile(ctx, string(mf.UID), doc)
	switch {
	case errors.Is(err, plexpush.ErrRejected):
		// The receiver will never apply this document as it is (no library
		// of Plex's covers the path, most often): it is not sent again
		// until it changes.
		_ = p.failed("file", err)
		logging.FromContext(ctx).Info("Plex takes no row for a file", "file", r.Name, "path", mf.Spec.Path, "err", err)
	case err != nil:
		return p.failed("file", err)
	default:
		p.took("file", res.SyncWanted)
	}
	p.mu.Lock()
	p.files[r] = fileMemo{uid: mf.UID, version: doc.Version}
	p.mu.Unlock()
	return nil
}

// digest is a short hash of v's JSON.
func digest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// rewritten is what every metadata refresh rewrites under a displayed
// field without changing what Plex shows: when it was fetched, the
// document's schema, the ratings' drifting votes and scores, and when and
// from what the overlay was last rendered. Counting them made each routine
// refresh of a Series a whole-show refresh in Plex -- every season and
// episode read again from the provider, 76 shows in an hour (2026-10-21).
// A rating that changes the poster still moves the overlay's digest.
var rewritten = map[string][]string{
	"metadata": {"refreshedAt", "schemaVersion", "ratings"},
	"overlay":  {"updatedAt", "renderedFrom"},
}

// shown digests what Plex shows of a Movie or a Series: its metadata and
// its overlay, less what every refresh rewrites.
func shown(metadata, overlay any) string {
	keep := map[string]any{}
	for name, v := range map[string]any{"metadata": metadata, "overlay": overlay} {
		b, err := json.Marshal(v)
		if err != nil || string(b) == "null" {
			continue
		}
		var m map[string]any
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		for _, k := range rewritten[name] {
			delete(m, k)
		}
		keep[name] = m
	}
	return digest(keep)
}

// sortable picks the two ratings Plex sorts by from an item's ratings by
// source, in tenths of a point out of ten: the critics' is Rotten
// Tomatoes' Tomatometer; the audience's is IMDb's, else TMDB's, else
// Rotten Tomatoes' audience score. One audience source wherever it exists,
// so that a sort compares like with like. A score out of ten is stored in
// hundredths and one out of a hundred in hundredths too
// (Rating.ValueCentis); both round half up. (cluster-plex's
// clustarrobj.ratingsOf until ADR-0027.)
func sortable(ratings []catalogv1.Rating) (critic, audience plexpush.Rating) {
	by := make(map[catalogv1.RatingSource]int, len(ratings))
	for _, r := range ratings {
		by[r.Source] = int(r.ValueCentis)
	}
	outOfTen := func(s catalogv1.RatingSource) int { return (by[s] + 5) / 10 }
	outOfHundred := func(s catalogv1.RatingSource) int { return (by[s] + 50) / 100 }
	for _, v := range []int{outOfTen(catalogv1.RatingSourceIMDb), outOfTen(catalogv1.RatingSourceTMDB), outOfHundred(catalogv1.RatingSourceRTAudience)} {
		if v > 0 {
			audience = plexpush.Rating(v)
			break
		}
	}
	return plexpush.Rating(outOfHundred(catalogv1.RatingSourceRTCritic)), audience
}

// postItem posts what moved of an item since it was last seen, and
// answers whether its chain did: its ratings (and at its first sight,
// which a start is for every item), and a refresh when what Plex shows of
// it moved. An item seen for the first time is never refreshed for it.
func (p *Poster) postItem(ctx context.Context, r ref, now itemMemo, item plexpush.Item, rated bool) (chainMoved bool, was itemMemo, err error) {
	p.mu.Lock()
	was, seen := p.items[r]
	p.mu.Unlock()
	send := false
	if rated && (!seen || was.critic != now.critic || was.audience != now.audience) {
		item = rate(item, now)
		send = true
	}
	if seen && was.shown != now.shown {
		item.Refresh = true
		send = true
	}
	if send {
		res, err := p.Receiver.PutItems(ctx, []plexpush.Item{item})
		switch {
		case errors.Is(err, plexpush.ErrRejected):
			_ = p.failed("item", err)
			logging.FromContext(ctx).Warn("Plex refused an item's document", "kind", r.Kind, "name", r.Name, "err", err)
		case err != nil:
			return false, was, p.failed("item", err)
		default:
			p.took("item", res.SyncWanted)
		}
	}
	p.mu.Lock()
	p.items[r] = now
	p.mu.Unlock()
	return seen && was.chain != now.chain, was, nil
}

// rate gives item the two sortable ratings now holds: what an item's first
// post, and each change of a rating, carries.
func rate(item plexpush.Item, now itemMemo) plexpush.Item {
	item.Rating, item.AudienceRating = &now.critic, &now.audience
	return item
}

func guidList(guid, prior string) []string {
	if prior == "" {
		return []string{guid}
	}
	return []string{guid, prior}
}

// movieItem is what the poster remembers of a Movie and the item it posts
// for it.
func (p *Poster) movieItem(ctx context.Context, m *catalogv1.Movie) (itemMemo, plexpush.Item, error) {
	var id string
	var md *catalogv1.MovieMetadata
	if md = m.Status.Metadata; md != nil {
		id = md.ExternalIDs[plexKey]
	} else {
		md = &catalogv1.MovieMetadata{}
	}
	sh := p.sharing(ctx)
	guid, prior := guids(plexpush.MoviesIdentifier, plexpush.TypeMovie, string(m.UID), id, sh.shared)
	if sh.err != nil {
		return itemMemo{}, plexpush.Item{}, sh.err
	}
	now := itemMemo{
		chain: digest([]any{guid, prior, md.Title, md.Year, md.OriginalLanguage, labels(md.Keywords, m.Spec.Tags)}),
		shown: shown(m.Status.Metadata, m.Status.Overlay), ids: valid(id),
	}
	now.critic, now.audience = sortable(md.Ratings)
	return now, plexpush.Item{Type: plexpush.TypeMovie, GUIDs: guidList(guid, prior)}, nil
}

func (p *Poster) postMovie(ctx context.Context, r ref, m *catalogv1.Movie) error {
	now, item, err := p.movieItem(ctx, m)
	if err != nil {
		return err
	}
	moved, was, err := p.postItem(ctx, r, now, item, true)
	if err != nil || !moved {
		return err
	}
	if err := p.queueFiles(ctx, commonv1.MediaKindMovie, m.Namespace, m.Name); err != nil {
		return err
	}
	return p.queueSharers(ctx, r, was.ids, now.ids)
}

// seriesItem is movieItem for a Series.
func (p *Poster) seriesItem(ctx context.Context, s *catalogv1.Series) (itemMemo, plexpush.Item, error) {
	var id string
	var md *catalogv1.SeriesMetadata
	if md = s.Status.Metadata; md != nil {
		id = md.ExternalIDs[plexKey]
	} else {
		md = &catalogv1.SeriesMetadata{}
	}
	sh := p.sharing(ctx)
	guid, prior := guids(plexpush.TVIdentifier, plexpush.TypeShow, string(s.UID), id, sh.shared)
	ids := valid(id)
	seasons := make([]string, 0, len(md.PlexSeasons))
	for _, ps := range md.PlexSeasons {
		seasons = append(seasons, fmt.Sprintf("%d=%s/%t", ps.Number, ps.ID, sh.shared(ps.ID)))
		if plexID.MatchString(ps.ID) && !slices.Contains(ids, ps.ID) {
			ids = append(ids, ps.ID)
		}
	}
	if sh.err != nil {
		return itemMemo{}, plexpush.Item{}, sh.err
	}
	now := itemMemo{
		chain: digest([]any{guid, prior, md.Title, md.Year, md.OriginalLanguage, labels(md.Keywords, s.Spec.Tags), seasons}),
		shown: shown(s.Status.Metadata, s.Status.Overlay), ids: ids,
	}
	now.critic, now.audience = sortable(md.Ratings)
	return now, plexpush.Item{Type: plexpush.TypeShow, GUIDs: guidList(guid, prior)}, nil
}

func (p *Poster) postSeries(ctx context.Context, r ref, s *catalogv1.Series) error {
	now, item, err := p.seriesItem(ctx, s)
	if err != nil {
		return err
	}
	moved, was, err := p.postItem(ctx, r, now, item, true)
	if err != nil || !moved {
		return err
	}
	if err := p.queueSeriesFiles(ctx, s.Namespace, s.Name); err != nil {
		return err
	}
	return p.queueSharers(ctx, r, was.ids, now.ids)
}

// FirstItem is the item the poster posts of a Movie or a Series the first
// time it sees it, which a start is for every one: its guids and its two
// sortable ratings, and no refresh.
type FirstItem struct {
	// ID is the Movie's or the Series' uid.
	ID   string
	Item plexpush.Item
}

// FirstItems builds the item of every Movie and Series as a start posts
// them (postItem's first sight), with the same builders the poster's own
// posts use. An item whose build fails is an error.
func (p *Poster) FirstItems(ctx context.Context) ([]FirstItem, error) {
	var out []FirstItem
	var movies catalogv1.MovieList
	if err := p.Reader.List(ctx, &movies, client.InNamespace(p.Namespace)); err != nil {
		return nil, fmt.Errorf("plexlibrary: list the movies: %w", err)
	}
	for i := range movies.Items {
		now, item, err := p.movieItem(ctx, &movies.Items[i])
		if err != nil {
			return nil, err
		}
		out = append(out, FirstItem{ID: string(movies.Items[i].UID), Item: rate(item, now)})
	}
	var series catalogv1.SeriesList
	if err := p.Reader.List(ctx, &series, client.InNamespace(p.Namespace)); err != nil {
		return nil, fmt.Errorf("plexlibrary: list the series: %w", err)
	}
	for i := range series.Items {
		now, item, err := p.seriesItem(ctx, &series.Items[i])
		if err != nil {
			return nil, err
		}
		out = append(out, FirstItem{ID: string(series.Items[i].UID), Item: rate(item, now)})
	}
	return out, nil
}

func (p *Poster) postEpisode(ctx context.Context, r ref, e *catalogv1.Episode) error {
	var s catalogv1.Series
	if err := p.Reader.Get(ctx, types.NamespacedName{Namespace: e.Namespace, Name: e.Spec.SeriesRef}, &s); err != nil {
		return client.IgnoreNotFound(err)
	}
	// The episode's own node, as a file's document would carry it.
	sh := p.sharing(ctx)
	doc := EpisodeFile(&catalogv1.MediaFile{}, &s, []Covered{{Episode: e}}, sh.shared)
	if sh.err != nil {
		return sh.err
	}
	node := doc.Items[0].Chain[2]
	now := itemMemo{
		chain: digest(node),
		shown: digest([]any{e.Status.Title, e.Status.Overview, e.Status.AirDate}),
	}
	moved, _, err := p.postItem(ctx, r, now, plexpush.Item{Type: plexpush.TypeEpisode, GUIDs: guidList(node.GUID, node.PriorGUID)}, false)
	if err != nil || !moved {
		return err
	}
	return p.queueFiles(ctx, commonv1.MediaKindEpisode, e.Namespace, e.Name)
}

// queueFiles queues the files of an item, whose documents carry its chain.
func (p *Poster) queueFiles(ctx context.Context, kind commonv1.MediaKind, namespace, name string) error {
	files, err := mfindex.FilesOf(ctx, p.Reader, namespace, kind, name)
	if err != nil {
		return err
	}
	for i := range files {
		p.queue.Add(ref{KindMediaFile, namespace, files[i].Name})
	}
	return nil
}

// queueSeriesFiles queues the files of every Episode of a Series.
func (p *Poster) queueSeriesFiles(ctx context.Context, namespace, name string) error {
	var episodes catalogv1.EpisodeList
	if err := p.Reader.List(ctx, &episodes, client.InNamespace(namespace), client.MatchingFields{seriesctl.EpisodeBySeriesRefIndex: name}); err != nil {
		return fmt.Errorf("plexlibrary: episodes of %s: %w", name, err)
	}
	for i := range episodes.Items {
		if err := p.queueFiles(ctx, commonv1.MediaKindEpisode, namespace, episodes.Items[i].Name); err != nil {
			return err
		}
	}
	return nil
}

// queueSharers queues the files of every other Movie and Series recording
// a Plex id the item began or stopped recording: whether that id names one
// thing or several changed for them, and with it their guids, while
// nothing of their own did.
func (p *Poster) queueSharers(ctx context.Context, self ref, was, now []string) error {
	for _, id := range append(append([]string(nil), was...), now...) {
		if slices.Contains(was, id) && slices.Contains(now, id) {
			continue
		}
		in := []client.ListOption{client.InNamespace(p.Namespace), client.MatchingFields{PlexIDIndex: id}}
		var movies catalogv1.MovieList
		if err := p.Reader.List(ctx, &movies, in...); err != nil {
			return err
		}
		for i := range movies.Items {
			if (ref{KindMovie, movies.Items[i].Namespace, movies.Items[i].Name}) == self {
				continue
			}
			if err := p.queueFiles(ctx, commonv1.MediaKindMovie, movies.Items[i].Namespace, movies.Items[i].Name); err != nil {
				return err
			}
		}
		var series catalogv1.SeriesList
		if err := p.Reader.List(ctx, &series, in...); err != nil {
			return err
		}
		for i := range series.Items {
			if (ref{KindSeries, series.Items[i].Namespace, series.Items[i].Name}) == self {
				continue
			}
			if err := p.queueSeriesFiles(ctx, series.Items[i].Namespace, series.Items[i].Name); err != nil {
				return err
			}
		}
	}
	return nil
}

// sync compares the whole library with what the receiver holds: every
// file of every Movie and of every Series' Episodes, by id and version.
// The receiver removes the rows no file names and answers the files to
// post, which are queued. It reads the library an item at a time through
// the indexes, and keeps an id, a version and the keys for each file.
func (p *Poster) sync(ctx context.Context) error {
	p.mu.Lock()
	var wait time.Duration
	if !p.lastSync.IsZero() {
		wait = p.lastSync.Add(syncApart).Sub(p.Now())
	}
	p.mu.Unlock()
	if wait > 0 {
		p.queue.AddAfter(ref{Kind: kindSync}, wait)
		return nil
	}
	log := logging.FromContext(ctx)
	listed, err := p.List(ctx, false)
	if err != nil {
		return err
	}
	list := listed.Files
	byID := map[string]ref{}
	for id, f := range listed.Refs {
		byID[id] = ref{KindMediaFile, f.Namespace, f.Name}
	}
	res, err := p.Receiver.Sync(ctx, list, false)
	if err != nil {
		return p.failed("sync", err)
	}
	p.took("sync", false)
	p.mu.Lock()
	p.lastSync = p.Now()
	p.mu.Unlock()
	for _, id := range res.Needed {
		if r, ok := byID[id]; ok {
			// Whatever this process believes it posted, the receiver does
			// not hold it.
			p.mu.Lock()
			delete(p.files, r)
			p.mu.Unlock()
			p.queue.Add(r)
		}
	}
	log.Info("the library was compared with Plex's", "files", len(list), "toPost", len(res.Needed), "current", res.Current, "rowsRemoved", res.Deleted)
	return nil
}

// FileRef names a MediaFile.
type FileRef struct{ Namespace, Name string }

// Listing is the library as a sync lists it.
type Listing struct {
	// Files are the sync's files, by MediaFile uid.
	Files []plexpush.SyncFile
	// Refs name each file by its id.
	Refs map[string]FileRef
	// Unbuilt is why each file listed without a version has none.
	Unbuilt map[string]Unbuilt
}

// List lists every file of every Movie and of every Series' Episodes, by id
// and version, as a sync sends them: the one listing the poster's sync and
// the cutover preview both make. A file whose document cannot be built is
// an error, unless keepGoing, which lists it without a version and says why
// in Unbuilt. It reads the library an item at a time through the indexes,
// and keeps an id, a version and the keys for each file, never the document.
func (p *Poster) List(ctx context.Context, keepGoing bool) (*Listing, error) {
	out := &Listing{Refs: map[string]FileRef{}, Unbuilt: map[string]Unbuilt{}}
	seen := map[types.UID]bool{}
	add := func(mf *catalogv1.MediaFile) error {
		if seen[mf.UID] {
			return nil
		}
		seen[mf.UID] = true
		doc, why, err := p.buildFile(ctx, mf)
		if err != nil {
			if !keepGoing || ctx.Err() != nil {
				return err
			}
			why = UnbuiltError
		}
		f := plexpush.SyncFile{ID: string(mf.UID)}
		if why == "" {
			f.Version, f.Keys = doc.Version, doc.Keys()
		} else {
			out.Unbuilt[f.ID] = why
		}
		out.Files = append(out.Files, f)
		out.Refs[f.ID] = FileRef{mf.Namespace, mf.Name}
		if p.Progress != nil {
			p.Progress(len(out.Files))
		}
		return nil
	}
	var movies catalogv1.MovieList
	if err := p.Reader.List(ctx, &movies, client.InNamespace(p.Namespace)); err != nil {
		return nil, fmt.Errorf("plexlibrary: list the movies: %w", err)
	}
	for i := range movies.Items {
		files, err := mfindex.FilesOf(ctx, p.Reader, p.Namespace, commonv1.MediaKindMovie, movies.Items[i].Name)
		if err != nil {
			return nil, err
		}
		for j := range files {
			if err := add(&files[j]); err != nil {
				return nil, err
			}
		}
	}
	var series catalogv1.SeriesList
	if err := p.Reader.List(ctx, &series, client.InNamespace(p.Namespace)); err != nil {
		return nil, fmt.Errorf("plexlibrary: list the series: %w", err)
	}
	for i := range series.Items {
		var episodes catalogv1.EpisodeList
		if err := p.Reader.List(ctx, &episodes, client.InNamespace(p.Namespace),
			client.MatchingFields{seriesctl.EpisodeBySeriesRefIndex: series.Items[i].Name}); err != nil {
			return nil, fmt.Errorf("plexlibrary: episodes of %s: %w", series.Items[i].Name, err)
		}
		for e := range episodes.Items {
			files, err := mfindex.FilesOf(ctx, p.Reader, p.Namespace, commonv1.MediaKindEpisode, episodes.Items[e].Name)
			if err != nil {
				return nil, err
			}
			for j := range files {
				if err := add(&files[j]); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// File builds the document of the MediaFile ref names, as the poster posts
// it. why is "" for a document, and UnbuiltGone for a file that is not
// there.
func (p *Poster) File(ctx context.Context, ref FileRef) (doc plexpush.File, why Unbuilt, err error) {
	var mf catalogv1.MediaFile
	if err := p.Reader.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}, &mf); err != nil {
		if apierrors.IsNotFound(err) {
			return doc, UnbuiltGone, nil
		}
		return doc, "", err
	}
	return p.buildFile(ctx, &mf)
}
