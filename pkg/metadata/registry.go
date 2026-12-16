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
	"fmt"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// Registry composes every configured provider of every kind, in priority
// order (index order within each slice). It does not fetch credentials, own
// http.Clients or rate limiters itself -- the gateway (ADR-0007) builds and
// owns the concrete providers and assembles a Registry from them.
type Registry struct {
	Movies     []MovieProvider
	Series     []SeriesProvider
	Artists    []ArtistProvider
	Books      []BookProvider
	Audiobooks []AudiobookProvider
	Comics     []ComicProvider
	Artwork    []ArtworkProvider
	Resolvers  []IDResolver
	// Ratings is ordered by priority like Artwork: the gateway's
	// enrichRatings (app/catalog/metadata/enrich.go) walks it in order,
	// computing what each provider still needs to be asked for rather than
	// taking a single "first that answers" result the way Lookup does.
	Ratings []RatingsProvider
	// Extras fill a series' tagline, when its provider gave none, and its
	// keywords from TMDB's tv record (SeriesExtrasProvider), first answer
	// wins.
	Extras []SeriesExtrasProvider
	// Markers supply a file's skip segments (TheIntroDB), first answer wins.
	Markers []MarkersProvider
	// Biographies answer an artist's or author's biography from its links
	// (wikipedia), first answer wins; the gateway asks only when the
	// primary provider's own overview is empty (2026-11-10 design §5.4).
	Biographies []BiographyProvider
	// Portraits answer an artist's photo from its links when no Artwork
	// provider gave it a poster (wikipedia: the Wikidata image), first
	// answer wins.
	Portraits []PortraitProvider
	// Pages answer an Author's, a Book's or a Comic's page on a
	// supplementary provider's site (hardcover, for an Open Library-keyed
	// item; metron, for a ComicVine-keyed comic); the gateway asks every
	// one whose type the document's Links lack, after the primary lookup,
	// and appends each Link answered (2026-11-10 design §9.3, §9.4).
	Pages []PageProvider
	// AudiobookSearchers search a marketplace's catalogue for Add New
	// (audible), first answer wins (2026-11-10 design §5.6).
	AudiobookSearchers []AudiobookSearcher
	// AudiobookAuthors answer an Audible author by ASIN (audnexus), first
	// answer wins: an Author identified by its ASIN ([Registry.Lookup],
	// since 2026-12-13) and Add New's author link (2026-11-10 design D11).
	AudiobookAuthors []AudiobookAuthorProvider
	// SimilarArtists list the artists similar to an Artist, by its
	// MusicBrainz id (listenbrainz), first answer wins; the gateway asks
	// only when the primary provider gave the Artist none, which MusicBrainz
	// never does (owner, 2026-12-16, design §13).
	SimilarArtists []SimilarArtistsProvider
	// Plex supplies Plex's own season and episode ids for a series
	// (PlexProvider), first answer wins. A plex client is also an
	// IDResolver, which is how a Movie or Series gets its KeyPlex id.
	Plex []PlexProvider
	// ImageSets choose an item's image set (MediUX), first answer wins.
	ImageSets []ImageSetProvider
	// Trailers list the videos named for a movie or series (TMDB, then
	// TheTVDB for a series): the first that lists any answers.
	Trailers []TrailerProvider
}

// ArtistReleaser is the first ArtistProvider in priority order that lists an
// artist's releases (ArtistReleaser), or nil when none does.
func (r *Registry) ArtistReleaser() ArtistReleaser {
	if r == nil {
		return nil
	}
	for _, p := range r.Artists {
		if ar, ok := p.(ArtistReleaser); ok {
			return ar
		}
	}
	return nil
}

