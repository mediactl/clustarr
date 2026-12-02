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

package manager

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/app/catalog/controller/metadatarefresh"
	"github.com/mediactl/clustarr/app/catalog/history/replay"
	"github.com/mediactl/clustarr/app/catalog/identity"
	"github.com/mediactl/clustarr/app/import/controller/librarydelete"
	"github.com/mediactl/clustarr/app/import/controller/missingfile"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libindex"
)

var updateExtractors = flag.Bool("update", false, "rewrite testdata/extractors.golden from the extractors' outputs")

// noIndexer takes an index and keeps nothing: the registry is what is read.
type noIndexer struct{}

func (noIndexer) IndexField(context.Context, client.Object, string, client.IndexerFunc) error {
	return nil
}

// libraryIndexes registers every field index the manager registers on a
// library kind, as its register does (remediation.RegisterIndexes and the
// controllers that add their own), through libindex.Registering, and
// answers the registry. TestEveryLibraryIndexIsInTheStore (F2) holds this
// list to the manager's own registrations.
func libraryIndexes(t *testing.T, scheme *runtime.Scheme) (*libindex.Registry, library.Schemas) {
	t.Helper()
	schemas, err := library.Embedded()
	require.NoError(t, err)
	reg := &libindex.Registry{}
	idx := libindex.Registering(noIndexer{}, scheme, func(gvk schema.GroupVersionKind) bool { return schemas.For(gvk) != nil }, reg)
	ctx := t.Context()
	require.NoError(t, remediation.RegisterIndexes(ctx, idx))
	require.NoError(t, missingfile.RegisterIndexes(ctx, idx))
	require.NoError(t, librarydelete.RegisterIndexes(ctx, idx))
	require.NoError(t, mfindex.RegisterTranscodeProfile(ctx, idx))
	require.NoError(t, mfindex.RegisterTranscodeOpen(ctx, idx))
	require.NoError(t, mfindex.RegisterSubtitleProfile(ctx, idx))
	require.NoError(t, replay.RegisterIndexes(ctx, idx))
	require.NoError(t, metadatarefresh.RegisterIndexes(ctx, idx))
	for _, fi := range identity.RowIndexes() {
		require.NoError(t, idx.IndexField(ctx, fi.Object, fi.Name, fi.Extract))
	}
	return reg, schemas
}

// extractorFixtures are the objects of test/data/libindex, by kind, in
// file and document order.
func extractorFixtures(t *testing.T, scheme *runtime.Scheme) map[string][]client.Object {
	t.Helper()
	decode := serializer.NewCodecFactory(scheme).UniversalDeserializer()
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "test", "data", "libindex", "*.yaml"))
	require.NoError(t, err)
	sort.Strings(files)
	out := map[string][]client.Object{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		docs := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(raw)))
		for {
			doc, err := docs.Read()
			if err != nil {
				break
			}
			if strings.TrimSpace(string(doc)) == "" {
				continue
			}
			obj, gvk, err := decode.Decode(doc, nil, nil)
			require.NoError(t, err, f)
			out[gvk.Kind] = append(out[gvk.Kind], obj.(client.Object))
		}
	}
	return out
}

