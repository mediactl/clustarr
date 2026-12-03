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
	"path"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var (
	rootFolders = settingsOf(mapping.RootFolders)
	scanKind    = catalogv1.GroupVersion.WithKind("LibraryScan")
)

// rootFolderService is clustarr.v1.RootFolderService.
type rootFolderService struct {
	pb.UnimplementedRootFolderServiceServer
	*Server
}

func (s rootFolderService) GetRootFolder(ctx context.Context, req *pb.GetRootFolderRequest) (*pb.RootFolder, error) {
	return rootFolders.get(ctx, s.Server, req.GetId())
}

func (s rootFolderService) ListRootFolders(ctx context.Context, req *pb.ListRootFoldersRequest) (*pb.ListRootFoldersResponse, error) {
	var where []data.Match
	if len(req.GetKinds()) > 0 {
		m := data.Match{Path: "spec.kind"}
		for _, k := range req.GetKinds() {
			name := mapping.RootFolderKindName(k)
			if name == "" {
				return nil, status.Errorf(codes.InvalidArgument, "kind %d is no kind of root folder", k)
			}
			m.Values = append(m.Values, name)
		}
		where = append(where, m)
	}
	out, next, err := rootFolders.list(ctx, s.Server, req, where...)
	if err != nil {
		return nil, err
	}
	return &pb.ListRootFoldersResponse{RootFolders: out, NextPageToken: next}, nil
}

func (s rootFolderService) CreateRootFolder(ctx context.Context, req *pb.CreateRootFolderRequest) (*pb.RootFolder, error) {
	return rootFolders.createChecked(ctx, s.Server, req.GetRootFolder(), req.GetValidateOnly())
}

func (s rootFolderService) UpdateRootFolder(ctx context.Context, req *pb.UpdateRootFolderRequest) (*pb.RootFolder, error) {
	return rootFolders.updateChecked(ctx, s.Server, req.GetRootFolder(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s rootFolderService) DeleteRootFolder(ctx context.Context, req *pb.DeleteRootFolderRequest) (*pb.DeleteRootFolderResponse, error) {
	return &pb.DeleteRootFolderResponse{}, rootFolders.remove(ctx, s.Server, req.GetId())
}

// ScanRootFolder implements clustarr.v1.RootFolderService: a LibraryScan
// request object, which the scan controller acts on.
func (s rootFolderService) ScanRootFolder(ctx context.Context, req *pb.ScanRootFolderRequest) (*pb.ScanRootFolderResponse, error) {
	var rf catalogv1.RootFolder
	if err := s.read(ctx, rootFolders.GVK, req.GetId(), &rf); err != nil {
		return nil, refusal(err)
	}
	subpath := req.GetSubpath()
	if subpath != "" {
		clean := path.Clean(subpath)
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, status.Errorf(codes.InvalidArgument, "subpath %q is not a folder under the root", subpath)
		}
		if subpath = clean; subpath == "." {
			subpath = ""
		}
	}
	// The scan is the request's as a LibraryScan's settings, of this root.
	scan := &catalogv1.LibraryScan{}
	if err := mapping.LibraryScans.Apply(&pb.LibraryScan{
		RootFolder: rf.Name, Subpath: subpath, DryRun: req.GetDryRun(), Rename: req.GetRename(), Mode: req.GetMode(),
	}, scan); err != nil {
		return nil, refusal(err)
	}
	scan.APIVersion, scan.Kind = catalogv1.GroupVersion.String(), "LibraryScan"
	scan.Namespace, scan.GenerateName = s.namespace, rf.Name+"-"
	scan.Labels = map[string]string{clustarrv1.LabelOrigin: origin(ctx)}
	// An assignment by hand is a full scan of one folder, under a name
	// that says what it is; the import worker checks the item against the
	// root when it carries the scan out.
	if assign := req.GetAssign(); assign != nil {
		target, err := mapping.AssignTarget(assign)
		switch {
		case err != nil:
			return nil, refusal(err)
		case subpath == "":
			return nil, status.Error(codes.InvalidArgument, "files are assigned from one folder under the root: name its subpath")
		case req.GetDryRun() || scan.Spec.Rename == catalogv1.ScanRenameDryRun || scan.Spec.Rename == catalogv1.ScanRenameApply:
			return nil, status.Error(codes.InvalidArgument, "a scan that assigns files neither renames nor runs dry")
		}
		scan.GenerateName = "assign-"
		scan.Spec.Mode = catalogv1.ScanModeFull
		scan.Annotations = map[string]string{mapping.AnnotationAssign: target}
	}
	if err := s.create(ctx, scanKind, scan); err != nil {
		return nil, refusal(err)
	}
	return &pb.ScanRootFolderResponse{Scan: scan.Name}, nil
}
