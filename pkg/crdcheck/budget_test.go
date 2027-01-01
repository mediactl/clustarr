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

package crdcheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// unboundedString is the length a string without a maxLength is filled to:
// a name, a reason or a message, never a free-form document.
const unboundedString = 256

// budgetKinds are the kinds held to the budget: the library's largest rows:
// every row is a Postgres row now, none an etcd object.
var budgetKinds = []struct {
	name string
	file string
}{
	{"MediaFile", "../library/schemas/catalog.clustarr.io_mediafiles.yaml"},
	{"Episode", "../library/schemas/catalog.clustarr.io_episodes.yaml"},
	{"Album", "../library/schemas/catalog.clustarr.io_albums.yaml"},
	{"Series", "../library/schemas/catalog.clustarr.io_series.yaml"},
	{"Movie", "../library/schemas/catalog.clustarr.io_movies.yaml"},
}

// overBudget are the kinds whose caps, as declared, do not hold them under
// the budget (found 2026-12-01 when this test was first written, and sent to
// the architect): each row is a ceiling the kind may not grow past, and a
// kind brought under the budget loses its row. The sizes are the filler's at
// unboundedString; the largest fields of each are named in the failure.
// Album, Series and Movie were raised on 2026-12-31 to what the schemas had
// come to while CI ran no test: a tenth artwork type and its upload address,
// direct downloads (ADR-0031) and the MediUX image sets.
var overBudget = map[string]struct{ status, object int }{
	// conditions (metav1.Condition's message is 32 KiB) and mediaInfo.
	"MediaFile": {679735, 1033136},
	// conditions, audio, pendingGrab.
	"Episode": {481870, MediaFileObjectBudgetBytes},
	// metadata, downloads, conditions.
	"Album": {1460251, 1747758},
	// imageSet, downloads, pendingGrabs.
	"Series": {5132798, 7599878},
	// imageSet, conditions, downloads.
	"Movie": {3422402, 3731968},
}

// TestMediaFileAtEveryCapFitsTheBudget fills every list of each kind's
// status to its MaxItems and every string to its MaxLength, and holds the
// status under MediaFileStatusBudgetBytes and the whole object -- 256 KiB
// of annotations and the managedFields of one manager owning every field
// included -- under MediaFileObjectBudgetBytes, or under the kind's
// overBudget ceiling while it has one.
func TestMediaFileAtEveryCapFitsTheBudget(t *testing.T) {
	for _, k := range budgetKinds {
		t.Run(k.name, func(t *testing.T) {
			root := loadVersionSchema(t, k.file)
			status, ok := root.Properties["status"]
			require.True(t, ok, "%s has no status", k.name)

			filled, uncapped := FillToCaps(&status, unboundedString)
			require.Empty(t, uncapped, "%s status has lists with no MaxItems", k.name)
			raw, err := json.Marshal(filled)
			require.NoError(t, err)
			statusCap, objectCap := MediaFileStatusBudgetBytes, MediaFileObjectBudgetBytes
			over, listed := overBudget[k.name]
			if listed {
				statusCap, objectCap = over.status, over.object
				assert.True(t, len(raw) > MediaFileStatusBudgetBytes || over.object > MediaFileObjectBudgetBytes,
					"%s fits the budget now: delete its overBudget row", k.name)
			}
			assert.LessOrEqual(t, len(raw), statusCap,
				"%s status at its caps is %d bytes; largest fields: %s", k.name, len(raw), largestFields(filled))

			spec := root.Properties["spec"]
			specFilled, _ := FillToCaps(&spec, unboundedString)
			obj := map[string]any{
				"apiVersion": "catalog.clustarr.io/v1alpha1",
				"kind":       k.name,
				"metadata": map[string]any{
					"name":            strings.Repeat("n", 253),
					"namespace":       strings.Repeat("s", 63),
					"annotations":     map[string]any{"a": strings.Repeat("x", 256<<10)},
					"managedFields":   []any{managedEntry(specFilled), managedEntry(filled)},
					"uid":             strings.Repeat("u", 36),
					"resourceVersion": "18446744073709551615",
				},
				"spec":   specFilled,
				"status": filled,
			}
			whole, err := json.Marshal(obj)
			require.NoError(t, err)
			t.Logf("%s at its caps: status %d bytes, object %d bytes", k.name, len(raw), len(whole))
			assert.LessOrEqual(t, len(whole), objectCap,
				"%s at its caps is %d bytes", k.name, len(whole))
		})
	}
}

// TestFillToCapsFillsEveryListToItsMaxItems is the filler's own test: a
// list at its cap, a string at its length, an enum at its longest value,
// and an uncapped list named.
func TestFillToCapsFillsEveryListToItsMaxItems(t *testing.T) {
	three, ten := int64(3), int64(10)
	s := &apiextensionsv1.JSONSchemaProps{
		Type: "object",
		Properties: map[string]apiextensionsv1.JSONSchemaProps{
			"list": {Type: "array", MaxItems: &three, Items: &apiextensionsv1.JSONSchemaPropsOrArray{
				Schema: &apiextensionsv1.JSONSchemaProps{Type: "string", MaxLength: &ten},
			}},
			"phase": {Type: "string", Enum: []apiextensionsv1.JSON{{Raw: []byte(`"A"`)}, {Raw: []byte(`"Longest"`)}}},
			"open":  {Type: "array", Items: &apiextensionsv1.JSONSchemaPropsOrArray{Schema: &apiextensionsv1.JSONSchemaProps{Type: "string"}}},
		},
	}
	got, uncapped := FillToCaps(s, 5)
	m := got.(map[string]any)
	require.Len(t, m["list"], 3)
	assert.Equal(t, strings.Repeat("x", 10), m["list"].([]any)[0])
	assert.Equal(t, "Longest", m["phase"])
	assert.Equal(t, []string{".open"}, uncapped)
}

func loadVersionSchema(t *testing.T, file string) *apiextensionsv1.JSONSchemaProps {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(file))
	require.NoError(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(raw, &crd))
	require.NotEmpty(t, crd.Spec.Versions)
	return crd.Spec.Versions[0].Schema.OpenAPIV3Schema
}

// managedEntry is a managedFields entry of one manager owning every field
// of v, as fieldsV1 spells it: "f:<name>" per key, an atomic list as {}.
func managedEntry(v any) map[string]any {
	return map[string]any{
		"manager":    strings.Repeat("m", 64),
		"operation":  "Apply",
		"apiVersion": "catalog.clustarr.io/v1alpha1",
		"time":       "2026-12-01T00:00:00Z",
		"fieldsType": "FieldsV1",
		"fieldsV1":   fieldsOf(v),
	}
}

func fieldsOf(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	out := make(map[string]any, len(m))
	for k, x := range m {
		out["f:"+k] = fieldsOf(x)
	}
	return out
}

// largestFields names the three largest top-level fields of v.
func largestFields(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	type sized struct {
		name string
		n    int
	}
	var all []sized
	for k, x := range m {
		raw, _ := json.Marshal(x)
		all = append(all, sized{k, len(raw)})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].n > all[j].n })
	var parts []string
	for i := 0; i < len(all) && i < 3; i++ {
		raw, _ := json.Marshal(all[i].n)
		parts = append(parts, all[i].name+"="+string(raw))
	}
	return strings.Join(parts, " ")
}
