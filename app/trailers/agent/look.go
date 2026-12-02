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
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonboulle/clockwork"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/trailerplan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/trailers"
	"github.com/mediactl/clustarr/pkg/ytfetch"
)

const (
	// DefaultPace is the wait after each fetch, so the site sees a
	// trickle.
	DefaultPace = 20 * time.Second
	// throttlePause is how long nothing is fetched after the site refused
	// this client.
	throttlePause = time.Hour
	// maxCandidates is how many of an item's videos are tried in one look
	// when the ones before have no video to fetch.
	maxCandidates = 3
	// clockSlack is how far ahead of this process's clock the manager's
	// may run: a look it asked for a moment before the record lapses here
	// is a look that is due.
	clockSlack = time.Minute
)

// Facts are what a trailer file holds.
type Facts struct {
	SizeBytes      int64
	DurationMillis int64
	Width, Height  int
	VideoCodec     string
	AudioCodec     string
}

// Looker looks at one item's trailer for each task the manager hands it,
// and keeps the item's record: its answer. It reads no custom resource --
// a task carries what the look reads of the item (schema.TrailerLookTask).
// Every seam is a function, so a test runs it with no cluster, program or
// FFmpeg.
type Looker struct {
	// KV is the clustarr-trailers bucket; the looker is its only writer.
	KV events.KV
	// PlexExtras answers Plex's own extras for a Plex id
	// (rpc.catalog.metadata.extras), and Videos the videos the trailer
	// providers name (rpc.catalog.metadata.trailers).
	PlexExtras func(ctx context.Context, plexID string) ([]json.RawMessage, error)
	Videos     func(ctx context.Context, kind commonv1.MediaKind, ids map[string]string) ([]trailers.Video, error)
	// Fetch fetches a video's page into dir; Mux joins a picture and a
	// sound into an MP4; Probe reads a finished file; Place moves it onto
	// the media volume.
	Fetch func(ctx context.Context, url, dir string) (ytfetch.Fetched, error)
	Mux   func(ctx context.Context, video, audio, output string) error
	Probe func(ctx context.Context, path string) (Facts, error)
	Place func(src, dst string) error
	// DataDir is where the media volume is mounted: a trailer is placed,
	// and removed, only under it. Empty holds a task to no directory (a
	// test's).
	DataDir string
	// ScratchDir is where a fetch is assembled; Language is the language a
	// trailer is preferred in.
	ScratchDir string
	Language   string
	Pace       time.Duration
	Clock      clockwork.Clock

	// mu makes the looks one at a time, whatever hands them over: the
	// site is to see a trickle, and the books below are one look's.
	mu          sync.Mutex
	pausedUntil time.Time
	// records is every record read or written, by key: the looker is the
	// bucket's only writer, so what it holds is what the bucket holds, and
	// a look asks the bucket only for an item it has not seen.
	records map[string]record
}

// record is a stored entry and the revision it was read or written at;
// absent is a key the bucket does not hold.
type record struct {
	entry  trailers.Entry
	rev    uint64
	absent bool
}

// item is a Movie or Series as a task names it.
type item struct {
	ref       trailers.Item
	kind      string // trailers.KindMovie or KindSeries
	mediaKind commonv1.MediaKind
	uid, name string
	ids       map[string]string
	plexIDs   []string // its own, then its seasons'
}

// Handle is the domain's consumer (events.ConsumerTrailers): a look at one
// item's trailer, or the removal of a gone item's. A task that cannot be
// read, or that names a place off the media volume, is dead-lettered; a
// look that could not be decided is delivered again on the consumer's
// backoff; every other is acknowledged once its record says what it found.
func (s *Looker) Handle(ctx context.Context, m events.Message) error {
	ctx, span := tracing.Start(logging.Subsystem(ctx, "trailers.agent"), "trailers.agent.Handle")
	defer span.End()
	env := m.Envelope()
	s.mu.Lock()
	defer s.mu.Unlock()
	// A look that fetches outlasts the consumer's AckWait many times over.
	defer s.keepAlive(ctx, m)()
	switch env.Schema {
	case (schema.TrailerLookTask{}).Schema():
		var task schema.TrailerLookTask
		if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
			return events.Discard("undecodable trailer look", err)
		}
		err := s.Look(ctx, task)
		tracing.RecordError(span, err)
		return err
	case (schema.TrailerForgetTask{}).Schema():
		var task schema.TrailerForgetTask
		if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
			return events.Discard("undecodable trailer removal", err)
		}
		err := s.Forget(ctx, task)
		tracing.RecordError(span, err)
		return err
	}
	return events.Discard("not a trailer task", fmt.Errorf("schema %q", env.Schema))
}

