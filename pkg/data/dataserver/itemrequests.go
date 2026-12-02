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
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// itemService is clustarr.v1.ItemService: what an item is asked whatever
// its kind. Each is a patch of the object that holds the item -- a setting,
// or the annotation its controllers act on -- made without reading the
// object, so it needs nothing of the kind but its name.
type itemService struct {
	pb.UnimplementedItemServiceServer
	*Server
}

// ask patches the item of gvk an id names, when the kind and the patch
// stand.
func (s itemService) ask(ctx context.Context, gvk schema.GroupVersionKind, id string, patch []byte, err error) error {
	if err != nil {
		return refusal(err)
	}
	if id == "" {
		return status.Error(codes.InvalidArgument, "the request names no id")
	}
	_, err = s.layer.Patch(ctx, gvk, client.ObjectKey{Namespace: s.namespace, Name: id}, data.MergePatch, patch,
		data.WriteOptions{FieldManager: FieldManager})
	return refusal(err)
}

// SetItemMonitored implements clustarr.v1.ItemService. A series is read
// first: one that was unmonitored is monitored with its seasons, at the
// version read.
func (s itemService) SetItemMonitored(ctx context.Context, req *pb.SetItemMonitoredRequest) (*pb.SetItemMonitoredResponse, error) {
	gvk, err := mapping.Item(req.GetKind())
	if err != nil {
		return nil, refusal(err)
	}
	if req.GetKind() == pb.MediaKind_MEDIA_KIND_SERIES && req.GetMonitored() {
		seasons := false
		err := retried(func() error {
			var m catalogv1.Series
			if err := s.read(ctx, gvk, req.GetId(), &m); err != nil {
				return err
			}
			patch, err := mapping.MonitoredPatch(true, "")
			if seasons = mapping.Unmonitored(&m); seasons {
				patch, err = mapping.MonitorSeriesPatch(&m)
			}
			if err != nil {
				return err
			}
			return s.patch(ctx, gvk, m.Name, patch, &m)
		})
		if err != nil {
			return nil, refusal(err)
		}
		return &pb.SetItemMonitoredResponse{Seasons: seasons}, nil
	}
	patch, err := mapping.MonitoredPatch(req.GetMonitored(), "")
	if err := s.ask(ctx, gvk, req.GetId(), patch, err); err != nil {
		return nil, err
	}
	return &pb.SetItemMonitoredResponse{}, nil
}

// RefreshItemMetadata implements clustarr.v1.ItemService.
func (s itemService) RefreshItemMetadata(ctx context.Context, req *pb.RefreshItemMetadataRequest) (*pb.RefreshItemMetadataResponse, error) {
	gvk, err := mapping.Refreshable(req.GetKind())
	if err != nil {
		return nil, refusal(err)
	}
	patch, err := mapping.RefreshPatch(s.now())
	if err := s.ask(ctx, gvk, req.GetId(), patch, err); err != nil {
		return nil, err
	}
	return &pb.RefreshItemMetadataResponse{}, nil
}

// DeleteItem implements clustarr.v1.ItemService: the request the
// library-delete controller carries out.
func (s itemService) DeleteItem(ctx context.Context, req *pb.DeleteItemRequest) (*pb.DeleteItemResponse, error) {
	gvk, err := mapping.Deletable(req.GetKind())
	if err != nil {
		return nil, refusal(err)
	}
	patch, err := mapping.DeletePatch(req.GetDeleteFiles(), req.GetAddExclusion())
	if err := s.ask(ctx, gvk, req.GetId(), patch, err); err != nil {
		return nil, err
	}
	return &pb.DeleteItemResponse{}, nil
}

// CancelItemDelete implements clustarr.v1.ItemService.
func (s itemService) CancelItemDelete(ctx context.Context, req *pb.CancelItemDeleteRequest) (*pb.CancelItemDeleteResponse, error) {
	gvk, err := mapping.Item(req.GetKind())
	if err != nil {
		return nil, refusal(err)
	}
	patch, err := mapping.CancelDeletePatch()
	if err := s.ask(ctx, gvk, req.GetId(), patch, err); err != nil {
		return nil, err
	}
	return &pb.CancelItemDeleteResponse{}, nil
}
