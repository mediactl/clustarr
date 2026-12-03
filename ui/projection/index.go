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

package projection

import (
	"cmp"
	"path"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/mirror"
)

// Index is the lookup ui/plex needs over the catalogue's movies, series and
// episodes, as the data service carries them: by lasting id (Plex's
// ratingKey, D.3), by the external ids a Plex match request's guid carries
// (tmdb, tvdb, imdb -- D.4), a series' episodes (for the /children and
// /grandchildren routes, D.2), and the movie and episode files by path
// suffix (rule 0 of the filename-match spec, 2026-09-30) -- and, under
// [IndexOptions.Music], the same over artists, albums, authors and
// audiobooks for the music and audiobook roots (2026-11-10 design §7.5).
// It is built from the projection's mirror ([IndexOf]) on demand: the Plex
// provider is an occasional, unauthenticated protocol call from Plex Media
// Server, which asks in bursts, so ui memoises one Index for [IndexTTL]
// ([IndexMemo]). An Index is shared by concurrent requests and is
// read-only; the messages it holds are the mirror's, never changed.
type Index struct {
	// ns is the namespace the data service serves, which every object here
	// is of: a name lookup in another finds nothing.
	ns string

	movies   map[string]*pb.Movie
	series   map[string]*pb.Series
	episodes map[string]*pb.Episode

	tmdbMovies map[int64]*pb.Movie
	tmdbSeries map[int64]*pb.Series
	tvdbSeries map[int64]*pb.Series
	imdbMovies map[string]*pb.Movie
	imdbSeries map[string]*pb.Series

	// plexIDs maps a Plex metadata id to what it names ([Index.ByPlexID]);
	// plexShared holds the ids two items claim, which name neither.
	plexIDs    map[string]plexRef
	plexShared map[string]bool
	// collections buckets movies by their TMDB collection id, and
	// collectionPlex maps a collection's Plex id to that TMDB id
	// ([Index.CollectionByPlexID]); a Plex id two collections claim is in
	// collectionPlexShared and names neither.
	collections          map[int64][]*pb.Movie
	collectionPlex       map[string]int64
	collectionPlexShared map[string]bool

	// episodesBySeries buckets every episode by its series' lasting id;
	// episodeSeries is its reverse, for [Index.SeriesOfEpisode].
	episodesBySeries map[string][]*pb.Episode
	episodeSeries    map[string]string
	// The same objects by name, which a file's media reference names them
	// by.
	movieByName   map[string]*pb.Movie
	episodeByName map[string]*pb.Episode
	// filesByBase buckets every movie and episode file -- and, under
	// [IndexOptions.Music], every album and audiobook one -- by its base
	// name, for [Index.FilesEndingWith].
	filesByBase map[string][]*pb.MediaFile

	// The music and audiobook roots' lookups, built only under
	// [IndexOptions.Music]; music records whether they were.
	music      bool
	artists    map[string]*pb.Artist
	albums     map[string]*pb.Album
	authors    map[string]*pb.Author
	audiobooks map[string]*pb.Audiobook

	artistByName    map[string]*pb.Artist
	albumByName     map[string]*pb.Album
	authorByName    map[string]*pb.Author
	audiobookByName map[string]*pb.Audiobook
	// mbArtists and mbAlbums resolve a match request's "mbid://" guid
	// ([Index.ByMBID]); asins an "asin://" one ([Index.ByASIN]).
	mbArtists map[string]*pb.Artist
	mbAlbums  map[string]*pb.Album
	asins     map[string]*pb.Audiobook
	// albumsByArtist buckets every album by its artist's lasting id, by
	// release date then title; albumArtist is its reverse. The audiobook
	// pair is the same through an audiobook's author (design D11), and
	// unlinkedAudiobooks buckets the audiobooks with no author by their
	// first credited author's name, for the audiobooks root's synthetic
	// artist (design §7.2).
	albumsByArtist     map[string][]*pb.Album
	albumArtist        map[string]string
	audiobooksByAuthor map[string][]*pb.Audiobook
	audiobookAuthor    map[string]string
	unlinkedAudiobooks map[string][]*pb.Audiobook

	mediaFileByName map[string]*pb.MediaFile
}

