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
	"context"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui/mirror"
	"github.com/mediactl/clustarr/ui/plex"
	"github.com/mediactl/clustarr/ui/projection"
)

// fixtureNS is the namespace the provider's fixtures are in: the data
// service's.
const fixtureNS = "default"

// indexOver is the provider's index as the ui builds it: of a mirror of the
// data service served over c, the manager's objects as the test stands for
// them. Each call lists again, as the ui's memo rebuilds every window, so a
// test that changes c is answered from the change.
func indexOver(t *testing.T, c client.Client, o projection.IndexOptions) plex.IndexFunc {
	t.Helper()
	served := datatest.Serve(t, c, datatest.Options{Namespace: fixtureNS})
	kinds := []mirror.Kind{mirror.Movies, mirror.Series, mirror.Episodes, mirror.Files}
	if o.Music {
		kinds = append(kinds, mirror.Artists, mirror.Albums, mirror.Authors, mirror.Audiobooks)
	}
	m := mirror.New(served, nil, kinds...)
	return func(ctx context.Context) (*projection.Index, error) {
		if err := m.Refresh(ctx); err != nil {
			return nil, err
		}
		return projection.IndexOf(m, fixtureNS, o), nil
	}
}
