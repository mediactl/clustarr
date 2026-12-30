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

package timetest_test

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// leafWindows are the windows the leaves' rules read the clock against:
// the other kinds', and the three days to the dates the cases set.
var leafWindows = append(slices.Clone(otherWindows), 3*24*time.Hour)

// TestTheLeavesPlanTheSameUntilTheirDueTime is the time test of the kinds a
// container makes -- Episode, Album, Issue -- each with its date long past
// and three days off (the ADR-0025 batch, A2: the leaves had none of their
// own; a date is what a leaf's plan turns on with nothing else moving).
func TestTheLeavesPlanTheSameUntilTheirDueTime(t *testing.T) {
	const ns = "time-leaves"
	l := start(t, ns)
	g := &gateway{episodes: map[string][]metadata.Episode{}}
	l.Bus.Answer = g.answer
	now := l.Clock.Now()
	day := 24 * time.Hour

	t.Run("Episodes", func(t *testing.T) {
		tvdb := int64(82000)
		long, soon := now.Add(-400*day), now.Add(3*day)
		g.mu.Lock()
		g.episodes[strconv.FormatInt(tvdb, 10)] = []metadata.Episode{
			{SeasonNumber: 1, EpisodeNumber: 1, Title: "Aired", AirDate: &long},
			{SeasonNumber: 1, EpisodeNumber: 2, Title: "Airing", AirDate: &soon},
		}
		g.mu.Unlock()
		s := &catalogv1alpha1.Series{
			ObjectMeta: metav1.ObjectMeta{Name: "leaf-series", Namespace: ns},
			Spec:       catalogv1alpha1.SeriesSpec{TvdbID: tvdb, QualityProfileRef: profile, RootFolderRef: "tv"},
		}
		require.NoError(t, l.API.Create(l.Ctx, s))
		l.Synced(t, s)
		seed(t, l, s, k8s.ManagerCatalogMetadata, map[string]any{"metadata": map[string]any{
			"title": "A Series", "year": 2020, "status": "continuing", "refreshedAt": stamp(l.Clock.Now()),
			"schemaVersion": metadata.SchemaVersion(commonv1.MediaKindSeries),
		}})
		var eps []catalogv1alpha1.Episode
		require.Eventually(t, func() bool {
			l.Synced(t, s)
			l.PassReported(t, remediation.KindSeries, ns, s.Name)
			var list catalogv1alpha1.EpisodeList
			require.NoError(t, l.API.List(l.Ctx, &list, client.InNamespace(ns)))
			eps = eps[:0]
			for _, e := range list.Items {
				if e.Spec.SeriesRef == s.Name {
					eps = append(eps, e)
				}
			}
			return len(eps) == 2
		}, 30*time.Second, 100*time.Millisecond, "the fan-out creates the two episodes")
		for i := range eps {
			ep := &eps[i]
			t.Run("S01E0"+strconv.Itoa(int(ep.Spec.EpisodeNumber)), func(t *testing.T) {
				holds(t, l, remediation.KindEpisode, ep, leafWindows, s)
			})
		}
	})

	t.Run("Albums", func(t *testing.T) {
		a := &catalogv1alpha1.Artist{
			ObjectMeta: metav1.ObjectMeta{Name: "leaf-artist", Namespace: ns},
			Spec:       catalogv1alpha1.ArtistSpec{MusicBrainzID: "a74b1b7f-71a5-4011-9441-d0b5e4122712", QualityProfileRef: profile, RootFolderRef: "music"},
		}
		require.NoError(t, l.API.Create(l.Ctx, a))
		l.Synced(t, a)
		for i, tc := range []struct {
			name    string
			release time.Time
		}{{"released long ago", now.Add(-400 * day)}, {"released in three days", now.Add(3 * day)}} {
			t.Run(tc.name, func(t *testing.T) {
				al := &catalogv1alpha1.Album{
					ObjectMeta: metav1.ObjectMeta{Name: "leaf-album-" + strconv.Itoa(i), Namespace: ns},
					Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: a.Name, ReleaseGroupID: "b1392450-e666-3926-a536-22c65f834433", QualityProfileRef: new(profile)},
				}
				al.Spec.ReleaseGroupID = al.Spec.ReleaseGroupID[:35] + strconv.Itoa(i)
				require.NoError(t, l.API.Create(l.Ctx, al))
				l.Synced(t, al)
				seed(t, l, al, k8s.ManagerCatalogMetadata, map[string]any{"metadata": map[string]any{
					"title": "An Album", "schemaVersion": metadata.SchemaVersion(commonv1.MediaKindAlbum),
					"refreshedAt": stamp(l.Clock.Now()), "releaseDate": stamp(tc.release),
				}})
				holds(t, l, remediation.KindAlbum, al, leafWindows, a)
			})
		}
	})

	t.Run("Issues", func(t *testing.T) {
		c := &catalogv1alpha1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "leaf-comic", Namespace: ns},
			Spec:       catalogv1alpha1.ComicSpec{Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-2", QualityProfileRef: profile, RootFolderRef: "comics"},
		}
		require.NoError(t, l.API.Create(l.Ctx, c))
		l.Synced(t, c)
		for i, tc := range []struct {
			name  string
			cover time.Time
		}{{"on sale long ago", now.Add(-400 * day)}, {"on sale in three days", now.Add(3 * day)}} {
			t.Run(tc.name, func(t *testing.T) {
				iss := &catalogv1alpha1.Issue{
					ObjectMeta: metav1.ObjectMeta{Name: "leaf-issue-" + strconv.Itoa(i), Namespace: ns},
					Spec:       catalogv1alpha1.IssueSpec{ComicRef: c.Name, Number: strconv.Itoa(i + 1), CalculatedNumberCentis: int32(100 * (i + 1))},
				}
				require.NoError(t, l.API.Create(l.Ctx, iss))
				l.Synced(t, iss)
				seed(t, l, iss, k8s.ManagerCatalogFanout, map[string]any{"title": "An Issue", "date": stamp(tc.cover)})
				holds(t, l, remediation.KindIssue, iss, leafWindows, c)
			})
		}
	})
}
