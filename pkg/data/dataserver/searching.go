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

package dataserver

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// writeRetries is how often a change made of what was read is made again
// after another writer changed the object in between.
const writeRetries = 3

// retried makes a change that is read, then written at the version read,
// again while the write is refused for another writer's.
func retried(change func() error) error {
	var err error
	for range writeRetries {
		if err = change(); !apierrors.IsConflict(err) {
			return err
		}
	}
	return err
}

// CreateSearch implements clustarr.v1.SearchService: a Search request
// object, named for its item when it names no id, which the search
// controller acts on.
func (s searchService) CreateSearch(ctx context.Context, req *pb.CreateSearchRequest) (*pb.Search, error) {
	msg := req.GetSearch()
	if msg == nil {
		return nil, status.Error(codes.InvalidArgument, "the request carries no search")
	}
	if (msg.Query == nil) == (msg.GetMedia() == nil) {
		return nil, status.Error(codes.InvalidArgument, "a search is for a query or for an item: one of them")
	}
	if ref := msg.GetMedia(); ref != nil {
		if _, err := mapping.Item(ref.GetKind()); err != nil {
			return nil, refusal(err)
		}
	}
	if msg.Season != nil && msg.GetSeason() < 0 {
		return nil, status.Errorf(codes.InvalidArgument, "season %d is not a season", msg.GetSeason())
	}
	search := &catalogv1.Search{}
	if err := searches.Apply(msg, search); err != nil {
		return nil, refusal(err)
	}
	search.APIVersion, search.Kind = catalogv1.GroupVersion.String(), "Search"
	search.Namespace, search.Name = s.namespace, msg.GetId()
	if search.Name == "" {
		search.GenerateName = "search-"
		if ref := search.Spec.MediaRef; ref != nil {
			if ref.Name == "" {
				return nil, status.Error(codes.InvalidArgument, "a search's item is named by its id")
			}
			search.GenerateName = ref.Name + "-"
		}
	}
	search.Labels = map[string]string{clustarrv1.LabelOrigin: origin(ctx)}
	if err := s.create(ctx, searches.GVK, search); err != nil {
		return nil, refusal(err)
	}
	return searches.Message(search), nil
}

// GrabSearchResults implements clustarr.v1.SearchService.
func (s searchService) GrabSearchResults(ctx context.Context, req *pb.GrabSearchResultsRequest) (*pb.Search, error) {
	var search catalogv1.Search
	err := retried(func() error {
		if err := s.read(ctx, searches.GVK, req.GetId(), &search); err != nil {
			return err
		}
		if mapping.Grabbed(&search, req.GetGuids(), req.GetOverride()) {
			return nil
		}
		patch, err := mapping.GrabPatch(&search, req.GetGuids(), req.GetOverride())
		if err != nil {
			return err
		}
		return s.patch(ctx, searches.GVK, search.Name, patch, &search)
	})
	if err != nil {
		return nil, refusal(err)
	}
	return searches.Message(&search), nil
}
