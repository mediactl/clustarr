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

package rescan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/app/import/scanprogress"
	"github.com/mediactl/clustarr/app/import/worker/fileimport"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/fsops"
	"github.com/mediactl/clustarr/pkg/mediainfo"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

const (
	// HeartbeatInterval is how often the walk sends an in-progress ack,
	// checked before each file. ConsumerImportScan sets a BackOff, and a
	// BackOff replaces AckWait as the acknowledgement deadline
	// (events.Subscription.Backoff): a first delivery must be acked, or
	// extended, within BackOff[0], 30s -- not the 60s AckWait that
	// topology.go pins to the worker Deployment's
	// terminationGracePeriodSeconds. Between two beats the walk may wait
	// out this interval, resolve an imdb id (defaultMetadataTimeout) and
	// probe a file (videoProbeTimeout), so the three together must fit
	// inside that deadline with room for the walk's own work;
	// TestTheWalkFitsTheScanConsumersAckDeadline holds them to it. (The
	// walk also beats immediately before each probe, so the sum is a
	// bound that holds even without that beat.) It is also at most a
	// third of that deadline, so two heartbeats can be lost before a lapse
	// (NATS research 2026-10-07, S9; held by
	// test/guards.TestHeartbeatsFitTheirDeadline).
	HeartbeatInterval = 3 * time.Second

	// checkpointInterval is how often the running tally is written to the
	// clustarr-progress bucket. The LibraryScan controller polls at 3s, so
	// checkpointing faster only costs KV writes without making the CRD any
	// fresher.
	checkpointInterval = 3 * time.Second

	// defaultMetadataTimeout bounds one imdb-to-tmdb resolve RPC. A walk
	// makes at most one per id-carrying file, and a gateway that is down
	// must leave those files unmatched quickly rather than stall the scan.
	defaultMetadataTimeout = 10 * time.Second

	// defaultIdentifyTimeout bounds one call identifying an unmapped folder
	// (identify.go: a search, a tag's lookup). Such a call waits its turn
	// at the metadata agent's MusicBrainz limiter, one request a second,
	// beside the metadata the walk's own proposals start (each new Artist's
	// document, its album browse, every Album's lookup and track listing),
	// and the gateway's handler is given the caller's remaining time as its
	// deadline: rate.Limiter.Wait refuses at once a wait past it, so at
	// defaultMetadataTimeout every folder after the first few failed while
	// ten requests were queued. The walk heartbeats while the call is in
	// flight (gateway.call), so the budget is not held to the delivery's
	// ack deadline.
	defaultIdentifyTimeout = 2 * time.Minute

	// maxUnmatched caps the unmatched list the worker accumulates in
	// memory. It is catalogv1alpha1.LibraryScanStatus.Unmatched's own
	// MaxItems: the controller sorts newest-first and truncates to the same
	// number, so carrying more would only inflate the KV value. The worker
	// keeps the newest by dropping the oldest as it goes.
	maxUnmatched = 200
)

// Worker handles clustarr.work.import.scan.* messages: one message is one
// LibraryScan's walk. See this package's doc comment for how Task C12
// registers it.
type Worker struct {
	// Client is the cache-backed client the walk reads Movies and
	// MediaFiles through and applies them with.
	Client client.Client

	// APIReader reads past the cache: it says whether a LibraryScan the
	// cache does not hold is gone, or was made a moment ago. Nil leaves the
	// cache's answer to stand.
	APIReader client.Reader

	// Bus carries the progress checkpoints, the observations the manager's
	// scan applier decides on, and the metadata-resolve RPC.
	Bus events.Bus

	// Clock is the time source, injected so tests are deterministic.
	Clock func() time.Time

	// MetadataTimeout bounds one resolve RPC. Zero means
	// defaultMetadataTimeout.
	MetadataTimeout time.Duration

	// IdentifyTimeout bounds one Lookup or Search identifying an unmapped
	// folder. Zero means defaultIdentifyTimeout.
	IdentifyTimeout time.Duration

	// ProbeAudio reads a music file's codec and bitrate, so a lossy track
	// freezes the tier its bitrate puts it on
	// (fileimport.FrozenFileQuality, which bounds it by
	// fileimport.AudioProbeTimeout). NewWorker sets the import domain's
	// prober's ProbeAudio; nil freezes by extension alone.
	ProbeAudio fileimport.AudioProber

	// Catalogue is the TRaSH custom-format corpus a scanned movie file is
	// scored against, as the file-import worker scores an imported one.
	// NewWorker sets catalogue.LoadedCatalogue(); nil means the same.
	Catalogue *catalogue.Catalogue

	// ProbeVideo reads a video file's technical description, at most once
	// per walked file however many decisions read it (fileProbe): its
	// CLUSTARR_PROFILE tag is the last test of whether a file named like a
	// kept source's transcode output is one (keptOutput), and its stream
	// corrects a new movie file's name-derived quality (attributeMediaFile).
	// NewWorker sets a closure over the import domain's prober, bounded by
	// videoProbeTimeout; nil probes nothing, so only
	// the kept source's own record can confirm a kept output, and a scanned
	// file freezes the quality its name says.
	ProbeVideo VideoProber

	// Lookup and Search ask the metadata gateway what an unmapped folder
	// under a music, book or audiobook root is (identify.go; the 2026-11-10
	// non-video libraries design's D16): Lookup validates the MusicBrainz
	// artist id a folder's tags agree on, Search finds an artist, author or
	// audiobook by the folder's name. nil asks over Bus
	// (events.RPCMetadataLookup, events.RPCMetadataSearch). Each call is
	// bounded by IdentifyTimeout, long enough to wait its turn at the
	// metadata agent's MusicBrainz limiter, and the walk heartbeats before
	// it and while it is in flight, so a walk of 390 unmapped folders, one
	// search each under that limiter, never outlives its delivery.
	Lookup LookupFunc
	Search SearchFunc

	// Releases answers every release of an album's release group, tracks
	// and all, for a file the album's selected release does not settle
	// (fileimport.AttributeTrackIn): the walk asks once per group and
	// attributes the file in the release whose number and title it fits.
	// nil asks the metadata gateway's lookup verb over Bus, which answers
	// from its metadata cache. Bounded by IdentifyTimeout, heartbeating, as
	// Lookup is.
	Releases ReleasesLookup

	// ArtistAlbums answers every release group credited to an artist, of
	// every type, for a file whose ALBUM tag names an album the artist's
	// metadata profile does not list (tagAlbum): asked once a walk per
	// artist. nil asks the metadata gateway's lookup verb over Bus, which
	// answers from its album-list cache. Bounded by IdentifyTimeout,
	// heartbeating, as Lookup is.
	ArtistAlbums ArtistAlbumsLookup

	// SampleMaxBytes is the video size floor (fsops.IsSuspectedSample): a
	// video file smaller than this whose name does not mark it a sample is
	// a SUSPECTED sample. The walk records it in LibraryScan.status.unmatched
	// with the reason [CodeSuspectedSample] instead of attributing it --
	// never skips it, since a size cannot tell a promo clip from a short
	// film -- unless a MediaFile already records the path, or the scan is a
	// manual assignment; see walk. Zero disables the size rule. NewWorker
	// sets fsops.DefaultSampleMaxBytes; a Worker built as a literal without
	// it has the rule off.
	SampleMaxBytes int64
}

