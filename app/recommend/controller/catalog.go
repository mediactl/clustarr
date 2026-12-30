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

package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/metadata/extended"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/topics"
)

// CatalogEvery is the catalog pass's default period, and catalogFirstAfter
// its first pass's delay after the lease is won.
const (
	CatalogEvery      = 10 * time.Minute
	catalogFirstAfter = 90 * time.Second
	// maxCast is how many of an extended document's roles a title keeps.
	maxCast = 8
)

// Catalog writes every Movie and Series of the library as the recommend
// agent reads it (the recommender design, 2026-12-16, §3, §6): a
// recommend.Title in clustarr-recommend-catalog under recommend.CatalogKey,
// since an agent cannot read the library. It is the bucket's only writer.
//
// The pass reads the library from the manager's cache, each item's
// extended document for its people and similar titles, and the Placer for
// its Plex section. It writes only what changed and deletes the entries of
// items that are gone; it reads the bucket once.
type Catalog struct {
	// Reader is the manager's cache (Movies and Series).
	Reader    client.Reader
	Namespace string
	// Extended is clustarr-metadata-extended; Catalog is the bucket the
	// pass writes.
	Extended events.KV
	Catalog  events.KV
	// Placer finds the Plex section of each title.
	Placer *collection.Placer
	// Every is the pass's period (CatalogEvery when zero).
	Every time.Duration
	Clock func() time.Time

	// walked is set once a pass of this process has been through the whole
	// library (Ready).
	walked atomic.Bool
	// arrived is the newest AddedAt, in Unix nanoseconds, of an on-server
	// title the last pass wrote; zero before the first pass.
	arrived atomic.Int64
	// index is what the last complete pass found on the server: a pass
	// that read every title and failed none replaces it, one that failed
	// part way leaves the one before (Indexed, Place, Liked).
	index atomic.Pointer[catalogIndex]
	// shrunk counts the passes in a row whose index was refused for
	// holding under half the titles of the one that stands.
	shrunk atomic.Int32
}

// shrunkPasses is how many passes in a row may find under half the titles
// the index holds before the index is replaced all the same: a server that
// lost a library has lost it, one that is starting has not.
const shrunkPasses = 3

// catalogIndex is every on-server title of one complete pass, by TitleID.
type catalogIndex struct {
	titles map[string]indexedTitle
	// unplaced are the titles whose read failed in the pass and that no
	// earlier pass placed: whether they are on the server, and where, is
	// not known.
	unplaced map[string]bool
	// liked remembers Liked's answers: the index never changes, and the
	// keeper asks the same of it for every person at every keeping.
	likedMu sync.Mutex
	liked   map[string]int
}

// indexedTitle is what the keeper asks of a title: where it is, what kind,
// and what it is about.
type indexedTitle struct {
	section  string
	kind     recommend.Kind
	genres   []string
	keywords []string
}

// Indexed says a complete pass of this process has been through the
// library, so Place and Liked answer from the whole of it. Until then the
// keeper neither makes nor deletes a person's collection: evidence read
// from no index, or half of one, reads as none, and a manager restart
// would delete everyone's.
func (c *Catalog) Indexed() bool { return c.index.Load() != nil }

// Place is the Plex section and kind of the on-server title id, as the
// last complete pass saw it; false for a title not on the server, or none.
func (c *Catalog) Place(id string) (string, recommend.Kind, bool) {
	idx := c.index.Load()
	if idx == nil {
		return "", "", false
	}
	t, ok := idx.titles[id]
	return t.section, t.kind, ok
}

// Liked is how many on-server titles of section and kind match at least
// one of likes (topics.Matching on their genres and keywords).
func (c *Catalog) Liked(section string, kind recommend.Kind, likes []string) int {
	idx := c.index.Load()
	if idx == nil || len(likes) == 0 {
		return 0
	}
	key := section + "\x00" + string(kind) + "\x00" + strings.Join(likes, "\x00")
	idx.likedMu.Lock()
	n, ok := idx.liked[key]
	idx.likedMu.Unlock()
	if ok {
		return n
	}
	for _, t := range idx.titles {
		if t.section == section && t.kind == kind && len(topics.Matching(likes, t.genres, t.keywords)) > 0 {
			n++
		}
	}
	idx.likedMu.Lock()
	if idx.liked == nil {
		idx.liked = map[string]int{}
	}
	idx.liked[key] = n
	idx.likedMu.Unlock()
	return n
}

// Unplaced says the last pass could not read the title id and no earlier
// pass had placed it: it may be on the server, and a person it is evidence
// for is not said to have none.
func (c *Catalog) Unplaced(id string) bool {
	idx := c.index.Load()
	return idx != nil && idx.unplaced[id]
}

