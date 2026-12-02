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
	"encoding/json"
	"errors"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// MaxQueue is the most downloads one list of them answers.
const MaxQueue = 2000

// downloadService is clustarr.v1.DownloadService. A download is an entry
// of its item's status; what a person asks of it is an annotation on that
// item, which the grab lifecycle acts on.
type downloadService struct {
	pb.UnimplementedDownloadServiceServer
	*Server
}

// errFull ends a list of downloads at MaxQueue.
var errFull = errors.New("the queue is full")

// ListDownloads implements clustarr.v1.DownloadService: the downloads of
// every item with one in hand, read from each kind that holds them with
// only its name and its downloads cut from each object.
func (s downloadService) ListDownloads(ctx context.Context, req *pb.ListDownloadsRequest) (*pb.ListDownloadsResponse, error) {
	phases, err := mapping.DownloadPhaseNames(req.GetPhases())
	if err != nil {
		return nil, refusal(err)
	}
	kinds := req.GetOwnerKinds()
	if len(kinds) == 0 {
		kinds = mapping.GrabOwners()
	}
	resp := &pb.ListDownloadsResponse{}
	for _, kind := range kinds {
		gvk, err := mapping.GrabOwner(kind)
		if err != nil {
			return nil, refusal(err)
		}
		q := data.Query{
			Namespace: s.namespace, Where: []data.Match{{Path: catalogv1.FieldDownloadPhase, Values: phasesInHand}},
			OrderBy: []data.Order{{Path: "metadata.name"}}, Mask: []string{"metadata.name", "status.downloads"},
		}
		_, err = s.layer.List(ctx, gvk, q, func(o data.Object) error {
			var item struct {
				Status struct {
					Downloads []catalogv1.DownloadEntry `json:"downloads"`
				} `json:"status"`
			}
			if err := json.Unmarshal(o.JSON, &item); err != nil {
				return status.Errorf(codes.Internal, "decode %s %s: %v", gvk.Kind, o.Name, err)
			}
			for i, d := range mapping.Downloads(item.Status.Downloads) {
				if len(req.GetPhases()) > 0 && !slices.Contains(phases, string(item.Status.Downloads[i].Phase)) {
					continue
				}
				if len(resp.Downloads) == MaxQueue {
					resp.Truncated = true
					return errFull
				}
				resp.Downloads = append(resp.Downloads, &pb.QueuedDownload{OwnerKind: kind, Owner: o.Name, Download: d})
			}
			return nil
		})
		if errors.Is(err, errFull) {
			return resp, nil
		}
		if err != nil {
			return nil, refusal(err)
		}
	}
	return resp, nil
}

// phasesInHand are every phase an item records for the download it has in
// hand: what picks the items with one.
var phasesInHand, _ = mapping.DownloadPhaseNames(nil)

// oneShot sets a one-shot request on the item that owns a download.
func (s downloadService) oneShot(ctx context.Context, kind pb.MediaKind, owner, key, value string, err error) error {
	if err != nil {
		return refusal(err)
	}
	return s.annotate(ctx, kind, owner, key, func(string) (*string, error) { return &value, nil }, false)
}

// annotate sets one annotation of the item that owns a download to what
// next makes of its present value. A standing annotation is a list other
// requests add to, so it is read and written at the version read, again
// when another writer got in between.
func (s downloadService) annotate(
	ctx context.Context, kind pb.MediaKind, owner, key string, next func(current string) (*string, error), standing bool,
) error {
	gvk, err := mapping.GrabOwner(kind)
	if err != nil {
		return refusal(err)
	}
	if owner == "" {
		return status.Error(codes.InvalidArgument, "the request names no item")
	}
	at := client.ObjectKey{Namespace: s.namespace, Name: owner}
	return refusal(retried(func() error {
		current, version := "", ""
		if standing {
			o, err := s.layer.Get(ctx, gvk, at, []string{"metadata"})
			if err != nil {
				return err
			}
			var item struct {
				Metadata struct {
					Annotations map[string]string `json:"annotations"`
				} `json:"metadata"`
			}
			if err := json.Unmarshal(o.JSON, &item); err != nil {
				return status.Errorf(codes.Internal, "decode %s %s: %v", gvk.Kind, owner, err)
			}
			current, version = item.Metadata.Annotations[key], o.ResourceVersion
		}
		value, err := next(current)
		if err != nil {
			return err
		}
		patch, err := mapping.AnnotationPatch(key, value, version)
		if err != nil {
			return err
		}
		_, err = s.layer.Patch(ctx, gvk, at, data.MergePatch, patch, data.WriteOptions{FieldManager: FieldManager})
		return err
	}))
}