// IndexOptions are what [IndexOf] builds beyond the movies, series and
// episodes.
type IndexOptions struct {
	// Music builds the music and audiobook roots' lookups.
	Music bool
}

// Namespace is the namespace every object of the index is of: the data
// service's.
func (idx *Index) Namespace() string { return idx.ns }

// key is the name lookup's key of name in namespace: name in the
// service's namespace, nothing in another.
func (idx *Index) key(namespace, name string) string {
	if namespace != idx.ns {
		return "\x00"
	}
	return name
}

// IndexOf builds the Index of what m holds, in namespace ns. A nil mirror
// is an empty Index.
func IndexOf(m *mirror.Mirror, ns string, o IndexOptions) *Index {
	idx := &Index{
		ns:     ns,
		movies: map[string]*pb.Movie{}, series: map[string]*pb.Series{}, episodes: map[string]*pb.Episode{},
		tmdbMovies: map[int64]*pb.Movie{}, tmdbSeries: map[int64]*pb.Series{}, tvdbSeries: map[int64]*pb.Series{},
		imdbMovies: map[string]*pb.Movie{}, imdbSeries: map[string]*pb.Series{},
		plexIDs: map[string]plexRef{}, plexShared: map[string]bool{},
		collections: map[int64][]*pb.Movie{}, collectionPlex: map[string]int64{}, collectionPlexShared: map[string]bool{},
		episodesBySeries: map[string][]*pb.Episode{}, episodeSeries: map[string]string{},
		movieByName: map[string]*pb.Movie{}, episodeByName: map[string]*pb.Episode{},
		filesByBase: map[string][]*pb.MediaFile{},
		music:       o.Music,
		artists:     map[string]*pb.Artist{}, albums: map[string]*pb.Album{}, authors: map[string]*pb.Author{},
		audiobooks:   map[string]*pb.Audiobook{},
		artistByName: map[string]*pb.Artist{}, albumByName: map[string]*pb.Album{}, authorByName: map[string]*pb.Author{},
		audiobookByName: map[string]*pb.Audiobook{},
		mbArtists:       map[string]*pb.Artist{}, mbAlbums: map[string]*pb.Album{}, asins: map[string]*pb.Audiobook{},
		albumsByArtist: map[string][]*pb.Album{}, albumArtist: map[string]string{},
		audiobooksByAuthor: map[string][]*pb.Audiobook{}, audiobookAuthor: map[string]string{},
		unlinkedAudiobooks: map[string][]*pb.Audiobook{},
		mediaFileByName:    map[string]*pb.MediaFile{},
	}
	if m == nil {
		return idx
	}
	for _, mv := range mirror.All[*pb.Movie](m, mirror.Movies) {
		idx.movies[mv.GetUid()] = mv
		idx.movieByName[mv.GetId()] = mv
		if id := mv.GetTmdbId(); id != 0 {
			idx.tmdbMovies[id] = mv
		}
		md := mv.GetMetadata()
		if imdb := md.GetExternalIds()["imdb"]; imdb != "" {
			idx.imdbMovies[imdb] = mv
		}
		idx.addPlexID(md.GetExternalIds()["plex"], plexRef{uid: mv.GetUid()})
		if col := md.GetCollection(); col.GetTmdbId() != 0 {
			idx.collections[col.GetTmdbId()] = append(idx.collections[col.GetTmdbId()], mv)
			idx.addCollectionPlexID(col.GetPlexId(), col.GetTmdbId())
		}
	}
	for _, ms := range idx.collections {
		slices.SortFunc(ms, func(a, b *pb.Movie) int {
			return cmp.Or(cmp.Compare(a.GetMetadata().GetYear(), b.GetMetadata().GetYear()), cmp.Compare(a.GetId(), b.GetId()))
		})
	}
	seriesByName := map[string]*pb.Series{}
	for _, s := range mirror.All[*pb.Series](m, mirror.Series) {
		idx.series[s.GetUid()] = s
		seriesByName[s.GetId()] = s
		if id := s.GetTvdbId(); id != 0 {
			idx.tvdbSeries[id] = s
		}
		md := s.GetMetadata()
		if imdb := md.GetExternalIds()["imdb"]; imdb != "" {
			idx.imdbSeries[imdb] = s
		}
		if tmdb, err := strconv.ParseInt(md.GetExternalIds()["tmdb"], 10, 64); err == nil && tmdb != 0 {
			idx.tmdbSeries[tmdb] = s
		}
		idx.addPlexID(md.GetExternalIds()["plex"], plexRef{uid: s.GetUid()})
		for _, ps := range md.GetPlexSeasons() {
			idx.addPlexID(ps.GetId(), plexRef{uid: s.GetUid(), season: ps.GetNumber(), isSeason: true})
		}
	}
	for _, ep := range mirror.All[*pb.Episode](m, mirror.Episodes) {
		idx.episodes[ep.GetUid()] = ep
		idx.addPlexID(ep.GetPlexId(), plexRef{uid: ep.GetUid()})
		idx.episodeByName[ep.GetId()] = ep
		if s, ok := seriesByName[ep.GetSeries()]; ok {
			idx.episodesBySeries[s.GetUid()] = append(idx.episodesBySeries[s.GetUid()], ep)
			idx.episodeSeries[ep.GetUid()] = s.GetUid()
		}
	}
	if o.Music {
		idx.indexMusic(m)
	}
	for _, f := range mirror.All[*pb.MediaFile](m, mirror.Files) {
		switch kindOf(f.GetMedia().GetKind()) {
		case mediakind.Movie, mediakind.Episode:
		case mediakind.Album, mediakind.Audiobook:
			if !o.Music {
				continue
			}
			idx.mediaFileByName[f.GetId()] = f
		default:
			continue
		}
		if f.GetPath() == "" {
			continue
		}
		base := path.Base(f.GetPath())
		idx.filesByBase[base] = append(idx.filesByBase[base], f)
	}
	return idx
}