// Arrived is when the newest title on the server arrived, as the last pass
// saw it; zero when no pass has been through the library (Due.Arrived).
func (c *Catalog) Arrived() time.Time {
	n := c.arrived.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

// Ready is whether a pass of this process has been through the whole
// library: until then the bucket may hold a part of it (a first start
// holds none), and a turn chosen from it would be chosen from that part.
// talos, 2026-12-16: the first turn was published two minutes after the
// manager started, when the first pass had written 435 of 1,490 movies.
func (c *Catalog) Ready() bool { return c.walked.Load() }

// Run passes every Every until ctx ends, the first catalogFirstAfter after
// it starts. A pass that fails is logged and the next is still Every later.
func (c *Catalog) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.controller")
	every := c.Every
	if every <= 0 {
		every = CatalogEvery
	}
	t := time.NewTimer(catalogFirstAfter)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if err := c.Once(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: the catalog pass failed", "err", err)
		}
		t.Reset(every)
	}
}

// Once is one pass.
func (c *Catalog) Once(ctx context.Context) (err error) {
	ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.controller"), "recommend.catalog.Once")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	have, err := c.have(ctx)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	var wrote, same int
	var newest time.Time
	var errs []error
	// failed are the TitleIDs of the titles whose read failed this pass
	// ("" for one that failed before its id was known).
	var failed []string
	indexed := map[string]indexedTitle{}
	write := func(t recommend.Title) {
		if t.OnServer {
			indexed[t.ID] = indexedTitle{section: t.Section, kind: t.Kind, genres: t.Genres, keywords: t.Keywords}
		}
		if t.OnServer && t.AddedAt.After(newest) {
			newest = t.AddedAt
		}
		key := recommend.CatalogKey(t.Kind, t.TmdbID)
		want[key] = true
		b, err := json.Marshal(t)
		if err != nil {
			errs = append(errs, err)
			return
		}
		if old, ok := have[key]; ok && bytes.Equal(old, b) {
			same++
			return
		}
		if _, err := c.Catalog.Put(ctx, key, b); err != nil {
			errs = append(errs, fmt.Errorf("the catalog entry %s: %w", key, err))
			return
		}
		wrote++
	}

	var movies catalogv1.MovieList
	if err := c.Reader.List(ctx, &movies, client.InNamespace(c.Namespace)); err != nil {
		return fmt.Errorf("recommend: Movies: %w", err)
	}
	var nMovies, nSeries int
	for i := range movies.Items {
		m := &movies.Items[i]
		if m.DeletionTimestamp != nil {
			continue
		}
		t, ok, err := c.movie(ctx, m)
		if err != nil {
			errs = append(errs, err)
			failed = append(failed, t.ID)
			continue
		}
		if ok {
			nMovies++
			write(t)
		}
	}
	var series catalogv1.SeriesList
	if err := c.Reader.List(ctx, &series, client.InNamespace(c.Namespace)); err != nil {
		return fmt.Errorf("recommend: Series: %w", err)
	}
	for i := range series.Items {
		s := &series.Items[i]
		if s.DeletionTimestamp != nil {
			continue
		}
		t, ok, err := c.series(ctx, s)
		if err != nil {
			errs = append(errs, err)
			failed = append(failed, t.ID)
			continue
		}
		if ok {
			nSeries++
			write(t)
		}
	}
	// An item whose read failed this pass keeps its entry: only a key the
	// library no longer holds is deleted, and only when every read worked.
	var deleted int
	if len(errs) == 0 {
		for key := range have {
			if want[key] {
				continue
			}
			if err := c.Catalog.Delete(ctx, key); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
				errs = append(errs, fmt.Errorf("delete the catalog entry %s: %w", key, err))
				continue
			}
			deleted++
		}
	}
	// Every title was read, whatever a write or a read of one failed: a
	// title that fails every pass does not hold every turn back.
	c.walked.Store(true)
	c.storeIndex(ctx, indexed, failed, nMovies+nSeries+len(failed))
	if !newest.IsZero() {
		c.arrived.Store(newest.UnixNano())
	}
	metrics.RecommendCatalogTitles.WithLabelValues(string(recommend.KindMovie)).Set(float64(nMovies))
	metrics.RecommendCatalogTitles.WithLabelValues(string(recommend.KindSeries)).Set(float64(nSeries))
	logging.FromContext(ctx).InfoContext(ctx, "recommend: catalog pass", "movies", nMovies, "series", nSeries,
		"written", wrote, "unchanged", same, "deleted", deleted)
	return errors.Join(errs...)
}

