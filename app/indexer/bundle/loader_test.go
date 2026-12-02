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

package bundle

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/app/indexer/bundle/embedded"
	"github.com/mediactl/clustarr/pkg/cardigann"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestAnAppliedBundleIsNotParsed (the architect, 2026-12-02): when every
// definition the bundle would apply is already its IndexerDefinition, byte
// for byte -- or an operator's object of the name, left alone -- a start
// parses none of the bundle; a definition that differs, or has no object,
// sends the start down the whole load. The bundle changes only with a
// build, and parsing all 752 definitions at every start was 24% of a
// manager start's CPU on talos. Falsify by loading the bundle every time.
func TestAnAppliedBundleIsNotParsed(t *testing.T) {
	corpus, err := embedded.FS()
	require.NoError(t, err)
	file := func(name string) []byte {
		data, err := fs.ReadFile(corpus, name)
		require.NoError(t, err)
		return data
	}
	fsys := fstest.MapFS{
		"1337x.yml":   {Data: file("1337x.yml")},
		"btstate.yml": {Data: file("btstate.yml")},
		"btsate.yml":  {Data: file("btstate.yml")}, // a stale copy of the id: refused, as LoadBundle refuses it
	}
	object := func(name, yaml string, bundled bool) *indexv1alpha1.IndexerDefinition {
		o := &indexv1alpha1.IndexerDefinition{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: indexv1alpha1.IndexerDefinitionSpec{YAML: yaml}}
		if bundled {
			o.Labels = map[string]string{LabelBundled: "true"}
		}
		return o
	}
	loads := 0
	saved := loadBundle
	t.Cleanup(func() { loadBundle = saved })
	loadBundle = func(fs.FS) ([]cardigann.BundledDefinition, []cardigann.BundleIssue, error) {
		loads++
		return nil, nil, nil
	}
	sync := func(objs ...client.Object) Result {
		t.Helper()
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(objs...).Build()
		res, err := (&Loader{Client: c, FS: fsys}).SyncOnce(t.Context())
		require.NoError(t, err)
		return res
	}

	res := sync(object("1337x", string(file("1337x.yml")), true), object("btstate", string(file("btstate.yml")), false))
	assert.Zero(t, loads, "an applied bundle was parsed")
	assert.Equal(t, Result{Unchanged: 1, Kept: 1, Refused: 1}, res)

	sync(object("1337x", string(file("1337x.yml"))+"\n# edited\n", true), object("btstate", string(file("btstate.yml")), true))
	assert.Equal(t, 1, loads, "a definition that differs from its object was not loaded")
	sync(object("1337x", string(file("1337x.yml")), true))
	assert.Equal(t, 2, loads, "a definition with no object was not loaded")
}
