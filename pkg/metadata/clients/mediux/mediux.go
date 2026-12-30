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

// Package mediux is a client for MediUX's image sets
// (docs/superpowers/specs/2026-10-22-mediux-image-sets-automation-design.md)
// over its public REST API, https://api.mediux.io (docs.mediux.io/api; the
// whole documentation is one text file at docs.mediux.io/llms-full.txt),
// read on 2026-12-30 and recorded live that day (test/data/metadata/mediux).
// Until then this client spoke the Directus GraphQL endpoint MediUX retired
// when it moved to mediux.io: images.mediux.io stopped resolving on
// 2026-12-07 and no set was chosen for any item from that day to the port.
//
//   - Every route is an anonymous GET: no account, key or token, no query
//     string. A result is under "data"; a failure has "data": null and an
//     "error" with a code.
//   - A title has an id of MediUX's own, and its providers' ids in
//     externalIds. A title is found by a provider's id at
//     /{shows,movies}/{tmdb,tvdb}/<id>, which answers 302 to the title
//     (or 404): the id in that answer is the one every other route takes.
//     It has been the TMDB id for every show and film asked, but the
//     documentation does not say so and this client does not assume it.
//   - /{shows,movies}/<id>/sets lists a title's sets without their images
//     (title, creator, downloadCount); /{shows,movies}/<id>/assets lists
//     its own images of every set (posters, backdrops, logos), each naming
//     its set; /seasons/<id>/assets lists a season's posters and its
//     episodes' titlecards the same way. So a show costs the lookup, two
//     requests and one per season, however many sets it has, where asking
//     set by set (/show-set/<id>, which has everything of one set) would
//     cost one per set. A film's assets include its images in collection
//     sets; /collections/<id>/sets says how often each of those was taken.
//   - An image is an id and its original's extension. It is served from
//     https://img.mediux.io: /assets/jpg/<id>.jpg is a JPEG copy fitted to
//     its slot's box (a poster within 1000x1500),
//     /assets/original/<id>.<extension> the file as uploaded. A logo has
//     no JPEG copy. The copies can be switched off (/config,
//     images.areas.assets.jpg), which this client does not ask about: the
//     artwork fetcher's failure would say so.
//   - MediUX no longer ranks a set; it counts its downloads.
//   - Asking for one URL more than five times in ten seconds is a 429 with
//     Retry-After; a 429 without it is the network edge's, to be waited out
//     for ten minutes at least (RateLimitWait).
//
// The caller owns the rate limiter (Config.Limiter), as every client.
package mediux

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/httpjson"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// DefaultBaseURL is MediUX's API.
const DefaultBaseURL = "https://api.mediux.io"

// DefaultRate and DefaultBurst are the limit a caller should give this
// client with no spec.rateLimit. MediUX publishes one limit, on a URL asked
// again (five times in ten seconds), and asks for low concurrency; this
// client asks for one URL at a time and for none more than twice in an
// answer (a series found by its TheTVDB id is read once for the id and
// once for its sets, the first time only), so a request a second with a
// burst of five is well inside both (a lookup's redirect, which net/http
// follows, is a second request on the one wait, to another URL), and the
// cache in front of it asks for an item once a week at most.
const (
	DefaultRate  rate.Limit = 1
	DefaultBurst int        = 5
)

// RateLimitWait is how long a 429 that names no Retry-After is waited out:
// it comes from the network edge, and MediUX asks for ten minutes at least.
const RateLimitWait = 10 * time.Minute

// Quality is which rendering of an image a set's URLs name.
type Quality string

const (
	// QualityOptimized is MediUX's JPEG copy of an image, fitted to its
	// slot's box.
	QualityOptimized Quality = "optimized"
	// QualityOriginal is the file the creator uploaded.
	QualityOriginal Quality = "original"
)

// Config configures a Client.
type Config struct {
	HTTPClient *http.Client
	// BaseURL is the API's host; DefaultBaseURL when empty.
	BaseURL   string
	Limiter   *rate.Limiter
	UserAgent string
	// Quality is the rendering a set's URLs name; optimized when empty.
	Quality Quality
}