// The rescan worker's RBAC: reads only (ADR-0019 §7.6). It reads the
// catalog items a file may belong to, the MediaFiles that record paths (and,
// in their transcode blocks, the outputs and parts it must not adopt), the
// RootFolder
// and LibraryScan it walks for, and the QualityProfiles it scores a file
// against. Every write -- an item created, a MediaFile recorded or deleted,
// a post-transcode change handed to catalog -- is the manager's scan
// applier's (app/import/manager/scanapply), from this walk's observations.
//
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=rootfolders,verbs=get;list;watch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=libraryscans,verbs=get;list;watch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=qualityprofiles,verbs=get;list;watch

// NewWorker builds a Worker with the production clock, timeout and sample
// threshold, probing through prober, the import domain's one prober (spec
// 2026-10-06 §6.6): ProbeAudio is its ProbeAudio and ProbeVideo its Probe
// under videoProbeTimeout. A nil prober probes nothing.
func NewWorker(c client.Client, bus events.Bus, prober mediainfo.Prober) *Worker {
	w := &Worker{
		Client: c, Bus: bus, Clock: time.Now, MetadataTimeout: defaultMetadataTimeout,
		Catalogue: catalogue.LoadedCatalogue(), SampleMaxBytes: fsops.DefaultSampleMaxBytes,
	}
	if prober != nil {
		w.ProbeAudio = prober.ProbeAudio // bounded by fileimport.FrozenFileQuality
		w.ProbeVideo = func(ctx context.Context, path string) (*commonv1.MediaInfo, error) {
			pctx, cancel := context.WithTimeout(ctx, videoProbeTimeout)
			defer cancel()
			mi, _, err := prober.Probe(pctx, path)
			return mi, err
		}
	}
	return w
}

func (w *Worker) now() time.Time {
	if w.Clock != nil {
		return w.Clock()
	}
	return time.Now()
}

func (w *Worker) metadataTimeout() time.Duration {
	if w.MetadataTimeout > 0 {
		return w.MetadataTimeout
	}
	return defaultMetadataTimeout
}

func (w *Worker) identifyTimeout() time.Duration {
	if w.IdentifyTimeout > 0 {
		return w.IdentifyTimeout
	}
	return defaultIdentifyTimeout
}

// scanState is everything one walk carries. It exists so the per-file
// handler in mediafile.go takes one parameter instead of eight.
type scanState struct {
	task     schema.ScanTask
	scan     *catalogv1alpha1.LibraryScan
	root     *catalogv1alpha1.RootFolder
	movies   []MovieCandidate
	progress scanprogress.Progress

	// nonVideo holds the candidates of a music, book, audiobook or comic
	// root folder; nil for a movie root.
	nonVideo *nonVideoIndex

	// releases is each release group's every release the walk asked the
	// gateway for (albumReleases), nil for one it could not have, and
	// releaseErrs why it could not.
	releases    map[string][]metadata.AlbumRelease
	releaseErrs map[string]error

	// artistAlbums is each artist's (by MusicBrainz id) every release group
	// the walk asked the gateway for (tagAlbum), nil for one it could not
	// have; proposedAlbums the release groups the walk has proposed as
	// albums, each once.
	artistAlbums   map[string][]metadata.Album
	proposedAlbums map[string]bool

	// series holds the series of a series root folder, with their
	// episodes.
	series []SeriesCandidate

	// manual is the scan's import-target annotation, resolved; nil unless
	// the scan is a manual assignment.
	manual *manualAssign

	// manualHasMedia is true when a manual assignment's walk holds at least
	// one plain media file, which makes any suspected sample beside it a
	// promo clip to leave behind (walkHoldsMedia).
	manualHasMedia bool

	// resumeAfter is a resumed tally's Resume path: the walk passes over
	// every file up to and including it, whose outcome is already counted.
	resumeAfter string

	// transcodeOutputs maps each status.transcode.result.outputPath of a
	// MediaFile in the scan's namespace (cleaned) to that file's name -- a
	// Swapping block's, whose swap the loop has not incorporated yet, or a
	// Succeeded kept copy's (replaceSource=false): files the walk must not
	// adopt unless a MediaFile already records them. Listed once per scan
	// (transcodeBlocks).
	transcodeOutputs map[string]string

	// liveTranscodes holds the first eight characters of the UID of every
	// MediaFile in the scan's namespace whose transcode is Queued, Running
	// or Swapping: the files whose dispatches' part files the walk never
	// reports (reportOrphanPart). Listed with transcodeOutputs.
	liveTranscodes map[string]bool

	// creates holds the items this walk proposed to create, by name: every
	// later file of the same item carries the same proposal, so the
	// applier refuses or records them alike.
	creates map[string]*schema.ItemCreate

	// profiles caches the QualityProfiles a movie walk scores files with,
	// by name; a nil entry is a profile that could not be used.
	profiles map[string]*quality.Profile

	// lastCheckpoint is when the running tally last reached the KV bucket.
	lastCheckpoint time.Time

	// lastHeartbeat is when the delivery's ack deadline was last extended.
	lastHeartbeat time.Time

	// keepAlive extends the delivery's ack deadline from inside one file's
	// handling (walk sets it): now sends a heartbeat at once, before each
	// RPC and probe a folder's identification makes, and otherwise one is
	// sent only once HeartbeatInterval has passed. nil sends none.
	keepAlive func(ctx context.Context, now bool) error
}