// indexMusic builds the music and audiobook roots' lookups.
func (idx *Index) indexMusic(m *mirror.Mirror) {
	for _, a := range mirror.All[*pb.Artist](m, mirror.Artists) {
		idx.artists[a.GetUid()] = a
		idx.artistByName[a.GetId()] = a
		if id := a.GetMusicBrainzId(); id != "" {
			idx.mbArtists[id] = a
		}
	}
	for _, al := range mirror.All[*pb.Album](m, mirror.Albums) {
		idx.albums[al.GetUid()] = al
		idx.albumByName[al.GetId()] = al
		if id := al.GetReleaseGroupId(); id != "" {
			idx.mbAlbums[id] = al
		}
		if artist, ok := idx.artistByName[al.GetArtist()]; ok {
			idx.albumsByArtist[artist.GetUid()] = append(idx.albumsByArtist[artist.GetUid()], al)
			idx.albumArtist[al.GetUid()] = artist.GetUid()
		}
	}
	for _, als := range idx.albumsByArtist {
		slices.SortFunc(als, compareAlbums)
	}
	for _, a := range mirror.All[*pb.Author](m, mirror.Authors) {
		idx.authors[a.GetUid()] = a
		idx.authorByName[a.GetId()] = a
	}
	for _, ab := range mirror.All[*pb.Audiobook](m, mirror.Audiobooks) {
		idx.audiobooks[ab.GetUid()] = ab
		idx.audiobookByName[ab.GetId()] = ab
		if asin := ab.GetAsin(); asin != "" {
			idx.asins[asin] = ab
		}
		if ref := ab.GetAuthor(); ref != "" {
			if author, ok := idx.authorByName[ref]; ok {
				idx.audiobooksByAuthor[author.GetUid()] = append(idx.audiobooksByAuthor[author.GetUid()], ab)
				idx.audiobookAuthor[ab.GetUid()] = author.GetUid()
				continue
			}
		}
		name := FirstAuthorName(ab)
		idx.unlinkedAudiobooks[name] = append(idx.unlinkedAudiobooks[name], ab)
	}
	for _, abs := range idx.audiobooksByAuthor {
		slices.SortFunc(abs, compareAudiobooks)
	}
	for _, abs := range idx.unlinkedAudiobooks {
		slices.SortFunc(abs, compareAudiobooks)
	}
}

