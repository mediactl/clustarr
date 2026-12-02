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

package mapping

import (
	"fmt"
	"sort"

	"google.golang.org/protobuf/proto"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var seriesTypes = map[catalogv1.SeriesType]pb.SeriesType{
	catalogv1.SeriesTypeStandard: pb.SeriesType_SERIES_TYPE_STANDARD,
	catalogv1.SeriesTypeDaily:    pb.SeriesType_SERIES_TYPE_DAILY,
	catalogv1.SeriesTypeAnime:    pb.SeriesType_SERIES_TYPE_ANIME,
}

var episodeOrders = map[catalogv1.EpisodeOrder]pb.EpisodeOrder{
	catalogv1.EpisodeOrderOfficial: pb.EpisodeOrder_EPISODE_ORDER_OFFICIAL,
	catalogv1.EpisodeOrderDVD:      pb.EpisodeOrder_EPISODE_ORDER_DVD,
	catalogv1.EpisodeOrderAbsolute: pb.EpisodeOrder_EPISODE_ORDER_ABSOLUTE,
}

var seriesPhases = map[catalogv1.SeriesPhase]pb.SeriesPhase{
	catalogv1.SeriesPhasePending:     pb.SeriesPhase_SERIES_PHASE_PENDING,
	catalogv1.SeriesPhaseReady:       pb.SeriesPhase_SERIES_PHASE_READY,
	catalogv1.SeriesPhaseUnmonitored: pb.SeriesPhase_SERIES_PHASE_UNMONITORED,
}

var episodePhases = map[catalogv1.EpisodePhase]pb.EpisodePhase{
	catalogv1.EpisodePhaseUnaired:           pb.EpisodePhase_EPISODE_PHASE_UNAIRED,
	catalogv1.EpisodePhaseWanted:            pb.EpisodePhase_EPISODE_PHASE_WANTED,
	catalogv1.EpisodePhaseDelayed:           pb.EpisodePhase_EPISODE_PHASE_DELAYED,
	catalogv1.EpisodePhaseDownloading:       pb.EpisodePhase_EPISODE_PHASE_DOWNLOADING,
	catalogv1.EpisodePhaseImported:          pb.EpisodePhase_EPISODE_PHASE_IMPORTED,
	catalogv1.EpisodePhaseTranscoded:        pb.EpisodePhase_EPISODE_PHASE_TRANSCODED,
	catalogv1.EpisodePhaseCutoffUnmet:       pb.EpisodePhase_EPISODE_PHASE_CUTOFF_UNMET,
	catalogv1.EpisodePhaseCutoffUnevaluated: pb.EpisodePhase_EPISODE_PHASE_CUTOFF_UNEVALUATED,
	catalogv1.EpisodePhaseUnmonitored:       pb.EpisodePhase_EPISODE_PHASE_UNMONITORED,
}

// nameOf is the value a controller or a person writes for an enum on the
// wire, "" for one the table has none for.
func nameOf[K ~string, V comparable](table map[K]V, v V) string {
	for name, e := range table {
		if e == v {
			return string(name)
		}
	}
	return ""
}

// SeriesTypeName, EpisodePhaseName: what a list filters by.
func SeriesTypeName(v pb.SeriesType) string     { return nameOf(seriesTypes, v) }
func EpisodePhaseName(v pb.EpisodePhase) string { return nameOf(episodePhases, v) }

// Series maps a Series, with its seasons, to the message.
func Series(m *catalogv1.Series) *pb.Series {
	out := &pb.Series{
		Id: m.Name, TvdbId: m.Spec.TvdbID, SeriesType: seriesTypes[m.Spec.SeriesType], Monitored: ptr.Deref(m.Spec.Monitored, false),
		SeasonFolder: ptr.Deref(m.Spec.SeasonFolder, false), EpisodeOrder: episodeOrders[m.Spec.EpisodeOrder],
		QualityProfile: m.Spec.QualityProfileRef, RootFolder: m.Spec.RootFolderRef,
		DelayProfile: ptr.Deref(m.Spec.DelayProfileRef, ""), TranscodeProfile: ptr.Deref(m.Spec.TranscodeProfileRef, ""),
		SubtitleProfile: ptr.Deref(m.Spec.SubtitleProfileRef, ""), Folder: ptr.Deref(m.Spec.Folder, ""), Tags: m.Spec.Tags,
		CreatedAt: timeValue(m.CreationTimestamp), Version: m.ResourceVersion,
	}
	if md := m.Status.Metadata; md != nil {
		out.Title, out.SortTitle, out.Year, out.Overview = md.Title, md.SortTitle, md.Year, md.Overview
		out.Network, out.AirTime, out.RuntimeMinutes, out.Genres = md.Network, md.AirTime, md.RuntimeMinutes, md.Genres
		out.Certification, out.RunStatus, out.FirstAired = md.Certification, string(md.Status), timeOf(md.FirstAired)
		out.ExternalIds, out.Images, out.MetadataRefreshedAt = md.ExternalIDs, Images(md.Images), timeValue(md.RefreshedAt)
	}
	st := m.Status
	out.State = &pb.SeriesState{
		Phase: seriesPhases[st.Phase], Path: st.Path, EpisodeCount: st.EpisodeCount, EpisodeFileCount: st.EpisodeFileCount,
		MissingEpisodeCount: st.MissingEpisodeCount, DownloadingEpisodeCount: st.DownloadingEpisodeCount,
		NextAiring: timeOf(st.NextAiring), PreviousAiring: timeOf(st.PreviousAiring), LastSearchedAt: timeOf(st.LastSearchedAt),
		Downloads:       Downloads(st.Downloads),
		DeleteRequested: m.Annotations[catalogv1.AnnotationDelete] != "", DeleteError: m.Annotations[catalogv1.AnnotationDeleteError],
	}
	out.Seasons = Seasons(m)
	return out
}

// Seasons are a Series' seasons, in order: each one the Series counts
// episodes for or a person set, with whether it is monitored (what a person
// set, else what the Series applied), its title and its images.
func Seasons(m *catalogv1.Series) []*pb.Season {
	byNumber := map[int32]*pb.Season{}
	season := func(n int32) *pb.Season {
		s, ok := byNumber[n]
		if !ok {
			s = &pb.Season{Series: m.Name, Number: n}
			byNumber[n] = s
		}
		return s
	}
	for _, st := range m.Status.Seasons {
		s := season(st.Number)
		s.Monitored, s.EpisodeCount, s.EpisodeFileCount = st.Monitored, st.EpisodeCount, st.EpisodeFileCount
		s.SizeBytes, s.NextAiring = st.SizeBytes, timeOf(st.NextAiring)
	}
	for _, sp := range m.Spec.Seasons {
		if sp.Monitored != nil {
			season(sp.Number).Monitored = *sp.Monitored
		} else {
			season(sp.Number)
		}
	}
	if md := m.Status.Metadata; md != nil {
		for _, t := range md.SeasonTitles {
			if s, ok := byNumber[t.Season]; ok && s.Title == "" {
				s.Title = t.Title
			}
		}
		for _, i := range md.SeasonImages {
			if s, ok := byNumber[i.Season]; ok {
				s.Images = append(s.Images, &pb.Image{Type: string(i.Type), Url: i.URL})
			}
		}
	}
	out := make([]*pb.Season, 0, len(byNumber))
	for _, s := range byNumber {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

func seriesSettable(p *pb.Series) *pb.Series {
	return &pb.Series{
		Id: p.GetId(), TvdbId: p.GetTvdbId(), SeriesType: p.GetSeriesType(), Monitored: p.GetMonitored(), SeasonFolder: p.GetSeasonFolder(),
		EpisodeOrder: p.GetEpisodeOrder(), QualityProfile: p.GetQualityProfile(), RootFolder: p.GetRootFolder(),
		DelayProfile: p.GetDelayProfile(), TranscodeProfile: p.GetTranscodeProfile(), SubtitleProfile: p.GetSubtitleProfile(),
		Folder: p.GetFolder(), Tags: p.GetTags(), Title: p.GetTitle(),
	}
}

// specName is the spec's value of an enum a person sets: "" for the
// unspecified one, which leaves the kind's default, and a refusal for a
// number that is no value.
func specName[K ~string, V comparable](table map[K]V, v V, unspecified V, field string) (K, error) {
	if v == unspecified {
		return "", nil
	}
	for name, e := range table {
		if e == v {
			return name, nil
		}
	}
	return "", apierrors.NewBadRequest(fmt.Sprintf("%s %v is no value of it", field, v))
}

// NewSeries is the Series a create request asks for, named name.
func NewSeries(p *pb.Series, namespace, name string) (*catalogv1.Series, error) {
	if !proto.Equal(p, seriesSettable(p)) {
		return nil, apierrors.NewBadRequest("a new series carries what a person sets, and a title to name it by: its metadata, state and seasons are output only")
	}
	if p.GetTvdbId() <= 0 {
		return nil, apierrors.NewBadRequest("a series is added by its TVDB id")
	}
	kind, err := specName(seriesTypes, p.GetSeriesType(), pb.SeriesType_SERIES_TYPE_UNSPECIFIED, "series_type")
	if err != nil {
		return nil, err
	}
	order, err := specName(episodeOrders, p.GetEpisodeOrder(), pb.EpisodeOrder_EPISODE_ORDER_UNSPECIFIED, "episode_order")
	if err != nil {
		return nil, err
	}
	return &catalogv1.Series{
		TypeMeta:   metav1.TypeMeta{APIVersion: catalogv1.GroupVersion.String(), Kind: "Series"},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: catalogv1.SeriesSpec{
			TvdbID: p.GetTvdbId(), SeriesType: kind, Monitored: ptr.To(p.GetMonitored()), SeasonFolder: ptr.To(p.GetSeasonFolder()),
			EpisodeOrder: order, QualityProfileRef: p.GetQualityProfile(), RootFolderRef: p.GetRootFolder(),
			DelayProfileRef: optional(p.GetDelayProfile()), TranscodeProfileRef: optional(p.GetTranscodeProfile()),
			SubtitleProfileRef: optional(p.GetSubtitleProfile()), Folder: optional(p.GetFolder()), Tags: p.GetTags(),
		},
	}, nil
}

var seriesFields = map[string]field[*pb.Series]{
	"monitored":     func(p *pb.Series) (string, any, error) { return "monitored", p.GetMonitored(), nil },
	"season_folder": func(p *pb.Series) (string, any, error) { return "seasonFolder", p.GetSeasonFolder(), nil },
	"series_type": func(p *pb.Series) (string, any, error) {
		v, err := specName(seriesTypes, p.GetSeriesType(), pb.SeriesType_SERIES_TYPE_UNSPECIFIED, "series_type")
		if err == nil && v == "" {
			err = apierrors.NewBadRequest("series_type is set to a type")
		}
		return "seriesType", string(v), err
	},
	"episode_order": func(p *pb.Series) (string, any, error) {
		v, err := specName(episodeOrders, p.GetEpisodeOrder(), pb.EpisodeOrder_EPISODE_ORDER_UNSPECIFIED, "episode_order")
		if err == nil && v == "" {
			err = apierrors.NewBadRequest("episode_order is set to an order")
		}
		return "episodeOrder", string(v), err
	},
	"quality_profile": func(p *pb.Series) (string, any, error) {
		return "qualityProfileRef", p.GetQualityProfile(), required("quality_profile", p.GetQualityProfile())
	},
	"root_folder": func(p *pb.Series) (string, any, error) {
		return "rootFolderRef", p.GetRootFolder(), required("root_folder", p.GetRootFolder())
	},
	"delay_profile": func(p *pb.Series) (string, any, error) { return "delayProfileRef", clearable(p.GetDelayProfile()), nil },
	"transcode_profile": func(p *pb.Series) (string, any, error) {
		return "transcodeProfileRef", clearable(p.GetTranscodeProfile()), nil
	},
	"subtitle_profile": func(p *pb.Series) (string, any, error) {
		return "subtitleProfileRef", clearable(p.GetSubtitleProfile()), nil
	},
	"folder": func(p *pb.Series) (string, any, error) { return "folder", clearable(p.GetFolder()), nil },
	"tags": func(p *pb.Series) (string, any, error) {
		if len(p.GetTags()) == 0 {
			return "tags", nil, nil
		}
		return "tags", p.GetTags(), nil
	},
}

// SeriesPatch is the merge patch an update of the fields mask names makes.
func SeriesPatch(p *pb.Series, mask []string) ([]byte, error) {
	return specPatch("series", p, mask, seriesFields, p.GetVersion())
}

// SeasonPatch is the merge patch that sets whether a season of m is
// monitored: the Series' whole list of seasons with that one set, in order
// (a merge patch replaces a list), applied only to the version m was read
// at so a change made meanwhile is not lost.
func SeasonPatch(m *catalogv1.Series, number int32, monitored bool) ([]byte, error) {
	seasons := make([]catalogv1.SeasonSpec, 0, len(m.Spec.Seasons)+1)
	found := false
	for _, s := range m.Spec.Seasons {
		if s.Number == number {
			s.Monitored, found = ptr.To(monitored), true
		}
		seasons = append(seasons, s)
	}
	if !found {
		seasons = append(seasons, catalogv1.SeasonSpec{Number: number, Monitored: ptr.To(monitored)})
	}
	sort.SliceStable(seasons, func(i, j int) bool { return seasons[i].Number < seasons[j].Number })
	return versioned(map[string]any{"spec": map[string]any{"seasons": seasons}}, m.ResourceVersion)
}

// Episode maps an episode and its files to the message.
func Episode(e *catalogv1.Episode, files []*catalogv1.MediaFile) *pb.Episode {
	st := e.Status
	out := &pb.Episode{
		Id: e.Name, Series: e.Spec.SeriesRef, SeasonNumber: e.Spec.SeasonNumber, EpisodeNumber: e.Spec.EpisodeNumber,
		Monitored: ptr.Deref(e.Spec.Monitored, false),
		Title:     st.Title, Overview: st.Overview, AirDate: timeOf(st.AirDate), RuntimeMinutes: st.RuntimeMinutes,
		AbsoluteNumber: st.AbsoluteNumber, TvdbId: st.TvdbID, Images: Images(st.Images), FinaleType: st.FinaleType,
		State: &pb.EpisodeState{
			Phase: episodePhases[st.Phase], HasFile: st.HasFile, CutoffMet: st.CutoffMet, CutoffReason: st.CutoffReason,
			WrongLanguage: st.WrongLanguage, DownloadPhase: downloadPhases[st.DownloadPhase], LastSearchedAt: timeOf(st.LastSearchedAt),
		},
		Version: e.ResourceVersion,
	}
	if st.FileQuality != nil {
		out.State.FileQuality = Quality(*st.FileQuality)
	}
	for _, f := range files {
		out.Files = append(out.Files, MediaFile(f))
	}
	return out
}
