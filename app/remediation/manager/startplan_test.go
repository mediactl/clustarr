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

package manager_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// planRig is a store with MediaFiles written through the store's client and
// their passes recorded through the progress writer, as the loop records
// them.
type planRig struct {
	t      *testing.T
	ctx    context.Context
	st     *library.Store
	c      client.Client
	p      *readwrite.Progress
	reader remediation.StartReader
}

const planNS = "media"

func newPlanRig(t *testing.T) *planRig {
	t.Helper()
	st := librarytest.Start(t).Store(t, nil)
	inner := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()
	p := &readwrite.Progress{DB: st.DB(), Now: func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }}
	return &planRig{
		t: t, ctx: t.Context(), st: st, c: readwrite.NewClient(inner, st, false, k8s.DefaultFieldOwner), p: p,
		reader: remediationmanager.StoreStart(p, st),
	}
}

func fileKey(name string) remediation.Key {
	return remediation.Key{Kind: remediation.KindMediaFile, Namespace: planNS, Name: name}
}

// file writes a MediaFile and records its pass, naming refs as the keys its
// events wake.
func (r *planRig) file(name string, refs ...remediation.Key) {
	r.t.Helper()
	mf := &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Namespace: planNS, Name: name},
		Spec:       catalogv1alpha1.MediaFileSpec{MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}, Path: "/data/movies/" + name + ".mkv"},
	}
	require.NoError(r.t, r.c.Create(r.ctx, mf))
	r.passed(name, string(mf.UID), refs...)
}

func (r *planRig) passed(name, uid string, refs ...remediation.Key) {
	r.t.Helper()
	k := readwrite.Key{Kind: "MediaFile", Namespace: planNS, Name: name}
	var named []readwrite.Key
	for _, ref := range refs {
		named = append(named, readwrite.Key{Kind: string(ref.Kind), Namespace: ref.Namespace, Name: ref.Name})
	}
	r.p.Named(k, named)
	r.p.Passed(k, r.p.Begin(k), readwrite.PassRecord{UID: uid})
	require.NoError(r.t, r.p.Flush(r.ctx))
}

// settle records the kind's floor at its head: every write so far passed.
func (r *planRig) settle() map[string]remediation.StoredCursor {
	r.t.Helper()
	head, err := r.reader.Head(r.ctx, "MediaFile")
	require.NoError(r.t, err)
	return map[string]remediation.StoredCursor{remediation.KindSource("MediaFile"): {Floor: head, Created: "c1"}}
}

// plan reads the state and plans it, counting the bodies the name function
// reads: a row's own key when live, and the keys its events last woke.
func (r *planRig) plan(cursors map[string]remediation.StoredCursor, mode remediation.StartMode, inflight []remediation.Key) (remediation.StartPlan, int) {
	r.t.Helper()
	var in func(context.Context) ([]remediation.Key, error)
	if inflight != nil {
		in = func(context.Context) ([]remediation.Key, error) { return inflight, nil }
	}
	st, err := remediation.ReadStartState(r.ctx, r.reader, cursors, []string{"MediaFile"}, mode, in)
	require.NoError(r.t, err)
	bodies := 0
	plan := remediation.PlanStart(st, func(kind string, nn types.NamespacedName, live bool) []remediation.Key {
		var keys []remediation.Key
		if live {
			bodies++
			keys = append(keys, remediation.Key{Kind: remediation.KeyKind(kind), Namespace: nn.Namespace, Name: nn.Name})
		}
		refs, err := r.reader.Refs(r.ctx, kind, nn.Namespace, nn.Name)
		require.NoError(r.t, err)
		return append(keys, refs...)
	})
	return plan, bodies
}

