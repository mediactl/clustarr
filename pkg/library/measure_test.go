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

package library_test

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/test/librarytest"
)

// kindMeasure is one kind's figures, native against JSON.
type kindMeasure struct {
	Kind               string     `json:"kind"`
	Writes             int        `json:"writes"`
	StatementsPerWrite float64    `json:"statementsPerWrite"`
	ComposeShare       float64    `json:"composeShare"`
	NativeWrite        [2]float64 `json:"nativeWriteMsP50P99"`
	JSONWrite          [2]float64 `json:"jsonWriteMsP50P99"`
	NativeGet          [2]float64 `json:"nativeGetMsP50P99"`
	JSONGet            [2]float64 `json:"jsonGetMsP50P99"`
}

func percentiles(d []time.Duration) [2]float64 {
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	at := func(q float64) float64 { return float64(d[int(q*float64(len(d)-1))]) / 1e6 }
	return [2]float64{at(0.50), at(0.99)}
}

// TestMeasureTheNativeStorageAgainstTheJSONStorage is the native-columns
// plan's N12 measurement, run on asking (CLUSTARR_LIBRARY_MEASURE=1): per
// kind, 300 accepted random legal writes of its shares on each storage --
// the census's managers by their real operations -- with each write's
// latency, the native statements per write and Compose's share of a native
// write's time; then 2,000 Gets of the written object on each. Its figures
// go to the log and, as JSON, to $CLUSTARR_LIBRARY_MEASURE_OUT.
func TestMeasureTheNativeStorageAgainstTheJSONStorage(t *testing.T) {
	if os.Getenv("CLUSTARR_LIBRARY_MEASURE") == "" {
		t.Skip("a measurement: set CLUSTARR_LIBRARY_MEASURE=1")
	}
	tab := ownership.Default()
	var out []kindMeasure
	for _, sch := range mustSchemas(t) {
		kind := sch.GVK.Kind
		native := nativeStore(t)
		jsonStore := librarytest.Start(t).Store(t, nil)
		ctx := t.Context()
		g := &writeGen{tab: tab, kind: kind, rng: rand.New(rand.NewPCG(3, uint64(len(kind)))), root: sch.StructuralForTest()}
		seed := withMeta(sch, map[string]any{"spec": validSpecs[kind]})
		for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "labels", "annotations", "finalizers", "ownerReferences"} {
			unstructured.RemoveNestedField(seed.Object, "metadata", k)
		}
		sp := sch.StructuralForTest().Properties["spec"]
		g.pin(&sp, "spec", validSpecs[kind])
		for _, st := range []*library.Store{native, jsonStore} {
			var err error
			if kind == "MediaFile" {
				_, err = st.Apply(ctx, seed.DeepCopy(), "import-worker", false, true)
			} else {
				_, err = st.Create(ctx, seed.DeepCopy(), "clustarr")
			}
			require.NoError(t, err)
		}
		send := func(st *library.Store, sh ownership.Share, body map[string]any) (time.Duration, error) {
			status := sh.Subresource == "status"
			start := time.Now()
			var err error
			if patchShares[sh] {
				_, err = st.Patch(ctx, sch, "media", "x", []byte(mustJSON(body)), sh.Manager, status)
			} else {
				applied := &unstructured.Unstructured{Object: body}
				applied.SetAPIVersion(sch.GVK.GroupVersion().String())
				applied.SetKind(kind)
				applied.SetName("x")
				applied.SetNamespace("media")
				_, err = st.Apply(ctx, applied, sh.Manager, status, true)
			}
			return time.Since(start), err
		}
		m := kindMeasure{Kind: kind}
		var nativeTimes, jsonTimes []time.Duration
		statements := library.NativeStatementsForTest()
		write0, compose0 := library.NativeWriteTimesForTest()
		shares := g.shares()
		for step := 0; m.Writes < 300 && step < 6000; step++ {
			sh := shares[g.rng.IntN(len(shares))]
			body := g.body(sh, patchShares[sh])
			dj, errJ := send(jsonStore, sh, runtimeCopy(body))
			dn, errN := send(native, sh, runtimeCopy(body))
			if errJ != nil || errN != nil {
				continue
			}
			m.Writes++
			jsonTimes, nativeTimes = append(jsonTimes, dj), append(nativeTimes, dn)
		}
		write1, compose1 := library.NativeWriteTimesForTest()
		m.StatementsPerWrite = float64(library.NativeStatementsForTest()-statements) / float64(m.Writes)
		m.ComposeShare = float64(compose1-compose0) / float64(write1-write0)
		m.NativeWrite, m.JSONWrite = percentiles(nativeTimes), percentiles(jsonTimes)
		for _, side := range []struct {
			st   *library.Store
			into *[2]float64
		}{{native, &m.NativeGet}, {jsonStore, &m.JSONGet}} {
			var times []time.Duration
			for range 2000 {
				start := time.Now()
				_, err := side.st.Get(ctx, sch, "media", "x", false)
				require.NoError(t, err)
				times = append(times, time.Since(start))
			}
			*side.into = percentiles(times)
		}
		t.Logf("%-9s writes %d, statements/write %.2f, compose %.1f%% of a native write; write ms p50/p99 native %.2f/%.2f json %.2f/%.2f; get ms p50/p99 native %.2f/%.2f json %.2f/%.2f",
			kind, m.Writes, m.StatementsPerWrite, 100*m.ComposeShare, m.NativeWrite[0], m.NativeWrite[1], m.JSONWrite[0], m.JSONWrite[1],
			m.NativeGet[0], m.NativeGet[1], m.JSONGet[0], m.JSONGet[1])
		out = append(out, m)
	}
	if path := os.Getenv("CLUSTARR_LIBRARY_MEASURE_OUT"); path != "" {
		raw, err := json.MarshalIndent(out, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0o644))
	}
}

func runtimeCopy(m map[string]any) map[string]any { return runtime.DeepCopyJSON(m) }
