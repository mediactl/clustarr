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

package search

import (
	"context"
	"fmt"
	"slices"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/app/catalog/worker/titleindex"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// SeasonSearchable reports a task the worker answers as a season search
// (series search design §5.2): MediaRef kind series with Season set, or
// since 2026-11-10 (design D10) kind comic with Season set -- the volume
// search, the manager's season task for a Comic. A series task without a
// season is refused: Sonarr has no interactive series search, and a series
// is searched one season at a time.
func SeasonSearchable(task schema.SearchTask) bool {
	return (task.MediaRef.Kind == commonv1.MediaKindSeries || task.MediaRef.Kind == commonv1.MediaKindComic) && task.Season != nil
}

// snapshotSeason reads the Series and the season's Episodes (through
// titleindex.IndexEpisodeSeriesSeason) and builds the season snapshot
// (series search design §5.2, §6.1): the request's ids -- the series' tvdb
// id, the season's scene season, no episode, anime, title and year -- and
// the decision Target: kind series, monitored, available, anime, each
// episode's runtime, and the identity of every episode of the season
// (monitored or not: identity asks "is this release for this season", not
// "is it wanted") in season-search mode, with the series' TheXEM table and
// its library namesakes. Its owner is the Series. A Comic's season is its
// volume (snapshotVolume).
func (w *Worker) snapshotSeason(ctx context.Context, ns string, ref commonv1.MediaRef, season int32) (itemSnapshot, error) {
	if ref.Kind == commonv1.MediaKindComic {
		return w.snapshotVolume(ctx, ns, ref)
	}
	snap := itemSnapshot{
		Target: decision.Target{
			Kind: commonv1.MediaKindSeries,
			Key:  events.MediaKey(string(ref.Kind), ns, ref.Name),
		},
	}
	var s catalogv1alpha1.Series
	if err := w.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: ref.Name}, &s); err != nil {
		return snap, fmt.Errorf("get Series %s/%s: %w", ns, ref.Name, err)
	}
	snap.Dub = dubs.From(ctx).Series(&s)
	var list catalogv1alpha1.EpisodeList
	if err := w.Client.List(ctx, &list, client.InNamespace(ns),
		client.MatchingFields{titleindex.IndexEpisodeSeriesSeason: titleindex.SeasonKey(s.Name, season)}); err != nil {
		return snap, fmt.Errorf("list the Episodes of %s season %d: %w", s.Name, season, err)
	}
	eps := make([]*catalogv1alpha1.Episode, 0, len(list.Items))
	for i := range list.Items {
		eps = append(eps, &list.Items[i])
	}
	slices.SortFunc(eps, func(a, b *catalogv1alpha1.Episode) int {
		return int(a.Spec.EpisodeNumber) - int(b.Spec.EpisodeNumber)
	})

	snap.QualityProfileRef = s.Spec.QualityProfileRef
	scene := SceneMappings(ctx, w.SceneMaps, s.Spec.TvdbID)
	anime := s.Spec.SeriesType == catalogv1alpha1.SeriesTypeAnime
	snap.IDs.TvdbID = s.Spec.TvdbID
	snap.IDs.Anime = anime
	first, others := SceneSeasons(scene, season, eps)
	snap.IDs.Season, snap.IDs.OtherSeasons = &first, others
	var seriesRuntime int32
	if md := s.Status.Metadata; md != nil {
		snap.IDs.Year = md.Year
		snap.IDs.OriginalLanguageTag = md.OriginalLanguage
		// The title alone on the wire: a season query names no number.
		snap.IDs.Title = md.Title
		snap.Target.OriginalLanguageTag = md.OriginalLanguage
		seriesRuntime = md.RuntimeMinutes
	}

	seriesMonitored := ptr.Deref(s.Spec.Monitored, true)
	now := w.now()
	runtimes := make(map[int]int, len(eps))
	anyMonitored, anyAvailable := false, false
	for _, e := range eps {
		anyMonitored = anyMonitored || ptr.Deref(e.Spec.Monitored, true)
		anyAvailable = anyAvailable || episodeAvailable(e, now)
		rt := e.Status.RuntimeMinutes
		if rt == 0 {
			rt = seriesRuntime
		}
		// Zero stays zero: pkg/decision applies its own 45-minute
		// fallback per episode.
		runtimes[int(e.Spec.EpisodeNumber)] = int(rt)
	}
	snap.Target.Monitored = seriesMonitored && anyMonitored
	snap.Target.Available = anyAvailable
	snap.Target.Anime = anime
	snap.Target.RuntimeByEpisode = runtimes

	snap.Target.Identity = EpisodeIdentity(&s, eps...)
	snap.Target.Identity.Season = int(season)
	snap.Target.Identity.SceneMappings, snap.Target.Identity.SceneSeasonNames = SceneReadings(ctx, w.Client, w.SceneMaps, &s, scene)
	snap.Target.Identity.Numbering = SeriesNumbering(ctx, w.Client, &s)
	if md := s.Status.Metadata; md != nil {
		// What a text indexer is asked beside the title: one page of a
		// franchise's title holds none of one season's packs.
		snap.IDs.SeasonTexts = seasonTexts(md.Title, anime, season, first, snap.Target.Identity.SceneSeasonNames, md.AlternateTitles)
	}
	// A season search takes any release of the season: singles,
	// multi-episode releases and packs (decision.Identity.SeasonSearch).
	// Set here, at the season search's own call site, never in
	// EpisodeIdentity, which the RSS matcher shares.
	snap.Target.Identity.SeasonSearch = true
	snap.Target.Identity.OnlySeason = onlySeason(&s, season)
	snap.Target.Identity.Namesakes = w.namesakes(ctx, ns, &s)
	snap.Owner = itemread.Ref(&s)
	return snap, nil
}

