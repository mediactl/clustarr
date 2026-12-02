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

package actions

import (
	"context"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// A scan is asked of the data service (clustarr.v1.RootFolderService,
// ADR-0028), which makes the LibraryScan request object the import worker
// carries out, of a root folder that is there and a folder beneath it. An
// action here answers the id of the scan made: where its outcome is read.

// scan asks for a scan of a root folder.
func (a *Actions) scan(ctx context.Context, action string, req *pb.ScanRootFolderRequest) (string, error) {
	made, err := ask(ctx, a, action, rootFolderService, func(ctx context.Context, c pb.RootFolderServiceClient) (*pb.ScanRootFolderResponse, error) {
		return c.ScanRootFolder(ctx, req)
	})
	return made.GetScan(), err
}

// Rescan is "rescan" (§A3.2): a scan of the whole of a root folder.
func (a *Actions) Rescan(ctx context.Context, rootFolder string) (string, error) {
	return a.scan(ctx, "Rescan", &pb.ScanRootFolderRequest{Id: rootFolder})
}

// RescanPath is a scan of one folder beneath a root folder (Radarr's
// "Refresh & Scan", design 2026-09-24); an empty subpath is all of it.
func (a *Actions) RescanPath(ctx context.Context, rootFolder, subpath string) (string, error) {
	return a.scan(ctx, "RescanPath", &pb.ScanRootFolderRequest{Id: rootFolder, Subpath: subpath})
}

// RenameFiles is a scan that renames what it finds to the root folder's
// naming (design 2026-09-24-probe-driven-naming §5): on paper when dryRun,
// its plan in the scan's outcome, else for real.
func (a *Actions) RenameFiles(ctx context.Context, rootFolder, subpath string, dryRun bool) (string, error) {
	rename := pb.ScanRename_SCAN_RENAME_APPLY
	if dryRun {
		rename = pb.ScanRename_SCAN_RENAME_DRY_RUN
	}
	return a.scan(ctx, "RenameFiles", &pb.ScanRootFolderRequest{Id: rootFolder, Subpath: subpath, Rename: rename})
}

// ManualAssignTarget is the item the Unmatched page assigns a folder's
// files to: its kind as a route names it, its id, and the id of one
// episode of a series or one issue of a comic.
type ManualAssignTarget struct {
	Kind string
	Name string
	Key  string
}

// ManualAssign is the Unmatched page's "assign" (Task G3-4;
// app/import/worker/rescan, "Manual assignment"): a full scan of one
// folder beneath a root folder that gives every file the scanner would not
// attribute to target. The import worker checks the item against the root
// folder when it carries the scan out, and says in the scan's outcome
// whether it took it.
func (a *Actions) ManualAssign(ctx context.Context, rootFolder, subpath string, target ManualAssignTarget) (string, error) {
	assign := &pb.MediaRef{Kind: MediaKind(target.Kind), Name: target.Name}
	if target.Key != "" {
		assign.Keys = []string{target.Key}
	}
	return a.scan(ctx, "ManualAssign", &pb.ScanRootFolderRequest{Id: rootFolder, Subpath: subpath, Assign: assign})
}
