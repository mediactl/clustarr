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

package admission

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/types"

	transcodev1alpha1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
)

func heapAfterGC() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// ledgerRetained is the heap a ledger of n files holds once the documents
// its views were decoded from are gone. Each view's strings are slices of a
// per-file document, as a JSON decode's can be.
func ledgerRetained(t *testing.T, n int) uint64 {
	t.Helper()
	l, _ := newTestLedger(t, map[string]int32{"cpu": 0}, 3)
	before := heapAfterGC()
	for i := range n {
		doc := strings.Repeat("x", 2048) + fmt.Sprintf("|%05d|media|show-s01e01-%05d|hevc|cpu|libx265|", i, i)
		tail := doc[2048:]
		parts := strings.Split(tail, "|")
		v := fv(parts[1], int64(i), "")
		v.UID = types.UID(parts[1])
		v.Key = types.NamespacedName{Namespace: parts[2], Name: parts[3]}
		v.Profile, v.Pool = parts[4], parts[5]
		v.Encoder = parts[6]
		v.Class = transcodev1alpha1.Hardware(parts[5])
		l.Observe(v)
	}
	after := heapAfterGC()
	runtime.KeepAlive(l)
	return after - before
}

// 20,000 files held about 19 MB on talos. The ledger keeps one copy of each
// repeated string and none of the documents its views were sliced from.
func TestLedgerRetainsLittlePerFile(t *testing.T) {
	const n = 20000
	got := ledgerRetained(t, n)
	t.Logf("ledger of %d files retains %d bytes (%d per file)", n, got, got/n)
	assert.Less(t, got/n, uint64(900), "bytes retained per file")
}
