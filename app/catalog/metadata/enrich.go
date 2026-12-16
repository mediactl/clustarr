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

package metadata

import (
	"context"
	"errors"
	"slices"
	"strings"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// resolveIDs runs every registered IDResolver for kind over ids, each one
// seeing what the ones before it added. ExternalIDs.Merge keeps the first
// value for a key present in both, so a resolver can only add ids, never
// override one already trusted. A resolver that fails, or cannot serve
// kind or these ids, adds nothing and stops nothing: a crosswalk is a
// best-effort addition to a record, never a condition of having one.
func resolveIDs(ctx context.Context, reg *pkgmetadata.Registry, kind commonv1.MediaKind, ids pkgmetadata.ExternalIDs) pkgmetadata.ExternalIDs {
	if ids == nil {
		ids = pkgmetadata.ExternalIDs{}
	}
	for _, r := range reg.Resolvers {
		rCtx, rSpan := tracing.Start(ctx, "metadata.IDResolver.Resolve")
		resolved, err := r.Resolve(rCtx, kind, ids)
		if err != nil {
			tracing.RecordError(rSpan, err)
			rSpan.End()
			continue
		}
		rSpan.End()
		ids = ids.Merge(resolved)
	}
	return ids
}

// enrich folds the Registry's crosswalk and artwork providers into a
// document the Handler has just fetched, before it is cached and written
// to status.metadata -- the one place the gateway builds a record's
// ExternalIDs and Images. specIDs are the ids the object's spec names
// (target.go's externalIDs); known are the ExternalIDs its status.metadata
// already carries.
//
//   - ExternalIDs: the document's own ids, then specIDs, then whatever the
//     Resolvers add (resolveIDs), then known. Each source only adds keys,
//     so the primary provider's ids always win and a fresh crosswalk beats
//     a remembered one. known comes last and only fills gaps: every write
//     here is a complete server-side apply of status.metadata, so an id a
//     resolver supplied last refresh but could not this time -- Kitsu
//     answering 502 once -- would otherwise be released and vanish until
//     the next refresh (CLAUDE.md: a transient failure must not gut a
//     healthy object). The spec's non-id keys ("region", which target.go
//     threads through the map for an Audiobook) are left out.
//   - Images: the document's own images first -- for a Series its TMDB tv
//     record's logos and posters in the titles' language ahead of them and
//     the rest of that record's after (withExtraImages) -- then each
//     ArtworkProvider's
//     in priority order, skipping a URL already present. An image scoped to
//     one season is dropped: the CRD's Image has no season field, so a
//     season-3 poster would otherwise read as the series' poster. The
//     builders in patch.go cap the list at the CRD's 50.
//
// Every call is best effort, like resolveIDs: an artwork provider that
// fails leaves the document as the primary provider returned it. A Book
// carries no images in pkg/metadata and an Audiobook a single one, so
// neither takes artwork; no artwork provider serves those kinds anyway.
func enrich(ctx context.Context, reg *pkgmetadata.Registry, kind commonv1.MediaKind, specIDs, known pkgmetadata.ExternalIDs, doc any) {
	if reg == nil || (len(reg.Resolvers) == 0 && len(reg.Artwork) == 0 && len(reg.Extras) == 0 && len(reg.Biographies) == 0 &&
		len(reg.Pages) == 0 && len(reg.Portraits) == 0 && len(reg.SimilarArtists) == 0 && len(reg.AudiobookAuthors) == 0) {
		return
	}
	ctx, span := tracing.Start(ctx, "metadata.enrich")
	defer span.End()

	idsp, imagesp := docFields(doc)
	if idsp == nil {
		return
	}
	ids := idsp.Merge(nonIDKeysRemoved(specIDs))
	*idsp = resolveIDs(ctx, reg, kind, ids).Merge(known)

	if s, ok := doc.(*pkgmetadata.Series); ok {
		extras := seriesExtras(ctx, reg.Extras, *idsp)
		if s.Tagline == "" {
			s.Tagline = extras.Tagline
		}
		s.Keywords = extras.Keywords
		s.Images = withExtraImages(s.Images, extras.Images, s.Language)
		withExtraCertifications(s, extras)
		if len(extras.Similar) > 0 {
			s.Similar = extras.Similar
		}
	}

	// An artist's or author's biography when its own provider gave none
	// (MusicBrainz's annotations are mostly empty; Open Library's bios
	// often are): the first BiographyProvider that answers from the
	// document's links (2026-11-10 design §5.4), folded in before the cache
	// write like the artwork, so a cache hit costs no request.
	switch d := doc.(type) {
	case *pkgmetadata.Artist:
		if d.Overview == "" {
			d.Overview, d.BiographySource = biography(ctx, reg.Biographies, d.Links)
		}
	case *pkgmetadata.Author:
		if d.Overview == "" {
			d.Overview, _ = biography(ctx, reg.Biographies, d.Links)
		}
	}

	// The artists or authors similar to an Artist or an Author whose own
	// provider listed none (owner, 2026-12-16, recommendations design §13):
	// MusicBrainz has no similar artists, and an Open Library author has no
	// Audible list. Folded in before the cache write like the biography.
	switch d := doc.(type) {
	case *pkgmetadata.Artist:
		if len(d.Similar) == 0 {
			d.Similar = similarArtists(ctx, reg.SimilarArtists, (*idsp)[pkgmetadata.KeyMBArtist])
		}
	case *pkgmetadata.Author:
		// An Audible-keyed author (an ASIN) came from Audnexus, whose record
		// already carries its list: nothing to ask.
		if len(d.Similar) == 0 && (*idsp)[pkgmetadata.KeyASIN] == "" {
			d.Similar = similarAuthors(ctx, reg.AudiobookAuthors, d.Name)
		}
	}

	// A supplementary provider's page for an Author, a Book or a Comic
	// another provider answered (Hardcover's for an Open Library-keyed
	// item, 2026-11-10 design §9.3; Metron's for a ComicVine-keyed comic,
	// §9.4: the Lookup is first-success with primaries ahead of
	// supplementaries, so the primary's document never carries it): every
	// PageProvider whose page the document's Links lack is asked with the
	// ids the document settled on -- the crosswalk's additions among them
	// (the metron id Metron's Resolve added for a ComicVine comic), a
	// Book's with its first edition's ISBN-13 beside them, as its ratings
	// are asked (bookRatingIDs) -- and its Link appended, so a primary that
	// recorded the page itself (Hardcover answering a Hardcover-keyed Book,
	// Metron a Metron-sourced Comic) is neither doubled nor asked for it
	// again. Folded in before the cache write like the artwork, so a cache
	// hit costs no request.
	switch d := doc.(type) {
	case *pkgmetadata.Author:
		d.Links = pageLinks(ctx, reg.Pages, kind, *idsp, d.Links)
	case *pkgmetadata.Book:
		d.Links = pageLinks(ctx, reg.Pages, kind, bookRatingIDs(d), d.Links)
	case *pkgmetadata.ComicVolume:
		d.Links = pageLinks(ctx, reg.Pages, kind, *idsp, d.Links)
	}

	if imagesp == nil {
		return
	}
	// A URL is kept once per type: one image may serve two roles (an
	// artist's fanart.tv thumb is its poster too, the only portrait it has).
	seen := make(map[imageRole]bool, len(*imagesp))
	for _, img := range *imagesp {
		seen[roleOf(img)] = true
	}
	for _, p := range reg.Artwork {
		aCtx, aSpan := tracing.Start(ctx, "metadata.ArtworkProvider.Artwork")
		imgs, err := p.Artwork(aCtx, kind, *idsp)
		if err != nil {
			tracing.RecordError(aSpan, err)
			aSpan.End()
			continue
		}
		aSpan.End()
		for _, img := range imgs {
			if img.URL == "" || img.Season != nil || seen[roleOf(img)] {
				continue
			}
			seen[roleOf(img)] = true
			*imagesp = append(*imagesp, img)
		}
	}

	// An artist no artwork provider gave a poster takes its portrait from
	// its links (the Wikidata image; owner, 2026-11-16: 157 of 387 artists
	// had no fanart.tv portrait, 111 of them a Wikidata image), so its card,
	// page and artist.jpg have a picture.
	if d, ok := doc.(*pkgmetadata.Artist); ok && !slices.ContainsFunc(*imagesp, func(img pkgmetadata.Image) bool {
		return img.Type == pkgmetadata.ImageTypePoster
	}) {
		if img, ok := portrait(ctx, reg.Portraits, d.Links); ok && !seen[roleOf(img)] {
			*imagesp = append(*imagesp, img)
		}
	}
}

// similarAudibleRegion is the Audible marketplace an author is found and
// read in for its similar authors: the author has no region of its own, and
// Audnexus's US catalogue is the one that lists every author.
const similarAudibleRegion = "us"

// similarArtists is the first SimilarArtistsProvider's non-empty answer for
// the artist with MusicBrainz id mbid. A provider that fails is logged at
// WARN and skipped: similar artists are an addition to a record, never a
// condition of having one.
func similarArtists(ctx context.Context, providers []pkgmetadata.SimilarArtistsProvider, mbid string) []pkgmetadata.SimilarRef {
	if mbid == "" {
		return nil
	}
	for _, p := range providers {
		pCtx, span := tracing.Start(ctx, "metadata.SimilarArtistsProvider.SimilarArtists")
		refs, err := p.SimilarArtists(pCtx, mbid)
		if err != nil {
			tracing.RecordError(span, err)
			span.End()
			if !errors.Is(err, pkgmetadata.ErrNotFound) {
				logging.FromContext(ctx).WarnContext(ctx, "metadata: similar artists (non-fatal)", "provider", p.Name(), "mbid", mbid, "err", err)
			}
			continue
		}
		span.End()
		if len(refs) > 0 {
			return refs
		}
	}
	return nil
}

// similarAuthors is the authors Audible lists as similar to an author an
// Audible provider does not key: the author is found by exact name (an
// AudiobookAuthorFinder among the providers) and the Similar of its record
// taken. A failure is logged at WARN and leaves the list empty. Only
// Similar is taken from the record; the author's own fields stay as its
// primary provider gave them.
func similarAuthors(ctx context.Context, providers []pkgmetadata.AudiobookAuthorProvider, name string) []pkgmetadata.SimilarRef {
	if strings.TrimSpace(name) == "" {
		return nil
	}
	for _, p := range providers {
		f, ok := p.(pkgmetadata.AudiobookAuthorFinder)
		if !ok {
			continue
		}
		fCtx, span := tracing.Start(ctx, "metadata.AudiobookAuthorFinder.FindAuthor")
		asin, err := f.FindAuthor(fCtx, name, similarAudibleRegion)
		if err != nil {
			tracing.RecordError(span, err)
			span.End()
			if !errors.Is(err, pkgmetadata.ErrNotFound) {
				logging.FromContext(ctx).WarnContext(ctx, "metadata: find the Audible author (non-fatal)", "provider", p.Name(), "name", name, "err", err)
			}
			continue
		}
		span.End()
		if asin == "" {
			continue
		}
		aCtx, span := tracing.Start(ctx, "metadata.AudiobookAuthorProvider.AudiobookAuthor")
		au, err := p.AudiobookAuthor(aCtx, asin, similarAudibleRegion)
		if err != nil {
			tracing.RecordError(span, err)
			span.End()
			logging.FromContext(ctx).WarnContext(ctx, "metadata: similar authors (non-fatal)", "provider", p.Name(), "asin", asin, "err", err)
			continue
		}
		span.End()
		if au != nil && len(au.Similar) > 0 {
			return au.Similar
		}
	}
	return nil
}

// portrait is the first PortraitProvider's answer from links.
func portrait(ctx context.Context, providers []pkgmetadata.PortraitProvider, links []pkgmetadata.Link) (pkgmetadata.Image, bool) {
	for _, p := range providers {
		pCtx, span := tracing.Start(ctx, "metadata.PortraitProvider.Portrait")
		img, err := p.Portrait(pCtx, links)
		if err != nil {
			tracing.RecordError(span, err)
			span.End()
			continue
		}
		span.End()
		if img.URL != "" {
			return img, true
		}
	}
	return pkgmetadata.Image{}, false
}

// ratingSources maps a provider's source name onto the CRD's RatingSource
// enum: every pkg/metadata.RatingSource* constant by its own name, in lower
// case, plus the musicbrainz client's "mb". The two lists are held equal by
// pkg/crdcheck's TestRatingSourceEnumMatchesPkgMetadata; a name outside
// them is dropped by ratingSource, since the apiserver rejects the whole
// status apply for an unknown one (2026-11-10 design D8), and a wrong badge
// is worse than a missing one.
var ratingSources = func() map[string]catalogv1alpha1.RatingSource {
	m := map[string]catalogv1alpha1.RatingSource{
		pkgmetadata.RatingSourceIMDb:        catalogv1alpha1.RatingSourceIMDb,
		pkgmetadata.RatingSourceTMDB:        catalogv1alpha1.RatingSourceTMDB,
		pkgmetadata.RatingSourceRTCritic:    catalogv1alpha1.RatingSourceRTCritic,
		pkgmetadata.RatingSourceRTAudience:  catalogv1alpha1.RatingSourceRTAudience,
		pkgmetadata.RatingSourceMetacritic:  catalogv1alpha1.RatingSourceMetacritic,
		pkgmetadata.RatingSourceTrakt:       catalogv1alpha1.RatingSourceTrakt,
		pkgmetadata.RatingSourceLetterboxd:  catalogv1alpha1.RatingSourceLetterboxd,
		pkgmetadata.RatingSourceMusicBrainz: catalogv1alpha1.RatingSourceMusicBrainz,
		pkgmetadata.RatingSourceAudnexus:    catalogv1alpha1.RatingSourceAudnexus,
		pkgmetadata.RatingSourceHardcover:   catalogv1alpha1.RatingSourceHardcover,
		pkgmetadata.RatingSourceAniList:     catalogv1alpha1.RatingSourceAniList,
		pkgmetadata.RatingSourceComicVine:   catalogv1alpha1.RatingSourceComicVine,
		pkgmetadata.RatingSourceMyAnimeList: catalogv1alpha1.RatingSourceMyAnimeList,
		"mb":                                catalogv1alpha1.RatingSourceMusicBrainz,
	}
	out := make(map[string]catalogv1alpha1.RatingSource, len(m))
	for k, v := range m {
		out[strings.ToLower(k)] = v
	}
	return out
}()

// ratingSource is the CRD RatingSource a provider's source name stands for,
// case-insensitively; ok is false for a name the enum lacks.
func ratingSource(name string) (catalogv1alpha1.RatingSource, bool) {
	s, ok := ratingSources[strings.ToLower(strings.TrimSpace(name))]
	return s, ok
}

// ratingValid reports whether a rating is worth recording: a source with a
// zero ValueCentis and zero Votes is "nothing to report", not a genuine zero
// score, and a value off the CRD's 0-10000 would be rejected whole.
func ratingValid(r pkgmetadata.Rating) bool {
	return (r.ValueCentis != 0 || r.Votes != 0) && r.ValueCentis >= 0 && r.ValueCentis <= 10000
}

// enrichRatings computes status.metadata.ratings for kind, from seed, then
// reg.Ratings in priority order (spec §C.2), given the ids the primary
// fetch and enrich's crosswalk settled on, and prior -- the target's
// current status.metadata.ratings, read before this refresh started. Since
// the 2026-11-10 design (§5.4) it runs for every kind with ratings: the six
// non-video kinds seed it with their own provider's rating (MusicBrainz's
// "mb", Audnexus's, AniList's), read through ratingSource.
//
// seed is the document's own Ratings, exactly as the primary fetch
// (Registry.Lookup, in worker.go) already returned it -- mapMovie
// (pkg/metadata/clients/tmdb) builds Ratings{"tmdb": ...} as a side effect
// of every movie fetch, whether that fetch just happened or came back from
// the cache. seed is folded into filled FIRST, before any RatingsProvider
// is even consulted: this is what stops a provider that is ALSO the
// primary MovieProvider/SeriesProvider for this document (tmdb is both)
// from being asked, a few lines later, to fetch the very same document a
// second time to answer a source it already answered for free. Fix round
// 1: without this, tmdb's own row in spec §C.2's table -- "from the fetch
// it already performs" -- was untrue in the code: every refresh, cached
// document or not, doubled TMDB's traffic and limiter consumption, because
// enrichRatings always found "tmdb" unfilled and always called
// tmdb.Client.Ratings, which re-ran the whole GetMovieDetails call.
//
// After seeding, for each provider in reg.Ratings, in order, this computes
// need: the sources (RatingsProvider.RatingSources(kind)) that provider
// declares and that neither seed nor a higher-priority provider has
// already filled this pass. A provider whose need is empty is skipped
// without a call -- "a provider not declaring a source is never asked for
// it" extends to "and never asked again once seed or a higher-priority
// provider already filled everything it could offer". A provider that IS
// called is called exactly once; on error this logs at warn and moves on
// to the next provider, filling nothing -- a failing provider must not
// blank a source seed, a previous provider (this pass), or a past one
// already supplied. On success only the sources still in need are copied
// from its result, even if it returned more: a provider must never
// overwrite a source seed or a higher-priority provider already filled.
//
// Once every provider has been tried, any source still unfilled is carried
// forward from prior -- exactly as resolveIDs above carries known ids
// forward -- so a provider outage this pass cannot strip a rating badge a
// past refresh already earned. A source with both a zero ValueCentis and
// zero Votes is dropped rather than copied, from seed exactly as from a
// provider's result (Review Focus 5): that shape is "nothing to report",
// not a genuine zero score, and a Rating with no votes at all would render
// as a 0/10 badge no source actually reported.
func enrichRatings(ctx context.Context, reg *pkgmetadata.Registry, kind commonv1.MediaKind, ids pkgmetadata.ExternalIDs, seed pkgmetadata.Ratings, prior []catalogv1alpha1.Rating) []catalogv1alpha1.Rating {
	ctx, span := tracing.Start(ctx, "metadata.enrichRatings")
	defer span.End()

	filled := make(map[catalogv1alpha1.RatingSource]catalogv1alpha1.Rating, len(seed)+len(prior))
	for name, r := range seed {
		src, ok := ratingSource(name)
		if !ok || !ratingValid(r) {
			continue
		}
		filled[src] = catalogv1alpha1.Rating{Source: src, ValueCentis: r.ValueCentis, Votes: max(r.Votes, 0)}
	}

	if reg != nil {
		for _, p := range reg.Ratings {
			declared := p.RatingSources(kind)
			if len(declared) == 0 {
				continue
			}
			var need []string
			for _, s := range declared {
				src, ok := ratingSource(s)
				if !ok {
					continue
				}
				if _, ok := filled[src]; !ok {
					need = append(need, s)
				}
			}
			if len(need) == 0 {
				continue
			}

			rCtx, rSpan := tracing.Start(ctx, "metadata.RatingsProvider.Ratings")
			result, err := p.Ratings(rCtx, kind, ids)
			if err != nil {
				tracing.RecordError(rSpan, err)
				rSpan.End()
				logging.FromContext(ctx).Warn("ratings provider failed", "provider", p.Name(), "err", err)
				continue
			}
			rSpan.End()

			for _, s := range need {
				r, ok := result[s]
				if !ok || !ratingValid(r) {
					continue
				}
				src, _ := ratingSource(s)
				filled[src] = catalogv1alpha1.Rating{Source: src, ValueCentis: r.ValueCentis, Votes: max(r.Votes, 0)}
			}
		}
	}

	for _, r := range prior {
		if _, ok := ratingSource(string(r.Source)); !ok {
			continue
		}
		if _, ok := filled[r.Source]; !ok {
			filled[r.Source] = r
		}
	}

	if len(filled) == 0 {
		return nil
	}
	out := make([]catalogv1alpha1.Rating, 0, len(filled))
	for _, r := range filled {
		out = append(out, r)
	}
	return out
}

// docFields returns pointers to a fetched document's ExternalIDs and, for
// the kinds that carry a list of them, Images.
func docFields(doc any) (*pkgmetadata.ExternalIDs, *[]pkgmetadata.Image) {
	switch d := doc.(type) {
	case *pkgmetadata.Movie:
		return &d.IDs, &d.Images
	case *pkgmetadata.Series:
		return &d.IDs, &d.Images
	case *pkgmetadata.Artist:
		return &d.IDs, &d.Images
	case *pkgmetadata.Album:
		return &d.IDs, &d.Images
	case *pkgmetadata.Author:
		return &d.IDs, &d.Images
	case *pkgmetadata.ComicVolume:
		return &d.IDs, &d.Images
	case *pkgmetadata.Book:
		return &d.IDs, nil
	case *pkgmetadata.Audiobook:
		return &d.IDs, nil
	default:
		return nil, nil
	}
}

// nonIDKeys are keys target.go threads through an ExternalIDs map that are
// parameters, not ids.
var nonIDKeys = map[string]bool{"region": true}

func nonIDKeysRemoved(ids pkgmetadata.ExternalIDs) pkgmetadata.ExternalIDs {
	out := make(pkgmetadata.ExternalIDs, len(ids))
	for k, v := range ids {
		if !nonIDKeys[k] {
			out[k] = v
		}
	}
	return out
}

// withExtraImages is a series' images with its TMDB tv record's: TMDB's
// logos and posters in the titles' language first, so a series' logo is
// TMDB's as a film's is (owner, 2026-11-17: "we can standardize on TMDB
// for english logos") and so is the poster it falls back to when none
// without text can take the logo ("tmdb may also be used for falling back
// to english language posters"; catalogartwork.Item.Sources), then the
// series provider's own, so it keeps the background it had, then the rest
// of TMDB's -- the posters without text (catalogartwork.Titled), the
// backdrops, a logo in no language. A URL is kept once per type.
func withExtraImages(own, extra []pkgmetadata.Image, language string) []pkgmetadata.Image {
	if len(extra) == 0 {
		return own
	}
	titleLogo := func(img pkgmetadata.Image) bool {
		named := img.Type == pkgmetadata.ImageTypeLogo || img.Type == pkgmetadata.ImageTypePoster
		return named && img.Language != "" && img.Language == language
	}
	out := make([]pkgmetadata.Image, 0, len(own)+len(extra))
	seen := make(map[imageRole]bool, len(own)+len(extra))
	add := func(imgs []pkgmetadata.Image, keep func(pkgmetadata.Image) bool) {
		for _, img := range imgs {
			if img.URL == "" || seen[roleOf(img)] || !keep(img) {
				continue
			}
			seen[roleOf(img)] = true
			out = append(out, img)
		}
	}
	add(extra, titleLogo)
	add(own, func(pkgmetadata.Image) bool { return true })
	add(extra, func(pkgmetadata.Image) bool { return true })
	return out
}

// withExtraCertifications gives a series its TMDB tv record's age ratings
// for the countries its own provider has none for, and chooses its rating
// again from the two together (owner, 2026-11-27: "Why do many anime
// series not have a content rating? Can we retrieve this from tmdb? e.g.
// Maria the Virgin Witch", then "Build it and also translate foreign only
// ratings like MA 15+ as TV-MA"). The order is the series provider's:
// the region's, else the origin country's, else the US one, else another
// country's translated to the US television scale
// (pkgmetadata.PickSeriesCertification).
//
// A published rating the series provider chose stands in for the origin
// step, since it is the origin's or the US's when it is not the region's:
// so a rating TheTVDB had is replaced by the region's alone, never by one
// lower in the order. Chosen from nothing published -- none, or a
// translation -- the origin is the tv record's.
func withExtraCertifications(s *pkgmetadata.Series, extras pkgmetadata.SeriesExtras) {
	if len(extras.Certifications) == 0 {
		return
	}
	own := pkgmetadata.Certification{Country: s.CertificationCountry, Rating: s.Certification}
	origin := extras.OriginCountry
	if pkgmetadata.CertificationPublished(s.Certifications, own) {
		origin = own.Country
	}
	s.Certifications = pkgmetadata.MergeCertifications(s.Certifications, extras.Certifications)
	cert := pkgmetadata.PickSeriesCertification(s.Certifications, extras.Region, origin)
	s.Certification, s.CertificationCountry = cert.Rating, cert.Country
}

// seriesExtras asks each extras provider in turn for a series' tagline,
// keywords, images and age ratings (TheTVDB has no tagline or keywords,
// few images and often no US rating; TMDB's tv record has them, spec
// 2026-09-30 §3.4), with the ids the crosswalk settled on. Best effort: a
// failure, or an empty answer, asks the next.
func seriesExtras(ctx context.Context, providers []pkgmetadata.SeriesExtrasProvider, ids pkgmetadata.ExternalIDs) pkgmetadata.SeriesExtras {
	for _, p := range providers {
		tctx, span := tracing.Start(ctx, "metadata.SeriesExtrasProvider.SeriesExtras")
		x, err := p.SeriesExtras(tctx, ids)
		if err != nil {
			tracing.RecordError(span, err)
		}
		span.End()
		if err == nil && (x.Tagline != "" || len(x.Keywords) > 0 || len(x.Images) > 0 || len(x.Certifications) > 0) {
			return x
		}
	}
	return pkgmetadata.SeriesExtras{}
}

// pageLinks asks each PageProvider for kind's page addressed by ids and
// returns links with every answered Link whose type links did not already
// carry appended, in provider order. A provider whose page the document
// already carries -- a Link of its Name(), the type the PageProvider
// contract has it answer -- is not asked at all: the primary recorded it
// (Hardcover's own Author and Book, Metron's own Comic), and the ask would
// cost a request per cache miss whose answer is thrown away. Best effort,
// as biography is: a provider that fails is logged and skipped
// (ErrUnsupported, a kind it has no pages for, silently), and an empty
// Link -- an item it cannot address -- adds nothing.
func pageLinks(ctx context.Context, providers []pkgmetadata.PageProvider, kind commonv1.MediaKind, ids pkgmetadata.ExternalIDs, links []pkgmetadata.Link) []pkgmetadata.Link {
	if len(providers) == 0 {
		return links
	}
	have := make(map[string]bool, len(links))
	for _, l := range links {
		have[l.Type] = true
	}
	for _, p := range providers {
		if have[p.Name()] {
			continue
		}
		pCtx, span := tracing.Start(ctx, "metadata.PageProvider.Page")
		link, err := p.Page(pCtx, kind, ids)
		if err != nil {
			tracing.RecordError(span, err)
			span.End()
			if !errors.Is(err, pkgmetadata.ErrUnsupported) {
				logging.FromContext(ctx).Warn("page provider failed", "provider", p.Name(), "kind", kind, "err", err)
			}
			continue
		}
		span.End()
		if link.Type == "" || link.URL == "" || have[link.Type] {
			continue
		}
		have[link.Type] = true
		links = append(links, link)
	}
	return links
}

// biography asks each provider in turn for a biography from links; the
// first answer wins, a failure (ErrNotFound included) moves on, and no
// answer leaves both empty.
func biography(ctx context.Context, providers []pkgmetadata.BiographyProvider, links []pkgmetadata.Link) (text, source string) {
	if len(providers) == 0 || len(links) == 0 {
		return "", ""
	}
	for _, p := range providers {
		bCtx, span := tracing.Start(ctx, "metadata.BiographyProvider.Biography")
		text, source, err := p.Biography(bCtx, links)
		if err != nil {
			tracing.RecordError(span, err)
			span.End()
			continue
		}
		span.End()
		if text != "" {
			return text, source
		}
	}
	return "", ""
}
