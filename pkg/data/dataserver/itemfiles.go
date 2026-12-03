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
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/fields"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// What a page asks of an item that is neither the item nor a change to it
// (ADR-0028): the files under it, and the folder a scan of it names.

// MaxItemFiles is the most files ListItemFiles answers for one item.
const MaxItemFiles = 500

// childFiles is the names of the files the children of parent hold, each
// once: the children are read through their parent's index a page at a
// time, never a list of the namespace.
func childFiles[T any, PT mapping.Object[T], M proto.Message](
	ctx context.Context, s *Server, k item[T, PT, M], path string, selectable bool, parent string,
) ([]string, error) {
	q := data.Query{Namespace: s.namespace, Limit: MaxPageSize}
	if selectable {
		q.Fields = fields.OneTermEqualSelector(path, parent)
	} else {
		q.Where = []data.Match{{Path: path, Values: []string{parent}}}
	}
	var refs []string
	for {
		meta, err := s.layer.List(ctx, k.GVK, q, func(o data.Object) error {
			obj := PT(new(T))
			if err := decodeObject(o, obj); err != nil {
				return err
			}
			for _, ref := range k.files(obj) {
				if ref != "" && !slices.Contains(refs, ref) {
					refs = append(refs, ref)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if q.Continue = meta.Continue; q.Continue == "" {
			return refs, nil
		}
	}
}

// ownFiles is the names of the files an item itself holds.
func ownFiles[T any, PT mapping.Object[T], M proto.Message](ctx context.Context, s *Server, k item[T, PT, M], id string) ([]string, error) {
	obj := PT(new(T))
	if err := s.read(ctx, k.GVK, id, obj); err != nil {
		return nil, err
	}
	return k.files(obj), nil
}

// itemFiles is the names of the files of an item of kind: a container's
// are its children's.
func (s itemService) itemFiles(ctx context.Context, kind pb.MediaKind, id string) ([]string, error) {
	switch kind {
	case pb.MediaKind_MEDIA_KIND_MOVIE:
		return ownFiles(ctx, s.Server, movies, id)
	case pb.MediaKind_MEDIA_KIND_EPISODE:
		return ownFiles(ctx, s.Server, episodes, id)
	case pb.MediaKind_MEDIA_KIND_ALBUM:
		return ownFiles(ctx, s.Server, albums, id)
	case pb.MediaKind_MEDIA_KIND_BOOK:
		return ownFiles(ctx, s.Server, books, id)
	case pb.MediaKind_MEDIA_KIND_AUDIOBOOK:
		return ownFiles(ctx, s.Server, audiobooks, id)
	case pb.MediaKind_MEDIA_KIND_ISSUE:
		return ownFiles(ctx, s.Server, issues, id)
	case pb.MediaKind_MEDIA_KIND_SERIES:
		return childFiles(ctx, s.Server, episodes, "spec.seriesRef", true, id)
	case pb.MediaKind_MEDIA_KIND_ARTIST:
		return childFiles(ctx, s.Server, albums, albums.parent, albums.selectable, id)
	case pb.MediaKind_MEDIA_KIND_AUTHOR:
		return childFiles(ctx, s.Server, books, books.parent, books.selectable, id)
	case pb.MediaKind_MEDIA_KIND_COMIC:
		return childFiles(ctx, s.Server, issues, issues.parent, issues.selectable, id)
	}
	return nil, status.Errorf(codes.InvalidArgument, "kind %d is no kind of item", kind)
}

// ListItemFiles implements clustarr.v1.ItemService.
func (s itemService) ListItemFiles(ctx context.Context, req *pb.ListItemFilesRequest) (*pb.ListItemFilesResponse, error) {
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "the request names no id")
	}
	limit := int(req.GetLimit())
	if limit <= 0 || limit > MaxItemFiles {
		limit = MaxItemFiles
	}
	refs, err := s.itemFiles(ctx, req.GetKind(), req.GetId())
	if err != nil {
		return nil, refusal(err)
	}
	if len(refs) > limit {
		return &pb.ListItemFilesResponse{OverLimit: true}, nil
	}
	resp := &pb.ListItemFilesResponse{}
	for _, ref := range refs {
		f, err := s.file(ctx, &ref)
		if err != nil {
			return nil, refusal(err)
		}
		if f != nil {
			resp.Files = append(resp.Files, mapping.MediaFile(f))
		}
	}
	sort.SliceStable(resp.Files, func(i, j int) bool { return resp.Files[i].GetPath() < resp.Files[j].GetPath() })
	return resp, nil
}

// GetItemFolder implements clustarr.v1.ItemService. An item that is not
// there has no folder: the answer is empty, as it is for an item with
// nothing on disk.
func (s itemService) GetItemFolder(ctx context.Context, req *pb.GetItemFolderRequest) (*pb.ItemFolder, error) {
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "the request names no id")
	}
	gvk, err := mapping.Item(req.GetKind())
	if err != nil {
		return nil, refusal(err)
	}
	var itemPath, root string
	// fileDir, for a standalone book, is the folder its file is in, read
	// only when status.path is no folder under the root (below).
	var fileDir func() (string, error)
	id := req.GetId()
	switch req.GetKind() {
	case pb.MediaKind_MEDIA_KIND_MOVIE:
		var m catalogv1.Movie
		err = s.read(ctx, gvk, id, &m)
		itemPath, root = m.Status.Path, m.Spec.RootFolderRef
	case pb.MediaKind_MEDIA_KIND_SERIES:
		var m catalogv1.Series
		err = s.read(ctx, gvk, id, &m)
		itemPath, root = m.Status.Path, m.Spec.RootFolderRef
	case pb.MediaKind_MEDIA_KIND_ARTIST:
		var m catalogv1.Artist
		err = s.read(ctx, gvk, id, &m)
		itemPath, root = m.Status.Path, m.Spec.RootFolderRef
	case pb.MediaKind_MEDIA_KIND_AUTHOR:
		var m catalogv1.Author
		err = s.read(ctx, gvk, id, &m)
		itemPath, root = m.Status.Path, m.Spec.RootFolderRef
	case pb.MediaKind_MEDIA_KIND_COMIC:
		var m catalogv1.Comic
		err = s.read(ctx, gvk, id, &m)
		itemPath, root = m.Status.Path, m.Spec.RootFolderRef
	case pb.MediaKind_MEDIA_KIND_AUDIOBOOK:
		var m catalogv1.Audiobook
		err = s.read(ctx, gvk, id, &m)
		itemPath, root = m.Status.Path, m.Spec.RootFolderRef
	case pb.MediaKind_MEDIA_KIND_BOOK:
		// A standalone book's own root and folder; an author's book has no
		// folder of its own, even when its own root overrides its author's
		// (a scan from its page would work the author's whole folder). The
		// folder, <root>/{Book Title}, is the import's own making when it
		// places the book's file, so a standalone book without a file has
		// no folder on disk yet: nothing to scan, and never the whole root.
		var b catalogv1.Book
		err = s.read(ctx, gvk, id, &b)
		standalone := (b.Spec.AuthorRef == nil || *b.Spec.AuthorRef == "") && b.Spec.RootFolderRef != nil && *b.Spec.RootFolderRef != ""
		if err == nil && standalone && b.Status.HasFile {
			itemPath, root = b.Status.Path, *b.Spec.RootFolderRef
			fileDir = func() (string, error) {
				f, err := s.file(ctx, b.Status.FileRef)
				if err != nil || f == nil || f.Spec.Path == "" {
					return "", err
				}
				return filepath.Dir(f.Spec.Path), nil
			}
		}
	}
	if status.Code(refusal(err)) == codes.NotFound {
		return &pb.ItemFolder{}, nil
	}
	if err != nil {
		return nil, refusal(err)
	}
	if itemPath == "" || root == "" {
		return &pb.ItemFolder{}, nil
	}
	var rf catalogv1.RootFolder
	if err := s.read(ctx, catalogv1.GroupVersion.WithKind("RootFolder"), root, &rf); err != nil {
		if status.Code(refusal(err)) == codes.NotFound {
			return &pb.ItemFolder{}, nil
		}
		return nil, refusal(err)
	}
	if rf.Spec.Path == "" {
		return &pb.ItemFolder{}, nil
	}
	rel, rerr := filepath.Rel(rf.Spec.Path, itemPath)
	if (rerr != nil || rel == ".") && fileDir != nil {
		// A belt for a standalone book whose status.path predates
		// 2026-11-10 and is its root's own path: the folder is then its
		// file's, until the Book's next pass writes it.
		dir, err := fileDir()
		if err != nil {
			return nil, refusal(err)
		}
		if dir != "" {
			rel, rerr = filepath.Rel(rf.Spec.Path, dir)
		}
	}
	if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return &pb.ItemFolder{}, nil
	}
	return &pb.ItemFolder{RootFolder: root, Subpath: rel}, nil
}
