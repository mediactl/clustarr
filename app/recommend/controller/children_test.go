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
package controller_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// childrenApplies are the applies the keeper made, with who made them.
type childrenApplies struct {
	mu   sync.Mutex
	sent []childrenApply
}

type childrenApply struct {
	manager string
	name    string
	json    string
}

func (a *childrenApplies) by(manager string) []childrenApply {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []childrenApply
	for _, s := range a.sent {
		if s.manager == manager {
			out = append(out, s)
		}
	}
	return out
}

type childrenRig struct {
	keeper  *controller.Collections
	client  client.Client
	clock   *clockwork.FakeClock
	applies *childrenApplies
}

// edit changes the declared collection as whoever declared it would.
func (r childrenRig) edit(t *testing.T, name string, change func(*catalogv1.PlexCollection)) {
	t.Helper()
	var pc catalogv1.PlexCollection
	require.NoError(t, r.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &pc))
	pc.Spec.Library, pc.Spec.ItemType = "Movies", catalogv1.PlexItemMovie
	change(&pc)
	require.NoError(t, r.client.Update(t.Context(), &pc))
}

// childrenLibrary holds every film of the fixture catalog, so each row's
// titles are in the library; only the first few when only is above 0.
func childrenLibrary(only int) []client.Object {
	var out []client.Object
	n := 0
	for _, ti := range rt.Catalog() {
		if ti.Kind != recommend.KindMovie {
			continue
		}
		if only > 0 && n == only {
			break
		}
		n++
		out = append(out, ownedMovie(fmt.Sprintf("m%d", ti.TmdbID), ti.TmdbID, fmt.Sprintf("p%d", ti.TmdbID)))
	}
	return out
}

func childrenNew(t *testing.T, rowsN int, library int, extra ...client.Object) childrenRig {
	t.Helper()
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	pc := recommended("weeknight", "u-weeknight", "")
	pc.Spec.Recommended.Rows = int32(rowsN) //nolint:gosec // a small test number
	pc.Spec.Recommended.Limit = 12
	objs := append(childrenLibrary(library), pc)
	objs = append(objs, extra...)
	applies := &childrenApplies{}
	base := withIndexes(fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexCollection{})).Build()
	c := interceptor.NewClient(base, interceptor.Funcs{Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
		b, err := json.Marshal(obj)
		require.NoError(t, err)
		o := &client.ApplyOptions{}
		o.ApplyOptions(opts)
		var meta struct {
			Metadata struct{ Name string } `json:"metadata"`
		}
		require.NoError(t, json.Unmarshal(b, &meta))
		applies.mu.Lock()
		applies.sent = append(applies.sent, childrenApply{manager: o.FieldManager, name: meta.Metadata.Name, json: string(b)})
		applies.mu.Unlock()
		return c.Apply(ctx, obj, opts...)
	}})
	clock := clockwork.NewFakeClockAt(now)
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	return childrenRig{
		keeper: &controller.Collections{
			Client: c, Namespace: ns, Signals: bus.KV(events.BucketRecommendSignals), Picks: bus.KV(events.BucketRecommend),
			Clock: clock.Now,
		},
		client: c, clock: clock, applies: applies,
	}
}

// childrenRows forms the rows of a person who has watched what rt.Loved
// says, through the real planners.
func childrenRows(t *testing.T, rowsN int) []recommend.Row {
	t.Helper()
	res := rows.Make(rows.Input{Taste: rt.Profile(true, nil, rt.Loved()...), Declared: rt.Declared(rowsN, 12), Managed: true, Now: rt.Now})
	require.GreaterOrEqual(t, len(res.Rows), 2)
	return res.Rows
}