// beatNow is keepAlive, a no-op when the walk set none.
func (s *scanState) beatNow(ctx context.Context, now bool) error {
	if s.keepAlive == nil {
		return nil
	}
	return s.keepAlive(ctx, now)
}

// incremental reports whether unchanged fingerprints may be skipped. The CRD
// defaults spec.mode to incremental, so an empty mode is incremental too.
func (s *scanState) incremental() bool {
	return s.task.Mode != string(catalogv1alpha1.ScanModeFull)
}

// unmatched records one file the walk could not attribute, keeping only the
// newest maxUnmatched entries. The scanner never guesses: this is the only
// thing that happens to a file MatchMovie declined.
func (s *scanState) unmatched(path, code, reason string, candidates []string, at time.Time) {
	s.progress.Unmatched = append(s.progress.Unmatched, scanprogress.UnmatchedFile{
		Path:       path,
		Reason:     reason,
		Candidates: candidates,
		SeenAt:     at,
	})
	if len(s.progress.Unmatched) > maxUnmatched {
		s.progress.Unmatched = s.progress.Unmatched[len(s.progress.Unmatched)-maxUnmatched:]
	}
	kind := ""
	if s.root != nil {
		kind = string(s.root.Spec.Kind) // a closed enum, so a bounded label
	}
	metrics.ImportUnmatchedTotal.WithLabelValues(kind, code).Inc()
}

