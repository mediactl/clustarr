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

package k8s

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// refusedRune is held against the decoder itself: the apiserver reads an
// apply with sigs.k8s.io/yaml, and encoding/json is what writes it. Every
// character of the basic plane's first quarter, the stretch around its end
// and the start of the next plane is encoded and decoded, and the ones the
// decoder refuses are exactly the ones refusedRune names.
func TestRefusedRuneIsWhatTheDecoderRefuses(t *testing.T) {
	check := func(r rune) {
		doc, err := json.Marshal(map[string]string{"text": "a" + string(r) + "b"})
		require.NoError(t, err)
		_, err = yaml.YAMLToJSON(doc)
		if refusedRune(r) {
			require.Error(t, err, "U+%04X is refused", r)
			assert.Contains(t, err.Error(), "control characters are not allowed", "U+%04X", r)
			return
		}
		require.NoError(t, err, "U+%04X is read", r)
	}
	for r := rune(0); r < 0x4000; r++ {
		check(r)
	}
	for r := rune(0xD7F0); r < 0xD800; r++ {
		check(r)
	}
	for r := rune(0xE000); r < 0xE010; r++ {
		check(r)
	}
	for r := rune(0xFFF0); r < 0x10010; r++ {
		check(r)
	}
	check(0x1F600)
	check(0x10FFFF)
}

// The title is the one a usenet indexer returned on 2026-12-30: an
// apostrophe sent as Windows-1252's 0x92 and read as U+0092.
const refusedTitle = "The Useful Idiot- Why We Aren\u0092t Done With Him Yet"

func TestCleanApplyReplacesWhatTheApiserverRefuses(t *testing.T) {
	ac := catalogac.Search("idiot-abc", "ns").WithStatus(
		catalogac.SearchStatus().
			WithPhase(catalogv1alpha1.SearchPhaseCompleted).
			WithObservedGeneration(3).
			WithIndexerOutcomes(
				catalogac.IndexerOutcome().WithName("first").WithState(catalogv1alpha1.IndexerOutcomeOK).WithCount(73),
				catalogac.IndexerOutcome().WithName("second").WithState(catalogv1alpha1.IndexerOutcomeError).
					WithError("read \x7f"+refusedTitle+"\uFFFE: tab\there, next line\u0085, café, \x01"),
			),
	)
	before, err := json.Marshal(ac)
	require.NoError(t, err)
	_, err = yaml.YAMLToJSON(before)
	require.Error(t, err, "the apiserver refuses the configuration as it is")

	cleanApply(ac)

	after, err := json.Marshal(ac)
	require.NoError(t, err)
	_, err = yaml.YAMLToJSON(after)
	require.NoError(t, err, "and reads it cleaned")

	require.Len(t, ac.Status.IndexerOutcomes, 2)
	assert.Equal(t, "read \uFFFDThe Useful Idiot- Why We Aren\uFFFDt Done With Him Yet\uFFFD: tab\there, next line\u0085, café, \x01",
		*ac.Status.IndexerOutcomes[1].Error, "only the refused characters are replaced")

	// Nothing else moved: the cleaned configuration is the first one with
	// that one string changed.
	want := catalogac.Search("idiot-abc", "ns").WithStatus(
		catalogac.SearchStatus().
			WithPhase(catalogv1alpha1.SearchPhaseCompleted).
			WithObservedGeneration(3).
			WithIndexerOutcomes(
				catalogac.IndexerOutcome().WithName("first").WithState(catalogv1alpha1.IndexerOutcomeOK).WithCount(73),
				catalogac.IndexerOutcome().WithName("second").WithState(catalogv1alpha1.IndexerOutcomeError).
					WithError(*ac.Status.IndexerOutcomes[1].Error),
			),
	)
	assert.Equal(t, want, ac)
}

func TestCleanApplyLeavesACleanConfigurationAlone(t *testing.T) {
	status := catalogac.SearchStatus().WithIndexerOutcomes(
		catalogac.IndexerOutcome().WithName("first").WithError("tab\there, next line\u0085, café, \x01, 日本語, 😀"))
	ac := catalogac.Search("idiot-abc", "ns").WithStatus(status)
	cleanApply(ac)
	assert.Same(t, status, ac.Status, "nothing is rebuilt when nothing is refused")
	assert.Equal(t, "tab\there, next line\u0085, café, \x01, 日本語, 😀", *ac.Status.IndexerOutcomes[0].Error)

	var typedNil *catalogac.SearchApplyConfiguration
	assert.NotPanics(t, func() { cleanApply(typedNil) })
}

func TestCleanUnstructured(t *testing.T) {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1",
		"kind":       "Search",
		"metadata":   map[string]any{"name": "idiot-abc", "namespace": "ns"},
		"status": map[string]any{
			"observedGeneration": int64(3),
			"results":            []any{map[string]any{"title": refusedTitle, "sizeBytes": int64(2397249)}},
			"by\u0090key":        "kept",
		},
	}}
	cleanUnstructured(u)
	doc, err := json.Marshal(u.Object)
	require.NoError(t, err)
	_, err = yaml.YAMLToJSON(doc)
	require.NoError(t, err)
	status := u.Object["status"].(map[string]any)
	assert.Equal(t, "The Useful Idiot- Why We Aren\uFFFDt Done With Him Yet", status["results"].([]any)[0].(map[string]any)["title"])
	assert.Equal(t, int64(2397249), status["results"].([]any)[0].(map[string]any)["sizeBytes"])
	assert.Equal(t, "kept", status["by\uFFFDkey"])
	assert.NotContains(t, status, "by\u0090key")
	assert.Equal(t, int64(3), status["observedGeneration"])
}
