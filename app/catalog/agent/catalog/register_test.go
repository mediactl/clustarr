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

package catalog

import (
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/events/membus"
)

// wiringManager is a manager that answers only what buildWorkers asks.
type wiringManager struct {
	ctrl.Manager
	api client.Reader
}

func (m wiringManager) GetClient() client.Client    { return nil }
func (m wiringManager) GetAPIReader() client.Reader { return m.api }

// uncachedReader stands for the manager's API reader.
type uncachedReader struct{ client.Reader }

// TestTheRendererReadsProfilesUncached: the render's decision reads overlay
// profiles through the manager's API reader, never its cache, so a lagging
// informer cannot get an overlay drawn under a profile hash the profile no
// longer has. The renderer has held only that reader since 555a1a06 (T1),
// so the property is the wiring's: the handler test that swapped its reader
// for a stale one went (2026-12-01, the guard triage).
func TestTheRendererReadsProfilesUncached(t *testing.T) {
	api := &uncachedReader{}
	w, err := buildWorkers(wiringManager{api: api}, membus.New(clockwork.NewRealClock()), Options{})
	require.NoError(t, err)
	assert.Same(t, api, w.render.Reader, "the renderer reads through the manager's API reader")
}