// onlySeason reports whether season is the series' one regular season, by
// its status.seasons rollup (specials aside): what lets a release named
// for the series alone be read as that season's pack
// (decision.Identity.OnlySeason). False until the rollup lists it.
func onlySeason(s *catalogv1alpha1.Series, season int32) bool {
	if season < 1 {
		return false
	}
	found := false
	for _, st := range s.Status.Seasons {
		switch st.Number {
		case 0:
		case season:
			found = true
		default:
			return false
		}
	}
	return found
}

// snapshotVolume reads the Comic and builds the volume snapshot (2026-11-10
// design D10: the Series' season search with the season layer removed): the
// request's ids -- the comic's title and start year, no issue number, so
// the text query is the title alone and the comics category -- and the
// decision Target: kind comic, monitored, available, and the identity of
// the volume in season-search mode (the comic's titles, no issue and no
// year, since a volume runs for years and takes any issue of the series).
// pkg/decision judges a release by its series alone (volumeRejection), and
// the grab planner attributes each approved release to the Issues its
// numbers name; the query also feeds the release index the Issues' own
// index-only searches read. Its owner is the Comic. It reads no Issue: the manager asks for a volume only
// when two or more of its monitored, released issues are missing.
func (w *Worker) snapshotVolume(ctx context.Context, ns string, ref commonv1.MediaRef) (itemSnapshot, error) {
	snap := itemSnapshot{
		Target: decision.Target{
			Kind: commonv1.MediaKindComic,
			Key:  events.MediaKey(string(ref.Kind), ns, ref.Name),
		},
	}
	var co catalogv1alpha1.Comic
	if err := w.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: ref.Name}, &co); err != nil {
		return snap, fmt.Errorf("get Comic %s/%s: %w", ns, ref.Name, err)
	}
	snap.QualityProfileRef = co.Spec.QualityProfileRef
	snap.Target.Monitored = ptr.Deref(co.Spec.Monitored, true)
	snap.Target.Available = true
	snap.Target.Identity.SeasonSearch = true
	if md := co.Status.Metadata; md != nil {
		snap.IDs.Title = md.Title
		snap.IDs.Year = md.Year
		snap.Target.Identity.Titles = appendTitles(snap.Target.Identity.Titles, md.Title)
		snap.Target.Identity.Titles = appendTitles(snap.Target.Identity.Titles, md.AlternateTitles...)
	}
	snap.Owner = itemread.Ref(&co)
	return snap, nil
}

// MaxOtherSeasons bounds the further scene seasons one season search asks
// for: each is a query of every indexer.
const MaxOtherSeasons = 5

// SceneSeasons are the scene seasons a search of the stored season asks
// for: first the one SceneSeason names among the season's wanted episodes
// (among all of them when none is wanted), then every other scene season
// that holds a wanted one, lowest first, at most MaxOtherSeasons.
//
// A season the scene splits was searched by its larger part alone, the
// rest "left to the sweep" (series search design §12). TVDB keeps
// Ascendance of a Bookworm's 60 episodes in one season and the scene in
// four: its season search asked for scene season 4, whose 24 episodes then
// filled every kept result, and episodes 1 to 36 were never asked for
// (talos, 2026-11-27, 33 of them missing). Only seasons with a wanted
// episode are asked, so a season that is whole costs no query.
func SceneSeasons(scene []decision.SceneMapping, season int32, eps []*catalogv1alpha1.Episode) (first int32, others []int32) {
	var wanted []*catalogv1alpha1.Episode
	for _, e := range eps {
		if e.Status.Phase == catalogv1alpha1.EpisodePhaseWanted {
			wanted = append(wanted, e)
		}
	}
	if len(wanted) == 0 {
		return SceneSeason(scene, season, eps), nil
	}
	first = SceneSeason(scene, season, wanted)
	seen := map[int32]bool{first: true}
	for _, e := range wanted {
		if s, _, _ := searchNumbering(scene, e); !seen[s] {
			seen[s] = true
			others = append(others, s)
		}
	}
	slices.Sort(others)
	if len(others) > MaxOtherSeasons {
		others = others[:MaxOtherSeasons]
	}
	return first, others
}

// SceneSeason is the scene season most of eps map to in scene (TheXEM),
// the stored season when the series is unmapped. Each episode counts under
// its scene season, or its stored one where scene has no row for it; a tie
// keeps the stored season, else the lowest. The other scene seasons a
// split season has are SceneSeasons'.
func SceneSeason(scene []decision.SceneMapping, season int32, eps []*catalogv1alpha1.Episode) int32 {
	if len(scene) == 0 || len(eps) == 0 {
		return season
	}
	counts := map[int32]int{}
	for _, e := range eps {
		s, _, _ := searchNumbering(scene, e)
		counts[s]++
	}
	best, bestN := season, counts[season]
	keys := make([]int32, 0, len(counts))
	for s := range counts {
		keys = append(keys, s)
	}
	slices.Sort(keys)
	for _, s := range keys {
		if counts[s] > bestN {
			best, bestN = s, counts[s]
		}
	}
	return best
}
