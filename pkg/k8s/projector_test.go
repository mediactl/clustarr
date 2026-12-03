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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

// TestAPredicatesProjectionsAgreeWithIt (the ADR-0025 batch, E2): for every
// predicate helper and their And and Or, an update passes exactly when the
// projections it compares changed -- so a watch fed by a library kind's
// change feed, which holds no old object, wakes what the informer's did.
func TestAPredicatesProjectionsAgreeWithIt(t *testing.T) {
	obj := func(gen int64, tier, dead string) client.Object {
		o := &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Name: "o", Generation: gen, Labels: map[string]string{"tier": tier}}}
		if dead != "" {
			o.Annotations = map[string]string{AnnotationDeadLettered: dead}
		}
		return o
	}
	tier := StatusFieldChanged(func(o client.Object) string { return o.GetLabels()["tier"] })
	preds := map[string]predicate.Predicate{
		"generation":   GenerationChanged(),
		"field":        tier,
		"deadLettered": DeadLetteredAnnotationChanged(),
		"or":           Or(GenerationChanged(), tier, DeadLetteredAnnotationChanged()),
		"and":          And(GenerationChanged(), tier),
		"annotations":  AnnotationsChanged(AnnotationDeadLettered, "other"),
		"labels":       LabelsChanged(),
		"updateOf":     UpdateOf(func(o client.Object) string { return o.GetLabels()["tier"] }),
		"orUpdateOf":   Or(UpdateOf(func(o client.Object) string { return o.GetLabels()["tier"] }), UpdateOf(func(o client.Object) int64 { return o.GetGeneration() })),
	}
	states := []client.Object{obj(1, "a", ""), obj(2, "a", ""), obj(1, "b", ""), obj(2, "b", "x"), obj(1, "a", "x")}
	for name, p := range preds {
		pr, ok := p.(Projector)
		require.True(t, ok, "%s is a Projector", name)
		for i, old := range states {
			for j, nw := range states {
				changed := map[string]bool{}
				for _, proj := range pr.Projections() {
					if proj.Of(old) != proj.Of(nw) {
						changed[proj.Name] = true
					}
				}
				want := p.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: nw})
				assert.Equal(t, want, pr.PassesChanged(changed), fmt.Sprintf("%s: %d -> %d", name, i, j))
			}
		}
	}
	for _, old := range states {
		for _, nw := range states {
			ev := event.UpdateEvent{ObjectOld: old, ObjectNew: nw}
			assert.Equal(t, predicate.LabelChangedPredicate{}.Update(ev), LabelsChanged().Update(ev), "LabelsChanged is LabelChangedPredicate")
		}
	}
	// A create and a delete pass for every Projector but an UpdatesOnly one.
	for name, want := range map[string]bool{"updateOf": true, "orUpdateOf": true, "or": false, "annotations": false} {
		assert.Equal(t, want, IsUpdatesOnly(preds[name].(Projector)), name)
		assert.Equal(t, !want, preds[name].Create(event.CreateEvent{Object: states[0]}), name+" create")
	}
	assert.False(t, IsUpdatesOnly(Or(UpdateOf(func(o client.Object) string { return "" }), tier).(Projector)), "an Or passes a create when one member does")
	assert.True(t, IsUpdatesOnly(And(UpdateOf(func(o client.Object) string { return "" }), tier).(Projector)), "an And passes none when one member passes none")
	all, ok := ProjectorOf([]predicate.Predicate{GenerationChanged(), tier})
	require.True(t, ok)
	assert.True(t, all.PassesChanged(map[string]bool{all.Projections()[0].Name: true, all.Projections()[1].Name: true}))
	assert.False(t, all.PassesChanged(map[string]bool{all.Projections()[0].Name: true}), "a watch's predicates must all pass")
	_, ok = ProjectorOf([]predicate.Predicate{predicate.Funcs{}})
	assert.False(t, ok, "a hand-written predicate is no Projector")
}