// maxIndexFailures is how many titles of listed may fail to be read in a
// pass that still replaces the index: the larger of 3 and one in a hundred.
// More is an outage (Plex down during a roll), and the previous index
// stands.
func maxIndexFailures(listed int) int {
	return max(3, listed/100)
}

// storeIndex replaces the index with what this pass found, when the pass
// listed the library and few titles failed; a title that failed keeps the
// entry the previous index had for it, and with none is unplaced: where it
// is, is not known, and the keeper does not count it as no evidence (the
// first pass after a start has no previous index to carry). A pass with
// more failures leaves the previous index, and so does one where a title
// failed before its id was known and no index stands: whose evidence that
// title is cannot be said.
//
// A pass that found no title on the server makes no index, and one that
// found under half of what the index holds is refused shrunkPasses-1 times
// running: Plex answers "no section holds it" for every title while it
// starts, and an index of that would read as nobody having evidence, so
// every person's collection would be deleted.
func (c *Catalog) storeIndex(ctx context.Context, indexed map[string]indexedTitle, failed []string, listed int) {
	if len(failed) > maxIndexFailures(listed) {
		logging.FromContext(ctx).WarnContext(ctx, "recommend: the catalog index was not replaced: too many titles failed",
			"failed", len(failed), "allowed", maxIndexFailures(listed), "titles", listed)
		return
	}
	prev := c.index.Load()
	unplaced := map[string]bool{}
	for _, id := range failed {
		if id == "" {
			if prev == nil {
				logging.FromContext(ctx).WarnContext(ctx, "recommend: no catalog index yet: a title failed before its id was read",
					"failed", len(failed), "titles", listed)
				return
			}
			continue
		}
		if prev != nil {
			if t, ok := prev.titles[id]; ok {
				indexed[id] = t
				continue
			}
			if !prev.unplaced[id] {
				// The index stood through passes that read the title, and
				// it was not on the server then.
				continue
			}
		}
		unplaced[id] = true
	}
	if len(indexed) == 0 {
		logging.FromContext(ctx).WarnContext(ctx, "recommend: the catalog index was not replaced: no title is on the server", "titles", listed)
		return
	}
	if prev != nil && len(indexed)*2 < len(prev.titles) {
		if n := c.shrunk.Add(1); n < shrunkPasses {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: the catalog index was not replaced: under half its titles are on the server",
				"onServer", len(indexed), "indexed", len(prev.titles), "passes", n)
			return
		}
	}
	c.shrunk.Store(0)
	if len(unplaced) > 0 {
		logging.FromContext(ctx).InfoContext(ctx, "recommend: the catalog index holds titles it could not place", "unplaced", len(unplaced))
	}
	c.index.Store(&catalogIndex{titles: indexed, unplaced: unplaced})
}

// have is the bucket's entries by key, read once.
func (c *Catalog) have(ctx context.Context) (map[string][]byte, error) {
	entries, err := c.Catalog.Entries(ctx)
	if err != nil {
		return nil, fmt.Errorf("recommend: read the catalog: %w", err)
	}
	out := make(map[string][]byte, len(entries))
	for _, e := range entries {
		out[e.Key] = e.Value
	}
	return out, nil
}

// movie is m as a Title; false for a movie with no TMDB id.
func (c *Catalog) movie(ctx context.Context, m *catalogv1.Movie) (recommend.Title, bool, error) {
	md := m.Status.Metadata
	tmdb := m.Spec.TmdbID
	if tmdb == 0 && md != nil {
		tmdb, _ = strconv.ParseInt(md.ExternalIDs["tmdb"], 10, 64)
	}
	if tmdb <= 0 {
		return recommend.Title{}, false, nil
	}
	t := recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, tmdb), Kind: recommend.KindMovie, TmdbID: tmdb,
		Title: m.Name, Name: m.Name,
	}
	if md != nil {
		t.Title = firstOf(md.Title, m.Name)
		t.Year = md.Year
		t.ImdbID = md.ExternalIDs["imdb"]
		t.Genres = md.Genres
		t.Keywords = md.Keywords
		t.Runtime = md.RuntimeMinutes
		t.Certification = md.Certification
		t.Language = firstOf(md.OriginalLanguage, md.Language)
		t.Countries = md.Countries
		t.Summary = md.Overview
		t.Tagline = md.Tagline
		t.Rating, t.Votes = ratingOf(md.Ratings)
		if md.Collection != nil {
			t.Franchise = md.Collection.Name
		}
	}
	doc, err := c.doc(ctx, commonv1.MediaKindMovie, m.UID)
	if err != nil {
		return t, false, err
	}
	fill(&t, doc)
	shelf, err := c.Placer.Place(ctx, m)
	if err != nil {
		return t, false, fmt.Errorf("recommend: %w", err)
	}
	t.Section = shelf.Section
	t.OnServer = m.Status.HasFile && shelf.Section != ""
	if t.OnServer {
		t.AddedAt = addedAt(m.CreationTimestamp.Time, m.Status.AvailableAt)
		if q := m.Status.FileQuality; q != nil && q.Resolution > 0 {
			t.Resolution = strconv.Itoa(int(q.Resolution)) + "p"
		}
		t.Audio = m.Status.FileAudioLanguages
	}
	return t, true, nil
}