// Client asks MediUX for sets.
type Client struct {
	h       *httpjson.Client
	baseURL string
	quality Quality
}

// New makes a Client. MediUX's public API takes no credentials.
func New(cfg Config) *Client {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	q := cfg.Quality
	if q == "" {
		q = QualityOptimized
	}
	return &Client{
		h:       &httpjson.Client{Provider: "mediux", HTTP: cfg.HTTPClient, Limiter: cfg.Limiter, UserAgent: cfg.UserAgent, MaxBody: 16 << 20},
		baseURL: base, quality: q,
	}
}

// Name is the provider's name.
func (c *Client) Name() string { return "mediux" }

// File is one image of a set: its id, its original's file extension, the
// code of its language ("en") and when it last changed. Its JSON is the
// cache's (mediuxcache), not MediUX's.
type File struct {
	ID        string    `json:"id"`
	Extension string    `json:"extension,omitempty"`
	Language  string    `json:"language,omitempty"`
	Updated   time.Time `json:"updatedAt"`
}

// Creator is a set's maker.
type Creator struct {
	Username string `json:"username"`
}

// ShowSet is one show's set. A set holds one image a slot.
type ShowSet struct {
	ID      string    `json:"id"`
	Title   string    `json:"title,omitempty"`
	Creator Creator   `json:"creator"`
	Created time.Time `json:"createdAt"`
	Updated time.Time `json:"updatedAt"`
	// Downloads is how often the set was taken, MediUX's downloadCount.
	Downloads     int            `json:"downloads,omitempty"`
	Poster        *File          `json:"poster,omitempty"`
	Backdrop      *File          `json:"backdrop,omitempty"`
	Logo          *File          `json:"logo,omitempty"`
	SeasonPosters []SeasonPoster `json:"seasonPosters,omitempty"`
	Titlecards    []Titlecard    `json:"titlecards,omitempty"`
}

// SeasonPoster is a season's poster in a set.
type SeasonPoster struct {
	File
	Season int32 `json:"season"`
}

// Titlecard is an episode's thumbnail in a set.
type Titlecard struct {
	File
	Season  int32 `json:"season"`
	Episode int32 `json:"episode"`
}

// Show is a show as MediUX records it, with its sets.
type Show struct {
	// ID is MediUX's own id of the show, which its routes take.
	ID     string    `json:"id"`
	Title  string    `json:"title,omitempty"`
	TMDBID string    `json:"tmdbID,omitempty"`
	TVDBID string    `json:"tvdbID,omitempty"`
	IMDBID string    `json:"imdbID,omitempty"`
	Sets   []ShowSet `json:"sets,omitempty"`
}

// MovieSet is one film's set, or a collection set's images of one film.
type MovieSet struct {
	ID        string    `json:"id"`
	Title     string    `json:"title,omitempty"`
	Creator   Creator   `json:"creator"`
	Created   time.Time `json:"createdAt"`
	Updated   time.Time `json:"updatedAt"`
	Downloads int       `json:"downloads,omitempty"`
	Poster    *File     `json:"poster,omitempty"`
	Backdrop  *File     `json:"backdrop,omitempty"`
	Logo      *File     `json:"logo,omitempty"`
}

// Movie is a film as MediUX records it, with its sets.
type Movie struct {
	// ID is MediUX's own id of the film, which its routes take.
	ID     string     `json:"id"`
	Title  string     `json:"title,omitempty"`
	TMDBID string     `json:"tmdbID,omitempty"`
	IMDBID string     `json:"imdbID,omitempty"`
	Sets   []MovieSet `json:"sets,omitempty"`
	// CollectionID is MediUX's id of the collection the film belongs to,
	// "" for a film in none.
	CollectionID string `json:"collectionID,omitempty"`
	// CollectionSets are the collection sets' images of this film, one
	// entry per collection set, in the order MediUX lists the images. The
	// film's own routes say whose each is and no more: WithCollection adds
	// a set's title and downloads from the collection's list.
	CollectionSets []MovieSet `json:"collectionSets,omitempty"`
}

