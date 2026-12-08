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

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

func movieObject(name string, extraLabels map[string]any) *unstructured.Unstructured {
	labels := map[string]any{}
	for k, v := range extraLabels {
		labels[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Movie",
		"metadata": map[string]any{"name": name, "namespace": "default", "uid": "uid-" + name, "labels": labels},
		"spec":     map[string]any{"tmdbID": int64(1)},
		"status":   map[string]any{"phase": "Downloaded", "downloadPhase": "Downloading"},
	}}
}

// copyHarness is a store, the Movie schema and a dynamic client whose list
// answers whatever source holds, in order.
type copyHarness struct {
	st     *library.Store
	sch    *library.Schema
	dyn    *dynamicfake.FakeDynamicClient
	source []unstructured.Unstructured
}

func newCopyHarness(t *testing.T) *copyHarness {
	t.Helper()
	st := librarytest.Start(t).Store(t, nil)
	var sch *library.Schema
	for _, s := range st.Schemas().Sorted() {
		if s.GVK.Kind == "Movie" {
			sch = s
		}
	}
	require.NotNil(t, sch)
	gvr := sch.GVK.GroupVersion().WithResource(sch.Resource)
	h := &copyHarness{st: st, sch: sch}
	h.dyn = dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{gvr: "MovieList"})
	h.dyn.PrependReactor("list", sch.Resource, func(clienttesting.Action) (bool, runtime.Object, error) {
		l := &unstructured.UnstructuredList{Items: h.source}
		l.SetGroupVersionKind(sch.GVK.GroupVersion().WithKind("MovieList"))
		return true, l, nil
	})
	return h
}

func (h *copyHarness) run(t *testing.T, o copyOptions) (string, error) {
	t.Helper()
	var out bytes.Buffer
	o.out = &out
	o.page = 500
	err := copyKinds(t.Context(), h.dyn, h.st, []*library.Schema{h.sch}, o)
	return out.String(), err
}

func (h *copyHarness) names(t *testing.T) []string {
	t.Helper()
	rows, err := h.st.DB().QueryContext(t.Context(), `SELECT name FROM library.movie ORDER BY name`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		out = append(out, n)
	}
	return out
}

