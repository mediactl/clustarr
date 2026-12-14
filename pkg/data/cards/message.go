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
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// ItemMessage is li as the data service answers it (clustarr.v1.LibraryItem),
// field for field; ItemOf reads it back (TestAnItemSurvivesItsMessage).
func ItemMessage(li LibraryItem) *pb.LibraryItem {
	return &pb.LibraryItem{
		Name: li.Ref.Name, Kind: KindEnum(li.Kind), Tab: string(li.Tab), Title: li.Title, Monitored: li.Monitored, Phase: li.Phase,
		HasFile: li.HasFile, MissingEpisodes: li.MissingEpisodes, DownloadingEpisodes: li.DownloadingEpisodes,
		MissingChildren: li.MissingChildren, DownloadingChildren: li.DownloadingChildren, CutoffUnmetChildren: li.CutoffUnmetChildren,
		ChildFileCount: li.ChildFileCount, DeleteMode: li.DeleteMode, DeleteExclude: li.DeleteExclude, DeleteError: li.DeleteError,
		Year: li.Year, Poster: li.Poster, ArtKey: li.ArtKey, QualityProfile: li.QualityProfileRef, ProviderId: li.ProviderID,
		Added: stamp(li.Added), RootFolder: li.RootFolder, Path: li.Path, Tags: li.Tags, Container: li.Container,
		Genres: li.Genres, SubGenres: li.SubGenres, Keywords: li.Keywords, Studios: li.Studios, Networks: li.Networks, Countries: li.Countries,
		OriginalLanguage: li.OriginalLanguage, Certification: li.Certification, RuntimeMinutes: li.RuntimeMinutes, Ratings: li.Ratings,
		Collection: li.Collection, ReleaseStatus: li.ReleaseStatus, MinimumAvailability: li.MinimumAvailability,
		InCinemas: stamp(li.InCinemas), DigitalRelease: stamp(li.DigitalRelease), PhysicalRelease: stamp(li.PhysicalRelease),
		Released: stamp(li.Released), SeriesType: li.SeriesType, FirstAired: stamp(li.FirstAired),
		NextAiring: stamp(li.NextAiring), PreviousAiring: stamp(li.PreviousAiring),
		SeasonCount: li.SeasonCount, EpisodeCount: li.EpisodeCount, EpisodeFileCount: li.EpisodeFileCount, SizeBytes: li.SizeBytes,
		Quality: li.Quality, VideoCodec: li.VideoCodec, Hdr: li.HDR, AudioLanguages: li.AudioLanguages,
	}
}

// ItemOf is m, an item of namespace ns, as its card's item.
func ItemOf(ns string, m *pb.LibraryItem) LibraryItem {
	return LibraryItem{
		Ref: Ref{Namespace: ns, Name: m.GetName()}, Kind: KindOf(m.GetKind()), Tab: Tab(m.GetTab()), Title: m.GetTitle(),
		Monitored: m.GetMonitored(), Phase: m.GetPhase(), HasFile: m.GetHasFile(),
		MissingEpisodes: m.GetMissingEpisodes(), DownloadingEpisodes: m.GetDownloadingEpisodes(),
		MissingChildren: m.GetMissingChildren(), DownloadingChildren: m.GetDownloadingChildren(), CutoffUnmetChildren: m.GetCutoffUnmetChildren(),
		ChildFileCount: m.GetChildFileCount(), DeleteMode: m.GetDeleteMode(), DeleteExclude: m.GetDeleteExclude(), DeleteError: m.GetDeleteError(),
		Year: m.GetYear(), Poster: m.GetPoster(), ArtKey: m.GetArtKey(), QualityProfileRef: m.GetQualityProfile(), ProviderID: m.GetProviderId(),
		Added: momentOf(m.GetAdded()), RootFolder: m.GetRootFolder(), Path: m.GetPath(), Tags: m.GetTags(), Container: m.GetContainer(),
		Genres: m.GetGenres(), SubGenres: m.GetSubGenres(), Keywords: m.GetKeywords(), Studios: m.GetStudios(), Networks: m.GetNetworks(),
		Countries: m.GetCountries(), OriginalLanguage: m.GetOriginalLanguage(), Certification: m.GetCertification(),
		RuntimeMinutes: m.GetRuntimeMinutes(), Ratings: m.GetRatings(), Collection: m.GetCollection(), ReleaseStatus: m.GetReleaseStatus(),
		MinimumAvailability: m.GetMinimumAvailability(), InCinemas: momentOf(m.GetInCinemas()), DigitalRelease: momentOf(m.GetDigitalRelease()),
		PhysicalRelease: momentOf(m.GetPhysicalRelease()), Released: momentOf(m.GetReleased()), SeriesType: m.GetSeriesType(),
		FirstAired: momentOf(m.GetFirstAired()), NextAiring: momentOf(m.GetNextAiring()), PreviousAiring: momentOf(m.GetPreviousAiring()),
		SeasonCount: m.GetSeasonCount(), EpisodeCount: m.GetEpisodeCount(), EpisodeFileCount: m.GetEpisodeFileCount(), SizeBytes: m.GetSizeBytes(),
		Quality: m.GetQuality(), VideoCodec: m.GetVideoCodec(), HDR: m.GetHdr(), AudioLanguages: m.GetAudioLanguages(),
	}
}

// stamp is t as a message's time, nil for none.
func stamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}
