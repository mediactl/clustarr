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

package plex_test

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui/plex"
)

// fixtureNS is the namespace the provider's fixtures are in: the data
// service's.
const fixtureNS = "default"

// indexOptions are what a test's index is built with.
type indexOptions struct {
	// Music answers the music and audiobook lookups.
	Music bool
}

// indexOver is the provider's index as the ui builds it: over the data
// service served over c, the manager's objects as the test stands for
// them. Each request asks the service again, so a test that changes c is
// answered from the change.
func indexOver(t *testing.T, c client.Client, o indexOptions) plex.IndexFunc {
	t.Helper()
	served := datatest.Serve(t, c, datatest.Options{Namespace: fixtureNS})
	return plex.LookupIndex(served.Lookup, fixtureNS, o.Music)
}
