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
	"encoding/json"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/itemtest/looptest"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// seriesWindows are the windows a Series' rules read the clock against.
var seriesWindows = []time.Duration{
	series.EndedRecentWindow,
	searchplan.PostReleaseDelay, searchplan.PostReleaseWindow, searchplan.Timeout, searchplan.RepublishEvery,
	wantedcron.MinimumGap, wantedcron.MaximumGap,
	metadata.RefreshRetry,
}

// gateway answers the containers' child lookups, by the id asked for.
type gateway struct {
	mu       sync.Mutex
	episodes map[string][]metadata.Episode // by tvdb id
}

func (g *gateway) answer(subject string, in, out any) (bool, error) {
	req, ok := in.(schema.MetadataRequest)
	resp, okOut := out.(*schema.MetadataResponse)
	if subject != events.RPCMetadataLookup || !ok || !okOut {
		return false, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	resp.Kind = req.Kind
	if req.Kind != commonv1.MediaKindEpisode {
		return true, nil // a container's children: none listed
	}
	for _, ep := range g.episodes[req.IDs["tvdb"]] {
		raw, err := json.Marshal(ep)
		if err != nil {
			return true, err
		}
		resp.Results = append(resp.Results, raw)
	}
	return true, nil
}

// TestASeriesPlansTheSameUntilItsDueTime is the Series' time test.
func TestASeriesPlansTheSameUntilItsDueTime(t *testing.T) {
	const ns = "time-series"
	l := start(t, ns)
	g := &gateway{episodes: map[string][]metadata.Episode{}}
	l.Bus.Answer = g.answer
	now := l.Clock.Now()
	aired := func(ago time.Duration) *time.Time { at := now.Add(-ago); return &at }
	day := 24 * time.Hour
	cases := []struct {
		name     string
		doc      map[string]any
		episodes []metadata.Episode
	}{
		{"with no document yet", nil, nil},
		{"continuing, its episodes aired long ago", map[string]any{"status": "continuing"}, []metadata.Episode{
			{SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: aired(400 * day)},
			{SeasonNumber: 1, EpisodeNumber: 2, Title: "Two", AirDate: aired(393 * day)},
		}},
		{"ended, its last episode a day short of the recent window's end", map[string]any{"status": "ended"}, []metadata.Episode{
			{SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: aired(60 * day)},
			{SeasonNumber: 1, EpisodeNumber: 2, Title: "Finale", AirDate: aired(series.EndedRecentWindow - day)},
		}},
		{"ended long ago", map[string]any{"status": "ended"}, []metadata.Episode{
			{SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: aired(900 * day)},
		}},
		{"continuing, its next episode three days off", map[string]any{"status": "continuing"}, []metadata.Episode{
			{SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: aired(4 * day)},
			{SeasonNumber: 1, EpisodeNumber: 2, Title: "Next", AirDate: aired(-3 * day)},
		}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tvdb := int64(81000 + i)
			g.mu.Lock()
			g.episodes[strconv.FormatInt(tvdb, 10)] = tc.episodes
			g.mu.Unlock()
			s := &catalogv1alpha1.Series{
				ObjectMeta: metav1.ObjectMeta{Name: "series-" + string(rune('a'+i)), Namespace: ns},
				Spec:       catalogv1alpha1.SeriesSpec{TvdbID: tvdb, QualityProfileRef: profile, RootFolderRef: "tv"},
			}
			require.NoError(t, l.API.Create(l.Ctx, s))
			l.Synced(t, s)
			if tc.doc != nil {
				md := map[string]any{
					"title": "A Series", "year": 2020, "refreshedAt": stamp(l.Clock.Now()),
					"schemaVersion": metadata.SchemaVersion(commonv1.MediaKindSeries),
				}
				for k, v := range tc.doc {
					md[k] = v
				}
				seed(t, l, s, k8s.ManagerCatalogMetadata, map[string]any{"metadata": md})
			}
			holds(t, l, remediation.KindSeries, s, seriesWindows)
		})
	}
}

var _ = looptest.Options{}