// Handle implements events.Handler. It walks the ScanTask's path, attributes
// what it finds, reports every change to the manager's scan applier
// (observe.go), and reports its tally through the clustarr-progress bucket
// -- never through LibraryScan.status, whose single writer is the
// LibraryScan controller. It writes nothing to Kubernetes (ADR-0019 §7.6);
// spec.rename is not a scan's any more: the remediation loop's rename
// actuator renames, waiting for an open scan of the folder.
func (w *Worker) Handle(ctx context.Context, m events.Message) error {
	ctx, span := tracing.Start(ctx, "rescan.Handle")
	defer span.End()

	env := m.Envelope()
	if env == nil {
		return events.Discard("scan task has no envelope", errors.New("rescan: nil envelope"))
	}

	var task schema.ScanTask
	if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
		return events.Discard("undecodable scan task", err)
	}
	if task.Path == "" || task.LibraryScanRef.Name == "" || task.RootFolderRef.Name == "" {
		return events.Discard("incomplete scan task",
			fmt.Errorf("rescan: scan task is missing path, libraryScanRef or rootFolderRef: %+v", task))
	}

	log := logging.FromContext(ctx).With(
		"libraryScan", task.LibraryScanRef.String(),
		"rootFolder", task.RootFolderRef.String(),
		"mode", task.Mode,
	)
	ctx = logging.NewContext(ctx, log)

	st := &scanState{task: task}

	var scan catalogv1alpha1.LibraryScan
	scanKey := types.NamespacedName{Namespace: task.LibraryScanRef.Namespace, Name: task.LibraryScanRef.Name}
	err := w.Client.Get(ctx, scanKey, &scan)
	if apierrors.IsNotFound(err) && w.APIReader != nil {
		// The manager publishes a scan's task as soon as it sees the scan,
		// and the task can arrive before the agent's own watch does. A
		// discard here would end the scan as Failed with nothing walked, so
		// the apiserver says whether the scan is gone.
		err = w.APIReader.Get(ctx, scanKey, &scan)
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			// The scan was deleted (its TTL elapsed, or a user removed
			// it). There is nobody left to report to, so the message is
			// finished rather than retried.
			return events.Discard("library scan no longer exists", err)
		}
		return w.abort(ctx, m, st, fmt.Errorf("rescan: get library scan %s: %w", scanKey, err))
	}
	if task.LibraryScanRef.UID != "" && string(scan.UID) != task.LibraryScanRef.UID {
		// A scan deleted and recreated under the same name is a different
		// scan; finishing the old task against it would report the wrong
		// tally under the wrong progress key.
		return events.Discard("library scan was replaced", fmt.Errorf(
			"rescan: library scan %s has uid %s, task was published for %s",
			scanKey, scan.UID, task.LibraryScanRef.UID))
	}
	st.scan = &scan

	switch scan.Status.Phase {
	case catalogv1alpha1.ScanPhaseCompleted, catalogv1alpha1.ScanPhaseFailed:
		// The controller has settled the scan -- finished, or failed for
		// want of progress or because this very task was dead-lettered. A
		// late delivery walking now would change the library with nobody
		// left to report it to.
		return events.Discard("library scan already settled", fmt.Errorf(
			"rescan: library scan %s is %s", scanKey, scan.Status.Phase))
	}

	done, err := w.resume(ctx, st)
	if err != nil {
		return w.abort(ctx, m, st, err)
	}
	if done {
		// A redelivery of a walk that already reported its final tally
		// (the ack was lost): walking again would overwrite that tally
		// with a partial one, driving the counters backwards.
		log.Debug("library scan already reported done; redelivery is a no-op")
		return nil
	}

	var root catalogv1alpha1.RootFolder
	rootKey := types.NamespacedName{Namespace: task.RootFolderRef.Namespace, Name: task.RootFolderRef.Name}
	if err := w.Client.Get(ctx, rootKey, &root); err != nil {
		return w.abort(ctx, m, st, fmt.Errorf("rescan: get root folder %s: %w", rootKey, err))
	}
	st.root = &root

	// A subpath that climbs out of the root folder ("../elsewhere") would
	// otherwise be walked, and every file found recorded against items of
	// this root. The LibraryScan controller joins spec.subpath without
	// checking it, and the UI creates LibraryScans, so the worker refuses.
	if !withinRoot(root.Spec.Path, task.Path) {
		return w.refuseScan(ctx, st, refuse("scan path %q is outside root folder %q (%s)",
			task.Path, root.Name, root.Spec.Path))
	}

	manual, err := w.resolveManualAssign(ctx, &scan, &root)
	switch {
	case errors.Is(err, errScanRefused):
		return w.refuseScan(ctx, st, err)
	case err != nil:
		return w.abort(ctx, m, st, err)
	}
	st.manual = manual
	if handled, err := w.scanMissingFolder(ctx, st); handled || err != nil {
		return err
	}
	if manual != nil {
		hasMedia, err := w.walkHoldsMedia(ctx, st)
		if err != nil {
			return w.abort(ctx, m, st, err)
		}
		st.manualHasMedia = hasMedia
	}

	outputs, live, err := w.transcodeBlocks(ctx, scan.Namespace)
	if err != nil {
		return w.abort(ctx, m, st, err)
	}
	st.transcodeOutputs, st.liveTranscodes = outputs, live

	switch {
	case st.manual != nil:
		// A manual assignment matches nothing, so it loads no candidates.
	case root.Spec.Kind == catalogv1alpha1.RootFolderKindMovie:
		if err := w.loadMovies(ctx, &st.movies, scan.Namespace, root.Name); err != nil {
			return w.abort(ctx, m, st, err)
		}
	case root.Spec.Kind == catalogv1alpha1.RootFolderKindSeries:
		series, err := w.loadSeries(ctx, scan.Namespace, &root)
		if err != nil {
			return w.abort(ctx, m, st, err)
		}
		st.series = series
	case fileKindForRoot(root.Spec.Kind) != "":
		idx, err := w.loadNonVideo(ctx, scan.Namespace, &root)
		if err != nil {
			return w.abort(ctx, m, st, err)
		}
		st.nonVideo = idx
	}

	if err := w.walk(ctx, m, st); err != nil {
		return w.abort(ctx, m, st, err)
	}
	if err := w.prunePass(ctx, st); err != nil {
		return w.abort(ctx, m, st, err)
	}

	st.progress.Done = true
	st.progress.Resume = ""
	if err := w.checkpoint(ctx, st, true); err != nil {
		// The walk itself succeeded; only the final report failed. Retry
		// so the controller is not left polling a Running scan forever.
		// The retry resumes from the last checkpoint, past every file.
		return events.Retry(checkpointInterval, err)
	}
	log.Info("library scan finished",
		"filesSeen", st.progress.FilesSeen,
		"filesMatched", st.progress.FilesMatched,
		"filesSkipped", st.progress.FilesSkipped,
		"unmatched", len(st.progress.Unmatched),
		"summary", st.progress.Summary())
	return nil
}

// resume seeds st.progress from this scan's own checkpoint, when one
// survives, so a redelivered task carries on from where the last delivery
// got to rather than starting the tally over. done is true when that
// checkpoint is the final one: the walk finished and only its ack was lost.
//
// A redelivery without a checkpoint -- the clustarr-progress bucket's TTL
// outlived the gap -- walks from the top; the LibraryScan controller never
// lets that restarted tally lower a counter it has already reported.
func (w *Worker) resume(ctx context.Context, st *scanState) (done bool, err error) {
	entry, err := w.Bus.KV(events.BucketProgress).Get(ctx, scanprogress.ProgressKey(w.scanUID(st)))
	switch {
	case errors.Is(err, events.ErrKeyNotFound):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("rescan: read progress checkpoint: %w", err)
	}
	prev, err := scanprogress.DecodeProgress(entry.Value)
	if err != nil {
		// An undecodable checkpoint cannot be resumed from; a fresh walk
		// overwrites it.
		logging.FromContext(ctx).Warn("ignoring an undecodable progress checkpoint", "err", err)
		return false, nil
	}
	if prev.Done {
		return true, nil
	}
	st.progress = prev
	st.resumeAfter = prev.Resume
	if prev.Resume != "" {
		logging.FromContext(ctx).Info("resuming a library scan after a redelivery", "after", prev.Resume,
			"filesSeen", prev.FilesSeen)
	}
	return false, nil
}

// resuming reports whether path's outcome is already in a resumed tally:
// it is at or before the checkpoint's Resume path in walk order. Once the
// walk passes that path it stops asking.
func (st *scanState) resuming(path string) bool {
	if st.resumeAfter == "" {
		return false
	}
	if walkOrderLess(st.resumeAfter, path) {
		st.resumeAfter = ""
		return false
	}
	return true
}

// walkOrderLess reports whether a comes before b in the order
// filepath.WalkDir visits them: directory entries sorted by name, each
// directory before everything beneath it -- which is a component-wise
// comparison, not a plain string one ("a/b" is visited before "a-c",
// although "a-c" < "a/b" as strings).
func walkOrderLess(a, b string) bool {
	as := strings.Split(filepath.Clean(a), string(filepath.Separator))
	bs := strings.Split(filepath.Clean(b), string(filepath.Separator))
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}

