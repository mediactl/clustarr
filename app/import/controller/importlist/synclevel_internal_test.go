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

package importlist

import (
	"testing"

	"github.com/stretchr/testify/assert"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	pkgimportlist "github.com/mediactl/clustarr/pkg/importlist"
)

// A list of what the library lacks loses a title when the title is
// downloaded. Admission refuses such a list a level that removes; one that
// stands from before the rule is held to logging, or its next sync would
// delete what it fetched.
func TestAListOfWhatTheLibraryLacksNeverRemoves(t *testing.T) {
	custom := catalogv1alpha1.ImportListSpec{Custom: &catalogv1alpha1.CustomList{URL: "https://example.com/list.json"}}
	llm := catalogv1alpha1.ImportListSpec{LLM: &catalogv1alpha1.LLMList{Prompt: "cozy mysteries"}}
	recommended := catalogv1alpha1.ImportListSpec{Recommended: &catalogv1alpha1.RecommendedList{User: "ann"}}
	removing := []catalogv1alpha1.SyncLevel{
		catalogv1alpha1.SyncLevelKeepAndUnmonitor, catalogv1alpha1.SyncLevelRemoveAndKeep, catalogv1alpha1.SyncLevelRemoveAndDelete,
	}
	for name, spec := range map[string]catalogv1alpha1.ImportListSpec{"llm": llm, "recommended": recommended} {
		for _, level := range removing {
			spec.SyncLevel = level
			assert.Equal(t, pkgimportlist.SyncLevelLogOnly, syncLevelOf(&catalogv1alpha1.ImportList{Spec: spec}), "%s at %s", name, level)
		}
		spec.SyncLevel = catalogv1alpha1.SyncLevelLogOnly
		assert.Equal(t, pkgimportlist.SyncLevelLogOnly, syncLevelOf(&catalogv1alpha1.ImportList{Spec: spec}), name)
		spec.SyncLevel = catalogv1alpha1.SyncLevelDisabled
		assert.Equal(t, pkgimportlist.SyncLevelDisabled, syncLevelOf(&catalogv1alpha1.ImportList{Spec: spec}), "%s with the sync off stays off", name)
	}
	for _, level := range append(removing, catalogv1alpha1.SyncLevelLogOnly, catalogv1alpha1.SyncLevelDisabled) {
		custom.SyncLevel = level
		assert.Equal(t, pkgimportlist.SyncLevel(level), syncLevelOf(&catalogv1alpha1.ImportList{Spec: custom}), "any other list keeps its own: %s", level)
	}
}
