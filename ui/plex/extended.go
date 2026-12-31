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

package plex

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/extended"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// urls is how a builder makes an absolute URL: external is --external-url,
// the base of an /art URL; photo gives a provider-hosted image (a person's
// photo, a season poster, an episode still) its public URL
// (Options.PhotoURL), since PMS keeps some such URLs, a person's photo
// above all, and fetches them through images.plex.tv. A nil photo drops
// such images.
type urls struct {
	external string
	photo    func(string) string
	// loc is the request's X-Plex-Country and X-Plex-Language.
	loc locale
	// episodeOrder is the order Plex asked seasons in, "" for the stored one.
	episodeOrder string
	// plexGUIDs is Options.PlexGUIDs.
	plexGUIDs bool
	// idx is the request's index, which a plex:// GUID is checked against.
	idx Index
	// sourced is set for a match result, whose artwork PMS is given by its
	// source URL rather than the ui's ([artworkFor.url]).
	sourced bool
	// artType is Options.ArtContentType.
	artType func(kind mediakind.Kind, uid string, t string) string
}

// proxied is the URL PMS is given for src (Options.PhotoURL), "" when there
// is no PhotoURL or no source.
func (u urls) proxied(src string) string {
	if u.photo == nil || src == "" {
		return ""
	}
	return u.photo(src)
}

// chosen is the URL PMS is given for a season's or an episode's image, own
// the one a person chose and other the one to take without it. A person's is
// handed over whatever its host -- they chose it, and PMS, not the ui,
// fetches it -- or, uploaded, at the ui's own /art/upload, which PMS
// downloads as it does a poster's /art; any other goes by proxied's hosts.
func (u urls) chosen(own, other string) string {
	if key, ok := events.ParseArtworkUpload(own); ok {
		return trimBase(u.external) + cards.ArtUploadPath(key)
	}
	if own == "" {
		return u.proxied(other)
	}
	own, _ = metadata.MediUXAssetURL(own)
	if p := u.proxied(own); p != "" || !publicURL(own) {
		return p
	}
	return own
}

// urlsFor is the urls every builder of one request uses, over idx.
func (h *handler) urlsFor(r *http.Request, idx Index) urls {
	return urls{
		external: h.opts.ExternalURL, photo: h.opts.PhotoURL, loc: localeOf(r),
		episodeOrder: r.URL.Query().Get("episodeOrder"),
		plexGUIDs:    h.opts.PlexGUIDs,
		artType:      h.opts.ArtContentType,
		idx:          idx,
	}
}

// PersonTag is one entry of a Role, Director, Producer or Writer array.
type PersonTag struct {
	Tag   string `json:"tag"`
	Thumb string `json:"thumb,omitempty"`
	Role  string `json:"role,omitempty"`
	Order int32  `json:"order,omitempty"`
}

// SimilarTag is one entry of the Similar array.
type SimilarTag struct {
	Guid string `json:"guid"`
	Tag  string `json:"tag,omitempty"`
}

// SeasonType is one entry of a show's SeasonType array.
type SeasonType struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Tag    string `json:"tag"`
	Title  string `json:"title"`
}

// tags is a string list as Tag objects, nil for none.
func tags(ss []string) []Tag {
	if len(ss) == 0 {
		return nil
	}
	out := make([]Tag, len(ss))
	for i, s := range ss {
		out[i] = Tag{Tag: s}
	}
	return out
}

// effectiveOrder mirrors episodeorder.EffectiveEpisodeOrder
// (app/catalog/episodeorder), which ui cannot import: the requested order,
// official when unset. Series type anime no longer forces absolute order
// (2026-10-06, anime dual-audio spec §3).
func effectiveOrder(s *pb.Series) string {
	if w := strings.ToLower(cards.Word(s.GetEpisodeOrder())); w != "" {
		return w
	}
	return orderOfficial
}