// FirstAuthorName is an audiobook's first credited author's name, "" for
// one crediting nobody.
func FirstAuthorName(ab *pb.Audiobook) string {
	if authors := ab.GetMetadata().GetAuthors(); len(authors) > 0 {
		return authors[0].GetName()
	}
	return ""
}

func compareAlbums(a, b *pb.Album) int {
	return cmp.Or(
		compareDates(a.GetMetadata().GetReleaseDate(), b.GetMetadata().GetReleaseDate()),
		cmp.Compare(a.GetMetadata().GetTitle(), b.GetMetadata().GetTitle()),
		cmp.Compare(a.GetId(), b.GetId()),
	)
}

func compareAudiobooks(a, b *pb.Audiobook) int {
	return cmp.Or(
		compareDates(a.GetMetadata().GetReleaseDate(), b.GetMetadata().GetReleaseDate()),
		cmp.Compare(a.GetMetadata().GetTitle(), b.GetMetadata().GetTitle()),
		cmp.Compare(a.GetId(), b.GetId()),
	)
}

// compareDates orders two dates, an unknown one last.
func compareDates(a, b *timestamppb.Timestamp) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return a.AsTime().Compare(b.AsTime())
}

// ByUID returns the Movie, Series or Episode with the given UID -- Plex's
// ratingKey, per D.3, always addresses exactly one of the three. A season
// has no object of its own (it is derived from a Series' status.seasons, see
// ui/plex/ratingkey.go's SeasonKey), so this never resolves one.
func (idx *Index) ByUID(uid string) (proto.Message, bool) {
	if m, ok := idx.movies[uid]; ok {
		return m, true
	}
	if s, ok := idx.series[uid]; ok {
		return s, true
	}
	if e, ok := idx.episodes[uid]; ok {
		return e, true
	}
	if a, ok := idx.artists[uid]; ok {
		return a, true
	}
	if al, ok := idx.albums[uid]; ok {
		return al, true
	}
	if a, ok := idx.authors[uid]; ok {
		return a, true
	}
	if ab, ok := idx.audiobooks[uid]; ok {
		return ab, true
	}
	return nil, false
}

// MovieByUID narrows [Index.ByUID] to a Movie.
func (idx *Index) MovieByUID(uid string) (*pb.Movie, bool) {
	m, ok := idx.movies[uid]
	return m, ok
}

// SeriesByUID narrows [Index.ByUID] to a Series.
func (idx *Index) SeriesByUID(uid string) (*pb.Series, bool) {
	s, ok := idx.series[uid]
	return s, ok
}

// EpisodeByUID narrows [Index.ByUID] to an Episode.
func (idx *Index) EpisodeByUID(uid string) (*pb.Episode, bool) {
	e, ok := idx.episodes[uid]
	return e, ok
}

// ByTMDB resolves a match request's "tmdb://<id>" guid (D.4 rule 1): a
// Movie by spec.tmdbID, a Series by status.metadata.externalIDs.tmdb (its
// spec identity is the tvdbID, [Index.ByTVDB], but the metadata gateway
// records the TMDB id too, and a Plex library's folder hints or its own
// agent's guids may name a show by either).
func (idx *Index) ByTMDB(kind mediakind.Kind, id int64) (proto.Message, bool) {
	switch kind {
	case mediakind.Movie:
		m, ok := idx.tmdbMovies[id]
		return m, ok
	case mediakind.Series:
		s, ok := idx.tmdbSeries[id]
		return s, ok
	default:
		return nil, false
	}
}

// ByTVDB resolves a match request's "tvdb://<id>" guid (D.4 rule 1) against
// spec.tvdbID -- Series only, the one catalog kind with a tvdbID.
func (idx *Index) ByTVDB(id int64) (*pb.Series, bool) {
	s, ok := idx.tvdbSeries[id]
	return s, ok
}

// plexRef is what a Plex id names: an item's UID and, for a season, its
// number.
type plexRef struct {
	uid      string
	season   int32
	isSeason bool
}

