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

// Package search answers the library search's descriptions (the library
// search design, 2026-12-31, section 4) in the recommend agent, which holds
// the catalog and asks the embedding model. It keeps a vector of each title's
// plot in one object a kind, and the index in memory.
package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jonboulle/clockwork"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
	"github.com/mediactl/clustarr/pkg/recommend/content/vectors"
	"github.com/mediactl/clustarr/pkg/recommend/search"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/version"
)

const (
	// refreshEvery is how often the catalog is read for what changed.
	refreshEvery = 5 * time.Minute
	// embedChunk is how many plots are asked between two writes of the
	// vectors: a pod stopped during a first pass loses no more than this.
	embedChunk = 160
	// maxObject caps a vectors object read.
	maxObject = 96 << 20
	// queryWait is the longest a search waits for its vector, inside the
	// second its reader waits; words alone answer then.
	queryWait = 700 * time.Millisecond
	// vectorWords is the shortest search, in words, given a vector. A word or
	// two is a name or a theme, which words find, and a vector always answers
	// something.
	vectorWords = 3
	// maxQuery is the longest search read, in bytes, and maxTitles the most
	// titles answered.
	maxQuery  = 512
	maxTitles = 100
)

// The modes of the recommend agent's --content-search.
const (
	ModeOff     = "off"
	ModeWords   = "words"
	ModeVectors = "vectors"
)

// KindVectors is the events.ObjectMetaKeyKind of the objects.
const KindVectors = "search-vectors"

// The values of clustarr_recommend_searches_total's label.
const (
	byBoth   = "both"
	byWords  = "words"
	byFailed = "failed"
)

var errNotReady = errors.New("recommend search: the catalog is not read yet")

// Embedder makes plots' vectors and a search's. It is an *embed.Client.
type Embedder interface {
	Vectors(ctx context.Context, cards []string) ([][]float32, error)
	Query(ctx context.Context, text string) ([]float32, error)
}

// Catalog is the titles; a *profile.Loader.
type Catalog interface {
	Titles(ctx context.Context, now time.Time) ([]recommend.Title, error)
}

// Searcher answers searches over the server's titles.
type Searcher struct {
	Catalog Catalog
	// Store is events.BucketRecommendModels.
	Store events.ObjectStore
	// Embed and Model are the embedding model's; with no Embed, titles are
	// found by words alone and nothing is stored.
	Embed Embedder
	Model string
	Clock clockwork.Clock

	index atomic.Pointer[search.Index]
	// held are the vectors as stored, by kind. Run alone uses it.
	held map[recommend.Kind]*vectors.Set
}

// Run keeps the index until ctx ends.
func (s *Searcher) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.agent")
	for {
		if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend search: the index is not whole; trying again", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.Clock.After(refreshEvery):
		}
	}
}

// Refresh reads the catalog and makes the index anew: at once with the vectors
// there are, and again when the missing ones are made. Its error says what is
// missing; the index stands without it.
func (s *Searcher) Refresh(ctx context.Context) (err error) {
	ctx, span := tracing.Start(ctx, "recommend.search.refresh")
	defer func() { tracing.RecordError(span, err); span.End() }()
	all, err := s.Catalog.Titles(ctx, s.Clock.Now())
	if err != nil {
		return fmt.Errorf("the catalog: %w", err)
	}
	var titles []recommend.Title
	for _, t := range all {
		if t.OnServer && t.Name != "" {
			titles = append(titles, t)
		}
	}
	if s.Embed == nil {
		s.index.Store(search.New(titles, nil))
		return nil
	}
	found := map[int][]float32{}
	var passes []*pass
	for _, kind := range []recommend.Kind{recommend.KindMovie, recommend.KindSeries} {
		p, perr := s.pass(ctx, kind, titles, found)
		if perr != nil {
			err = errors.Join(err, perr)
			continue
		}
		passes = append(passes, p)
	}
	s.index.Store(search.New(titles, found))
	for _, p := range passes {
		if len(p.missing) == 0 && len(p.set(found).IDs) == p.stood {
			continue
		}
		if perr := s.embed(ctx, p, found); perr != nil {
			err = errors.Join(err, perr)
		}
		s.index.Store(search.New(titles, found))
	}
	return err
}