// answer writes the model's answer, as the agent's turn does, with the
// settler's rows.
func (r childrenRig) answerRows(t *testing.T, account int64, rs []recommend.Row) {
	t.Helper()
	_, err := recommend.UpdatePicks(t.Context(), r.keeper.Picks, "u-weeknight", func(p *recommend.Picks) error {
		p.BuiltAt, p.Model, p.Account, p.Rows = now, "m", account, rs
		return nil
	})
	require.NoError(t, err)
}

func (r childrenRig) children(t *testing.T) []catalogv1.PlexCollection {
	t.Helper()
	var l catalogv1.PlexCollectionList
	require.NoError(t, r.client.List(t.Context(), &l, client.InNamespace(ns), client.MatchingLabels{controller.LabelFamily: "u-weeknight"}))
	return l.Items
}

func (r childrenRig) declared(t *testing.T) catalogv1.PlexCollection {
	t.Helper()
	var pc catalogv1.PlexCollection
	require.NoError(t, r.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "weeknight"}, &pc))
	return pc
}

func TestEachRowIsACollectionOfItsOwnLabelledForItsPerson(t *testing.T) {
	r := childrenNew(t, 6, 0)
	rs := childrenRows(t, 6)
	r.answerRows(t, owner, rs)
	require.NoError(t, r.keeper.Once(t.Context()))

	kids := r.children(t)
	require.Len(t, kids, len(rs))
	label := recommend.RowLabel(owner)
	assert.Equal(t, fmt.Sprintf("Clustarr-rec-%d", owner), label)
	byName := map[string]catalogv1.PlexCollection{}
	for _, k := range kids {
		byName[k.Name] = k
	}
	for i, row := range rs {
		k, ok := byName["weeknight-"+row.Key]
		require.True(t, ok, row.Key)
		assert.Equal(t, row.Title, k.Spec.Title)
		assert.Equal(t, []string{label}, k.Spec.Labels)
		assert.Equal(t, "Movies", k.Spec.Library)
		assert.Equal(t, clustarrv1.OriginRecommend, k.Labels[clustarrv1.LabelOrigin])
		assert.Equal(t, row.Key, k.Labels[controller.LabelRow])
		require.Len(t, k.OwnerReferences, 1)
		assert.Equal(t, types.UID("u-weeknight"), k.OwnerReferences[0].UID)
		assert.True(t, *k.OwnerReferences[0].Controller)
		require.NotNil(t, k.Spec.SortTitle)
		assert.Equal(t, fmt.Sprintf("Weeknight %02d %s", i+1, row.Title), *k.Spec.SortTitle)
		require.NotNil(t, k.Spec.Members)
		assert.GreaterOrEqual(t, len(k.Spec.Members.Items), recommend.MinRowPicks)
		assert.LessOrEqual(t, len(k.Spec.Members.Items), 12)
		for j, m := range k.Spec.Members.Items {
			assert.Equal(t, "Movie", m.Kind)
			assert.Equal(t, fmt.Sprintf("m%d", row.Picks[j].TmdbID), m.Name, "the row's order")
		}
	}

	pc := r.declared(t)
	assert.Equal(t, []string{label}, pc.Spec.Labels, "the declared collection carries the label too")
	require.NotNil(t, pc.Status.Recommended)
	require.Len(t, pc.Status.Recommended.Rows, len(rs))
	for i, st := range pc.Status.Recommended.Rows {
		assert.Equal(t, rs[i].Key, st.Key)
		assert.Equal(t, "weeknight-"+rs[i].Key, st.Collection)
		assert.EqualValues(t, len(byName["weeknight-"+rs[i].Key].Spec.Members.Items), st.Titles)
	}
}