// walk is the classify-and-dispatch loop. Every file is classified as its
// root folder's kind (fileimport.ClassifierFor), bounded by the root
// folder's path -- not the walked path, so a scan narrowed by spec.subpath
// classifies a file exactly as a full scan would.
//
// A part, an extras-folder file, a file whose NAME marks it a sample, and a
// non-media file are not considered: each is counted by what it is
// (Progress.NotMedia and friends) and matched against nothing. The first
// three are a release's own packaging, and a "-sample" file accompanies
// nearly every scene release, so listing each in the capped unmatched list
// would evict the genuinely unattributable files the list exists for. A
// SUSPECTED sample -- a video file only the size floor flags -- is never
// passed over; see suspectedSample.
//
// An entry the walk cannot read is listed as unmatched ([CodeUnreadable])
// and the walk carries on. After each file the tally's Resume marker moves
// to it, so a redelivery picks up after the last file checkpointed.
func (w *Worker) walk(ctx context.Context, m events.Message, st *scanState) error {
	st.keepAlive = func(ctx context.Context, now bool) error {
		if now {
			return w.heartbeat(ctx, m, st)
		}
		return w.beat(ctx, m, st)
	}
	classifier := fileimport.ClassifierFor(fileKindForRoot(st.root.Spec.Kind), st.root.Spec.Path, w.SampleMaxBytes)
	return classifier.Walk(ctx, st.task.Path, func(path string, info os.FileInfo, class fsops.FileClass) error {
		if err := w.beat(ctx, m, st); err != nil {
			return err
		}
		if st.resuming(path) {
			return nil
		}
		if err := w.visit(ctx, m, st, path, info, class); err != nil {
			return err
		}
		st.progress.Resume = path
		return w.checkpoint(ctx, st, false)
	}, func(path string, err error) error {
		if berr := w.beat(ctx, m, st); berr != nil {
			return berr
		}
		if st.resuming(path) {
			return nil
		}
		st.progress.Unreadable++
		st.unmatched(relPath(st.root.Spec.Path, path), CodeUnreadable, fmt.Sprintf(
			"could not be read, so the scan went on without it (and anything beneath it): %v", err), nil, w.now())
		st.progress.Resume = path
		return w.checkpoint(ctx, st, false)
	})
}

// visit is one walked file's outcome, by its class. A media file's
// decisions share one probe of it (fileProbe), run only if one needs it,
// and immediately after a heartbeat on m.
func (w *Worker) visit(
	ctx context.Context, m events.Message, st *scanState, path string, info os.FileInfo, class fsops.FileClass,
) error {
	probe := w.probeFor(path, func(ctx context.Context) error { return w.heartbeat(ctx, m, st) })
	if class == fsops.ClassMedia || class == fsops.ClassSuspectedSample {
		if skip, err := w.transcodeOutput(ctx, st, path, info, probe); err != nil || skip {
			return err
		}
	}
	switch class {
	case fsops.ClassMedia:
	case fsops.ClassSuspectedSample:
		surfaced, err := w.suspectedSample(ctx, st, path, info)
		if err != nil || surfaced {
			return err
		}
	default:
		switch class {
		case fsops.ClassPart:
			st.progress.Parts++
			if err := w.reportOrphanPart(ctx, st, path, info); err != nil {
				return err
			}
		case fsops.ClassExtra:
			st.progress.Extras++
		case fsops.ClassSample:
			st.progress.Samples++
		default:
			st.progress.NotMedia++
		}
		logging.FromContext(ctx).Debug("did not consider a walked file",
			"path", relPath(st.root.Spec.Path, path), "class", class.String())
		return nil
	}
	st.progress.FilesSeen++
	return w.handleMediaFile(ctx, st, path, info, probe)
}

// transcodeBlocks lists the scan namespace's MediaFiles once and returns
// the output path of every transcode block that names one the library must
// not adopt -- a Swapping block's, and a Succeeded kept copy's -- mapped to
// the file's name, and the first eight characters of the UID of every file
// whose transcode is in flight (Queued, Running, Swapping): the files a part
// may still belong to. One List per scan, from the cache, not one per file.
func (w *Worker) transcodeBlocks(ctx context.Context, ns string) (outputs map[string]string, live map[string]bool, err error) {
	var files catalogv1alpha1.MediaFileList
	if err := w.Client.List(ctx, &files, client.InNamespace(ns), client.UnsafeDisableDeepCopy); err != nil {
		return nil, nil, fmt.Errorf("rescan: list media files in %s: %w", ns, err)
	}
	outputs, live = map[string]string{}, map[string]bool{}
	for i := range files.Items {
		mf := &files.Items[i]
		t := mf.Status.Transcode
		if t == nil {
			continue
		}
		switch t.Phase {
		case catalogv1alpha1.TranscodePhaseQueued, catalogv1alpha1.TranscodePhaseRunning, catalogv1alpha1.TranscodePhaseSwapping:
			if uid := string(mf.UID); len(uid) >= 8 {
				live[uid[:8]] = true
			}
		}
		if t.Result == nil || t.Result.OutputPath == "" ||
			(t.Phase != catalogv1alpha1.TranscodePhaseSwapping && t.Phase != catalogv1alpha1.TranscodePhaseSucceeded) {
			continue
		}
		outputs[filepath.Clean(t.Result.OutputPath)] = mf.Name
	}
	return outputs, live, nil
}