// The orders clustarr stores, as their words.
const (
	orderOfficial = "official"
	orderDVD      = "dvd"
	orderAbsolute = "absolute"
)

// orderNames are TheTVDB's own names for the orders clustarr stores, used
// until a refresh records the series' seasonTypes.
var orderNames = map[string]string{
	orderOfficial: "Aired Order",
	orderDVD:      "DVD Order",
	orderAbsolute: "Absolute Order",
}

// seasonTypes is a show's SeasonType array: the one order clustarr stores
// for the series (spec 2026-09-30 §5.1), named as TheTVDB names it.
func seasonTypes(s *pb.Series) []SeasonType {
	id := effectiveOrder(s)
	name := orderNames[id]
	if name == "" {
		name = id
	}
	if meta := s.GetMetadata(); meta != nil {
		for _, st := range meta.SeasonTypes {
			if st.GetId() == id {
				name = st.Name
			}
		}
	}
	return []SeasonType{{ID: id, Source: "tvdb", Tag: name, Title: "TheTVDB (" + name + ")"}}
}

// ExtendedReadTimeout bounds the extended-document read on every metadata
// request, so a stalled bus costs Plex the item's people and similar
// titles, never the whole response.
const ExtendedReadTimeout = 2 * time.Second

// enrichExtended adds the people and similar titles from the item's
// extended-metadata document (pkg/metadata/extended). A missing document,
// or one that cannot be read, is no people -- never an error: Plex should
// still get everything else.
func (h *handler) enrichExtended(ctx context.Context, u urls, md *Metadata, kind mediakind.Kind, uid string, idx Index) {
	h.enrichExtendedWith(ctx, u, md, kind, uid, idx, h.seriesCast())
}

// seriesCast reads a series' cast from its extended document, once per
// series for the reader's life: an episode listing's episodes share it.
func (h *handler) seriesCast() func(ctx context.Context, series string) []extended.Person {
	// One read a series: the listing's episodes are enriched at once, and
	// the first to ask reads while the rest wait for it.
	type read struct {
		once sync.Once
		ps   []extended.Person
	}
	var mu sync.Mutex
	cache := map[string]*read{}
	return func(ctx context.Context, series string) []extended.Person {
		mu.Lock()
		r, ok := cache[series]
		if !ok {
			r = &read{}
			cache[series] = r
		}
		mu.Unlock()
		r.once.Do(func() {
			doc, ok, err := h.opts.Extended(ctx, mediakind.Series, series)
			if err != nil {
				logging.FromContext(ctx).WarnContext(ctx, "plex: read the series' extended metadata document for its episode", "err", err)
			} else if ok {
				r.ps = doc.Role
			}
		})
		return r.ps
	}
}

// enrichExtendedWith is enrichExtended with the series-cast reader given:
// an episode whose own document lists no cast (TheTVDB names only an
// episode's guest stars and crew; Cyberpunk: Edgerunners' episodes list
// producers alone, 2026-10-21) carries its show's cast, as Plex's own
// agent shows it.
func (h *handler) enrichExtendedWith(ctx context.Context, u urls, md *Metadata, kind mediakind.Kind, uid string, idx Index,
	seriesCast func(context.Context, string) []extended.Person,
) {
	if h.opts.Extended == nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, ExtendedReadTimeout)
	defer cancel()
	doc, ok, err := h.opts.Extended(rctx, kind, uid)
	if err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "plex: read the extended metadata document", "kind", kind, "err", err)
		return
	}
	if !ok {
		doc = extended.Doc{}
	}
	people := func(ps []extended.Person, crew bool) []PersonTag {
		if len(ps) == 0 {
			return nil
		}
		out := make([]PersonTag, len(ps))
		for i, p := range ps {
			role := p.Character
			if crew {
				role = p.Job
			}
			out[i] = PersonTag{Tag: p.Name, Thumb: u.proxied(p.Photo), Role: role, Order: p.Order}
		}
		return out
	}
	md.Role = people(doc.Role, false)
	if len(md.Role) == 0 && kind == mediakind.Episode && md.GrandparentRatingKey != "" && seriesCast != nil {
		md.Role = people(seriesCast(rctx, md.GrandparentRatingKey), false)
	}
	md.Director = people(doc.Director, true)
	md.Writer = people(doc.Writer, true)
	md.Producer = people(doc.Producer, true)
	for _, s := range doc.Similar {
		if guid := similarGuid(u, s, idx); guid != "" {
			// A title with no id Plex can link (an artist's similar
			// artists, until a document carries their MBIDs) is no
			// Similar entry: Plex needs the guid.
			md.Similar = append(md.Similar, SimilarTag{Guid: guid, Tag: s.Title})
		}
	}
	if len(md.Collection) == 1 {
		withCollectionDoc(u, &md.Collection[0], doc.Collection)
	}
}

