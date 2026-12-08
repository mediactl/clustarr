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

package remediation

import (
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// TestAStartPlansTheKeysNoPassWasEverRecordedFor (the architect's
// condition A, 2026-12-02): a library row with no pass on record is
// invisible to a resumed start's plan, to the version lane and to the audit
// lane, so only an event could reach it -- 5,335 Episodes on talos at rev
// 341, the quiet ones the informers' start-up pass had left out. A resumed
// start plans each under the reason unrecorded, apart from what it names
// (the restart line counts the named), and does not count while any is
// left; a key also named keeps its named reason. Falsify by planning only
// the named.
func TestAStartPlansTheKeysNoPassWasEverRecordedFor(t *testing.T) {
	nn := func(name string) types.NamespacedName { return types.NamespacedName{Namespace: "media", Name: name} }
	ep := func(name string) Key { return Key{Kind: KindEpisode, Namespace: "media", Name: name} }
	state := func(unrecorded ...types.NamespacedName) StartState {
		return StartState{Mode: StartResume, Kinds: []KindState{{
			Kind: "Episode", Cursor: &StoredCursor{Floor: 10}, Head: 12,
			Changed:    []RowAt{{NN: nn("changed"), Version: 12}},
			Unrecorded: unrecorded,
		}}}
	}
	self := func(_ string, nn types.NamespacedName, _ bool) []Key {
		return []Key{{Kind: KindEpisode, Namespace: nn.Namespace, Name: nn.Name}}
	}

	plan := PlanStart(state(nn("quiet"), nn("changed")), self)
	assert.Equal(t, map[Key]string{ep("quiet"): reasonUnrecorded, ep("changed"): reasonChange}, plan.Keys, "a resumed start passes what it names and what no pass was recorded for")
	assert.Equal(t, map[Key]string{ep("changed"): reasonChange}, plan.Named, "the unrecorded are not what the start names")
	assert.Equal(t, []Key{ep("quiet")}, plan.Unrecorded)
	assert.False(t, plan.Counting, "a start with keys no pass was recorded for does not count")

	plan = PlanStart(state(), self)
	assert.Equal(t, map[Key]string{ep("changed"): reasonChange}, plan.Keys)
	assert.Empty(t, plan.Unrecorded)
	assert.True(t, plan.Counting)
}

// TestAResumedStartQueuesTheKeysItsReckoningFound: a resumed start queues
// a library row no pass was recorded for (unrecorded), and what a custom
// resource edited while no manager ran wakes (resource) -- which the
// reckoning named for the judge alone, so under resume nothing passed it.
// (A custom resource no pass was recorded for was unrecorded too while an
// item kind could be one; every item kind is a row since ADR-0030, and a
// QualityProfile here is no item.) Falsify by sending the plan's names alone.
func TestAResumedStartQueuesTheKeysItsReckoningFound(t *testing.T) {
	ctx := context.Background()
	nn := func(name string) types.NamespacedName { return types.NamespacedName{Namespace: "media", Name: name} }

	t.Run("a library row", func(t *testing.T) {
		start := &recordedStart{
			cursors:    map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
			head:       map[string]int64{"MediaFile": 10},
			unrecorded: map[string][]types.NamespacedName{"MediaFile": {nn("quiet-file")}},
			known:      map[Key]bool{},
		}
		w, ws, _, get := shadowHarness(t, start)
		w.mode = StartResume
		require.NoError(t, w.reckon(ctx, ws, get, nil))
		assert.Equal(t, map[Key]string{media(KindMediaFile, "quiet-file"): reasonUnrecorded}, <-w.planned)
	})

	t.Run("custom resources", func(t *testing.T) {
		start := &recordedStart{
			cursors: map[string]StoredCursor{resourcesSource: {Floor: 1}},
			handled: map[string]map[types.NamespacedName]string{"QualityProfile": {nn("heat"): "7", nn("quiet"): "4"}},
			passed:  map[string]map[types.NamespacedName]struct{}{"QualityProfile": {nn("heat"): {}}},
			refs:    map[string][]Key{},
		}
		w, ws, _, cached, list, listed := firstVersionHarness(t, start)
		w.mode = StartResume
		mux := ws.by[reflect.TypeOf(&catalogv1alpha1.QualityProfile{})]
		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[Key]())
		t.Cleanup(q.ShutDown)
		for _, o := range []client.Object{
			&catalogv1alpha1.QualityProfile{ObjectMeta: at("media", "heat", "8")}, // edited while no manager ran
			&catalogv1alpha1.QualityProfile{ObjectMeta: at("media", "quiet", "4")},
		} {
			mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: o, IsInInitialList: true}, q)
			cached["QualityProfile"] = append(cached["QualityProfile"], o)
		}
		listed.dealt.Store(true)
		require.NoError(t, w.reckon(ctx, ws, nil, list))
		assert.Equal(t, map[Key]string{media(KindMovie, "heat"): reasonResource}, <-w.planned)
	})
}
