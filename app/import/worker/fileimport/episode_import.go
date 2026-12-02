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

package fileimport

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
	"github.com/mediactl/clustarr/pkg/release"
)

// episodePlan is everything an episode import needs, resolved from the
// target and its Series before any file is touched.
type episodePlan struct {
	namespace  string
	series     *catalogv1alpha1.Series
	rootFolder *catalogv1alpha1.RootFolder
	profile    quality.Profile

	// originalLanguageName is the series' original language, in the
	// vocabulary pkg/release and the custom-format catalogue share.
	originalLanguageName string

	// episodes are every Episode of the series.
	episodes []EpisodeCandidate

	// numbering is what a release's numbers are read through beside the
	// episodes themselves: the series' scene table, each row titled, and
	// its scene season names (seriesNumbering).
	numbering decision.Identity
	// granted are the Episodes the download was grabbed for, when it holds
	// one video file and no person runs the import: that file is theirs
	// and no other episode's (narrowToGranted). Nil otherwise.
	granted []EpisodeCandidate

	// named is the one episode the target names (an episode target, or a
	// series target keyed to one episode); nil for a pack.
	named *EpisodeCandidate

	// season is the one season the download is of (downloadSeason), 0 when
	// nothing says or it is of several: the season of a file whose name
	// gives a number and no season (bareEpisode, titledEpisode,
	// inDownloadSeason).
	season int
	// sceneName is the Download's release title when it names the one
	// episode file the download holds, else "": see runEpisodes.
	sceneName string
	// sceneParsed is sceneName parsed, whose numbering attributes that one
	// file when the file's own name attributes it to no episode.
	sceneParsed *release.ParsedRelease
}

// resolveSeries reads the target's Series, its root folder, profile and
// episodes. Errors wrapping errBlocked are terminal for this Download.
func (w *Worker) resolveSeries(ctx context.Context, ns string, target importtarget.ImportTarget, profileRef string) (episodePlan, error) {
	plan := episodePlan{namespace: ns}

	seriesName := target.Name
	namedEpisode := ""
	switch ref := target.FileRef(); {
	case target.Kind == commonv1.MediaKindEpisode:
		var ep catalogv1alpha1.Episode
		if err := w.getItem(ctx, ns, "episode", target.Name, &ep); err != nil {
			return plan, err
		}
		seriesName, namedEpisode = ep.Spec.SeriesRef, ep.Name
	case ref.Kind == commonv1.MediaKindEpisode:
		namedEpisode = ref.Name
	}

	var series catalogv1alpha1.Series
	if err := w.getItem(ctx, ns, "series", seriesName, &series); err != nil {
		return plan, err
	}
	if series.Status.Metadata == nil || series.Status.Metadata.Title == "" {
		return plan, fmt.Errorf("fileimport: series %s/%s has no metadata yet", ns, series.Name)
	}
	plan.series = &series

	root, err := w.getRoot(ctx, ns, series.Spec.RootFolderRef)
	if err != nil {
		return plan, err
	}
	if !importtarget.FileRefFitsRoot(commonv1.MediaRef{Kind: commonv1.MediaKindEpisode}, root.Spec.Kind) {
		return plan, blocked("root folder %q is a %s root; an episode file does not belong there", root.Name, root.Spec.Kind)
	}
	plan.rootFolder = root

	profile, err := w.resolveProfile(ctx, profileRef, series.Spec.QualityProfileRef)
	if err != nil {
		return plan, err
	}
	plan.profile = profile

	if lang := series.Status.Metadata.OriginalLanguage; lang != "" {
		if n, ok := catalogue.LanguageName(lang); ok {
			plan.originalLanguageName = n
		}
	}

	// The series' episodes only: spec.seriesRef is a selectable field the
	// library store filters by in its query, where a list of the namespace
	// read every Episode of the library per import.
	var episodes catalogv1alpha1.EpisodeList
	if err := w.Client.List(ctx, &episodes, client.InNamespace(ns), client.MatchingFields{"spec.seriesRef": series.Name}); err != nil {
		return plan, fmt.Errorf("fileimport: list episodes in %s: %w", ns, err)
	}
	for i := range episodes.Items {
		if ep := &episodes.Items[i]; ep.Spec.SeriesRef == series.Name {
			plan.episodes = append(plan.episodes, EpisodeCandidateFor(ep))
		}
	}
	plan.numbering = w.seriesNumbering(ctx, &series, plan.episodes)
	if namedEpisode != "" {
		for i := range plan.episodes {
			if plan.episodes[i].Name == namedEpisode {
				plan.named = &plan.episodes[i]
			}
		}
		if plan.named == nil {
			return plan, blocked("episode %q is not an episode of series %q", namedEpisode, series.Name)
		}
	}
	return plan, nil
}