// addPlexID records what id names; an id two items claim names neither.
func (idx *Index) addPlexID(id string, ref plexRef) {
	if id == "" {
		return
	}
	if prev, ok := idx.plexIDs[id]; ok && prev != ref {
		idx.plexShared[id] = true
	}
	idx.plexIDs[id] = ref
}

// addCollectionPlexID records that a collection's Plex id names TMDB
// collection tmdbID; an id two collections claim names neither.
func (idx *Index) addCollectionPlexID(id string, tmdbID int64) {
	if id == "" {
		return
	}
	if prev, ok := idx.collectionPlex[id]; ok && prev != tmdbID {
		idx.collectionPlexShared[id] = true
	}
	idx.collectionPlex[id] = tmdbID
}

// CollectionMovies is the library's movies of TMDB collection tmdbID,
// oldest first; none for a collection no Movie belongs to.
func (idx *Index) CollectionMovies(tmdbID int64) []*pb.Movie {
	return idx.collections[tmdbID]
}

// CollectionByPlexID resolves a collection's Plex id -- the 24-hex id of
// its plex://collection/ GUID, which PMS asks with once it holds the
// collection under it -- to its TMDB collection id.
func (idx *Index) CollectionByPlexID(id string) (int64, bool) {
	tmdbID, ok := idx.collectionPlex[id]
	if !ok || idx.collectionPlexShared[id] {
		return 0, false
	}
	return tmdbID, true
}

// ByPlexID resolves a Plex metadata id -- the 24-hex id of a plex:// GUID,
// which PMS sends in place of the ratingKey once it holds an item under
// that GUID -- to what it names, in plex.ParseRatingKey's shape: a Movie,
// Series or Episode UID, or a Series UID and season number. An id two
// items claim resolves to neither: the provider never guesses.
func (idx *Index) ByPlexID(id string) (uid string, season int32, isSeason, ok bool) {
	ref, found := idx.plexIDs[id]
	if !found || idx.plexShared[id] {
		return "", 0, false, false
	}
	return ref.uid, ref.season, ref.isSeason, true
}

// ByIMDb resolves a match request's "imdb://tt<id>" guid (D.4 rule 1) against
// status.metadata.externalIDs.imdb, for whichever kind the request names
// (movie or show; D.4's guid resolution never targets a season or episode
// directly -- rule 3 resolves their show first, by this same method).
func (idx *Index) ByIMDb(kind mediakind.Kind, id string) (proto.Message, bool) {
	switch kind {
	case mediakind.Movie:
		m, ok := idx.imdbMovies[id]
		return m, ok
	case mediakind.Series:
		s, ok := idx.imdbSeries[id]
		return s, ok
	default:
		return nil, false
	}
}

// Movies returns every indexed Movie, for D.4 rule 2's title/alternate-title
// scan when no guid resolves a match. Order is unspecified; a caller that
// needs a stable order (ui/plex/match.go) sorts it.
func (idx *Index) Movies() []*pb.Movie {
	out := make([]*pb.Movie, 0, len(idx.movies))
	for _, m := range idx.movies {
		out = append(out, m)
	}
	return out
}

// AllSeries returns every indexed Series, [Index.Movies]'s counterpart for
// D.4 rule 2's show matching.
func (idx *Index) AllSeries() []*pb.Series {
	out := make([]*pb.Series, 0, len(idx.series))
	for _, s := range idx.series {
		out = append(out, s)
	}
	return out
}

// Episodes returns every Episode owned by the Series with the given UID,
// for the /children (a season's episodes) and /grandchildren (a show's
// episodes) routes. Order is unspecified; ui/plex/children.go sorts it by
// season and episode number. The slice is a copy: an Index is shared by
// every request inside [IndexTTL], and a caller sorting the index's own
// slice in place would race every other reader.
func (idx *Index) Episodes(seriesUID string) []*pb.Episode {
	return append([]*pb.Episode(nil), idx.episodesBySeries[seriesUID]...)
}

