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

// Package media is clustarr-media, the recommender's MCP server (the
// recommender design, 2026-12-16, §6): one read-only server, on the
// official Go SDK, bound to one person when it is made. It offers the
// library and the person's taste as resources, five tools for what only the
// model can think to ask, and the prompt that assembles a turn's session.
// It writes nothing (§6.6).
package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// GatewayTTL is how long a title's provider document is kept (§6.4).
const GatewayTTL = 24 * time.Hour

// ErrBusy is the metadata gateway too busy to answer, or a provider
// throttled: the tool answers "try later" and the turn goes on (§12).
var ErrBusy = errors.New("media: the metadata gateway is busy")

// Gateway is what the server reads of a provider for a title the library
// lacks: the metadata gateway's lookup and search. A title's id is its
// TitleID, so a series is asked for by TMDB id and the implementation maps
// it to TheTVDB's.
type Gateway interface {
	// Title is the provider's document for the title, in the catalog's
	// shape, with OnServer unset.
	Title(ctx context.Context, kind recommend.Kind, tmdb int64) (recommend.Title, error)
	// Similar are the titles the provider lists beside it, in its order,
	// with the title and year the provider gives.
	Similar(ctx context.Context, kind recommend.Kind, tmdb int64) ([]recommend.Title, error)
	// Search are the provider's hits for a name, thin: id, title, year.
	Search(ctx context.Context, kind recommend.Kind, query string, year int32) ([]recommend.Title, error)
}

// Requester is the bus's request half.
type Requester interface {
	Request(ctx context.Context, subject string, in, out any) error
}

// BusGateway is a Gateway over the metadata gateway's RPC
// (clustarr.rpc.catalog.metadata.<lookup|search|resolve>). It keeps a
// title's document for GatewayTTL. The gateway paces and caches the
// providers; this adds no limiter.
type BusGateway struct {
	Bus     Requester
	Timeout time.Duration
	Clock   func() time.Time

	mu    sync.Mutex
	cache map[string]cachedDoc
}

type cachedDoc struct {
	title   recommend.Title
	similar []recommend.Title
	at      time.Time
}

func (g *BusGateway) now() time.Time {
	if g.Clock != nil {
		return g.Clock()
	}
	return time.Now()
}