func (h *copyHarness) events(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, h.st.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM library.event WHERE kind = 'Movie'`).Scan(&n))
	return n
}

// eventsWrittenBy counts the outbox rows by sequence, the kind's whole
// history: the head of the bigserial, so rows deleted since still count.
func (h *copyHarness) eventsWrittenBy(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, h.st.DB().QueryRowContext(t.Context(), `SELECT COALESCE(last_value, 0) FROM pg_sequences WHERE schemaname = 'library' AND sequencename = 'event_seq_seq'`).Scan(&n))
	return n
}

// TestACopyOverRowsIsRefusedUnlessReplaced: a copy made again must not keep
// a row the apiserver no longer has (review finding 3). The first copy
// finds an empty table and marks the kind copied; the second, over rows, is
// refused and changes nothing; --replace deletes first, so the row the
// source lost is gone.
func TestACopyOverRowsIsRefusedUnlessReplaced(t *testing.T) {
	h := newCopyHarness(t)
	h.source = []unstructured.Unstructured{*movieObject("a", nil), *movieObject("gone", nil)}

	// A dry run on an empty store marks nothing.
	_, err := h.run(t, copyOptions{dryRun: true})
	require.NoError(t, err)

	out, err := h.run(t, copyOptions{})
	require.NoError(t, err, out)
	assert.Equal(t, []string{"a", "gone"}, h.names(t))
	copied, err := h.st.Copied(t.Context())
	require.NoError(t, err)
	assert.Contains(t, copied, library.CopyMark{Kind: "Movie"}, "a finished copy leaves its marker")
	assert.Zero(t, h.events(t), "the copy's own events are removed")

	h.source = []unstructured.Unstructured{*movieObject("a", nil)}
	_, err = h.run(t, copyOptions{})
	require.ErrorContains(t, err, "--replace")
	assert.Equal(t, []string{"a", "gone"}, h.names(t), "a refused copy changes nothing")

	_, err = h.run(t, copyOptions{dryRun: true})
	require.NoError(t, err, "a dry run reads and counts whatever the table holds")

	out, err = h.run(t, copyOptions{replace: true})
	require.NoError(t, err, out)
	assert.Equal(t, []string{"a"}, h.names(t), "the stale row is gone")
	assert.Contains(t, out, "replaced: 2 rows deleted first")
	assert.Zero(t, h.events(t))
	copied, err = h.st.Copied(t.Context())
	require.NoError(t, err)
	assert.Contains(t, copied, library.CopyMark{Kind: "Movie"})
}

// TestTheFirstCopyMustFindNothingThere: a copy that began with an empty
// table and skipped an object (here one listed twice, as a writer racing
// the copy would leave) is a failure, and does not mark the kind copied.
func TestTheFirstCopyMustFindNothingThere(t *testing.T) {
	h := newCopyHarness(t)
	h.source = []unstructured.Unstructured{*movieObject("a", nil), *movieObject("a", nil)}
	_, err := h.run(t, copyOptions{})
	require.ErrorContains(t, err, "already there")
	copied, err := h.st.Copied(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, copied, library.CopyMark{Kind: "Movie"})
}

// TestAFailedCopyLeavesNoEventRows is review finding 5: the rows a copy
// wrote before it failed made outbox events too, and the relay would have
// published them as moves the day the manager starts.
func TestAFailedCopyLeavesNoEventRows(t *testing.T) {
	h := newCopyHarness(t)
	// A NUL in a label is no jsonb: the third insert fails after two
	// rows, and their events, are written.
	h.source = []unstructured.Unstructured{*movieObject("a", nil), *movieObject("b", nil), *movieObject("c", map[string]any{"k": "x\x00y"})}
	_, err := h.run(t, copyOptions{})
	require.Error(t, err)
	assert.Equal(t, []string{"a", "b"}, h.names(t), "the copy got as far as the bad object")
	require.Positive(t, h.eventsWrittenBy(t), "the copy's inserts did make outbox events (the test is not vacuous)")
	assert.Zero(t, h.events(t), "the failed copy's events are removed")
	copied, err := h.st.Copied(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, copied, library.CopyMark{Kind: "Movie"}, "a failed copy marks nothing")
}

// TestReparent is the way back after step 9 (review finding 1). The five
// CRDs are deleted and restored from the dump, so each parent comes back
// under a new uid; the old release's collector deletes every child whose
// owner it finds under another uid. The old release is the build whose
// store holds none of the five (they are custom resources again), which the
// test's second store, opened without their schemas, is.
func TestReparent(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CLUSTARR_REQUIRE_TOOLS") == "1" {
			t.Fatal("KUBEBUILDER_ASSETS is unset and CLUSTARR_REQUIRE_TOOLS=1")
		}
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	h := newReparentHarness(t)

	t.Run("without it the old collector deletes the child", func(t *testing.T) {
		s := h.scenario(t, "no-reparent")
		n, err := s.oldCollector.Sweep(t.Context())
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		assert.False(t, s.episodeExists(t), "the restored owner has a new uid, so the old one reads as gone")
	})

	t.Run("a dry run writes nothing", func(t *testing.T) {
		s := h.scenario(t, "dry-run")
		require.NoError(t, s.st.MarkCopied(t.Context(), "Series", "", 1))
		out, err := s.reparent(t, false)
		require.NoError(t, err)
		assert.Contains(t, out, "would rewrite 1 Episode rows")
		assert.Equal(t, s.oldUID, s.episodeOwnerUID(t))
		copied, err := s.st.Copied(t.Context())
		require.NoError(t, err)
		assert.Contains(t, copied, library.CopyMark{Kind: "Series"}, "a dry run keeps the marker")
		n, err := s.oldCollector.Sweep(t.Context())
		require.NoError(t, err)
		assert.Equal(t, 1, n, "nothing changed, so the collector still deletes")
	})

	t.Run("reparented, the old collector deletes nothing", func(t *testing.T) {
		s := h.scenario(t, "reparented")
		require.NoError(t, s.st.MarkCopied(t.Context(), "Series", "", 1))
		out, err := s.reparent(t, true)
		require.NoError(t, err)
		copied, err := s.st.Copied(t.Context())
		require.NoError(t, err)
		assert.NotContains(t, copied, library.CopyMark{Kind: "Series"}, "the write forgets the marker: going forward again needs --replace")
		assert.Contains(t, out, "rewrote 1 Episode rows")
		assert.Equal(t, s.newUID, s.episodeOwnerUID(t))
		assert.NotEqual(t, s.oldUID, s.newUID)
		var managed string
		require.NoError(t, s.st.DB().QueryRowContext(t.Context(), `SELECT managed::text FROM library.episode WHERE name = 'ep'`).Scan(&managed))
		assert.Contains(t, managed, s.newUID)
		assert.NotContains(t, managed, s.oldUID, "the ownership records follow the reference")
		n, err := s.oldCollector.Sweep(t.Context())
		require.NoError(t, err)
		assert.Zero(t, n)
		assert.True(t, s.episodeExists(t))
		// A second run finds nothing to do.
		out, err = s.reparent(t, true)
		require.NoError(t, err)
		assert.Regexp(t, `rewrote\s+0\s*\n$`, out)
	})
}

// dumpFor writes the off-cluster dump the runbook's step 4 makes: a list
// whose items hold the old uids.
func dumpFor(t *testing.T, name, uid string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": []any{map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Series",
		"metadata": map[string]any{"name": name, "namespace": "default", "uid": uid},
	}}})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "dump.json")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	return path
}

func movieIn(name, namespace string) unstructured.Unstructured {
	u := movieObject(name, nil)
	u.SetNamespace(namespace)
	return *u
}

// TestReplaceWithTheCRDGoneDeletesNothing: --replace used to delete every
// row and the marker before it learned it could not list the source (the
// CRD gone), and copied 0.
func TestReplaceWithTheCRDGoneDeletesNothing(t *testing.T) {
	h := newCopyHarness(t)
	h.source = []unstructured.Unstructured{*movieObject("a", nil)}
	_, err := h.run(t, copyOptions{})
	require.NoError(t, err)

	h.dyn.PrependReactor("list", h.sch.Resource, func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "catalog.clustarr.io", Resource: h.sch.Resource}, "")
	})
	_, err = h.run(t, copyOptions{replace: true})
	require.ErrorContains(t, err, "does not serve")
	assert.Equal(t, []string{"a"}, h.names(t), "the rows stay")
	copied, err := h.st.Copied(t.Context())
	require.NoError(t, err)
	assert.Contains(t, copied, library.CopyMark{Kind: "Movie"}, "and so does the marker")
}

// TestReplaceOfAnEmptySourceIsRefusedUnlessExpected: a served kind that
// lists nothing (a wrong --namespace) deletes nothing and marks nothing,
// whether or not the table has rows; --expect-empty is the way to say that
// 0 is right (Comic on talos).
func TestReplaceOfAnEmptySourceIsRefusedUnlessExpected(t *testing.T) {
	h := newCopyHarness(t)
	h.source = []unstructured.Unstructured{*movieObject("a", nil)}
	_, err := h.run(t, copyOptions{})
	require.NoError(t, err)

	h.source = nil
	_, err = h.run(t, copyOptions{replace: true})
	require.ErrorContains(t, err, "--expect-empty")
	assert.Equal(t, []string{"a"}, h.names(t))

	// A first copy that reads 0 marks nothing either.
	h2 := newCopyHarness(t)
	_, err = h2.run(t, copyOptions{})
	require.ErrorContains(t, err, "--expect-empty")
	copied, err := h2.st.Copied(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, copied, library.CopyMark{Kind: "Movie"}, "a copy of nothing is not a copy")

	out, err := h2.run(t, copyOptions{expectEmpty: map[string]bool{"Movie": true}})
	require.NoError(t, err, out)
	copied, err = h2.st.Copied(t.Context())
	require.NoError(t, err)
	assert.Contains(t, copied, library.CopyMark{Kind: "Movie"})

	// The dry run says so loudly and does not fail.
	out, err = h.run(t, copyOptions{dryRun: true})
	require.NoError(t, err)
	assert.Contains(t, out, "WARNING")
}

// TestANamespaceScopedReplaceLeavesTheOtherNamespaces: --replace deleted
// every namespace's rows while the copy read one.
func TestANamespaceScopedReplaceLeavesTheOtherNamespaces(t *testing.T) {
	h := newCopyHarness(t)
	h.source = []unstructured.Unstructured{movieIn("a", "one"), movieIn("b", "two")}
	_, err := h.run(t, copyOptions{})
	require.NoError(t, err)

	h.source = []unstructured.Unstructured{movieIn("a2", "one")}
	// Without --replace the namespace's own rows are what is refused.
	_, err = h.run(t, copyOptions{namespace: "one"})
	require.ErrorContains(t, err, "--replace")
	out, err := h.run(t, copyOptions{namespace: "one", replace: true})
	require.NoError(t, err, out)
	assert.Equal(t, []string{"a2", "b"}, h.names(t), "namespace one was replaced, two was not")
	assert.Contains(t, out, "replaced: 1 rows deleted first")

	// A copy of an empty namespace over rows of another is not refused for them.
	h.source = []unstructured.Unstructured{movieIn("c", "three")}
	_, err = h.run(t, copyOptions{namespace: "three"})
	require.NoError(t, err)
}

// TestForgetCopiedDeletesOnlyTheNamedKinds covers the way back's marker
// deletion (Store.ForgetCopied).
func TestForgetCopiedDeletesOnlyTheNamedKinds(t *testing.T) {
	h := newCopyHarness(t)
	require.NoError(t, h.st.MarkCopied(t.Context(), "Movie", "", 1))
	require.NoError(t, h.st.MarkCopied(t.Context(), "Series", "", 1))
	require.NoError(t, h.st.ForgetCopied(t.Context(), "", "Movie"))
	copied, err := h.st.Copied(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, copied, library.CopyMark{Kind: "Movie"})
	assert.Contains(t, copied, library.CopyMark{Kind: "Series"})
}

// TestACopyOfOneNamespaceMarksThatNamespaceOnly: --namespace scopes the
// copy, so its marker is the kind in that namespace; another namespace's
// objects are still uncopied (the manager's start guard looks for each
// namespace's marker), and the every-namespace marker is a separate row.
func TestACopyOfOneNamespaceMarksThatNamespaceOnly(t *testing.T) {
	h := newCopyHarness(t)
	h.source = []unstructured.Unstructured{*movieObject("a", nil)}
	_, err := h.run(t, copyOptions{namespace: "default"})
	require.NoError(t, err)
	copied, err := h.st.Copied(t.Context())
	require.NoError(t, err)
	assert.Contains(t, copied, library.CopyMark{Kind: "Movie", Namespace: "default"})
	assert.NotContains(t, copied, library.CopyMark{Kind: "Movie"}, "no marker for every namespace")
	assert.True(t, library.CopiedIn(copied, "Movie", "default"))
	assert.False(t, library.CopiedIn(copied, "Movie", "other"))
}

// TestAReplaceOfOneNamespaceForgetsItsMarkerAndTheEveryNamespaceOne: the
// other namespaces' markers stay.
func TestAReplaceOfOneNamespaceForgetsItsMarkerAndTheEveryNamespaceOne(t *testing.T) {
	h := newCopyHarness(t)
	h.source = []unstructured.Unstructured{*movieObject("a", nil)}
	ctx := t.Context()
	require.NoError(t, h.st.MarkCopied(ctx, "Movie", "", 1))
	require.NoError(t, h.st.MarkCopied(ctx, "Movie", "other", 1))
	_, err := h.run(t, copyOptions{namespace: "default"})
	require.NoError(t, err)
	_, err = h.run(t, copyOptions{namespace: "default", replace: true})
	require.NoError(t, err)
	copied, err := h.st.Copied(ctx)
	require.NoError(t, err)
	assert.NotContains(t, copied, library.CopyMark{Kind: "Movie"}, "the replace made the every-namespace marker stale")
	assert.Contains(t, copied, library.CopyMark{Kind: "Movie", Namespace: "other"})
	assert.Contains(t, copied, library.CopyMark{Kind: "Movie", Namespace: "default"})
}

// TestForgetCopiedInANamespaceLeavesTheOthers covers --forget-copy
// --namespace.
func TestForgetCopiedInANamespaceLeavesTheOthers(t *testing.T) {
	h := newCopyHarness(t)
	ctx := t.Context()
	require.NoError(t, h.st.MarkCopied(ctx, "Movie", "a", 1))
	require.NoError(t, h.st.MarkCopied(ctx, "Movie", "b", 1))
	require.NoError(t, h.st.ForgetCopied(ctx, "a", "Movie"))
	copied, err := h.st.Copied(ctx)
	require.NoError(t, err)
	assert.NotContains(t, copied, library.CopyMark{Kind: "Movie", Namespace: "a"})
	assert.Contains(t, copied, library.CopyMark{Kind: "Movie", Namespace: "b"})
}
