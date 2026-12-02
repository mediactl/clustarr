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

package manager

import (
	"maps"
	"slices"
	"testing"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	k8sevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/objindex"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// jetStreamBus is the in-memory bus as production's reports itself: with
// JetStream, so the replay actuator registers (history.DLQReaderFor). The
// constructors keep it and call nothing on it.
type jetStreamBus struct{ events.Bus }

type standInJetStream struct{ jetstream.JetStream }

func (jetStreamBus) JetStream() jetstream.JetStream { return standInJetStream{} }

// versionsManager answers only what the loop's constructors ask of a
// manager: they keep its clients and recorders, and call nothing on them.
type versionsManager struct {
	ctrl.Manager
	c client.Client
}

func (m versionsManager) GetClient() client.Client                       { return m.c }
func (m versionsManager) GetAPIReader() client.Reader                    { return m.c }
func (m versionsManager) GetEventRecorder(string) recorder.EventRecorder { return nil }

// TestEveryPlannerHasAVersion (the ADR-0025 batch, C1): every planner,
// actuator, item stage and item kind's own pass the loop runs, built as
// Register builds them, has a version in remediation.PlannerVersions, and
// every version names one of them -- a change to that code is raised there,
// so the keys passed under the old code are passed again by the pacer's
// version lane, and a version that names nothing cannot hide a change.
func TestEveryPlannerHasAVersion(t *testing.T) {
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()
	mgr := versionsManager{c: c}
	// Production's bus has JetStream and its manager an artwork index: with
	// both, every actuator and stage registers.
	env := &remediation.Env{IO: remediation.NewIOExecutor(1), DataDir: "/data", Bus: jetStreamBus{bus}}
	// ... and the trailers stage where the trailers agent runs.
	d := Deps{Env: env, Manager: mgr, Options: Options{Artwork: &objindex.Index{}, Trailers: true}}

	var registered []string
	for _, p := range Planners(d) {
		registered = append(registered, "planner/"+string(p.Name()))
	}
	for _, a := range Actuators(mgr, d) {
		registered = append(registered, "actuator/"+a.Name())
	}
	for _, s := range Stages(d) {
		registered = append(registered, "stage/"+string(s.Name()))
	}
	recorder := func(string) k8sevents.EventRecorder { return k8sevents.NewFakeRecorder(1) }
	for kind := range Items(c, k8s.MustNewScheme(), recorder, bus, env, nil) {
		registered = append(registered, "item/"+string(kind))
	}
	assert.ElementsMatch(t, registered, slices.Collect(maps.Keys(remediation.PlannerVersions())),
		"a planner, stage or kind the loop runs needs a version in plannersversion.go, and a version names something the loop runs")
	versions := remediation.PlannersVersions()
	for kind := range Items(c, k8s.MustNewScheme(), recorder, bus, env, nil) {
		assert.Len(t, versions[kind], 64, "%s has a version", kind)
	}
	assert.Len(t, versions[remediation.KindMediaFile], 64)
	assert.Len(t, versions, 11, "MediaFile and the ten item kinds")
}