// SeriesOfEpisode returns the Series that owns the Episode with the given
// UID -- [Index.Episodes]' reverse, for a ratingKey that resolves straight
// to an Episode (spec §D.3: an episode's ratingKey is its own UID, with no
// season or series segment), which still needs its show and season to build
// its parent/grandparent fields (spec §D.5).
func (idx *Index) SeriesOfEpisode(episodeUID string) (*pb.Series, bool) {
	owner, ok := idx.episodeSeries[episodeUID]
	if !ok {
		return nil, false
	}
	s, ok := idx.series[owner]
	return s, ok
}

// FilesEndingWith returns the movie and episode MediaFiles -- and, under
// [IndexOptions.Music], the album and audiobook ones -- whose spec.path
// ends with "/"+rel. rel is a clean relative path to the file from some
// folder above it, as Plex names a match request's file relative to its
// own library folder; the caller cleans and vets it.
func (idx *Index) FilesEndingWith(rel string) []*pb.MediaFile {
	suffix := "/" + rel
	var out []*pb.MediaFile
	for _, f := range idx.filesByBase[path.Base(rel)] {
		if strings.HasSuffix(f.GetPath(), suffix) {
			out = append(out, f)
		}
	}
	return out
}

// MovieByName returns the Movie a MediaFile's spec.mediaRef names.
func (idx *Index) MovieByName(namespace, name string) (*pb.Movie, bool) {
	m, ok := idx.movieByName[idx.key(namespace, name)]
	return m, ok
}

// EpisodeByName returns the Episode a MediaFile's spec.mediaRef names.
func (idx *Index) EpisodeByName(namespace, name string) (*pb.Episode, bool) {
	e, ok := idx.episodeByName[idx.key(namespace, name)]
	return e, ok
}

// Music reports whether the music and audiobook lookups below were built
// ([IndexOptions.Music]); without them every one answers "not found".
func (idx *Index) Music() bool { return idx.music }

// ArtistByUID narrows [Index.ByUID] to an Artist.
func (idx *Index) ArtistByUID(uid string) (*pb.Artist, bool) {
	a, ok := idx.artists[uid]
	return a, ok
}

// AlbumByUID narrows [Index.ByUID] to an Album.
func (idx *Index) AlbumByUID(uid string) (*pb.Album, bool) {
	a, ok := idx.albums[uid]
	return a, ok
}

// AuthorByUID narrows [Index.ByUID] to an Author.
func (idx *Index) AuthorByUID(uid string) (*pb.Author, bool) {
	a, ok := idx.authors[uid]
	return a, ok
}

// AudiobookByUID narrows [Index.ByUID] to an Audiobook.
func (idx *Index) AudiobookByUID(uid string) (*pb.Audiobook, bool) {
	a, ok := idx.audiobooks[uid]
	return a, ok
}

// Artists returns every indexed Artist, for the music root's title match.
// Order is unspecified; the caller sorts.
func (idx *Index) Artists() []*pb.Artist {
	out := make([]*pb.Artist, 0, len(idx.artists))
	for _, a := range idx.artists {
		out = append(out, a)
	}
	return out
}

// Albums returns every indexed Album. Order is unspecified.
func (idx *Index) Albums() []*pb.Album {
	out := make([]*pb.Album, 0, len(idx.albums))
	for _, a := range idx.albums {
		out = append(out, a)
	}
	return out
}

// Authors returns every indexed Author. Order is unspecified.
func (idx *Index) Authors() []*pb.Author {
	out := make([]*pb.Author, 0, len(idx.authors))
	for _, a := range idx.authors {
		out = append(out, a)
	}
	return out
}

// Audiobooks returns every indexed Audiobook. Order is unspecified.
func (idx *Index) Audiobooks() []*pb.Audiobook {
	out := make([]*pb.Audiobook, 0, len(idx.audiobooks))
	for _, a := range idx.audiobooks {
		out = append(out, a)
	}
	return out
}

// AlbumsOf returns the Albums whose spec.artistRef names the Artist with
// the given UID, by release date then title (the music root's
// artist->albums children). The slice is a copy, as [Index.Episodes]' is.
func (idx *Index) AlbumsOf(artistUID string) []*pb.Album {
	return append([]*pb.Album(nil), idx.albumsByArtist[artistUID]...)
}