// Each apply names what its manager owns whole: a row's collection is its
// whole spec, and the declared collection's apply is its labels alone, so
// the members' apply (a different manager) stays whole.
func TestTheRowsApplyNamesOnlyWhatItOwns(t *testing.T) {
	r := childrenNew(t, 4, 0)
	rs := childrenRows(t, 4)
	r.answerRows(t, owner, rs)
	require.NoError(t, r.keeper.Once(t.Context()))

	mine := r.applies.by(string(k8s.ManagerCatalogRecommendRows))
	require.NotEmpty(t, mine)
	var onDeclared []childrenApply
	for _, a := range mine {
		if a.name == "weeknight" {
			onDeclared = append(onDeclared, a)
		}
	}
	require.Len(t, onDeclared, 1, "the label is applied once")
	assert.JSONEq(t, fmt.Sprintf(`{"kind":"PlexCollection","apiVersion":"catalog.clustarr.io/v1alpha1",`+
		`"metadata":{"name":"weeknight","namespace":"clustarr-system"},"spec":{"labels":[%q]}}`, recommend.RowLabel(owner)), onDeclared[0].json)
	for _, a := range r.applies.by(string(k8s.ManagerCatalogRecommend)) {
		assert.NotContains(t, a.json, `"labels"`, "the members' apply does not carry the labels")
	}
	for _, a := range mine {
		if a.name != "weeknight" {
			assert.True(t, strings.HasPrefix(a.name, "weeknight-"), a.name)
			assert.Contains(t, a.json, `"members"`, "a row's collection is declared whole")
			assert.Contains(t, a.json, `"ownerReferences"`)
		}
	}
}

func TestAnUnchangedRowIsNotAppliedAgainAndAChangedOneIs(t *testing.T) {
	r := childrenNew(t, 4, 0)
	rs := childrenRows(t, 4)
	r.answerRows(t, owner, rs)
	require.NoError(t, r.keeper.Once(t.Context()))
	n := len(r.applies.by(string(k8s.ManagerCatalogRecommendRows)))
	// The fake keeps an apply as a typed object and so clears the library
	// and item type the labels' apply never sent; a server keeps them.
	r.edit(t, "weeknight", func(*catalogv1.PlexCollection) {})
	require.NoError(t, r.keeper.Once(t.Context()))
	assert.Len(t, r.applies.by(string(k8s.ManagerCatalogRecommendRows)), n, "nothing changed, nothing sent")

	// The first row lost a title.
	changed := make([]recommend.Row, len(rs))
	copy(changed, rs)
	changed[0].Picks = changed[0].Picks[1:]
	changed[0].Title = "Something else"
	r.answerRows(t, owner, changed)
	r.edit(t, "weeknight", func(*catalogv1.PlexCollection) {})
	require.NoError(t, r.keeper.Once(t.Context()))
	var got catalogv1.PlexCollection
	require.NoError(t, r.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "weeknight-" + rs[0].Key}, &got))
	assert.Equal(t, "Something else", got.Spec.Title)
	assert.Len(t, got.Spec.Members.Items, len(rs[0].Picks)-1)
	sent := map[string]int{}
	for _, a := range r.applies.by(string(k8s.ManagerCatalogRecommendRows)) {
		sent[a.name]++
	}
	assert.Equal(t, 2, sent["weeknight-"+rs[0].Key], "the row that changed was applied again")
	for _, row := range rs[1:] {
		assert.Equal(t, 1, sent["weeknight-"+row.Key], "%s did not change", row.Key)
	}
}

func TestARowThatIsGoneTakesItsCollectionAndItsStatusWithIt(t *testing.T) {
	r := childrenNew(t, 6, 0)
	rs := childrenRows(t, 6)
	r.answerRows(t, owner, rs)
	require.NoError(t, r.keeper.Once(t.Context()))
	require.Len(t, r.children(t), len(rs))

	r.answerRows(t, owner, rs[:1])
	require.NoError(t, r.keeper.Once(t.Context()))
	kids := r.children(t)
	require.Len(t, kids, 1)
	assert.Equal(t, "weeknight-"+rs[0].Key, kids[0].Name)
	assert.Len(t, r.declared(t).Status.Recommended.Rows, 1)

	// The person asks for Top picks alone.
	r.edit(t, "weeknight", func(pc *catalogv1.PlexCollection) { pc.Spec.Recommended.Rows = 1 })
	require.NoError(t, r.keeper.Once(t.Context()))
	assert.Empty(t, r.children(t))
}