// listingReads bounds a listing's concurrent extended-document reads.
const listingReads = 8

// enrichEpisodes adds each listed episode's guest cast and crew, as
// [handler.enrichExtended] adds one's: PMS takes a season's episodes from
// the season's includeChildren=1 answer and asks for no episode by itself
// (talos, 2026-10-22), so an episode's people must ride every listing of
// it. Other items are left as they are. The reads share one
// ExtendedReadTimeout, so a stalled bus costs a listing its people once,
// not once per episode.
func (h *handler) enrichEpisodes(ctx context.Context, u urls, items []Metadata, idx Index) {
	if h.opts.Extended == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, ExtendedReadTimeout)
	defer cancel()
	slots := make(chan struct{}, listingReads)
	cast := h.seriesCast()
	var wg sync.WaitGroup
	// A lookup the data service could not answer fails the request
	// (recoverLookups); one made on a goroutine here is carried back to the
	// request's own, where it is recovered, rather than ending the process.
	var mu sync.Mutex
	var failed any
	for i := range items {
		if items[i].Type != metadataTypeEpisode {
			continue
		}
		md := &items[i]
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			defer func() {
				if rec := recover(); rec != nil {
					if _, ok := failureOf(rec); !ok {
						panic(rec)
					}
					mu.Lock()
					failed = rec
					mu.Unlock()
				}
			}()
			h.enrichExtendedWith(ctx, u, md, mediakind.Episode, md.RatingKey, idx, cast)
		}()
	}
	wg.Wait()
	if failed != nil {
		panic(failed)
	}
}

// similarGuid is a similar title's guid: clustarr's own, or its plex://
// GUID, when the title is in the catalog, so Plex can link it, else
// tmdb:// or tvdb://.
func similarGuid(u urls, s extended.Similar, idx Index) string {
	if s.TmdbID != 0 {
		if obj, ok := idx.ByTMDB(mediakind.Movie, s.TmdbID); ok {
			if m, ok := obj.(*pb.Movie); ok {
				return u.guid(moviesRoot.identifier, metadataTypeMovie, RatingKey(m.GetUid()), moviePlexID(m))
			}
		}
		return "tmdb://" + strconv.FormatInt(s.TmdbID, 10)
	}
	if s.TvdbID != 0 {
		if sr, ok := idx.ByTVDB(s.TvdbID); ok {
			return u.guid(tvRoot.identifier, metadataTypeShow, RatingKey(sr.GetUid()), seriesPlexID(sr))
		}
		return "tvdb://" + strconv.FormatInt(s.TvdbID, 10)
	}
	return ""
}

// otherOrder reports whether Plex asked for an episode order clustarr
// knows and does not store for s: the protocol says to return no season
// data then (spec 2026-09-30 §5.5). An id clustarr never advertises -- one
// left from the show's previous agent, or Plex's own -- is answered with
// the stored order, rather than a show with no seasons.
func (u urls) otherOrder(s *pb.Series) bool {
	_, known := orderNames[u.episodeOrder]
	return known && u.episodeOrder != effectiveOrder(s)
}