// transcodeOutput reports a media file transcode wrote. Once a MediaFile
// records the path -- catalog moved spec.path to a container change's new
// file, or the transcode replaced the file in place -- the file is the
// catalog's like any other, and skip is false. Until then a file a
// MediaFile's transcode block names is reported with that relation
// (schema.ScanObservation.TranscodeOutputOf)
// and no attribution, and the manager's scan applier leaves it alone,
// counting it (Progress.TranscodeOutputs, P44): a container change writes
// <stem>.<container> and retires the source, and replaceSource=false keeps
// the source and writes "<stem> - <profile>.<container>" beside it, and in
// the window before catalog's spec.path takeover -- and for good, for a
// kept source's derived file -- adopting the output would make a second
// MediaFile for the item, or an unmatched entry, or a new Movie. A kept
// source's derived file is recognised once its job is gone too, by its name
// beside the recorded source and transcode's tag (keptOutput).
func (w *Worker) transcodeOutput(
	ctx context.Context, st *scanState, path string, info os.FileInfo, probe *fileProbe,
) (skip bool, err error) {
	of, byBlock := st.transcodeOutputs[filepath.Clean(path)]
	if !byBlock {
		if _, _, named := keptOutputName(filepath.Base(path)); !named {
			return false, nil
		}
	}
	existing, err := w.existingMediaFile(ctx, st.scan.Namespace, path)
	if err != nil || existing != nil {
		return false, err
	}
	if !byBlock {
		return w.keptOutput(ctx, st, path, info, probe)
	}
	st.progress.FilesSeen++
	if err := w.reportTranscodeOutput(ctx, st, path, info, of, ""); err != nil {
		return false, err
	}
	logging.FromContext(ctx).Debug("reported a transcode output catalog has not recorded yet",
		"path", relPath(st.root.Spec.Path, path), "mediaFile", of)
	return true, nil
}

// reportTranscodeOutput reports a file transcode wrote for of (the
// MediaFile the transcode was of) with no attribution: the
// applier never adopts it. A dry run counts it as the applier would.
func (w *Worker) reportTranscodeOutput(
	ctx context.Context, st *scanState, path string, info os.FileInfo, of, profileTag string,
) error {
	if st.task.DryRun {
		st.progress.TranscodeOutputs++
		st.progress.FilesSkipped++
		return nil
	}
	return w.observe(ctx, st, schema.ScanObservation{
		Kind: schema.ScanObservationPresent, Path: path,
		SizeBytes: info.Size(), ModTime: info.ModTime().UTC(),
		TranscodeOutputOf: of, ProfileTag: profileTag,
	})
}

// walkHoldsMedia reports whether the walk of a manual assignment will visit
// at least one plain media file (fsops.ClassMedia). A person who assigns a
// FOLDER assigns the release in it, and a suspected sample beside real media
// there is the promo clip that ships with it: it is left behind, reported as
// unmatched, rather than swept into the item. A suspected sample that is the
// folder's only video -- or a file subpath naming it -- is what the person
// assigned, and is taken (see suspectedSample). It is a classification-only
// pass, with no side effect, so a redelivery repeating it is harmless.
func (w *Worker) walkHoldsMedia(ctx context.Context, st *scanState) (bool, error) {
	classifier := fileimport.ClassifierFor(fileKindForRoot(st.root.Spec.Kind), st.root.Spec.Path, w.SampleMaxBytes)
	found := false
	err := classifier.Walk(ctx, st.task.Path, func(_ string, _ os.FileInfo, class fsops.FileClass) error {
		if class == fsops.ClassMedia {
			found = true
			return filepath.SkipAll
		}
		return nil
	}, func(string, error) error { return nil })
	if err != nil {
		return false, fmt.Errorf("rescan: look for media under %s: %w", st.task.Path, err)
	}
	return found, nil
}

// suspectedSample decides a file only the size floor flags as a sample
// (fsops.ClassSuspectedSample). The scanner never guesses, and a size is a
// guess -- it cannot tell a promo clip from a 45 MiB short film or an old
// low-resolution episode -- so the file is recorded as unmatched with
// [CodeSuspectedSample], naming its size and the threshold, and counted as
// seen: surfaced is true and the walk moves on.
//
// Two cases are not a guess, and surfaced is false so the walk attributes
// the file like any other media file:
//
//   - a path a MediaFile already records: the MediaFile is its
//     attribution (see handleMediaFile), however it was made -- a manual
//     assignment, or an import under a lower threshold -- and reporting it
//     unmatched on every later scan would list a file that is in the
//     catalog.
//   - a manual assignment whose walk holds no other media file: a person
//     named this file's item -- by a subpath naming the file, or a folder
//     whose only video it is -- and a size does not overrule them. Without
//     this, the unmatched page's assign action could never assign the very
//     file this reports.
//
// A manual assignment of a folder that ALSO holds real media is the other
// way round: the small file beside the release is its promo clip, and is
// left behind -- surfaced as unmatched with the remedy -- rather than swept
// into the item with the real file (walkHoldsMedia).
func (w *Worker) suspectedSample(ctx context.Context, st *scanState, path string, info os.FileInfo) (surfaced bool, err error) {
	if fileKindForRoot(st.root.Spec.Kind) == "" {
		return false, nil
	}
	existing, err := w.existingMediaFile(ctx, st.scan.Namespace, path)
	if err != nil || existing != nil {
		return false, err
	}
	remedy := "; if it is real media, assign it by hand (the unmatched page's assign action, or a LibraryScan " +
		"annotated " + importtarget.AnnotationImportTarget + " whose subpath names this file)"
	if st.manual != nil {
		if !st.manualHasMedia {
			return false, nil
		}
		remedy = "; left behind by this manual assignment, because the folder it assigns also holds real media " +
			"and this is the promo clip beside it -- if it is real media, assign it with a subpath naming this file"
	}
	st.progress.FilesSeen++
	st.unmatched(relPath(st.root.Spec.Path, path), CodeSuspectedSample,
		fileimport.SuspectedSampleReason(info.Size(), w.SampleMaxBytes)+remedy, nil, w.now())
	return true, nil
}