// CollectionSet is one collection's set, as the collection's list has it:
// without its images.
type CollectionSet struct {
	ID        string    `json:"id"`
	Title     string    `json:"title,omitempty"`
	Creator   Creator   `json:"creator"`
	Created   time.Time `json:"createdAt"`
	Updated   time.Time `json:"updatedAt"`
	Downloads int       `json:"downloads,omitempty"`
}

// Collection is a collection as MediUX records it, with its sets.
type Collection struct {
	// ID is MediUX's own id of the collection.
	ID   string          `json:"id"`
	Sets []CollectionSet `json:"sets,omitempty"`
}

// WithCollection is m with each of its collection sets given the title,
// dates and downloads col's list has for it; m itself is not changed. A set
// the list does not name stays as the film's images described it.
func (m *Movie) WithCollection(col *Collection) *Movie {
	if m == nil || col == nil || len(m.CollectionSets) == 0 {
		return m
	}
	by := make(map[string]CollectionSet, len(col.Sets))
	for _, s := range col.Sets {
		by[s.ID] = s
	}
	out := *m
	out.CollectionSets = make([]MovieSet, len(m.CollectionSets))
	for i, s := range m.CollectionSets {
		if l, ok := by[s.ID]; ok {
			s.Title, s.Downloads, s.Created, s.Updated = l.Title, l.Downloads, l.Created, l.Updated
			if l.Creator.Username != "" {
				s.Creator = l.Creator
			}
		}
		out.CollectionSets[i] = s
	}
	return &out
}

// The wire's shapes, as recorded on 2026-12-30.

// wireID is an id as MediUX writes one: a number for a title or a set.
type wireID int64

func (i wireID) String() string { return strconv.FormatInt(int64(i), 10) }

type wireUser struct {
	Username string `json:"username"`
}

// wireImage is an image: of a set route, where the slot it fills says what
// it is, or of an assets route, where Set and Creator say whose.
type wireImage struct {
	ID        string    `json:"id"`
	Extension string    `json:"extension"`
	Language  string    `json:"language"`
	UpdatedAt time.Time `json:"updatedAt"`
	Set       *struct {
		Kind string `json:"kind"`
		ID   wireID `json:"id"`
	} `json:"set"`
	Creator *wireUser `json:"creator"`
}

func (i *wireImage) file() *File {
	if i == nil || i.ID == "" {
		return nil
	}
	return &File{ID: i.ID, Extension: strings.ToLower(strings.TrimPrefix(i.Extension, ".")), Language: i.Language, Updated: i.UpdatedAt}
}

// A set's kind, as an image names it.
const (
	wireShowSet       = "showSet"
	wireMovieSet      = "movieSet"
	wireCollectionSet = "collectionSet"
)

// in reports whether the image is of a set of kind, and that set's id. An
// image of no set -- one a creator added by itself -- is of none.
func (i *wireImage) in(kind string) (string, bool) {
	if i.Set == nil || i.Set.Kind != kind || i.Set.ID <= 0 || i.ID == "" {
		return "", false
	}
	return i.Set.ID.String(), true
}

