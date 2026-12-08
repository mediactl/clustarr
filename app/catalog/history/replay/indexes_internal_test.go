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

package replay

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
)

type recordedIndexes map[string][]string

func (r recordedIndexes) IndexField(_ context.Context, obj client.Object, field string, _ client.IndexerFunc) error {
	gvk, err := apiutil.GVKForObject(obj, k8s.MustNewScheme())
	if err != nil {
		return err
	}
	r[gvk.Kind] = append(r[gvk.Kind], field)
	return nil
}

// TestEveryReplayKindThatIsARowIsIndexedByItsRequests (ADR-0030, plan task
// 10): a replay request made while no manager ran is read at a start from
// the kind's ReplayIndex, so every replay kind that is a row of the library
// store registers it.
func TestEveryReplayKindThatIsARowIsIndexedByItsRequests(t *testing.T) {
	got := recordedIndexes{}
	assert.NoError(t, RegisterIndexes(t.Context(), got))
	rows := 0
	for _, gvk := range ReplayKinds {
		if !library.IsKind(gvk.GroupKind()) {
			continue
		}
		rows++
		assert.Contains(t, got[gvk.Kind], ReplayIndex, "%s is a row whose replay requests a start reads by this index", gvk.Kind)
	}
	assert.Equal(t, 10, rows, "the ten library kinds a replay serves")
}
