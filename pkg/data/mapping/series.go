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
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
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

// Series and Episode. A Series' metadata is its provider's and is lifted
// beside its settings; an Episode's own provider fields are its message's
// own beside its settings; their files are joined by the service; what a
// controller keeps for its own bookkeeping is left out.
var (
	_ = enumTable(seriesPhases)
	_ = enumTable(episodeOrders)
	_ = enumTable(episodePhases)

	Shows = Kind[catalogv1.Series, *catalogv1.Series, *pb.Series]{
		GVK: catalogv1.GroupVersion.WithKind("Series"), Lifted: []string{"metadata"},
		Computed: append([]string{"state.downloads", "state.grabs_pending"}, removal...),
		Unexposed: []string{
			"status.addOptionsApplied", "status.downloadNonces", "status.downloads", "status.metadata.schemaVersion",
			"status.metadataDispatch", "status.pendingGrabs", "status.seasonSearch.dispatch", "status.seasonSearch.seasons.seq",
		},
		Read: func(m *catalogv1.Series, p *pb.Series) {
			asked(m, p)
			p.State.Downloads = Downloads(m.Status.Downloads)
			p.State.GrabsPending = int32(len(m.Status.PendingGrabs)) //nolint:gosec // bounded by the status list's MaxItems
		},
	}
	Episodes = Kind[catalogv1.Episode, *catalogv1.Episode, *pb.Episode]{
		GVK: catalogv1.GroupVersion.WithKind("Episode"),
		Lifted: []string{
			"tvdbID", "plexID", "title", "overview", "airDate", "runtimeMinutes", "absoluteNumber", "sceneNumbering",
			"finaleType", "images",
		},
		Computed: []string{"files", "state.grab_pending"},
		Unexposed: []string{
			"status.donorSearchAttempts", "status.fileRef", "status.pendingGrab", "status.searchAttempts", "status.searchDispatch",
		},
		Read: func(e *catalogv1.Episode, p *pb.Episode) { p.State.GrabPending = e.Status.PendingGrab != nil },
	}
)

// SeriesName is the name of a new Series that names no id: made from its
// title and its TVDB id, as every other adder makes it.
func SeriesName(p *pb.Series) (string, error) {
	if p.GetTvdbId() <= 0 {
		return "", apierrors.NewBadRequest("a series is added by its TVDB id")
	}
	if p.GetMetadata().GetTitle() == "" {
		return "", apierrors.NewBadRequest("a new series names its id, or the title (in its metadata) its id is made from")
	}
	return names.Series(p.GetMetadata().GetTitle(), p.GetTvdbId()), nil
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
