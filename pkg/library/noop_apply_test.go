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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/test/librarytest"
)

// TestAnApplyThatChangesNothingTakesNoVersion (the ADR-0025 batch, C5; the
// architect's condition on A1-17): a scheduled scan of an unchanged root
// re-applies every file's spec as it stands, and that must wake no key --
// an apply that changes nothing takes no version and writes no change, so
// no event reaches the loop.
func TestAnApplyThatChangesNothingTakesNoVersion(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	sch := issueSchema(t, st)
	applied := func() *unstructured.Unstructured {
		u := newIssue("saga-1")
		u.SetNamespace("media")
		return u
	}
	first, err := st.Apply(ctx, applied(), "catalog-fanout", false, true)
	require.NoError(t, err)
	head, err := st.Head(ctx, sch)
	require.NoError(t, err)

	again, err := st.Apply(ctx, applied(), "catalog-fanout", false, true)
	require.NoError(t, err)
	assert.Equal(t, first.GetResourceVersion(), again.GetResourceVersion(), "the same apply again takes no version")
	changes, next, err := st.Changes(ctx, sch, head)
	require.NoError(t, err)
	assert.Empty(t, changes, "and writes no change: nothing wakes")
	assert.Equal(t, head, next)
}