func (g *BusGateway) request(ctx context.Context, subject string, req schema.MetadataRequest) (schema.MetadataResponse, error) {
	var resp schema.MetadataResponse
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := g.Bus.Request(ctx, subject, req, &resp); err != nil {
		if errors.Is(err, events.ErrResponderBusy) {
			return resp, ErrBusy
		}
		return resp, events.DescribeRequestError(subject, err)
	}
	if resp.Busy {
		return resp, ErrBusy
	}
	if resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

func mediaKind(k recommend.Kind) commonv1.MediaKind {
	if k == recommend.KindSeries {
		return commonv1.MediaKindSeries
	}
	return commonv1.MediaKindMovie
}

// doc is the title's document and similar titles, cached.
func (g *BusGateway) doc(ctx context.Context, kind recommend.Kind, tmdb int64) (cachedDoc, error) {
	key := recommend.CatalogKey(kind, tmdb)
	g.mu.Lock()
	c, ok := g.cache[key]
	g.mu.Unlock()
	if ok && g.now().Sub(c.at) < GatewayTTL {
		return c, nil
	}
	ids := map[string]string{metadata.KeyTMDB: strconv.FormatInt(tmdb, 10)}
	if kind == recommend.KindSeries {
		r, err := g.request(ctx, events.RPCMetadataResolve, schema.MetadataRequest{Kind: commonv1.MediaKindSeries, IDs: ids})
		if err != nil {
			return cachedDoc{}, err
		}
		tvdb := r.IDs[metadata.KeyTVDB]
		if tvdb == "" {
			return cachedDoc{}, fmt.Errorf("the provider has no TheTVDB id for %s", recommend.TitleID(kind, tmdb))
		}
		ids = map[string]string{metadata.KeyTVDB: tvdb}
	}
	resp, err := g.request(ctx, events.RPCMetadataLookup, schema.MetadataRequest{Kind: mediaKind(kind), IDs: ids})
	if err != nil {
		return cachedDoc{}, err
	}
	var d cachedDoc
	switch kind {
	case recommend.KindSeries:
		var s metadata.Series
		if err := jsonUnmarshal(resp.Result, &s); err != nil {
			return cachedDoc{}, err
		}
		d.title = seriesTitle(s, tmdb)
		d.similar = similarOf(kind, s.Similar)
	default:
		var m metadata.Movie
		if err := jsonUnmarshal(resp.Result, &m); err != nil {
			return cachedDoc{}, err
		}
		d.title = movieTitle(m, tmdb)
		d.similar = similarOf(kind, m.Similar)
	}
	for _, s := range d.similar {
		d.title.Similar = append(d.title.Similar, s.ID)
	}
	d.at = g.now()
	g.mu.Lock()
	if g.cache == nil {
		g.cache = map[string]cachedDoc{}
	}
	g.cache[key] = d
	g.mu.Unlock()
	return d, nil
}

// Title implements Gateway.
func (g *BusGateway) Title(ctx context.Context, kind recommend.Kind, tmdb int64) (recommend.Title, error) {
	d, err := g.doc(ctx, kind, tmdb)
	return d.title, err
}

// Similar implements Gateway.
func (g *BusGateway) Similar(ctx context.Context, kind recommend.Kind, tmdb int64) ([]recommend.Title, error) {
	d, err := g.doc(ctx, kind, tmdb)
	return d.similar, err
}

// Search implements Gateway.
func (g *BusGateway) Search(ctx context.Context, kind recommend.Kind, query string, year int32) ([]recommend.Title, error) {
	resp, err := g.request(ctx, events.RPCMetadataSearch, schema.MetadataRequest{Kind: mediaKind(kind), Text: query, Year: year})
	if err != nil {
		return nil, err
	}
	var out []recommend.Title
	for _, raw := range resp.Results {
		var h metadata.SearchHit
		if jsonUnmarshal(raw, &h) != nil {
			continue
		}
		tmdb, _ := strconv.ParseInt(h.IDs[metadata.KeyTMDB], 10, 64)
		id := recommend.TitleID(kind, tmdb)
		if id == "" {
			continue
		}
		out = append(out, recommend.Title{ID: id, Kind: kind, TmdbID: tmdb, Title: h.Title, Year: h.Year, Poster: h.Poster})
	}
	return out, nil
}

func similarOf(kind recommend.Kind, refs []metadata.SimilarRef) []recommend.Title {
	var out []recommend.Title
	for _, r := range refs {
		tmdb, _ := strconv.ParseInt(r.IDs[metadata.KeyTMDB], 10, 64)
		if id := recommend.TitleID(kind, tmdb); id != "" {
			out = append(out, recommend.Title{ID: id, Kind: kind, TmdbID: tmdb, Title: r.Title, Year: r.Year, Poster: r.Poster})
		}
	}
	return out
}

func peopleOf(ps []metadata.Person) (directors, cast []string) {
	for _, p := range ps {
		switch p.Kind {
		case metadata.PersonDirector:
			directors = append(directors, p.Name)
		case metadata.PersonCast:
			if len(cast) < 8 {
				cast = append(cast, p.Name)
			}
		}
	}
	return directors, cast
}

func ratingOf(rs metadata.Ratings) (float64, int64) {
	if r, ok := rs[metadata.RatingSourceTMDB]; ok {
		return float64(r.ValueCentis) / 100, int64(r.Votes)
	}
	return 0, 0
}

func movieTitle(m metadata.Movie, tmdb int64) recommend.Title {
	t := recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, tmdb), Kind: recommend.KindMovie, TmdbID: tmdb,
		ImdbID: m.IDs[metadata.KeyIMDb], Title: m.Title, Year: m.Year,
		Genres: m.Genres, Keywords: m.Keywords, Runtime: m.Runtime, Certification: m.Certification,
		Language: firstNonEmpty(m.OriginalLanguage, m.Language), Countries: m.Countries,
		Summary: m.Overview, Tagline: m.Tagline,
	}
	t.Directors, t.Cast = peopleOf(m.People)
	if m.Collection != nil {
		t.Franchise = m.Collection.Title
	}
	t.Rating, t.Votes = ratingOf(m.Ratings)
	return t
}

func seriesTitle(s metadata.Series, tmdb int64) recommend.Title {
	t := recommend.Title{
		ID: recommend.TitleID(recommend.KindSeries, tmdb), Kind: recommend.KindSeries, TmdbID: tmdb,
		ImdbID: s.IDs[metadata.KeyIMDb], Title: s.Title, Year: s.Year,
		Genres: s.Genres, Keywords: s.Keywords, Runtime: s.Runtime, Certification: s.Certification,
		Language: firstNonEmpty(s.OriginalLanguage, s.Language), Countries: s.Countries,
		Summary: s.Overview, Tagline: s.Tagline, Status: string(s.Status),
	}
	t.TvdbID, _ = strconv.ParseInt(s.IDs[metadata.KeyTVDB], 10, 64)
	t.Directors, t.Cast = peopleOf(s.People)
	t.Rating, t.Votes = ratingOf(s.Ratings)
	return t
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// jsonUnmarshal reads one provider document, which the gateway's answer
// already capped.
func jsonUnmarshal(b []byte, v any) error {
	if len(b) == 0 {
		return errors.New("the provider returned no document")
	}
	return json.Unmarshal(b, v)
}