// seriesNumbering reads what a release of the series is numbered through,
// as the search agent reads it for the grab (search.SceneMappings and
// SceneReadings): TheXEM's table for the series, each row under its TVDB
// episode's title, and the scene season each of its scene titles names. A
// download is attributed at import as it was judged at the grab; read
// literally here, a broadcast grabbed for the two episodes it holds was
// filed under the one its number names (talos, 2026-11-26: Panty &
// Stocking with Garterbelt, where import held four such downloads against
// the episode already there). TheXEM unavailable is logged and reads every
// number literally, as the search does.
//
// An anime series' own numbering goes with it (search.SeriesNumbering), so
// a release that counts through the series under season 1
// ("One.Piece.S01E1157") is filed as the episode it was grabbed for.
func (w *Worker) seriesNumbering(ctx context.Context, s *catalogv1alpha1.Series, episodes []EpisodeCandidate) decision.Identity {
	var id decision.Identity
	if s.Spec.SeriesType == catalogv1alpha1.SeriesTypeAnime {
		for _, e := range episodes {
			if e.Season >= 1 {
				id.Numbering = append(id.Numbering, decision.EpisodeNumbering{Season: e.Season, Episode: e.Number, Absolute: e.Absolute})
			}
		}
	}
	if w.SceneMaps == nil || s.Spec.TvdbID == 0 {
		return id
	}
	m, err := w.SceneMaps.SceneMap(ctx, s.Spec.TvdbID)
	if err != nil {
		logging.FromContext(ctx).Warn("fileimport: TheXEM scene numbering unavailable; reading file numbers literally",
			"series", s.Name, "tvdbID", s.Spec.TvdbID, "err", err)
		return id
	}
	if m == nil {
		return id
	}
	type place struct{ season, number int }
	titles := make(map[place]string, len(episodes))
	for _, e := range episodes {
		titles[place{e.Season, e.Number}] = e.Title
	}
	for _, row := range m.Mappings {
		id.SceneMappings = append(id.SceneMappings, decision.SceneMapping{
			Scene: decision.EpisodeNumbering(row.Scene),
			TVDB:  decision.EpisodeNumbering(row.TVDB),
			Title: titles[place{row.TVDB.Season, row.TVDB.Episode}],
		})
	}
	for _, n := range m.Names {
		if n.Season != nil && *n.Season > 0 && n.Title != "" {
			id.SceneSeasonNames = append(id.SceneSeasonNames, decision.SceneSeasonName{Title: n.Title, Season: *n.Season})
		}
	}
	return id
}

// episodesFor rebuilds the catalogv1alpha1.Episode objects
// catalogctx.Episode needs from the EpisodeCandidates MatchEpisodes settled
// on -- the inverse of EpisodeCandidateFor's own projection, not a second
// source of truth: every field catalogctx.Episode reads (spec.seasonNumber,
// spec.episodeNumber, status.title, status.absoluteNumber, status.airDate)
// is already carried on EpisodeCandidate, from the one real Episode
// resolveSeries read via the apiserver.
func episodesFor(cands []EpisodeCandidate) []catalogv1alpha1.Episode {
	out := make([]catalogv1alpha1.Episode, len(cands))
	for i, c := range cands {
		ep := catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: c.Name},
			Spec: catalogv1alpha1.EpisodeSpec{
				SeasonNumber:  int32(c.Season),
				EpisodeNumber: int32(c.Number),
			},
			Status: catalogv1alpha1.EpisodeStatus{Title: c.Title},
		}
		if c.Absolute != 0 {
			absolute := int32(c.Absolute)
			ep.Status.AbsoluteNumber = &absolute
		}
		if c.AirDate != "" {
			if t, err := time.Parse("2006-01-02", c.AirDate); err == nil {
				airDate := metav1.NewTime(t)
				ep.Status.AirDate = &airDate
			}
		}
		out[i] = ep
	}
	return out
}