func TestARowWithTooFewTitlesInTheLibraryIsNoCollectionButIsInTheStatus(t *testing.T) {
	// Only the first three films are held: no row reaches four.
	r := childrenNew(t, 4, 3)
	rs := childrenRows(t, 4)
	r.answerRows(t, owner, rs)
	require.NoError(t, r.keeper.Once(t.Context()))
	assert.Empty(t, r.children(t))
	pc := r.declared(t)
	require.NotNil(t, pc.Status.Recommended)
	require.NotEmpty(t, pc.Status.Recommended.Rows)
	for _, st := range pc.Status.Recommended.Rows {
		assert.Empty(t, st.Collection)
		assert.Less(t, int(st.Titles), recommend.MinRowPicks)
	}
}

func TestNoRowsAreMadeOfAnAnswerNotRead(t *testing.T) {
	r := childrenNew(t, 4, 0)
	require.NoError(t, r.keeper.Once(t.Context()))
	assert.Empty(t, r.children(t))
	assert.Nil(t, r.declared(t).Status.Recommended)
}

func TestACollectionOfNoOnePersonHasNoLabelAndOneThatHadLosesIt(t *testing.T) {
	r := childrenNew(t, 4, 0)
	rs := childrenRows(t, 4)
	r.answerRows(t, 0, rs)
	require.NoError(t, r.keeper.Once(t.Context()))
	kids := r.children(t)
	require.NotEmpty(t, kids)
	for _, k := range kids {
		assert.Empty(t, k.Spec.Labels)
	}
	assert.Empty(t, r.declared(t).Spec.Labels)

	r.answerRows(t, owner, rs)
	require.NoError(t, r.keeper.Once(t.Context()))
	assert.Equal(t, []string{recommend.RowLabel(owner)}, r.declared(t).Spec.Labels)

	r.answerRows(t, 0, rs)
	require.NoError(t, r.keeper.Once(t.Context()))
	assert.Empty(t, r.declared(t).Spec.Labels, "the label goes when the collection is no one person's")
	for _, k := range r.children(t) {
		assert.Empty(t, k.Spec.Labels)
	}
}

// A label made before 2026-12-16 began with a small letter, which Plex kept
// with a capital: the keeper writes the one form Plex keeps in its place,
// and still knows the older one for a row label when it is to go.
func TestALabelOfTheOlderFormIsReplacedAndIsStillKnownForARowLabel(t *testing.T) {
	r := childrenNew(t, 4, 0)
	rs := childrenRows(t, 4)
	older := fmt.Sprintf("clustarr-rec-%d", owner)
	require.True(t, recommend.IsRowLabel(older))
	require.True(t, recommend.IsRowLabel(recommend.RowLabel(owner)))
	require.False(t, recommend.IsRowLabel("by-hand"))
	put := func() {
		pc := r.declared(t)
		_, err := k8s.Apply(t.Context(), r.client, k8s.ManagerCatalogRecommendRows,
			catalogac.PlexCollection(pc.Name, pc.Namespace).WithSpec(catalogac.PlexCollectionSpec().WithLabels(older)))
		require.NoError(t, err)
		require.Equal(t, []string{older}, r.declared(t).Spec.Labels)
	}

	put()
	r.answerRows(t, owner, rs)
	require.NoError(t, r.keeper.Once(t.Context()))
	assert.Equal(t, []string{recommend.RowLabel(owner)}, r.declared(t).Spec.Labels, "the form Plex keeps, alone")

	put()
	r.answerRows(t, 0, rs)
	require.NoError(t, r.keeper.Once(t.Context()))
	assert.Empty(t, r.declared(t).Spec.Labels, "the older form goes with the person")
}
