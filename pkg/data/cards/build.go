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

package cards

import (
	"cmp"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// The builders: one card per parent item, each made from its message alone
// -- what the library page sorts and filters by is the item's own (a
// movie's file facts its status carries, a series' episode counts and
// seasons, a container's rollup), so a card needs no other object. Episodes,
// albums, issues and an author's books are children and have no card.

// card is what every kind's card takes of its message beside the kind's
// own fields: its id, kind and title (the provider's, else the id), its
// lasting id and when it was made, its artwork, and a removal asked of it.
type card struct {
	id, uid, title                              string
	kind                                        mediakind.Kind
	created                                     *timestamppb.Timestamp
	artwork                                     []*pb.Artwork
	overlay                                     *pb.OverlayEntry
	deleteRequested, deleteFiles, deleteExclude bool
	deleteError                                 string
}

// finish fills li with what every card reads of c.
func finish(ns string, li LibraryItem, c card) LibraryItem {
	li.Ref = Ref{Namespace: ns, Name: c.id}
	li.Kind, li.Title = c.kind, cmp.Or(c.title, c.id)
	li.ArtKey = ArtKeyOf(string(c.kind), c.uid, artPoster)
	if c.created != nil {
		li.Added = c.created.AsTime()
	} else {
		li.Added = time.Time{}
	}
	li.Poster = posterArt(c.kind, c.uid, c.artwork, c.overlay)
	if c.deleteRequested {
		li.DeleteMode = "records"
		if c.deleteFiles {
			li.DeleteMode = "files"
		}
	}
	li.DeleteExclude, li.DeleteError = c.deleteExclude, c.deleteError
	return li
}

// Movie is a Movie's card in namespace ns.
func Movie(ns string, v *pb.Movie) LibraryItem {
	st, md := v.GetState(), v.GetMetadata()
	li := LibraryItem{
		Tab: TabMovies, Monitored: monitoredOrDefault(v.Monitored),
		Phase: Word(st.GetPhase()), HasFile: st.GetHasFile(), QualityProfileRef: v.GetQualityProfile(),
		ProviderID: idOf(v.GetTmdbId()),
		RootFolder: v.GetRootFolder(), Path: st.GetPath(), Tags: v.GetTags(),
		MinimumAvailability: lowerWord(v.GetMinimumAvailability()),
		Year:                md.GetYear(),
		Genres:              md.GetGenres(), Keywords: md.GetKeywords(), Studios: md.GetStudios(), Countries: md.GetCountries(),
		OriginalLanguage: langTag(md.GetOriginalLanguage()),
		Certification:    md.GetCertification(), RuntimeMinutes: md.GetRuntimeMinutes(), Ratings: md.GetRatings(),
		ReleaseStatus: md.GetStatus(), Collection: md.GetCollection().GetName(),
		InCinemas: momentOf(md.GetInCinemas()), DigitalRelease: momentOf(md.GetDigitalRelease()), PhysicalRelease: momentOf(md.GetPhysicalRelease()),
	}
	if st.GetHasFile() {
		li.Quality = st.GetFileQuality().GetName()
		li.SizeBytes = st.GetFileSizeBytes()
		li.VideoCodec, li.HDR = st.GetFileVideoCodec(), st.GetFileHdr()
		li.AudioLanguages = st.GetFileAudioLanguages()
	}
	return finish(ns, li, card{
		id: v.GetId(), kind: mediakind.Movie, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(),
		artwork: st.GetArtwork(), overlay: st.GetOverlay(),
		deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
	})
}

// Series is a Series' card in namespace ns: on the Anime tab when its root
// folder is one of animeRoots, on TV otherwise.
func Series(ns string, v *pb.Series, animeRoots map[string]bool) LibraryItem {
	st, md := v.GetState(), v.GetMetadata()
	li := LibraryItem{
		Tab: TabTV, Monitored: monitoredOrDefault(v.Monitored),
		Phase: Word(st.GetPhase()), QualityProfileRef: v.GetQualityProfile(),
		HasFile:         st.GetEpisodeFileCount() > 0,
		MissingEpisodes: st.GetMissingEpisodeCount(), DownloadingEpisodes: st.GetDownloadingEpisodeCount(),
		ProviderID: idOf(v.GetTvdbId()),
		RootFolder: v.GetRootFolder(), Path: st.GetPath(), Tags: v.GetTags(),
		SeriesType:   lowerWord(v.GetSeriesType()),
		EpisodeCount: st.GetEpisodeCount(), EpisodeFileCount: st.GetEpisodeFileCount(),
		NextAiring: momentOf(st.GetNextAiring()), PreviousAiring: momentOf(st.GetPreviousAiring()),
		Year:   md.GetYear(),
		Genres: md.GetGenres(), SubGenres: md.GetSubGenres(), Keywords: md.GetKeywords(),
		Studios: md.GetStudios(), Countries: md.GetCountries(), Networks: md.GetNetworks(),
		OriginalLanguage: langTag(md.GetOriginalLanguage()),
		Certification:    md.GetCertification(), RuntimeMinutes: md.GetRuntimeMinutes(), Ratings: md.GetRatings(),
		ReleaseStatus: md.GetStatus(), FirstAired: momentOf(md.GetFirstAired()),
	}
	if len(li.Networks) == 0 && md.GetNetwork() != "" {
		li.Networks = []string{md.GetNetwork()}
	}
	for _, s := range st.GetSeasons() {
		li.SizeBytes += s.GetSizeBytes()
		if s.GetNumber() > 0 {
			li.SeasonCount++
		}
	}
	if animeRoots[li.RootFolder] {
		li.Tab = TabAnime
	}
	return finish(ns, li, card{
		id: v.GetId(), kind: mediakind.Series, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(),
		artwork: st.GetArtwork(), overlay: st.GetOverlay(),
		deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
	})
}

// Artist is an Artist's card in namespace ns.
func Artist(ns string, v *pb.Artist) LibraryItem {
	st, md := v.GetState(), v.GetMetadata()
	li := LibraryItem{
		Tab: TabMusic, Monitored: monitoredOrDefault(v.Monitored),
		Phase: Word(st.GetPhase()), HasFile: st.GetAlbumFileCount() > 0, QualityProfileRef: v.GetQualityProfile(),
		ChildFileCount: st.GetAlbumFileCount(),
		ProviderID:     v.GetMusicBrainzId(), Tags: v.GetTags(), RootFolder: v.GetRootFolder(), Path: st.GetPath(),
		Genres: md.GetGenres(), Ratings: md.GetRatings(), ReleaseStatus: md.GetStatus(),
	}
	withRollup(&li, st)
	if md.GetCountry() != "" {
		li.Countries = []string{md.GetCountry()}
	}
	return finish(ns, li, card{
		id: v.GetId(), kind: mediakind.Artist, title: md.GetName(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
		deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
	})
}

// Author is an Author's card in namespace ns.
func Author(ns string, v *pb.Author) LibraryItem {
	st, md := v.GetState(), v.GetMetadata()
	li := LibraryItem{
		Tab: TabBooks, Monitored: monitoredOrDefault(v.Monitored),
		Phase: Word(st.GetPhase()), HasFile: st.GetBookFileCount() > 0, QualityProfileRef: v.GetQualityProfile(),
		ChildFileCount: st.GetBookFileCount(),
		ProviderID:     v.GetOpenLibraryId(), Tags: v.GetTags(), RootFolder: v.GetRootFolder(), Path: st.GetPath(),
		Genres: md.GetGenres(), Ratings: md.GetRatings(),
	}
	if li.ProviderID == "" {
		// An author of audiobooks is known by its Audible id alone,
		// under the prefix an audiobook's is: the two never coincide.
		li.ProviderID = prefixedID(ProviderIDASIN, v.GetAsin())
	}
	withRollup(&li, st)
	return finish(ns, li, card{
		id: v.GetId(), kind: mediakind.Author, title: md.GetName(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
		deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
	})
}

// Book is a Book's card in namespace ns, false for an author's book, which
// is carded under its author.
func Book(ns string, v *pb.Book) (LibraryItem, bool) {
	if v.GetAuthor() != "" {
		return LibraryItem{}, false
	}
	st, md := v.GetState(), v.GetMetadata()
	li := LibraryItem{
		Tab: TabBooks, Monitored: monitoredOrDefault(v.Monitored),
		Phase: Word(st.GetPhase()), HasFile: st.GetHasFile(),
		ProviderID: prefixedID(ProviderIDOpenLibrary, v.GetWorkId()), Path: st.GetPath(),
		QualityProfileRef: v.GetQualityProfile(), RootFolder: v.GetRootFolder(),
		Released: momentOf(md.GetReleaseDate()), Year: yearOf(md.GetReleaseDate()),
		Genres: md.GetGenres(), Keywords: md.GetSubjects(), Ratings: md.GetRatings(),
	}
	if st.GetHasFile() {
		li.Quality = st.GetFileQuality().GetName()
	}
	if md.GetPublisher() != "" {
		li.Studios = []string{md.GetPublisher()}
	}
	return finish(ns, li, card{
		id: v.GetId(), kind: mediakind.Book, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
		deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
	}), true
}

// Audiobook is an Audiobook's card in namespace ns.
func Audiobook(ns string, v *pb.Audiobook) LibraryItem {
	st, md := v.GetState(), v.GetMetadata()
	li := LibraryItem{
		Tab: TabAudiobooks, Monitored: monitoredOrDefault(v.Monitored),
		Phase: Word(st.GetPhase()), HasFile: st.GetHasFile(), QualityProfileRef: v.GetQualityProfile(),
		ProviderID: prefixedID(ProviderIDASIN, v.GetAsin()), Tags: v.GetTags(), RootFolder: v.GetRootFolder(), Path: st.GetPath(),
		Container: v.GetAuthor(),
		Released:  momentOf(md.GetReleaseDate()), Year: yearOf(md.GetReleaseDate()),
		Genres: md.GetGenres(), Ratings: md.GetRatings(), RuntimeMinutes: md.GetRuntimeMinutes(),
		OriginalLanguage: langTag(md.GetLanguage()),
	}
	if st.GetHasFile() {
		li.Quality = st.GetFileQuality().GetName()
	}
	if md.GetPublisher() != "" {
		li.Studios = []string{md.GetPublisher()}
	}
	return finish(ns, li, card{
		id: v.GetId(), kind: mediakind.Audiobook, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
		deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
	})
}

// Comic is a Comic's card in namespace ns.
func Comic(ns string, v *pb.Comic) LibraryItem {
	st, md := v.GetState(), v.GetMetadata()
	li := LibraryItem{
		Tab: TabComics, Monitored: monitoredOrDefault(v.Monitored),
		Phase: Word(st.GetPhase()), HasFile: st.GetIssueFileCount() > 0, QualityProfileRef: v.GetQualityProfile(),
		ChildFileCount: st.GetIssueFileCount(),
		ProviderID:     prefixedID(v.GetSource(), v.GetSourceId()), Tags: v.GetTags(), RootFolder: v.GetRootFolder(), Path: st.GetPath(),
		Year: md.GetYear(), Genres: md.GetGenres(), Ratings: md.GetRatings(), Certification: md.GetAgeRating(),
		ReleaseStatus: md.GetStatus(),
	}
	withRollup(&li, st)
	if md.GetPublisher() != "" {
		li.Studios = []string{md.GetPublisher()}
	}
	return finish(ns, li, card{
		id: v.GetId(), kind: mediakind.Comic, title: md.GetTitle(), uid: v.GetUid(), created: v.GetCreatedAt(), artwork: st.GetArtwork(),
		deleteRequested: st.GetDeleteRequested(), deleteFiles: st.GetDeleteFiles(), deleteExclude: st.GetDeleteAddExclusion(), deleteError: st.GetDeleteError(),
	})
}