// Lookup fetches a single entity of kind, identified by ids, from the first
// provider in priority order whose call succeeds. "First-wins" here means
// the first provider whose call succeeds, not a field-level merge across
// providers of the same kind (layering a MusicBrainz rating onto an
// Audnexus audiobook, for example) -- that composition is the gateway's
// job, calling Lookup once per kind it needs and combining results itself.
func (r *Registry) Lookup(ctx context.Context, kind commonv1.MediaKind, ids ExternalIDs) (any, error) {
	switch kind {
	case commonv1.MediaKindMovie:
		return lookupFirst(r.Movies, func(p MovieProvider) (*Movie, error) {
			if tmdbID, ok := ids[KeyTMDB]; ok {
				return p.Movie(ctx, tmdbID, "")
			}
			return p.FindMovie(ctx, ids)
		})
	case commonv1.MediaKindSeries:
		tvdbID, ok := ids[KeyTVDB]
		if !ok {
			return nil, fmt.Errorf("metadata: series lookup requires %q in ExternalIDs", KeyTVDB)
		}
		return lookupFirst(r.Series, func(p SeriesProvider) (*Series, error) { return p.Series(ctx, tvdbID) })
	case commonv1.MediaKindArtist:
		mbid, ok := ids[KeyMBArtist]
		if !ok {
			return nil, fmt.Errorf("metadata: artist lookup requires %q in ExternalIDs", KeyMBArtist)
		}
		return lookupFirst(r.Artists, func(p ArtistProvider) (*Artist, error) { return p.Artist(ctx, mbid) })
	case commonv1.MediaKindAuthor:
		// An author keyed by an Audible ASIN alone ([AuthorIDs]) is the
		// audiobook provider's: no book provider knows the key.
		if asin := ids[KeyASIN]; asin != "" && ids[KeyOpenLibraryAuthor] == "" {
			region := ids["region"]
			if region == "" {
				region = "us"
			}
			return lookupFirst(r.AudiobookAuthors, func(p AudiobookAuthorProvider) (*Author, error) {
				return p.AudiobookAuthor(ctx, asin, region)
			})
		}
		return lookupFirst(r.Books, func(p BookProvider) (*Author, error) { return p.Author(ctx, ids) })
	case commonv1.MediaKindAudiobook:
		asin, ok := ids[KeyASIN]
		if !ok {
			return nil, fmt.Errorf("metadata: audiobook lookup requires %q in ExternalIDs", KeyASIN)
		}
		// AudiobookSpec.Region (design §4.2) has ten possible marketplaces,
		// not just "us" -- so the caller (app/catalog/metadata/target.go's
		// externalIDs) stuffs it into ids["region"] the same way
		// rpc.go's lookupEpisodes stuffs an episode order into
		// ids["order"]: Lookup's signature is fixed at (kind, ExternalIDs),
		// so an id-shaped extra parameter travels through the map rather
		// than widening the method. Defaulting to "us" when absent keeps
		// every existing caller (which never set it) working exactly as
		// before.
		region := ids["region"]
		if region == "" {
			region = "us"
		}
		return lookupFirst(r.Audiobooks, func(p AudiobookProvider) (*Audiobook, error) {
			a, err := p.Audiobook(ctx, asin, region)
			if err != nil || a == nil || len(a.Chapters) > 0 {
				return a, err
			}
			// The chapter markers are a request of their own (Audnexus's
			// /books/{asin}/chapters); a failure leaves the audiobook
			// without them rather than failing it (2026-11-10 design §5.4).
			if ch, cerr := p.Chapters(ctx, asin, region); cerr == nil {
				a.Chapters = ch
			}
			return a, nil
		})
	case commonv1.MediaKindComic:
		return lookupFirst(r.Comics, func(p ComicProvider) (*ComicVolume, error) { return p.Volume(ctx, ids) })
	case commonv1.MediaKindAlbum:
		mbReleaseGroupID, ok := ids[KeyMBReleaseGroup]
		if !ok {
			return nil, fmt.Errorf("metadata: album lookup requires %q in ExternalIDs", KeyMBReleaseGroup)
		}
		return lookupFirst(r.Artists, func(p ArtistProvider) (*Album, error) { return p.Album(ctx, mbReleaseGroupID) })
	case commonv1.MediaKindBook:
		return lookupFirst(r.Books, func(p BookProvider) (*Book, error) { return p.Book(ctx, ids) })
	default:
		// MediaKindEpisode and MediaKindIssue are deliberately absent, not
		// just unimplemented: both are 1:many children whose provider call
		// returns a list scoped by their parent's id (SeriesProvider.
		// Episodes(tvdbID, order), ComicProvider.Issues(volumeID)), and
		// "first entity from the first provider that succeeds" -- what
		// Lookup does for every case above -- is the wrong shape for a
		// list, exactly as this package's task C6 predecessor found for
		// Episode (see app/catalog/metadata/rpc.go's lookupEpisodes, which
		// bypasses this switch entirely). app/catalog/metadata/rpc.go's
		// lookupIssues is Issue's counterpart to lookupEpisodes, for the
		// same reason. Neither belongs here.
		return nil, fmt.Errorf("metadata: Lookup does not support kind %q", kind)
	}
}

// lookupFirst calls call against each provider in order, returning the
// first success. It joins every provider's error when all fail, and falls
// back to ErrNoProvider -- which wraps ErrNotFound, so a caller can always
// errors.Is against ErrNotFound -- when providers is empty.
func lookupFirst[P any, T any](providers []P, call func(P) (*T, error)) (*T, error) {
	var errs []error
	for _, p := range providers {
		v, err := call(p)
		if err == nil {
			return v, nil
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return nil, ErrNoProvider
	}
	return nil, errors.Join(errs...)
}
