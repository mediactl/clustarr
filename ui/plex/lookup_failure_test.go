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
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/plex"
)

// downLookup is a data service that cannot be reached.
type downLookup struct{ pb.LookupServiceClient }

func (downLookup) LookupItem(context.Context, *pb.LookupItemRequest, ...grpc.CallOption) (*pb.LookupItemResponse, error) {
	return nil, status.Error(codes.Unavailable, "the data service is down")
}

func (downLookup) ListPosters(context.Context, *pb.ListPostersRequest, ...grpc.CallOption) (*pb.ListPostersResponse, error) {
	return nil, status.Error(codes.Unavailable, "the data service is down")
}

// A lookup the data service could not answer is a 500, never a 404: Plex
// takes "not found" for the item's removal.
func TestALookupTheServiceCannotAnswerIsA500NotA404(t *testing.T) {
	h := plex.Handler(plex.Options{
		ExternalURL: externalURLFixture,
		Index:       plex.LookupIndex(downLookup{}, fixtureNS, false),
		Compact:     func(_ mediakind.Kind, _ string, _ bool) (string, bool) { return "d", true },
	})
	for _, path := range []string{
		"/plex/movies/library/metadata/11111111-1111-1111-1111-111111111111",
		"/plex/tv/library/metadata/11111111-1111-1111-1111-111111111111/children",
		"/plex/compact-posters",
	} {
		assert.Equal(t, http.StatusInternalServerError, getJSON(t, h, path).Code, path)
	}
}