// beat extends the delivery's ack deadline when HeartbeatInterval has
// elapsed. A library walk is the canonical long task: without this the broker
// redelivers it after its ack deadline and two workers walk the same tree.
func (w *Worker) beat(ctx context.Context, m events.Message, st *scanState) error {
	if !st.lastHeartbeat.IsZero() && w.now().Sub(st.lastHeartbeat) < HeartbeatInterval {
		return nil
	}
	return w.heartbeat(ctx, m, st)
}

// heartbeat extends the delivery's ack deadline now: beat's send, and the
// one fileProbe makes immediately before a probe.
func (w *Worker) heartbeat(ctx context.Context, m events.Message, st *scanState) error {
	st.lastHeartbeat = w.now()
	if err := m.InProgress(ctx); err != nil {
		return fmt.Errorf("rescan: heartbeat: %w", err)
	}
	return nil
}

// checkpoint writes the running tally to the clustarr-progress bucket, at
// most once per checkpointInterval unless force is set. A checkpoint failure
// mid-walk is logged and swallowed: losing one intermediate tally is not
// worth abandoning a walk that is otherwise succeeding, and the next
// checkpoint supersedes it. The final one (force) is not swallowed.
func (w *Worker) checkpoint(ctx context.Context, st *scanState, force bool) error {
	now := w.now()
	if !force && !st.lastCheckpoint.IsZero() && now.Sub(st.lastCheckpoint) < checkpointInterval {
		return nil
	}
	st.lastCheckpoint = now

	// The controller renders unmatched newest-first and truncates; sorting
	// here means a mid-walk checkpoint and the final one agree on which 200
	// entries survive.
	sorted := make([]scanprogress.UnmatchedFile, len(st.progress.Unmatched))
	copy(sorted, st.progress.Unmatched)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].SeenAt.After(sorted[j].SeenAt) })
	snapshot := st.progress
	snapshot.Unmatched = sorted

	data, err := snapshot.Encode()
	if err != nil {
		return err
	}
	if _, err := w.Bus.KV(events.BucketProgress).Put(ctx, scanprogress.ProgressKey(w.scanUID(st)), data); err != nil {
		err = fmt.Errorf("rescan: checkpoint progress: %w", err)
		if force {
			return err
		}
		logging.FromContext(ctx).Warn("checkpoint failed; continuing the walk", "err", err)
	}
	return nil
}

// scanUID is the key the progress checkpoint lives under: the object's own
// UID when the worker managed to read it, and otherwise the UID the task
// carried, so even an aborted task reports under the key the controller
// polls.
func (w *Worker) scanUID(st *scanState) string {
	if st.scan != nil && st.scan.UID != "" {
		return string(st.scan.UID)
	}
	return st.task.LibraryScanRef.UID
}

// abort ends a walk that could not finish. On anything but the final delivery
// it asks for a redelivery and leaves the scan Running, so a transient
// apiserver or filesystem blip is simply retried. On the final delivery it
// writes a Done checkpoint carrying the error, so the controller reports
// Failed instead of polling a scan that will never finish.
func (w *Worker) abort(ctx context.Context, m events.Message, st *scanState, cause error) error {
	if !w.finalAttempt(m) {
		return cause
	}
	st.progress.Done = true
	st.progress.Error = cause.Error()
	if err := w.checkpoint(ctx, st, true); err != nil {
		logging.FromContext(ctx).Error("could not report the failed scan", "err", err)
	}
	return cause
}

// finalAttempt reports whether this delivery is the last one the topology
// allows, so the failure is the scan's outcome rather than a hiccup.
func (w *Worker) finalAttempt(m events.Message) bool {
	spec, ok := events.Default().Consumer(events.ConsumerImportScan)
	if !ok || spec.MaxDeliver <= 0 {
		return true
	}
	return m.Attempt() >= uint64(spec.MaxDeliver) //nolint:gosec // MaxDeliver is a small positive constant
}

// gateway is one folder identification's calls to the metadata gateway
// (identify.go): each heartbeats first, runs under IdentifyTimeout with the
// walk heartbeating every identifyBeat while it is in flight, and goes to
// the Worker's Lookup or Search, else over Bus. A failed heartbeat is kept
// in err, which the caller returns once the identification is done: it
// ends the walk, and never reads as a lookup that failed.
type gateway struct {
	w   *Worker
	st  *scanState
	err error
}

// identifyBeat is how often the walk heartbeats while an identification call
// is in flight: HeartbeatInterval, a variable only so a test can watch the
// beats without waiting seconds for each.
var identifyBeat = HeartbeatInterval

// call runs fn under IdentifyTimeout on its own goroutine while the walk's
// goroutine, the only one that touches the scan's state, heartbeats every
// identifyBeat: the call may wait minutes at the MusicBrainz limiter, past
// the delivery's 30 s ack deadline. A failed heartbeat cancels the call and
// is fn's error and g.err.
func (g *gateway) call(ctx context.Context, fn func(ctx context.Context) error) error {
	if err := g.st.beatNow(ctx, true); err != nil {
		g.err = err
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, g.w.identifyTimeout())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fn(rpcCtx) }()
	tick := time.NewTicker(identifyBeat)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-tick.C:
			if err := g.st.beatNow(ctx, true); err != nil {
				g.err = err
				cancel()
				<-done
				return err
			}
		}
	}
}

func (g *gateway) lookup(ctx context.Context, kind commonv1.MediaKind, ids map[string]string) (string, map[string]string, error) {
	var name string
	var current map[string]string
	err := g.call(ctx, func(ctx context.Context) error {
		var err error
		if g.w.Lookup != nil {
			name, current, err = g.w.Lookup(ctx, kind, ids)
		} else {
			name, current, err = g.w.lookupRPC(ctx, kind, ids)
		}
		return err
	})
	return name, current, err
}