// series is s as a Title; false for a series with no TMDB id. A series is
// keyed by TheTVDB in the library; its TMDB id is in status.metadata.
func (c *Catalog) series(ctx context.Context, s *catalogv1.Series) (recommend.Title, bool, error) {
	md := s.Status.Metadata
	if md == nil {
		return recommend.Title{}, false, nil
	}
	tmdb, _ := strconv.ParseInt(md.ExternalIDs["tmdb"], 10, 64)
	if tmdb <= 0 {
		return recommend.Title{}, false, nil
	}
	t := recommend.Title{
		ID: recommend.TitleID(recommend.KindSeries, tmdb), Kind: recommend.KindSeries, TmdbID: tmdb,
		Title: firstOf(md.Title, s.Name), Name: s.Name, Year: md.Year,
		ImdbID: md.ExternalIDs["imdb"], Genres: md.Genres, Keywords: md.Keywords, Runtime: md.RuntimeMinutes,
		Certification: md.Certification, Language: firstOf(md.OriginalLanguage, md.Language),
		Summary: md.Overview, Tagline: md.Tagline,
		Status: string(md.Status),
	}
	t.TvdbID, _ = strconv.ParseInt(md.ExternalIDs["tvdb"], 10, 64)
	t.Rating, t.Votes = ratingOf(md.Ratings)
	doc, err := c.doc(ctx, commonv1.MediaKindSeries, s.UID)
	if err != nil {
		return t, false, err
	}
	fill(&t, doc)
	shelf, err := c.Placer.Place(ctx, s)
	if err != nil {
		return t, false, fmt.Errorf("recommend: %w", err)
	}
	t.Section = shelf.Section
	t.OnServer = s.Status.EpisodeFileCount > 0 && shelf.Section != ""
	if t.OnServer {
		t.AddedAt = addedAt(s.CreationTimestamp.Time, nil)
		t.Episodes = s.Status.EpisodeFileCount
		for _, se := range s.Status.Seasons {
			if se.Number > 0 && se.EpisodeFileCount > 0 {
				t.Seasons++
			}
		}
	}
	return t, true, nil
}

// doc is the item's extended document; an empty one while it is not
// written yet.
func (c *Catalog) doc(ctx context.Context, kind commonv1.MediaKind, uid types.UID) (extended.Doc, error) {
	e, err := c.Extended.Get(ctx, extended.Key(kind, uid))
	if errors.Is(err, events.ErrKeyNotFound) {
		return extended.Doc{}, nil
	}
	if err != nil {
		return extended.Doc{}, fmt.Errorf("recommend: the extended document of %s: %w", uid, err)
	}
	d, err := extended.Decode(e.Value)
	if err != nil {
		return extended.Doc{}, nil //nolint:nilerr // an undecodable document reads as none
	}
	return d, nil
}

// fill adds a document's directors, cast and similar titles.
func fill(t *recommend.Title, d extended.Doc) {
	for _, p := range d.Director {
		t.Directors = append(t.Directors, p.Name)
	}
	for i, p := range d.Role {
		if i == maxCast {
			break
		}
		t.Cast = append(t.Cast, p.Name)
	}
	for _, s := range d.Similar {
		if id := recommend.TitleID(t.Kind, s.TmdbID); id != "" {
			t.Similar = append(t.Similar, id)
		}
	}
}

// ratingOf is the TMDB community rating, 0 to 10, and its votes.
func ratingOf(rs []catalogv1.Rating) (float64, int64) {
	for _, r := range rs {
		if r.Source == catalogv1.RatingSourceTMDB {
			return float64(r.ValueCentis) / 100, int64(r.Votes)
		}
	}
	return 0, 0
}

// addedAt is when the copy arrived: the movie's availability, else the
// item's creation.
func addedAt(created time.Time, available *metav1.Time) time.Time {
	if available != nil && !available.IsZero() {
		return available.UTC()
	}
	return created.UTC()
}

func firstOf(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
