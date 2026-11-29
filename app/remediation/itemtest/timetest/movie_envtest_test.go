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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/movie"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/itemtest/looptest"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// movieWindows are the windows a Movie's rules read the clock against:
// each is a moment a plan could change at, so each is read on both sides.
var movieWindows = []time.Duration{
	movie.ReleasedRecentWindow,
	searchplan.PostReleaseDelay, searchplan.PostReleaseWindow, searchplan.Timeout, searchplan.RepublishEvery,
	wantedcron.MinimumGap, wantedcron.MaximumGap,
	metadata.RefreshRetry,
}

// aMovie creates a Movie and gives it the document the gateway would,
// refreshed at the clock's moment, with what the state adds.
func aMovie(t *testing.T, l *looptest.Loop, ns, name string, doc map[string]any, status map[string]any) *catalogv1alpha1.Movie {
	t.Helper()
	m := &catalogv1alpha1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1alpha1.MovieSpec{TmdbID: 949, QualityProfileRef: profile, RootFolderRef: "movies"},
	}
	require.NoError(t, l.API.Create(l.Ctx, m))
	l.Synced(t, m)
	if doc != nil {
		md := map[string]any{
			"title": "Heat", "year": 1995, "status": "released",
			"refreshedAt":   stamp(l.Clock.Now()),
			"schemaVersion": metadata.SchemaVersion(commonv1.MediaKindMovie),
		}
		for k, v := range doc {
			md[k] = v
		}
		seed(t, l, m, k8s.ManagerCatalogMetadata, map[string]any{"metadata": md})
	}
	if status != nil {
		seed(t, l, m, k8s.ManagerCatalogGrab, status)
	}
	return m
}

// TestAMoviePlansTheSameUntilItsDueTime is the Movie's time test.
func TestAMoviePlansTheSameUntilItsDueTime(t *testing.T) {
	l := start(t, "time-movie")
	now := l.Clock.Now()
	long := stamp(now.Add(-20 * 365 * 24 * time.Hour))
	cases := []struct {
		name   string
		doc    map[string]any
		status map[string]any
	}{
		{"with no document yet", nil, nil},
		{"released long ago, wanted", map[string]any{"digitalRelease": long, "physicalRelease": long, "inCinemas": long}, nil},
		{"released a day short of the recent window's end", map[string]any{
			"digitalRelease": stamp(now.Add(-movie.ReleasedRecentWindow + 24*time.Hour)), "inCinemas": stamp(now.Add(-90 * 24 * time.Hour)),
		}, nil},
		{"in cinemas, its digital release a week off", map[string]any{
			"status": "inCinemas", "inCinemas": stamp(now.Add(-10 * 24 * time.Hour)), "digitalRelease": stamp(now.Add(7 * 24 * time.Hour)),
		}, nil},
		{"announced, with no date", map[string]any{"status": "announced"}, nil},
		{"searched six times, part-way through its backoff", map[string]any{"digitalRelease": long, "physicalRelease": long, "inCinemas": long}, map[string]any{
			"searchAttempts": map[string]any{"count": 6, "initial": stamp(now.Add(-40 * 24 * time.Hour)), "latest": stamp(now.Add(-time.Hour))},
			"lastSearchedAt": stamp(now.Add(-time.Hour)),
			"searchDispatch": map[string]any{"seq": 7, "answeredSeq": 7, "dispatchedAt": stamp(now.Add(-time.Hour))},
		}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := aMovie(t, l, "time-movie", "movie-"+string(rune('a'+i)), tc.doc, tc.status)
			holds(t, l, remediation.KindMovie, m, movieWindows)
		})
	}
}