// PauseDownload implements clustarr.v1.DownloadService.
func (s downloadService) PauseDownload(ctx context.Context, req *pb.PauseDownloadRequest) (*pb.PauseDownloadResponse, error) {
	d := req.GetDownload()
	return &pb.PauseDownloadResponse{}, s.annotate(ctx, d.GetOwnerKind(), d.GetOwner(), catalogv1.AnnotationDownloadPaused,
		func(current string) (*string, error) {
			return mapping.PausedIntent(current, d.GetDownload(), req.GetPaused())
		}, true)
}

// SetDownloadPriority implements clustarr.v1.DownloadService.
func (s downloadService) SetDownloadPriority(ctx context.Context, req *pb.SetDownloadPriorityRequest) (*pb.SetDownloadPriorityResponse, error) {
	d := req.GetDownload()
	return &pb.SetDownloadPriorityResponse{}, s.annotate(ctx, d.GetOwnerKind(), d.GetOwner(), catalogv1.AnnotationDownloadPriority,
		func(current string) (*string, error) {
			return mapping.PriorityIntent(current, d.GetDownload(), req.GetPriority())
		}, true)
}

// RemoveDownload implements clustarr.v1.DownloadService.
func (s downloadService) RemoveDownload(ctx context.Context, req *pb.RemoveDownloadRequest) (*pb.RemoveDownloadResponse, error) {
	d := req.GetDownload()
	v, err := mapping.RemoveIntent(s.now(), d.GetDownload(), req.GetDeleteData(), req.GetBlocklist())
	return &pb.RemoveDownloadResponse{}, s.oneShot(ctx, d.GetOwnerKind(), d.GetOwner(), catalogv1.AnnotationDownloadRemove, v, err)
}

// ResumeDownload implements clustarr.v1.DownloadService.
func (s downloadService) ResumeDownload(ctx context.Context, req *pb.ResumeDownloadRequest) (*pb.ResumeDownloadResponse, error) {
	d := req.GetDownload()
	v, err := mapping.ResumeIntent(s.now(), d.GetDownload())
	return &pb.ResumeDownloadResponse{}, s.oneShot(ctx, d.GetOwnerKind(), d.GetOwner(), catalogv1.AnnotationDownloadResume, v, err)
}

// ImportDownload implements clustarr.v1.DownloadService.
func (s downloadService) ImportDownload(ctx context.Context, req *pb.ImportDownloadRequest) (*pb.ImportDownloadResponse, error) {
	d := req.GetDownload()
	v, err := mapping.ImportIntent(s.now(), d.GetDownload(), req.GetTargetKind(), req.GetTarget(), req.GetOverride())
	return &pb.ImportDownloadResponse{}, s.oneShot(ctx, d.GetOwnerKind(), d.GetOwner(), catalogv1.AnnotationDownloadImport, v, err)
}

// UnblockRelease implements clustarr.v1.DownloadService.
func (s downloadService) UnblockRelease(ctx context.Context, req *pb.UnblockReleaseRequest) (*pb.UnblockReleaseResponse, error) {
	v, err := mapping.UnblockIntent(s.now(), req.GetInfoHash(), req.GetIndexer(), req.GetGuid(), req.GetGlobal())
	return &pb.UnblockReleaseResponse{}, s.oneShot(ctx, req.GetOwnerKind(), req.GetOwner(), catalogv1.AnnotationDownloadUnblock, v, err)
}
