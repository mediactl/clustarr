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

package indexerdefinition

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	indexac "github.com/mediactl/clustarr/api/applyconfiguration/index/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/app/indexer/bundle/embedded"
	"github.com/mediactl/clustarr/pkg/cardigann"
	"github.com/mediactl/clustarr/pkg/k8s"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/summary.golden")

// TestADefinitionAlreadySummarisedIsNotParsed (the architect, 2026-12-02): a
// definition whose status is what this build makes of its spec.yaml -- at
// its generation, from these bytes, Valid with this summary version's
// message -- is neither parsed nor written; at every manager start the
// informer's initial list reconciled all 750, 5.5 s of rev 344's first
// minute on talos. One whose summary is an older version's, or whose bytes
// moved, is parsed and written again. Falsify by parsing every time.
func TestADefinitionAlreadySummarisedIsNotParsed(t *testing.T) {
	corpus, err := embedded.FS()
	require.NoError(t, err)
	yaml, err := fs.ReadFile(corpus, "1337x.yml")
	require.NoError(t, err)
	parsed, err := cardigann.Load(yaml)
	require.NoError(t, err)
	def := func(message, sha string) *indexv1alpha1.IndexerDefinition {
		d := &indexv1alpha1.IndexerDefinition{ObjectMeta: metav1.ObjectMeta{Name: "1337x", Generation: 3}, Spec: indexv1alpha1.IndexerDefinitionSpec{YAML: string(yaml)}}
		var conditions []metav1.Condition
		k8s.MarkTrue(d, &conditions, indexv1alpha1.IndexerDefinitionConditionValid, k8s.ReasonReconciled, "%s", message)
		s := summarise(parsed, string(yaml))
		s.Sha256 = sha
		d.Status = indexv1alpha1.IndexerDefinitionStatus{ObservedGeneration: 3, Conditions: conditions, ID: s.ID, Name: s.Name, Sha256: s.Sha256}
		return d
	}
	loads, writes := 0, 0
	saved := load
	t.Cleanup(func() { load = saved })
	load = func(data []byte) (*cardigann.Definition, error) {
		loads++
		return saved(data)
	}
	reconcileOne := func(d *indexv1alpha1.IndexerDefinition) {
		t.Helper()
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(d).WithStatusSubresource(d).
			WithInterceptorFuncs(interceptor.Funcs{SubResourceApply: func(context.Context, client.Client, string, runtime.ApplyConfiguration, ...client.SubResourceApplyOption) error {
				writes++
				return nil
			}}).Build()
		_, err := (&Reconciler{Client: c}).Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: d.Name}})
		require.NoError(t, err)
	}

	reconcileOne(def(validMessage(), digest(string(yaml))))
	assert.Equal(t, [2]int{0, 0}, [2]int{loads, writes}, "a definition already summarised was parsed or written")
	reconcileOne(def("validated against the bundled Cardigann v11 schema", digest(string(yaml))))
	assert.Equal(t, [2]int{1, 1}, [2]int{loads, writes}, "an older summary version's definition was not summarised again")
	reconcileOne(def(validMessage(), digest("something else")))
	assert.Equal(t, [2]int{2, 2}, [2]int{loads, writes}, "a definition whose bytes moved was not summarised again")
}

// TestTheSummaryVersionPinsTheSummaries (the architect, 2026-12-02, as B3
// pins the extractors): the skip above trusts summaryVersion to name what
// summarise and the validator make of every spec.yaml, so this golden holds
// it with a digest of their output over the embedded corpus. It fails when
// the output changes and the version does not -- bump summaryVersion, then
// run with -update -- and when the version changes and the output does not.
func TestTheSummaryVersionPinsTheSummaries(t *testing.T) {
	corpus, err := embedded.FS()
	require.NoError(t, err)
	defs, _, err := cardigann.LoadBundle(corpus)
	require.NoError(t, err)
	h := sha256.New()
	for _, d := range defs {
		out, err := json.Marshal(summarise(d.Definition, string(d.YAML)))
		require.NoError(t, err)
		h.Write(out)
	}
	got := fmt.Sprintf("%d %s\n", summaryVersion, hex.EncodeToString(h.Sum(nil)))
	const golden = "testdata/summary.golden"
	if *updateGolden {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(golden, []byte(got), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err, "run with -update to write the golden")
	wantVersion, wantDigest, _ := strings.Cut(strings.TrimSpace(string(want)), " ")
	gotVersion, gotDigest, _ := strings.Cut(strings.TrimSpace(got), " ")
	switch {
	case gotDigest != wantDigest && gotVersion == wantVersion:
		t.Fatalf("summarise's output over the corpus changed under summary version %s: bump summaryVersion, then run with -update", gotVersion)
	case gotVersion != wantVersion && gotDigest == wantDigest:
		t.Fatalf("summaryVersion moved from %s to %s with no change to summarise's output: every definition would be summarised again for nothing", wantVersion, gotVersion)
	case got != string(want):
		t.Fatalf("the golden is %q; run with -update", strings.TrimSpace(string(want)))
	}
}

// TestTheReconcilerReadsTheDefinitionWhole: the manager's cache keeps no
// spec.yaml (clients.StripDefinitionYAML), so the reconciler reads through
// its API reader: a definition summarised there is skipped, and one that
// is not is validated from the reader's spec.yaml, never from the cached
// copy's empty one. Falsify by reading through Client.
func TestTheReconcilerReadsTheDefinitionWhole(t *testing.T) {
	corpus, err := embedded.FS()
	require.NoError(t, err)
	yaml, err := fs.ReadFile(corpus, "1337x.yml")
	require.NoError(t, err)
	whole := &indexv1alpha1.IndexerDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "1337x", Generation: 2},
		Spec:       indexv1alpha1.IndexerDefinitionSpec{YAML: string(yaml)},
	}
	cached := whole.DeepCopy()
	cached.Spec.YAML = ""

	var applied *indexac.IndexerDefinitionApplyConfiguration
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(cached).WithStatusSubresource(cached).
		WithInterceptorFuncs(interceptor.Funcs{SubResourceApply: func(_ context.Context, _ client.Client, _ string, ac runtime.ApplyConfiguration, _ ...client.SubResourceApplyOption) error {
			applied = ac.(*indexac.IndexerDefinitionApplyConfiguration)
			return nil
		}}).Build()
	reader := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(whole).Build()
	_, err = (&Reconciler{Client: c, APIReader: reader}).Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "1337x"}})
	require.NoError(t, err)
	require.NotNil(t, applied, "the definition was not summarised")
	require.NotNil(t, applied.Status)
	assert.Equal(t, digest(string(yaml)), *applied.Status.Sha256, "the summary is not of the reader's spec.yaml")
	assert.Equal(t, "1337x", *applied.Status.ID)
}