// pass is one kind's titles and what of their vectors is to be made.
type pass struct {
	kind    recommend.Kind
	encoder string
	// at are the titles' positions, by ascending id, and ids, texts and
	// digests theirs.
	at      []int
	ids     []int32
	texts   []string
	digests [][32]byte
	// missing are positions in at; stood is how many the object held.
	missing []int
	stood   int
}

// set is what of found is the kind's, as it is stored.
func (p *pass) set(found map[int][]float32) *vectors.Set {
	set := &vectors.Set{Encoder: p.encoder}
	for i, at := range p.at {
		if v, ok := found[at]; ok {
			set.IDs = append(set.IDs, p.ids[i])
			set.Digests = append(set.Digests, p.digests[i])
			set.Vectors = append(set.Vectors, v)
		}
	}
	return set
}

// pass reads kind's vectors into found and says what is missing.
func (s *Searcher) pass(ctx context.Context, kind recommend.Kind, titles []recommend.Title, found map[int][]float32) (*pass, error) {
	p := &pass{kind: kind, encoder: s.Model + "/plot" + strconv.Itoa(card.PlotVersion)}
	byID := map[int32]int{}
	for i, t := range titles {
		if id := int32(t.TmdbID); t.Kind == kind && id > 0 && int64(id) == t.TmdbID && card.Plot(t) != "" { //nolint:gosec // checked
			if _, twice := byID[id]; !twice {
				byID[id] = i
				p.ids = append(p.ids, id)
			}
		}
	}
	slices.Sort(p.ids)
	for _, id := range p.ids {
		text := card.Plot(titles[byID[id]])
		p.at = append(p.at, byID[id])
		p.texts = append(p.texts, text)
		p.digests = append(p.digests, card.Digest(p.encoder, text))
	}
	standing, err := s.standing(ctx, kind)
	if err != nil {
		return nil, err
	}
	if standing != nil {
		p.stood = len(standing.IDs)
	}
	missing, have := vectors.Missing(standing, p.digests)
	p.missing = missing
	for i, v := range have {
		found[p.at[i]] = v
	}
	return p, nil
}

// embed makes what p misses, and stores the kind's vectors as they come.
func (s *Searcher) embed(ctx context.Context, p *pass, found map[int][]float32) error {
	if len(p.missing) == 0 {
		return s.keep(ctx, p.kind, p.set(found)) // titles left
	}
	for start := 0; start < len(p.missing); start += embedChunk {
		chunk := p.missing[start:min(start+embedChunk, len(p.missing))]
		texts := make([]string, len(chunk))
		for i, m := range chunk {
			texts[i] = p.texts[m]
		}
		made, embedErr := s.Embed.Vectors(ctx, texts)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		made = append(made, make([][]float32, max(0, len(chunk)-len(made)))...)
		for i, m := range chunk {
			if made[i] == nil {
				continue
			}
			// A server that answers another length under the same name is
			// another model: what is held is dropped and made again.
			for _, at := range p.at {
				if v := found[at]; v != nil && len(v) != len(made[i]) {
					delete(found, at)
				}
			}
			found[p.at[m]] = made[i]
		}
		if slices.ContainsFunc(made, func(v []float32) bool { return v != nil }) {
			if err := s.keep(ctx, p.kind, p.set(found)); err != nil {
				return err
			}
		}
		if embedErr != nil {
			return embedErr
		}
	}
	return nil
}