// wireSet is a set as a title's list has it, and the head of a set route.
type wireSet struct {
	ID            wireID    `json:"id"`
	Title         string    `json:"title"`
	Creator       wireUser  `json:"creator"`
	DownloadCount int       `json:"downloadCount"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type wireExternalIDs struct {
	TMDB *string `json:"tmdb"`
	TVDB *string `json:"tvdb"`
	IMDB *string `json:"imdb"`
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

// wireTitle is what this client reads of a show or a film.
type wireTitle struct {
	ID          wireID          `json:"id"`
	Title       string          `json:"title"`
	ExternalIDs wireExternalIDs `json:"externalIds"`
	Seasons     []struct {
		ID     wireID `json:"id"`
		Number int32  `json:"seasonNumber"`
	} `json:"seasons"`
	Collection *struct {
		ID wireID `json:"id"`
	} `json:"collection"`
}

// wireAssets is a show's or a film's own images of every set.
type wireAssets struct {
	Posters   []wireImage `json:"posters"`
	Backdrops []wireImage `json:"backdrops"`
	Logos     []wireImage `json:"logos"`
}

// wireSeasonAssets is a season's images of every set.
type wireSeasonAssets struct {
	Posters  []wireImage `json:"posters"`
	Episodes []struct {
		Number     int32       `json:"episodeNumber"`
		Titlecards []wireImage `json:"titlecards"`
	} `json:"episodes"`
}

// isID reports whether s is an id a route takes: digits. Anything else is
// a 400 from MediUX, and nothing it could have.
func isID(s string) bool {
	if s == "" || len(s) > 18 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// title is the show or film of family ("shows", "movies") that provider
// ("tmdb", "tvdb") numbers key, or ErrNotFound: the lookup route's 302,
// followed.
func (c *Client) title(ctx context.Context, family, provider, key string) (*wireTitle, error) {
	if !isID(key) {
		return nil, fmt.Errorf("mediux: %q is no %s id: %w", key, provider, metadata.ErrNotFound)
	}
	var t wireTitle
	if err := c.get(ctx, "/"+family+"/"+provider+"/"+key, &t); err != nil {
		return nil, err
	}
	if t.ID <= 0 {
		return nil, fmt.Errorf("mediux: %s %s %s: %w: a title with no id", family, provider, key, metadata.ErrDecode)
	}
	return &t, nil
}

// ShowByTVDB is the TMDB id of the show TheTVDB numbers tvdbID, or
// ErrNotFound: for a show MediUX does not have, and for one it has no
// TMDB id for, which ShowSets could not ask for.
func (c *Client) ShowByTVDB(ctx context.Context, tvdbID string) (string, error) {
	ctx, span := tracing.Start(ctx, "metadata.mediux.ShowByTVDB")
	defer span.End()
	t, err := c.title(ctx, "shows", "tvdb", tvdbID)
	if err != nil {
		tracing.RecordError(span, err)
		return "", err
	}
	tmdb := text(t.ExternalIDs.TMDB)
	if tmdb == "" {
		return "", fmt.Errorf("mediux: show %s (tvdb %s) has no TMDB id: %w", t.ID, tvdbID, metadata.ErrNotFound)
	}
	return tmdb, nil
}

// ShowSets is the show tmdbID with every set that has an image, or
// ErrNotFound for a show MediUX does not have or has no set for.
func (c *Client) ShowSets(ctx context.Context, tmdbID string) (*Show, error) {
	ctx, span := tracing.Start(ctx, "metadata.mediux.ShowSets")
	defer span.End()
	show, err := c.showSets(ctx, tmdbID)
	if err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	return show, nil
}

func (c *Client) showSets(ctx context.Context, tmdbID string) (*Show, error) {
	t, err := c.title(ctx, "shows", "tmdb", tmdbID)
	if err != nil {
		return nil, err
	}
	id := t.ID.String()
	var list []wireSet
	if err := c.get(ctx, "/shows/"+id+"/sets", &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		// Its other routes then have only the images of no set.
		return nil, fmt.Errorf("mediux: show %s has no sets: %w", tmdbID, metadata.ErrNotFound)
	}
	sets := newSets(list)
	var own wireAssets
	if err := c.get(ctx, "/shows/"+id+"/assets", &own); err != nil {
		return nil, err
	}
	for i := range own.Posters {
		if s := sets.of(&own.Posters[i], wireShowSet); s != nil && s.Poster == nil {
			s.Poster = own.Posters[i].file()
		}
	}
	for i := range own.Backdrops {
		if s := sets.of(&own.Backdrops[i], wireShowSet); s != nil && s.Backdrop == nil {
			s.Backdrop = own.Backdrops[i].file()
		}
	}
	for i := range own.Logos {
		if s := sets.of(&own.Logos[i], wireShowSet); s != nil && s.Logo == nil {
			s.Logo = own.Logos[i].file()
		}
	}
	for _, season := range t.Seasons {
		if season.ID <= 0 {
			continue
		}
		var a wireSeasonAssets
		err := c.get(ctx, "/seasons/"+season.ID.String()+"/assets", &a)
		switch {
		case isNotFound(err):
			continue // a season MediUX lists and has nothing for
		case err != nil:
			return nil, err
		}
		for i := range a.Posters {
			if s := sets.of(&a.Posters[i], wireShowSet); s != nil {
				s.SeasonPosters = append(s.SeasonPosters, SeasonPoster{File: *a.Posters[i].file(), Season: season.Number})
			}
		}
		for _, ep := range a.Episodes {
			for i := range ep.Titlecards {
				if s := sets.of(&ep.Titlecards[i], wireShowSet); s != nil {
					s.Titlecards = append(s.Titlecards, Titlecard{File: *ep.Titlecards[i].file(), Season: season.Number, Episode: ep.Number})
				}
			}
		}
	}
	show := &Show{
		ID: id, Title: t.Title, TMDBID: text(t.ExternalIDs.TMDB), TVDBID: text(t.ExternalIDs.TVDB), IMDBID: text(t.ExternalIDs.IMDB),
	}
	for _, s := range sets.order {
		if s.Poster != nil || s.Backdrop != nil || s.Logo != nil || len(s.SeasonPosters) > 0 || len(s.Titlecards) > 0 {
			show.Sets = append(show.Sets, *s)
		}
	}
	if len(show.Sets) == 0 {
		return nil, fmt.Errorf("mediux: none of show %s's %d sets has an image: %w", tmdbID, len(list), metadata.ErrNotFound)
	}
	return show, nil
}

// showSets is a show's sets being filled from its images.
type showSets struct {
	by    map[string]*ShowSet
	order []*ShowSet
}

func newSets(list []wireSet) *showSets {
	s := &showSets{by: make(map[string]*ShowSet, len(list))}
	for _, l := range list {
		if l.ID <= 0 {
			continue
		}
		set := &ShowSet{ID: l.ID.String(), Title: l.Title, Creator: Creator{Username: l.Creator.Username}, Created: l.CreatedAt, Updated: l.UpdatedAt, Downloads: l.DownloadCount}
		if _, dup := s.by[set.ID]; !dup {
			s.by[set.ID] = set
			s.order = append(s.order, set)
		}
	}
	return s
}

// of is the set img is an image of, nil for an image of no set of kind. A
// set the list did not name is kept by what its image says of it.
func (s *showSets) of(img *wireImage, kind string) *ShowSet {
	id, ok := img.in(kind)
	if !ok {
		return nil
	}
	if set, ok := s.by[id]; ok {
		return set
	}
	set := &ShowSet{ID: id, Updated: img.UpdatedAt}
	if img.Creator != nil {
		set.Creator.Username = img.Creator.Username
	}
	s.by[id] = set
	s.order = append(s.order, set)
	return set
}

// ShowSet is one show set by id, or ErrNotFound.
func (c *Client) ShowSet(ctx context.Context, id string) (*ShowSet, error) {
	ctx, span := tracing.Start(ctx, "metadata.mediux.ShowSet")
	defer span.End()
	if !isID(id) {
		return nil, fmt.Errorf("mediux: %q is no set id: %w", id, metadata.ErrNotFound)
	}
	var out struct {
		wireSet
		Show *struct {
			Poster   *wireImage `json:"poster"`
			Backdrop *wireImage `json:"backdrop"`
			Logo     *wireImage `json:"logo"`
			Seasons  []struct {
				Number   int32      `json:"seasonNumber"`
				Poster   *wireImage `json:"poster"`
				Episodes []struct {
					Number    int32      `json:"episodeNumber"`
					Titlecard *wireImage `json:"titlecard"`
				} `json:"episodes"`
			} `json:"seasons"`
		} `json:"show"`
	}
	if err := c.get(ctx, "/show-set/"+id, &out); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	if out.ID <= 0 || out.Show == nil {
		return nil, fmt.Errorf("mediux: no show set %s: %w", id, metadata.ErrNotFound)
	}
	set := &ShowSet{
		ID: out.ID.String(), Title: out.Title, Creator: Creator{Username: out.Creator.Username}, Created: out.CreatedAt, Updated: out.UpdatedAt, Downloads: out.DownloadCount,
		Poster: out.Show.Poster.file(), Backdrop: out.Show.Backdrop.file(), Logo: out.Show.Logo.file(),
	}
	for _, season := range out.Show.Seasons {
		if f := season.Poster.file(); f != nil {
			set.SeasonPosters = append(set.SeasonPosters, SeasonPoster{File: *f, Season: season.Number})
		}
		for _, ep := range season.Episodes {
			if f := ep.Titlecard.file(); f != nil {
				set.Titlecards = append(set.Titlecards, Titlecard{File: *f, Season: season.Number, Episode: ep.Number})
			}
		}
	}
	return set, nil
}

// MovieSets is the film tmdbID with its sets and the collection sets'
// images of it, or ErrNotFound for a film MediUX does not have or has no
// set's image of.
func (c *Client) MovieSets(ctx context.Context, tmdbID string) (*Movie, error) {
	ctx, span := tracing.Start(ctx, "metadata.mediux.MovieSets")
	defer span.End()
	m, err := c.movieSets(ctx, tmdbID)
	if err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	return m, nil
}

func (c *Client) movieSets(ctx context.Context, tmdbID string) (*Movie, error) {
	t, err := c.title(ctx, "movies", "tmdb", tmdbID)
	if err != nil {
		return nil, err
	}
	id := t.ID.String()
	var list []wireSet
	if err := c.get(ctx, "/movies/"+id+"/sets", &list); err != nil {
		return nil, err
	}
	// A film with no set of its own is still asked for its images: the
	// collection sets' are listed there and nowhere else of the film's.
	var own wireAssets
	if err := c.get(ctx, "/movies/"+id+"/assets", &own); err != nil {
		return nil, err
	}
	m := &Movie{ID: id, Title: t.Title, TMDBID: text(t.ExternalIDs.TMDB), IMDBID: text(t.ExternalIDs.IMDB)}
	if t.Collection != nil && t.Collection.ID > 0 {
		m.CollectionID = t.Collection.ID.String()
	}
	// Both kinds are filled as show sets are, a film's set being a show
	// set's item slots.
	sets, collection := newSets(list), newSets(nil)
	fill := func(images []wireImage, slot func(*ShowSet) **File) {
		for i := range images {
			s := sets.of(&images[i], wireMovieSet)
			if s == nil {
				s = collection.of(&images[i], wireCollectionSet)
			}
			if s != nil && *slot(s) == nil {
				*slot(s) = images[i].file()
			}
		}
	}
	fill(own.Posters, func(s *ShowSet) **File { return &s.Poster })
	fill(own.Backdrops, func(s *ShowSet) **File { return &s.Backdrop })
	fill(own.Logos, func(s *ShowSet) **File { return &s.Logo })
	movieSet := func(s *ShowSet) (MovieSet, bool) {
		return MovieSet{
			ID: s.ID, Title: s.Title, Creator: s.Creator, Created: s.Created, Updated: s.Updated, Downloads: s.Downloads,
			Poster: s.Poster, Backdrop: s.Backdrop, Logo: s.Logo,
		}, s.Poster != nil || s.Backdrop != nil || s.Logo != nil
	}
	for _, s := range sets.order {
		if set, ok := movieSet(s); ok {
			m.Sets = append(m.Sets, set)
		}
	}
	for _, s := range collection.order {
		if set, ok := movieSet(s); ok {
			m.CollectionSets = append(m.CollectionSets, set)
		}
	}
	if len(m.Sets) == 0 && len(m.CollectionSets) == 0 {
		return nil, fmt.Errorf("mediux: no set has an image of movie %s: %w", tmdbID, metadata.ErrNotFound)
	}
	return m, nil
}

// MovieSet is one film set by id, or ErrNotFound.
func (c *Client) MovieSet(ctx context.Context, id string) (*MovieSet, error) {
	ctx, span := tracing.Start(ctx, "metadata.mediux.MovieSet")
	defer span.End()
	if !isID(id) {
		return nil, fmt.Errorf("mediux: %q is no set id: %w", id, metadata.ErrNotFound)
	}
	var out struct {
		wireSet
		Movie *struct {
			Poster   *wireImage `json:"poster"`
			Backdrop *wireImage `json:"backdrop"`
			Logo     *wireImage `json:"logo"`
		} `json:"movie"`
	}
	if err := c.get(ctx, "/movie-set/"+id, &out); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	if out.ID <= 0 || out.Movie == nil {
		return nil, fmt.Errorf("mediux: no movie set %s: %w", id, metadata.ErrNotFound)
	}
	return &MovieSet{
		ID: out.ID.String(), Title: out.Title, Creator: Creator{Username: out.Creator.Username}, Created: out.CreatedAt, Updated: out.UpdatedAt, Downloads: out.DownloadCount,
		Poster: out.Movie.Poster.file(), Backdrop: out.Movie.Backdrop.file(), Logo: out.Movie.Logo.file(),
	}, nil
}

// CollectionSets is the collection id -- MediUX's own id of it, a Movie's
// CollectionID -- with its sets as its list has them, or ErrNotFound.
func (c *Client) CollectionSets(ctx context.Context, id string) (*Collection, error) {
	ctx, span := tracing.Start(ctx, "metadata.mediux.CollectionSets")
	defer span.End()
	if !isID(id) {
		return nil, fmt.Errorf("mediux: %q is no collection id: %w", id, metadata.ErrNotFound)
	}
	var list []wireSet
	if err := c.get(ctx, "/collections/"+id+"/sets", &list); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	col := &Collection{ID: id}
	for _, l := range list {
		if l.ID > 0 {
			col.Sets = append(col.Sets, CollectionSet{ID: l.ID.String(), Title: l.Title, Creator: Creator{Username: l.Creator.Username}, Created: l.CreatedAt, Updated: l.UpdatedAt, Downloads: l.DownloadCount})
		}
	}
	return col, nil
}

// redirects is how many redirects get follows itself, for an HTTP client
// that follows none: a lookup is one.
const redirects = 3

// get asks for path and decodes what its answer has under "data". A lookup
// answers 302 to the title's own route, which net/http follows by default;
// an HTTP client that does not is followed here, within the API's host.
func (c *Client) get(ctx context.Context, path string, out any) error {
	at := c.baseURL + path
	for hop := 0; ; hop++ {
		resp, err := c.h.Do(ctx, httpjson.Request{Method: http.MethodGet, URL: at, Header: http.Header{"Accept": {"application/json"}}})
		if err != nil {
			return err
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != http.StatusNotModified {
			next, err := c.redirect(at, resp.Header.Get("Location"))
			if err != nil || hop >= redirects {
				return &httpjson.StatusError{Provider: "mediux", Code: resp.StatusCode, Path: httpjson.Redact(at)}
			}
			at = next
			continue
		}
		if err := c.check(resp, at); err != nil {
			return err
		}
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := c.h.Decode(resp.Body, &envelope); err != nil {
			return err
		}
		if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
			return fmt.Errorf("mediux: %s: %w: no data", httpjson.Redact(at), metadata.ErrDecode)
		}
		return c.h.Decode(envelope.Data, out)
	}
}

// redirect is where a redirect from at to location leads, refused when it
// leaves the API's host.
func (c *Client) redirect(at, location string) (string, error) {
	from, err := url.Parse(at)
	if err != nil {
		return "", err
	}
	to, err := from.Parse(location)
	if err != nil || location == "" {
		return "", fmt.Errorf("mediux: a redirect to %q", location)
	}
	if to.Scheme != from.Scheme || to.Host != from.Host {
		return "", fmt.Errorf("mediux: a redirect off %s", from.Host)
	}
	return to.String(), nil
}

// check maps a status as every client does, with MediUX's own: a title or
// set that was removed (410) or is not on MediUX (422) is ErrNotFound, and
// a 429 that names no wait is waited out RateLimitWait.
func (c *Client) check(resp *httpjson.Response, at string) error {
	switch resp.StatusCode {
	case http.StatusGone, http.StatusUnprocessableEntity:
		return fmt.Errorf("mediux: status %d for %s: %w", resp.StatusCode, httpjson.Redact(at), metadata.ErrNotFound)
	case http.StatusTooManyRequests:
		wait := httpjson.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		if wait <= 0 {
			wait = RateLimitWait
		}
		return &metadata.RateLimitedError{Provider: "mediux", RetryAfter: wait}
	}
	return c.h.Check(resp, at)
}

// isNotFound reports an answer that MediUX has nothing at a path.
func isNotFound(err error) bool {
	return err != nil && errors.Is(err, metadata.ErrNotFound)
}

// ImageURL is the URL a set's file of slot kind is fetched from at the
// client's quality.
func (c *Client) ImageURL(f File, kind SlotKind) string {
	return ImageURL(f, kind, c.quality)
}

// ImageURL is where f, an image of slot kind, is fetched from at quality
// q: MediUX's JPEG copy of it, or the original for QualityOriginal and for
// a logo, which has no copy. An original's address has its extension, so a
// file that names none is its copy's whatever was asked.
func ImageURL(f File, kind SlotKind, q Quality) string {
	base := "https://" + metadata.MediUXImageHost + "/assets/"
	id := strings.ToLower(f.ID)
	if ext := strings.ToLower(strings.TrimPrefix(f.Extension, ".")); ext != "" && (q == QualityOriginal || kind == SlotLogo) {
		return base + "original/" + id + "." + ext
	}
	return base + "jpg/" + id + ".jpg"
}

// Policy is how a composition ranks an item's sets.
type Policy struct {
	// PreferredCreators are usernames whose sets win, earlier first.
	PreferredCreators []string
	// Languages are image languages to prefer: a language's code, as
	// MediUX names one ("en"), or its English name ("English"), which is
	// what MediUX named one by until its move. A set whose poster is in
	// one outranks one whose is not.
	Languages []string
	// Seasons are the series' season numbers; a set with a poster for each
	// is complete.
	Seasons []int32
	// Episodes is, by season, how many episodes the series has; a set with
	// a titlecard for each is complete.
	Episodes map[int32]int32
}

// SetURL is a set's page on MediUX, https://mediux.io/sets/<id>, the same
// path for a show, movie or collection set. The page has moved twice
// (metadata.MediUXSetURL has the history), so every stored link may be
// dead, and the item page derives its link from the id (ui.imageSetNote)
// rather than trusting a stored one. The shape is metadata.MediUXSetURL's,
// which the ui reads without linking this client.
func SetURL(id string) string {
	return metadata.MediUXSetURL(id)
}

// Ping proves the API answers: its configuration, the one route that is
// about no title. There are no credentials to prove.
func (c *Client) Ping(ctx context.Context) error {
	ctx, span := tracing.Start(ctx, "metadata.mediux.Ping")
	defer span.End()
	var out json.RawMessage
	if err := c.get(ctx, "/config", &out); err != nil {
		tracing.RecordError(span, err)
		return err
	}
	return nil
}

// Capabilities implements metadata.Provider: the client looks items up by
// TMDB id (and a show by its TheTVDB id) and supplies artwork.
func (c *Client) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{LookupBy: []string{metadata.KeyTMDB, metadata.KeyTVDB}, Artwork: true}
}
