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

package remediation

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/mediafilespec"
	"github.com/mediactl/clustarr/app/import/mediafilespec/specwrite"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/library/ownership/observe"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestMainGoSequencesComposeAsServerSideApply drives today's store, with
// the ownership observer attached, through the writes renderMain and the
// import spec writer make over a file's life -- import, status passes, a
// transcode swap, import's rescan of the swapped file, a re-point to a new
// file, a graft's start and end -- and an Episode's monitored flag set by
// the Series' first fan-out and then by a person. Static ownership must
// compose every one as server-side apply did (the native-columns design,
// §3.5; the architect: these are where the shared fields' holder sets are
// proved).
func TestMainGoSequencesComposeAsServerSideApply(t *testing.T) {
	var logs bytes.Buffer
	ctx := logging.NewContext(t.Context(), slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	st := librarytest.Start(t).StoreWith(t, library.Options{Observer: observe.New(ownership.Default())})
	inner := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()
	c := readwrite.NewClient(inner, st, false, k8s.DefaultFieldOwner)
	shares := [][3]string{
		{"MediaFile", "import-worker", "main"},
		{"MediaFile", "catalog", "main"},
		{"MediaFile", "catalog", "status"},
		{"Episode", "catalog-series", "main"},
		{"Episode", "clustarr-ui", "main"},
	}
	bad := func() float64 {
		var n float64
		for _, s := range shares {
			n += counter(t, metrics.LibraryOwnershipViolations.WithLabelValues(s[0], s[1], s[2]))
			n += counter(t, metrics.LibraryOwnershipDivergences.WithLabelValues(s[0], s[1], s[2]))
		}
		return n
	}
	before := bad()

	const ns, name = "media", "heat-file"
	ref := commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	importFile := func(path string, size int64, mod time.Time, original *bool) {
		t.Helper()
		_, err := specwrite.ApplyFacts(ctx, c, ns, name, "", ref, path, size, mod, mediafilespec.Frozen{Original: original})
		require.NoError(t, err)
	}
	status := func(probeHash, graftTag, codec string) {
		t.Helper()
		st := catalogac.MediaFileStatus().WithProbeHash(probeHash).
			WithMediaInfo(commonv1.MediaInfo{Container: "matroska", VideoCodec: codec, Width: 1920, Height: 1080})
		if graftTag != "" {
			st = st.WithGraftTag(graftTag)
		}
		_, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, catalogac.MediaFile(name, ns).WithStatus(st))
		require.NoError(t, err)
	}
	main := func(intent *MainIntent) {
		t.Helper()
		var mf catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &mf))
		ac, send := renderMain(&mf, &mf.Status, intent)
		if !send {
			return
		}
		_, err := k8s.Apply(ctx, c, k8s.ManagerCatalog, ac)
		require.NoError(t, err)
	}

	importFile("/data/movies/Heat.mkv", 9_000, t0, nil) // import
	status("p1", "", "h264")                            // the first probe
	main(nil)                                           // the loop's labels
	main(&MainIntent{Path: "/data/movies/Heat.mp4", SizeBytes: 4_000, ModTime: metav1.NewTime(t0.Add(time.Hour)), Swap: true})
	status("p2", "", "hevc")
	importFile("/data/movies/Heat.mp4", 4_000, t0.Add(time.Hour), nil) // the rescan observes the swapped file
	main(nil)
	importFile("/data/movies/Heat (2).mkv", 11_000, t0.Add(2*time.Hour), new(true)) // re-pointed to a new original
	status("p3", "", "h264")
	main(nil) // the source size is released
	// A graft's takeover, with new labels so that it applies: catalog sends
	// the path import holds, the same value, and joins it; the size and
	// time are the grafted file's, taken alone.
	status("p3", "graft-1", "av1")
	main(&MainIntent{Path: "/data/movies/Heat (2).mkv", SizeBytes: 11_500, ModTime: metav1.NewTime(t0.Add(3 * time.Hour))})
	// The graft ends with another label change: catalog's apply sends no
	// spec and leaves what it held. The path, import's too, stays.
	status("p3", "", "hevc")
	main(nil)

	ep := &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Name: "s01e01", Namespace: ns},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "heat-series", SeasonNumber: 1, EpisodeNumber: 1},
	}
	require.NoError(t, c.Create(ctx, ep))
	for _, w := range []struct{ manager, patch string }{
		{"catalog-series", `{"spec":{"monitored":false}}`}, // the Series' first fan-out
		{"clustarr-ui", `{"spec":{"monitored":true}}`},     // a person monitors it
	} {
		require.NoError(t, c.Patch(ctx, ep, client.RawPatch(types.MergePatchType, []byte(w.patch)), client.FieldOwner(w.manager)))
	}

	if after := bad(); after != before {
		var lines []string
		for _, l := range strings.Split(logs.String(), "\n") {
			if strings.Contains(l, "library.ownership") || strings.Contains(l, "share") || strings.Contains(l, "differently") {
				lines = append(lines, l)
			}
		}
		t.Fatalf("static ownership diverged from server-side apply %v time(s):\n%s", after-before, strings.Join(lines, "\n"))
	}
}

func counter(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}