// TestAStartWithNothingChangedPlansNothing (the ADR-0025 batch, D2b; the
// architect): 72,000 settled files, none changed past the floor, nothing
// owed and nothing in flight -- a resumed start plans no key and reads no
// body (ADR-0025's restart line, at most 1% of keys, as a unit test); a full
// start passes every key, and still reads no body.
func TestAStartWithNothingChangedPlansNothing(t *testing.T) {
	r := newPlanRig(t)
	for i := range 100 {
		r.file(fmt.Sprintf("f%05d", i))
	}
	// The rest are copies of those rows under new names and uids, through
	// the table's own stamp trigger, and their passes as the loop records
	// them: 72,000 in all.
	_, err := r.st.DB().ExecContext(r.ctx, `
INSERT INTO library.mediafile (namespace, name, body, status, managed)
SELECT namespace, name || '-' || g,
       jsonb_set(jsonb_set(body, '{metadata,name}', to_jsonb(name || '-' || g)), '{metadata,uid}', to_jsonb(md5(name || '-' || g))),
       status, managed
FROM library.mediafile, generate_series(1, 719) g`)
	require.NoError(t, err)
	_, err = r.st.DB().ExecContext(r.ctx, `
INSERT INTO library.progress (kind, namespace, name, uid)
SELECT 'MediaFile', namespace, name, body->'metadata'->>'uid' FROM library.mediafile
ON CONFLICT DO NOTHING`)
	require.NoError(t, err)
	cursors := r.settle()

	plan, bodies := r.plan(cursors, remediation.StartResume, []remediation.Key{})
	assert.Empty(t, plan.Named, "a resumed start with nothing changed plans nothing")
	assert.Empty(t, plan.Keys)
	assert.Zero(t, bodies, "and reads no body")
	assert.True(t, plan.Counting)

	plan, bodies = r.plan(cursors, remediation.StartFull, []remediation.Key{})
	assert.Len(t, plan.Keys, 72000, "a full start passes every key")
	assert.Empty(t, plan.Named, "and names none for its judge")
	assert.Zero(t, bodies)
	assert.True(t, plan.Counting, "a full start counts: its judge measures the named against what wrote")
}

// TestEachCauseIsPlannedWithItsReason (D2b): each cause of a resumed
// start's work is planned once, with its reason -- a write past the floor,
// a delete (the key and the keys it last woke), an object made again under
// its name (its old keys gone, itself changed: a uid, not a name, tells
// it), an owed key, a key in flight -- and a key merely due now is not
// planned: the due loader passes it (D10).
func TestEachCauseIsPlannedWithItsReason(t *testing.T) {
	r := newPlanRig(t)
	movie := func(name string) remediation.Key {
		return remediation.Key{Kind: remediation.KindMovie, Namespace: planNS, Name: name}
	}
	r.file("written")
	r.file("deleted", movie("deleted-owner"))
	r.file("remade", movie("remade-old-owner"))
	r.file("owed")
	r.file("inflight")
	r.file("due")
	r.file("quiet")
	cursors := r.settle()

	// While no manager ran:
	var mf catalogv1alpha1.MediaFile
	require.NoError(t, r.c.Get(r.ctx, types.NamespacedName{Namespace: planNS, Name: "written"}, &mf))
	mf.Spec.Path = "/data/movies/written (2).mkv"
	require.NoError(t, r.c.Update(r.ctx, &mf))
	require.NoError(t, r.c.Delete(r.ctx, &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: planNS, Name: "deleted"}}))
	require.NoError(t, r.c.Delete(r.ctx, &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: planNS, Name: "remade"}}))
	require.NoError(t, r.c.Create(r.ctx, &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Namespace: planNS, Name: "remade"},
		Spec:       catalogv1alpha1.MediaFileSpec{MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "ronin"}, Path: "/data/movies/remade.mkv"},
	}))
	r.p.Owe("S1", readwrite.Key{Kind: "MediaFile", Namespace: planNS, Name: "owed"})
	var due catalogv1alpha1.MediaFile
	require.NoError(t, r.c.Get(r.ctx, types.NamespacedName{Namespace: planNS, Name: "due"}, &due))
	k := readwrite.Key{Kind: "MediaFile", Namespace: planNS, Name: "due"}
	r.p.Passed(k, r.p.Begin(k), readwrite.PassRecord{UID: string(due.UID), NextDue: time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)})
	require.NoError(t, r.p.Flush(r.ctx))

	plan, _ := r.plan(cursors, remediation.StartResume, []remediation.Key{fileKey("inflight")})
	assert.Equal(t, map[remediation.Key]string{
		fileKey("written"):        "change",
		fileKey("deleted"):        "gone",
		movie("deleted-owner"):    "gone",
		fileKey("remade"):         "change",
		movie("remade-old-owner"): "gone",
		fileKey("owed"):           "owed",
		fileKey("inflight"):       "inflight",
	}, plan.Named)
	assert.NotContains(t, plan.Named, fileKey("due"), "a due key is the due loader's")
	assert.Empty(t, plan.Fallback)
	assert.True(t, plan.Counting)
}