// standing is kind's stored vectors, nil with none or with an object that
// fails its checks, whose plots are embedded again.
func (s *Searcher) standing(ctx context.Context, kind recommend.Kind) (*vectors.Set, error) {
	if set, ok := s.held[kind]; ok {
		return set, nil
	}
	_, body, err := s.Store.Get(ctx, train.SearchObject(kind))
	switch {
	case errors.Is(err, events.ErrObjectNotFound):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("the search vectors: %w", err)
	}
	defer func() { _ = body.Close() }()
	set, err := vectors.Load(body, maxObject)
	if err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "recommend search: the stored vectors are not read; every plot is embedded again", "err", err)
		return nil, nil
	}
	s.hold(kind, set)
	return set, nil
}

func (s *Searcher) hold(kind recommend.Kind, set *vectors.Set) {
	if s.held == nil {
		s.held = map[recommend.Kind]*vectors.Set{}
	}
	s.held[kind] = set
}

// keep stores kind's vectors. None is not stored: the file has no such form.
func (s *Searcher) keep(ctx context.Context, kind recommend.Kind, set *vectors.Set) error {
	if len(set.IDs) == 0 {
		return nil
	}
	var b bytes.Buffer
	if err := set.Write(&b); err != nil {
		return fmt.Errorf("write the search vectors: %w", err)
	}
	if _, err := s.Store.Put(ctx, train.SearchObject(kind), &b, events.ObjectMeta{Metadata: map[string]string{
		events.ObjectMetaKeyVersion:   events.RecommendModelsMetaVersion,
		events.ObjectMetaKeyKind:      KindVectors,
		events.ObjectMetaKeyWrittenBy: "agent-recommend@" + version.String(),
	}}); err != nil {
		return fmt.Errorf("put the search vectors: %w", err)
	}
	s.hold(kind, set)
	return nil
}

// Search answers a description. Its text is in no log line, span or error.
func (s *Searcher) Search(ctx context.Context, req schema.RecommendSearchRequest) (schema.RecommendSearchResponse, error) {
	index := s.index.Load()
	if index == nil {
		metrics.RecommendSearchesTotal.WithLabelValues(byFailed).Inc()
		return schema.RecommendSearchResponse{}, errNotReady
	}
	query := strings.ToValidUTF8(req.Query[:min(len(req.Query), maxQuery)], "")
	by := byWords
	var vector []float32
	if s.Embed != nil && search.Words(query) >= vectorWords {
		wait, cancel := context.WithTimeout(ctx, queryWait)
		v, err := s.Embed.Query(wait, query)
		cancel()
		if err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend search: the embedding model did not answer; words alone do", "err", err)
		} else {
			vector, by = v, byBoth
		}
	}
	out := schema.RecommendSearchResponse{}
	for _, t := range index.Find(query, vector, req.Kind, max(0, min(req.Limit, maxTitles))) {
		out.Titles = append(out.Titles, schema.RecommendSearchTitle{Kind: t.Kind, Name: t.Name})
	}
	metrics.RecommendSearchesTotal.WithLabelValues(by).Inc()
	return out, nil
}

// Serve answers events.RPCRecommendSearch until ctx ends.
func (s *Searcher) Serve(ctx context.Context, bus events.Requester) error {
	stop, err := bus.Serve(events.RPCRecommendSearch, events.QueueGroupRecommend, func(ctx context.Context, data []byte) ([]byte, error) {
		ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.agent"), "recommend.search.serve")
		defer span.End()
		var req schema.RecommendSearchRequest
		if err := json.Unmarshal(data, &req); err != nil {
			// The decoder's error may quote the request.
			return nil, errors.New("recommend search: the request is not read")
		}
		resp, err := s.Search(ctx, req)
		if err != nil {
			tracing.RecordError(span, err)
			return nil, err
		}
		return json.Marshal(resp)
	})
	if err != nil {
		return fmt.Errorf("recommend search: serve: %w", err)
	}
	defer stop()
	<-ctx.Done()
	return nil
}