// ArtistOfAlbum returns the Artist an Album's spec.artistRef names,
// [Index.AlbumsOf]'s reverse.
func (idx *Index) ArtistOfAlbum(albumUID string) (*pb.Artist, bool) {
	owner, ok := idx.albumArtist[albumUID]
	if !ok {
		return nil, false
	}
	a, ok := idx.artists[owner]
	return a, ok
}

// AudiobooksOf returns the Audiobooks whose spec.authorRef names the Author
// with the given UID, by release date then title. The slice is a copy.
func (idx *Index) AudiobooksOf(authorUID string) []*pb.Audiobook {
	return append([]*pb.Audiobook(nil), idx.audiobooksByAuthor[authorUID]...)
}

// AuthorOfAudiobook returns the Author an Audiobook's spec.authorRef names,
// false for an Audiobook without one (see [Index.UnlinkedAudiobooks]).
func (idx *Index) AuthorOfAudiobook(audiobookUID string) (*pb.Author, bool) {
	owner, ok := idx.audiobookAuthor[audiobookUID]
	if !ok {
		return nil, false
	}
	a, ok := idx.authors[owner]
	return a, ok
}

// UnlinkedAudiobooks returns the Audiobooks with no resolvable
// spec.authorRef, bucketed by their first credited author's name
// ([FirstAuthorName]; "" for one crediting nobody), each bucket by release
// date then title: the audiobooks root's synthetic artists (design §7.2).
// The map and its slices are copies.
func (idx *Index) UnlinkedAudiobooks() map[string][]*pb.Audiobook {
	out := make(map[string][]*pb.Audiobook, len(idx.unlinkedAudiobooks))
	for name, abs := range idx.unlinkedAudiobooks {
		out[name] = append([]*pb.Audiobook(nil), abs...)
	}
	return out
}

// ByMBID resolves a match request's "mbid://<id>" guid (design §7.3): an
// Artist by spec.musicBrainzID for kind artist, an Album by
// spec.releaseGroupID for kind album. A recording id names no object of
// its own (a track is a slice of its Album's status.tracks), so no other
// kind resolves.
func (idx *Index) ByMBID(kind mediakind.Kind, id string) (proto.Message, bool) {
	switch kind {
	case mediakind.Artist:
		a, ok := idx.mbArtists[id]
		return a, ok
	case mediakind.Album:
		a, ok := idx.mbAlbums[id]
		return a, ok
	default:
		return nil, false
	}
}

// ByASIN resolves a match request's "asin://<ASIN>" guid against Audiobook
// spec.asin (design §7.3).
func (idx *Index) ByASIN(asin string) (*pb.Audiobook, bool) {
	a, ok := idx.asins[asin]
	return a, ok
}

// ArtistByName returns the Artist an Album's spec.artistRef names.
func (idx *Index) ArtistByName(namespace, name string) (*pb.Artist, bool) {
	a, ok := idx.artistByName[idx.key(namespace, name)]
	return a, ok
}

// AlbumByName returns the Album a MediaFile's spec.mediaRef names.
func (idx *Index) AlbumByName(namespace, name string) (*pb.Album, bool) {
	a, ok := idx.albumByName[idx.key(namespace, name)]
	return a, ok
}

// AuthorByName returns the Author an Audiobook's spec.authorRef names.
func (idx *Index) AuthorByName(namespace, name string) (*pb.Author, bool) {
	a, ok := idx.authorByName[idx.key(namespace, name)]
	return a, ok
}

// AudiobookByName returns the Audiobook a MediaFile's spec.mediaRef names.
func (idx *Index) AudiobookByName(namespace, name string) (*pb.Audiobook, bool) {
	a, ok := idx.audiobookByName[idx.key(namespace, name)]
	return a, ok
}

// MediaFileByName returns the album or audiobook MediaFile an Album's
// status.tracks[].fileRef or an Audiobook's status.fileRefs names, under
// [IndexOptions.Music] only.
func (idx *Index) MediaFileByName(namespace, name string) (*pb.MediaFile, bool) {
	f, ok := idx.mediaFileByName[idx.key(namespace, name)]
	return f, ok
}