// heartbeat is how often a task in hand tells the bus it is: a third of
// the consumer's AckWait.
const heartbeat = 20 * time.Second

// keepAlive heartbeats m until the returned stop is called.
func (s *Looker) keepAlive(ctx context.Context, m events.Message) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(heartbeat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := m.InProgress(ctx); err != nil && ctx.Err() == nil {
					logging.FromContext(ctx).WarnContext(ctx, "trailers: heartbeat failed", "err", err)
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}

// under is whether path lies under the media volume.
func (s *Looker) under(path string) bool {
	if s.DataDir == "" {
		return true
	}
	rel, err := filepath.Rel(filepath.Clean(s.DataDir), filepath.Clean(path))
	return err == nil && filepath.IsAbs(path) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Look brings one item's record up to date: the answer to the manager's
// task. A record whose decision still stands is left as it is; a ready
// one whose file is where it lies is marked found; any other is decided
// again. What could not be known about the item is returned, and the task
// is delivered again; a pause of the fetching is not an error.
func (s *Looker) Look(ctx context.Context, task schema.TrailerLookTask) error {
	kind := trailerplan.KindOf(task)
	if kind == "" || task.Item.UID == "" || task.Item.Name == "" {
		return events.Discard("a trailer look of no movie or series", fmt.Errorf("item %+v", task.Item))
	}
	if task.Root == "" || !s.under(task.Root) {
		return events.Discard("trailer root refused", fmt.Errorf("root folder %q is not on the media volume", task.Root))
	}
	it := item{
		ref:  trailers.Item{Kind: task.Item.Kind, Namespace: task.Item.Namespace, Name: task.Item.Name, UID: task.Item.UID},
		kind: kind, mediaKind: commonv1.MediaKind(kind), uid: task.Item.UID, name: task.Item.Name,
		ids: task.IDs, plexIDs: task.PlexIDs,
	}
	log := logging.FromContext(ctx).With("kind", it.kind, "item", it.name)
	key := trailers.Key(it.kind, it.uid)
	now := s.Clock.Now()
	entry, rev, have, err := s.read(ctx, key)
	if err != nil {
		log.WarnContext(ctx, "trailers: read the item's record", "err", err)
		return err
	}
	if have && !entry.Due(now.Add(clockSlack)) {
		return nil
	}
	if have && entry.State == trailers.StateReady {
		switch found, known := present(entry.Path); {
		case !known:
			// A volume that does not answer says nothing about the file:
			// the look is asked for again.
			return nil
		case found:
			entry.VerifiedAt, entry.Item = now, &it.ref
			if err := s.write(ctx, key, entry, rev, true); err != nil {
				log.WarnContext(ctx, "trailers: write the item's record", "err", err)
				return err
			}
			return nil
		}
		log.InfoContext(ctx, "trailers: the item's trailer file is gone; it is fetched again", "path", entry.Path)
	}

	next, err := s.decide(ctx, log, it, task.Root, entry)
	if err != nil {
		if errors.Is(err, errPaused) || ctx.Err() != nil {
			return nil
		}
		log.WarnContext(ctx, "trailers: the item could not be decided; its look is delivered again", "err", err)
		return err
	}
	next.CheckedAt, next.Item = s.Clock.Now(), &it.ref
	if err := s.write(ctx, key, next, rev, have); err != nil {
		log.WarnContext(ctx, "trailers: write the item's record", "err", err)
		return err
	}
	if next.State == trailers.StateReady {
		log.InfoContext(ctx, "trailers: a trailer was fetched", "path", next.Path, "site", next.Video.Site, "provider", next.Video.Provider,
			"height", next.Height, "seconds", next.DurationMillis/1000, "bytes", next.SizeBytes)
	}
	return nil
}

// errPaused: nothing is fetched while the site is refusing this client.
var errPaused = errors.New("trailers: fetching is paused")

// decide is the item's next record: Plex has a trailer, no provider names
// one, or one was fetched or failed to be. An error is what could not be
// known, and writes nothing.
func (s *Looker) decide(ctx context.Context, log *slog.Logger, it item, root string, prev trailers.Entry) (trailers.Entry, error) {
	for _, id := range it.plexIDs {
		extras, err := s.PlexExtras(ctx, id)
		if err != nil {
			return trailers.Entry{}, fmt.Errorf("ask for Plex's extras of %s: %w", id, err)
		}
		if hasTrailer(extras) {
			return trailers.Entry{State: trailers.StatePlex}, nil
		}
	}
	videos, err := s.Videos(ctx, it.mediaKind, it.ids)
	if err != nil {
		return trailers.Entry{}, fmt.Errorf("ask which videos are named: %w", err)
	}
	ranked := trailers.Rank(videos, s.Language)
	if len(ranked) == 0 {
		return trailers.Entry{State: trailers.StateNone}, nil
	}
	if now := s.Clock.Now(); now.Before(s.pausedUntil) {
		return trailers.Entry{}, errPaused
	}

	// The best video first; one whose page has no video to fetch -- removed,
	// private, held for an age -- gives way to the next.
	dst := trailers.File(root, it.kind, it.uid)
	var video trailers.Video
	for i, candidate := range ranked {
		if i == maxCandidates {
			break
		}
		video = candidate
		var facts Facts
		facts, err = s.fetch(ctx, video, dst)
		select {
		case <-ctx.Done():
		case <-s.Clock.After(s.pace()):
		}
		if err == nil {
			return trailers.Entry{
				State: trailers.StateReady, Video: &video, Path: dst,
				SizeBytes: facts.SizeBytes, DurationMillis: facts.DurationMillis, Width: facts.Width, Height: facts.Height,
				VideoCodec: facts.VideoCodec, AudioCodec: facts.AudioCodec,
			}, nil
		}
		if ctx.Err() != nil {
			return trailers.Entry{}, ctx.Err()
		}
		if errors.Is(err, ytfetch.ErrThrottled) {
			s.pausedUntil = s.Clock.Now().Add(throttlePause)
			log.WarnContext(ctx, "trailers: the site is refusing this client; nothing is fetched for a while", "until", s.pausedUntil, "err", err)
			return trailers.Entry{}, errPaused
		}
		log.WarnContext(ctx, "trailers: the fetch failed", "site", video.Site, "video", video.Key, "candidate", i+1, "of", len(ranked), "err", err)
		if !errors.Is(err, ytfetch.ErrUnavailable) {
			break
		}
	}
	attempts := 1
	if prev.State == trailers.StateFailed && prev.Video != nil && prev.Video.Key == video.Key {
		attempts = prev.Attempts + 1
	}
	if errors.Is(err, ytfetch.ErrUnavailable) {
		// No page tried has a video, and none will grow one.
		attempts = trailers.MaxAttempts
	}
	return trailers.Entry{
		State: trailers.StateFailed, Video: &video, Attempts: attempts, Error: err.Error(),
		RetryAt: s.Clock.Now().Add(trailers.RetryAfter(attempts)),
	}, nil
}

func (s *Looker) pace() time.Duration {
	if s.Pace > 0 {
		return s.Pace
	}
	return DefaultPace
}

// fetch fetches video's page, joins what came apart, and places the MP4 at
// dst. Everything is assembled in a scratch directory of its own.
func (s *Looker) fetch(ctx context.Context, video trailers.Video, dst string) (Facts, error) {
	url := video.URL()
	if url == "" {
		return Facts{}, fmt.Errorf("%s video %q has no page to fetch", video.Site, video.Key)
	}
	dir, err := os.MkdirTemp(s.ScratchDir, "trailer-")
	if err != nil {
		return Facts{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	got, err := s.Fetch(ctx, url, dir)
	if err != nil {
		return Facts{}, err
	}
	out := got.Video
	if got.Audio != "" {
		out = filepath.Join(dir, "trailer.mp4")
		if err := s.Mux(ctx, got.Video, got.Audio, out); err != nil {
			return Facts{}, fmt.Errorf("join the picture and the sound: %w", err)
		}
	}
	facts, err := s.Probe(ctx, out)
	if err != nil {
		return Facts{}, fmt.Errorf("read the fetched file: %w", err)
	}
	if facts.DurationMillis <= 0 || facts.VideoCodec == "" || facts.AudioCodec == "" {
		return Facts{}, fmt.Errorf("the fetched file is not a video with sound (%d ms, video %q, audio %q)", facts.DurationMillis, facts.VideoCodec, facts.AudioCodec)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o775); err != nil {
		return Facts{}, err
	}
	if err := s.Place(out, dst); err != nil {
		return Facts{}, fmt.Errorf("place the trailer: %w", err)
	}
	return facts, nil
}

// hasTrailer is whether Plex's extras hold a trailer.
func hasTrailer(extras []json.RawMessage) bool {
	return slices.ContainsFunc(extras, trailers.IsPlexTrailer)
}

// present is whether a ready trailer's file is where the record says, and
// whether that could be known: only a file that is known gone is fetched
// again.
func present(path string) (found, known bool) {
	if _, err := os.Stat(path); err != nil {
		return false, errors.Is(err, os.ErrNotExist)
	}
	return true, true
}

func (s *Looker) read(ctx context.Context, key string) (trailers.Entry, uint64, bool, error) {
	if r, ok := s.records[key]; ok {
		return r.entry, r.rev, !r.absent, nil
	}
	e, err := s.KV.Get(ctx, key)
	if errors.Is(err, events.ErrKeyNotFound) {
		s.remember(key, record{absent: true})
		return trailers.Entry{}, 0, false, nil
	}
	if err != nil {
		return trailers.Entry{}, 0, false, err
	}
	// An unreadable record is an empty one: decided again and replaced.
	entry, _ := trailers.Decode(e.Value)
	s.remember(key, record{entry: entry, rev: e.Revision})
	return entry, e.Revision, true, nil
}

func (s *Looker) remember(key string, r record) {
	if s.records == nil {
		s.records = map[string]record{}
	}
	s.records[key] = r
}

// write stores the record over the revision it was read at, so a second
// writer that should not exist loses instead of interleaving; a lost write
// forgets what was held, and the bucket is asked again.
func (s *Looker) write(ctx context.Context, key string, e trailers.Entry, rev uint64, have bool) error {
	b, err := trailers.Encode(e)
	if err != nil {
		return err
	}
	var next uint64
	if have {
		next, err = s.KV.Update(ctx, key, b, rev)
	} else {
		next, err = s.KV.Create(ctx, key, b)
	}
	if err != nil {
		delete(s.records, key)
		return err
	}
	s.remember(key, record{entry: e, rev: next})
	return nil
}

// Forget removes the record of an item that is gone, and its file when
// the file lies in a root folder's trailers directory on the media volume:
// the answer to the manager's removal.
func (s *Looker) Forget(ctx context.Context, task schema.TrailerForgetTask) error {
	log := logging.FromContext(ctx).With("key", task.Key)
	entry, _, have, err := s.read(ctx, task.Key)
	if err != nil {
		return err
	}
	if !have {
		return nil
	}
	if entry.Path != "" && s.under(entry.Path) && inTrailersDir(entry.Path, task.Roots) {
		if err := os.Remove(entry.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove a gone item's trailer %s: %w", entry.Path, err)
		}
	}
	if err := s.KV.Delete(ctx, task.Key); err != nil {
		return fmt.Errorf("remove a gone item's record: %w", err)
	}
	delete(s.records, task.Key)
	log.InfoContext(ctx, "trailers: a gone item's trailer was removed", "path", entry.Path)
	return nil
}

// inTrailersDir is whether path lies directly in the trailers directory of
// one of the root folders: the only place a record's file is removed from.
func inTrailersDir(path string, roots []string) bool {
	dir := filepath.Dir(filepath.Clean(path))
	for _, root := range roots {
		if dir == trailers.Dir(root) {
			return true
		}
	}
	return false
}