// TestALostCursorCatchesUp (D2b; A1-2): a floor the feed was trimmed beyond
// while no manager ran is caught up, not passed whole: the rows written
// past it are read by version and the deletes by the anti-join, exactly
// those keys and the deleted one's parent, counted as a catch-up.
func TestALostCursorCatchesUp(t *testing.T) {
	r := newPlanRig(t)
	r.file("kept")
	r.file("gone-later", remediation.Key{Kind: remediation.KindMovie, Namespace: planNS, Name: "parent"})
	cursors := r.settle()
	r.file("added")
	require.NoError(t, r.c.Delete(r.ctx, &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: planNS, Name: "gone-later"}}))
	// The feed kept only what came after the floor's next writes.
	_, err := r.st.DB().ExecContext(r.ctx, `DELETE FROM library.change WHERE kind = 'MediaFile' AND seq <= $1`, cursors[remediation.KindSource("MediaFile")].Floor+1)
	require.NoError(t, err)

	plan, _ := r.plan(cursors, remediation.StartResume, nil)
	assert.Equal(t, map[remediation.Key]string{
		fileKey("added"):      "catchup",
		fileKey("gone-later"): "catchup",
		{Kind: remediation.KindMovie, Namespace: planNS, Name: "parent"}: "catchup",
	}, plan.Named)
	assert.Equal(t, []string{"MediaFile"}, plan.CatchUps)
	assert.Empty(t, plan.Fallback, "no whole pass")
	assert.True(t, plan.Counting)
}

// TestEachFallbackPassesItsKindAndDoesNotCount (D2b): a kind never
// recorded, one whose versions went backwards, a catch-up over the budget,
// and a start that could not read its state in time each pass the kind
// whole, say why, and do not count.
func TestEachFallbackPassesItsKindAndDoesNotCount(t *testing.T) {
	r := newPlanRig(t)
	r.file("a")
	r.file("b")
	head, err := r.reader.Head(r.ctx, "MediaFile")
	require.NoError(t, err)
	all := map[remediation.Key]string{fileKey("a"): "fallback", fileKey("b"): "fallback"}
	for _, tc := range []struct {
		name    string
		cursors map[string]remediation.StoredCursor
		reason  string
	}{
		{"no_cursor", nil, "no_cursor"},
		{"versions_backwards", map[string]remediation.StoredCursor{remediation.KindSource("MediaFile"): {Floor: head + 100}}, "versions_backwards"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, _ := r.plan(tc.cursors, remediation.StartResume, nil)
			assert.Equal(t, map[string]string{"MediaFile": tc.reason}, plan.Fallback)
			assert.Equal(t, all, plan.Named, "the kind passes whole")
			assert.False(t, plan.Counting)
		})
	}
	for _, failed := range []string{"reckon_failed", "reckon_late"} {
		t.Run(failed, func(t *testing.T) {
			st, err := remediation.ReadStartState(r.ctx, r.reader, r.settle(), []string{"MediaFile"}, remediation.StartResume, nil)
			require.NoError(t, err)
			st.Failed = failed
			for i := range st.Kinds {
				st.Kinds[i].Changed = nil // read late: what changed is not known
			}
			plan := remediation.PlanStart(st, func(string, types.NamespacedName, bool) []remediation.Key { return nil })
			assert.Equal(t, map[string]string{"MediaFile": failed}, plan.Fallback)
			assert.False(t, plan.Counting)
		})
	}
	t.Run("catchup_budget", func(t *testing.T) {
		st := remediation.StartState{Mode: remediation.StartResume, Kinds: []remediation.KindState{{
			Kind: "MediaFile", Cursor: &remediation.StoredCursor{Floor: 1}, Head: 60_000, Trim: 10,
			Changed: make([]remediation.RowAt, 50_001),
		}}}
		plan := remediation.PlanStart(st, func(string, types.NamespacedName, bool) []remediation.Key { return nil })
		assert.Equal(t, map[string]string{"MediaFile": "catchup_budget"}, plan.Fallback)
		assert.False(t, plan.Counting)
	})
}
