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

package projection_test

import (
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/mirror"
	"github.com/mediactl/clustarr/ui/projection"
)

// projectionOver is the projection over the data service served on c in
// namespace ns, as cmd/ui builds it: c holds the manager's objects, which
// the projection reads as the service's messages.
func projectionOver(t *testing.T, c client.Client, ns string, interval time.Duration, opts ...projection.Option) *projection.Projection {
	t.Helper()
	return projection.New(datatest.Serve(t, c, datatest.Options{Namespace: ns}), ns, interval, opts...)
}

// mirrorMovie is the movie id the projection's mirror holds.
func mirrorMovie(p *projection.Projection, id string) (*pb.Movie, bool) {
	return mirror.Get[*pb.Movie](p.Mirror(), mirror.Movies, id)
}
