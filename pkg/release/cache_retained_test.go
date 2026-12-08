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

package release

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// corpusTitles is n distinct release-style titles built from the fixture
// corpus: each fixture's own title with its first word made unique, so the
// cache sees n different keys of the shapes real titles have.
func corpusTitles(t *testing.T, n int) (titles []string, kinds []commonv1.MediaKind) {
	t.Helper()
	files, err := filepath.Glob("../../test/data/releases/*.json")
	require.NoError(t, err)
	type fx struct{ Title, Kind string }
	var all []fx
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		var fs []fx
		require.NoError(t, json.Unmarshal(data, &fs))
		all = append(all, fs...)
	}
	require.NotEmpty(t, all)
	for i := range n {
		f := all[i%len(all)]
		titles = append(titles, fmt.Sprintf("Show%d.%s", i, f.Title))
		kinds = append(kinds, commonv1.MediaKind(f.Kind))
	}
	return titles, kinds
}

func heapInUse() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// TestParseCacheRetainedBytes reports what a cached answer holds: run with
// -v. Not an assertion of a number, only that every second pass is a hit.
// 3,000 titles give a steady bytes-per-entry figure in seconds (30,000 took
// a minute and a half, in every make test).
func TestParseCacheRetainedBytes(t *testing.T) {
	if testing.Short() {
		t.Skip("parses 3,000 titles")
	}
	const n = 3000
	titles, kinds := corpusTitles(t, n)
	parseCache.Purge()
	t.Cleanup(parseCache.Purge)
	before := heapInUse()
	for i, title := range titles {
		_, _ = Parse(title, Options{Kind: kinds[i]})
	}
	after := heapInUse()
	reads := 0
	saved := parseAttempt
	parseAttempt = func(title string, o Options) (*ParsedRelease, error) { reads++; return saved(title, o) }
	t.Cleanup(func() { parseAttempt = saved })
	for i, title := range titles {
		_, _ = Parse(title, Options{Kind: kinds[i]})
	}
	t.Logf("entries=%d retained=%d bytes (%d B/entry) rereads=%d", parseCache.Len(), after-before, (after-before)/uint64(parseCache.Len()), reads)
	require.Zero(t, reads)
}

// BenchmarkParseHit is a cache hit: the cost a hit adds over the old clone.
func BenchmarkParseHit(b *testing.B) {
	const title = "Show1.The.Wire.S01E01.The.Target.720p.BluRay.x264-DEMAND"
	o := Options{Kind: commonv1.MediaKindEpisode}
	_, _ = Parse(title, o)
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Parse(title, o)
	}
}

// BenchmarkCloneHit is what a hit cost before answers were packed.
func BenchmarkCloneHit(b *testing.B) {
	p, _ := Parse("Show1.The.Wire.S01E01.The.Target.720p.BluRay.x264-DEMAND", Options{Kind: commonv1.MediaKindEpisode})
	b.ReportAllocs()
	for b.Loop() {
		_ = p.clone()
	}
}