func (g *gateway) search(ctx context.Context, kind commonv1.MediaKind, text, region string) ([]metadata.SearchHit, error) {
	var hits []metadata.SearchHit
	err := g.call(ctx, func(ctx context.Context) error {
		var err error
		if g.w.Search != nil {
			hits, err = g.w.Search(ctx, kind, text, region)
		} else {
			hits, err = g.w.searchRPC(ctx, kind, text, region)
		}
		return err
	})
	return hits, err
}

// lookupRPC asks the gateway's lookup verb for the item of kind ids name
// and answers the name its document carries (an artist's or author's name,
// an audiobook's title) and the ids the answer resolved (the provider's
// current ones: MusicBrainz answers a merged artist's old MBID with the
// artist it was merged into, under that artist's MBID). An unreachable
// gateway, an answer carrying an error, and a document naming nothing are
// errors, which identify.go turns into an unmatched folder, never a guess.
func (w *Worker) lookupRPC(ctx context.Context, kind commonv1.MediaKind, ids map[string]string) (string, map[string]string, error) {
	if w.Bus == nil {
		return "", nil, fmt.Errorf("rescan: no bus to look a %s up with", kind)
	}
	var resp schema.MetadataResponse
	if err := w.Bus.Request(ctx, events.RPCMetadataLookup, schema.MetadataRequest{Kind: kind, IDs: ids}, &resp); err != nil {
		return "", nil, fmt.Errorf("rescan: look up %s %v: %w", kind, ids, events.DescribeRequestError(events.RPCMetadataLookup, err))
	}
	if resp.Error != "" {
		return "", nil, fmt.Errorf("rescan: look up %s %v: %s", kind, ids, resp.Error)
	}
	var doc struct {
		Name  string `json:"name"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal(resp.Result, &doc); err != nil {
		return "", nil, fmt.Errorf("rescan: decode the %s lookup's answer: %w", kind, err)
	}
	if name := strings.TrimSpace(doc.Name); name != "" {
		return name, resp.IDs, nil
	}
	if title := strings.TrimSpace(doc.Title); title != "" {
		return title, resp.IDs, nil
	}
	return "", nil, fmt.Errorf("rescan: the gateway's %s lookup of %v names nothing", kind, ids)
}

// searchRPC asks the gateway's search verb for items of kind named text
// (in region, for an audiobook) and decodes its hits, in the provider's
// order. Its answer is not cached: a walk asks once per unmapped folder.
func (w *Worker) searchRPC(ctx context.Context, kind commonv1.MediaKind, text, region string) ([]metadata.SearchHit, error) {
	if w.Bus == nil {
		return nil, fmt.Errorf("rescan: no bus to search for a %s with", kind)
	}
	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: kind, Text: text, Region: region}
	if err := w.Bus.Request(ctx, events.RPCMetadataSearch, req, &resp); err != nil {
		return nil, fmt.Errorf("rescan: search for %s %q: %w", kind, text, events.DescribeRequestError(events.RPCMetadataSearch, err))
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("rescan: search for %s %q: %s", kind, text, resp.Error)
	}
	hits := make([]metadata.SearchHit, 0, len(resp.Results))
	for _, raw := range resp.Results {
		var h metadata.SearchHit
		if err := json.Unmarshal(raw, &h); err != nil {
			return nil, fmt.Errorf("rescan: decode a %s search hit: %w", kind, err)
		}
		hits = append(hits, h)
	}
	return hits, nil
}

// loadMovies reduces every Movie in the namespace to what MatchMovie needs,
// a Movie stored under another root folder than root marked so: MatchMovie
// attributes nothing to it, and proposes no second Movie for its id.
// It is read once per walk rather than per file: the cache-backed client
// serves the List locally, and one snapshot keeps the tally's
// created-versus-updated split coherent across the walk.
func (w *Worker) loadMovies(ctx context.Context, out *[]MovieCandidate, namespace, root string) error {
	var movies catalogv1alpha1.MovieList
	if err := w.Client.List(ctx, &movies, client.InNamespace(namespace)); err != nil {
		return fmt.Errorf("rescan: list movies in %s: %w", namespace, err)
	}
	*out = make([]MovieCandidate, 0, len(movies.Items))
	for i := range movies.Items {
		*out = append(*out, candidateFor(&movies.Items[i], root))
	}
	return nil
}

// candidateFor projects a Movie onto a MovieCandidate of a scan of root.
// Title and year come from status.metadata, which the metadata gateway
// fills in; a movie the gateway has not reached yet still matches by tmdb
// id, just not by title.
func candidateFor(m *catalogv1alpha1.Movie, root string) MovieCandidate {
	c := MovieCandidate{Name: m.Name, TmdbID: m.Spec.TmdbID, QualityProfileRef: m.Spec.QualityProfileRef}
	if m.Spec.RootFolderRef != root {
		c.OtherRootFolder = m.Spec.RootFolderRef
	}
	if m.Status.Metadata != nil {
		c.Title = m.Status.Metadata.Title
		c.Year = int(m.Status.Metadata.Year)
		c.OriginalLanguage = m.Status.Metadata.OriginalLanguage
	}
	return c
}

// relPath renders a walked path the way catalogv1alpha1.UnmatchedFile
// documents it: relative to the ROOT FOLDER, which is not the same as the
// walked directory whenever LibraryScan.spec.subpath narrows the scan.
//
// It falls back to the absolute path when the two are unrelated, or when the
// result would climb out of the root with "..", which would be a root folder
// and a task path that do not belong together -- better an absolute path in
// status than a misleading relative one.
func relPath(root, path string) string {
	if root == "" {
		return path
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "" || rel == "." || strings.HasPrefix(rel, "..") {
		return path
	}
	return rel
}
