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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

func issueSchema(t *testing.T, st *library.Store) *library.Schema {
	t.Helper()
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Issue"))
	require.NotNil(t, sch, "Issue is a library kind")
	return sch
}

func newIssue(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Issue",
		"metadata": map[string]any{"name": name, "namespace": "default"},
		"spec":     map[string]any{"comicRef": "saga", "number": "1", "calculatedNumberCentis": int64(100)},
	}}
}

func catalogScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	return scheme
}

// TestTheFeedIsInCommitOrder is design §4, item 1. A feed read by a cursor
// loses a change when a write with a lower sequence number commits after one
// with a higher: the reader has passed it. Here it cannot happen: a write
// takes its number from its kind's head row and holds that row until it
// commits, so a second write waits for the first and a reader never sees a
// number with an unseen one below it. The test holds a write open, shows
// that another neither commits nor appears to a reader while it is, and that
// both arrive in order once it ends. With the head row's lock taken out of
// the trigger (a sequence in its place) the second write commits first and
// the assertion that it is still waiting fails.
func TestTheFeedIsInCommitOrder(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := issueSchema(t, st)
	ctx := t.Context()
	for _, n := range []string{"a", "b"} {
		_, err := st.Create(ctx, newIssue(n), "clustarr")
		require.NoError(t, err)
	}
	_, cursor, err := st.Changes(ctx, sch, 0)
	require.NoError(t, err)

	// The first write: made, not committed.
	held, err := st.DB().BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = held.Rollback() }()
	_, err = held.ExecContext(ctx, `UPDATE library.issue SET body = jsonb_set(body, '{metadata,labels}', '{"n":"1"}') WHERE name = 'a'`)
	require.NoError(t, err)

	// The second, to another object, by the store.
	second := make(chan error, 1)
	go func() {
		_, err := st.Patch(context.WithoutCancel(ctx), sch, "default", "b", []byte(`{"metadata":{"labels":{"n":"2"}}}`), "clustarr-ui", false)
		second <- err
	}()
	select {
	case err := <-second:
		t.Fatalf("the second write committed while the first was open (err %v): its sequence number is above one a reader has not seen", err)
	case <-time.After(500 * time.Millisecond):
	}
	changes, next, err := st.Changes(ctx, sch, cursor)
	require.NoError(t, err)
	assert.Empty(t, changes, "nothing has committed")
	assert.Equal(t, cursor, next)

	require.NoError(t, held.Commit())
	require.NoError(t, <-second)
	changes, next, err = st.Changes(ctx, sch, cursor)
	require.NoError(t, err)
	require.Len(t, changes, 2)
	assert.Equal(t, []string{"a", "b"}, []string{changes[0].Name, changes[1].Name}, "in the order they committed")
	assert.Equal(t, cursor+2, next)
	assert.Less(t, changes[0].Version, changes[1].Version)
}