// TestAnIndexVersionMovesWithItsOutput is the architect's condition on the
// ADR-0025 batch's D-2 (B3): the index rows outlive the code that computed
// them, and an index is rebuilt only when its version moves. So per
// (kind, index) the golden file holds the version and a hash of the
// extractor's outputs over fixed objects (test/data/libindex): an output
// that moves under the same version fails ("raise this index's version"),
// as does a version raised with no change to its output; every extractor
// answers something for at least one fixture. Run with -update to rewrite
// the file after raising a version.
func TestAnIndexVersionMovesWithItsOutput(t *testing.T) {
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	reg, schemas := libraryIndexes(t, scheme)
	fixtures := extractorFixtures(t, scheme)
	type line struct {
		version  int
		hash     string
		answered int
	}
	got := map[string]line{}
	for _, gvk := range reg.Kinds() {
		require.NotNil(t, schemas.For(gvk))
		versions := reg.Versions(gvk)
		for name, fn := range reg.Registered(gvk) {
			h := sha256.New()
			answered := 0
			for _, obj := range fixtures[gvk.Kind] {
				values := append([]string(nil), fn(obj)...)
				sort.Strings(values)
				if len(values) > 0 {
					answered++
				}
				fmt.Fprintf(h, "%s/%s=%s\n", obj.GetNamespace(), obj.GetName(), strings.Join(values, "\x00"))
			}
			got[gvk.Kind+"/"+name] = line{version: versions[name], hash: hex.EncodeToString(h.Sum(nil))[:16], answered: answered}
		}
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	golden := filepath.Join("testdata", "extractors.golden")
	if *updateExtractors {
		var b strings.Builder
		b.WriteString("# <Kind>/<index> <version> <hash of its outputs over test/data/libindex> -- TestAnIndexVersionMovesWithItsOutput; rewrite with -update\n")
		for _, k := range keys {
			fmt.Fprintf(&b, "%s %d %s\n", k, got[k].version, got[k].hash)
		}
		require.NoError(t, os.WriteFile(golden, []byte(b.String()), 0o644))
	}
	raw, err := os.ReadFile(golden)
	require.NoError(t, err, "run with -update to write it")
	t.Logf("%d library indexes", len(keys))
	want := map[string]line{}
	for _, l := range strings.Split(string(raw), "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		var k, h string
		var v int
		_, err := fmt.Sscanf(l, "%s %d %s", &k, &v, &h)
		require.NoError(t, err, l)
		want[k] = line{version: v, hash: h}
	}
	for _, k := range keys {
		g := got[k]
		if g.answered == 0 {
			t.Errorf("%s answers nothing for every fixture: add an object to test/data/libindex that it indexes", k)
		}
		w, ok := want[k]
		switch {
		case !ok:
			t.Errorf("%s has no golden line: a new index -- run with -update", k)
		case w.version == g.version && w.hash != g.hash:
			t.Errorf("%s's output changed at version %d: raise this index's version (libindex.Versions), then run with -update", k, g.version)
		case w.version != g.version && w.hash == g.hash:
			t.Errorf("%s's version moved %d -> %d with no change to its output: put it back", k, w.version, g.version)
		case w.version != g.version:
			t.Errorf("%s moved to version %d: run with -update", k, g.version)
		}
	}
	for k := range want {
		if _, ok := got[k]; !ok {
			t.Errorf("%s is no longer registered: run with -update", k)
		}
	}
}

// TestEveryLibraryIndexIsAPureFunctionOfItsObject (the architect's guard on
// B3): an index row is computed when its object is written and kept across
// starts, so an extractor must answer from its object alone. One that read
// the clock would go stale as time passed, with nothing to rewrite it. Each
// extractor, built through the manager's registrations, answers the same
// for every fixture now and under a fake clock in 2000 and in 2001
// (testing/synctest). None can read another object: the registrations take
// only an indexer, so no extractor holds a reader.
func TestEveryLibraryIndexIsAPureFunctionOfItsObject(t *testing.T) {
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	reg, _ := libraryIndexes(t, scheme)
	fixtures := extractorFixtures(t, scheme)
	answers := func() map[string]string {
		out := map[string]string{}
		for _, gvk := range reg.Kinds() {
			for name, fn := range reg.Registered(gvk) {
				for _, obj := range fixtures[gvk.Kind] {
					values := append([]string(nil), fn(obj.DeepCopyObject().(client.Object))...)
					sort.Strings(values)
					out[gvk.Kind+"/"+name+" "+obj.GetName()] = strings.Join(values, ",")
				}
			}
		}
		return out
	}
	now := answers()
	synctest.Test(t, func(t *testing.T) {
		in2000 := answers()
		time.Sleep(365 * 24 * time.Hour)
		in2001 := answers()
		for k, v := range now {
			assert.Equal(t, v, in2000[k], "%s answers otherwise in 2000: an extractor reads the clock", k)
			assert.Equal(t, v, in2001[k], "%s answers otherwise in 2001: an extractor reads the clock", k)
		}
	})
}
