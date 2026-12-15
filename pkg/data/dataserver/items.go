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
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/naming/catalogctx"
)

// item is the calls every item of the music, book and comic libraries
// answers the same way: read with its files, listed by what a person asks
// of a library, added under the name every other adder gives it, changed by
// a mask, and removed, refreshed and searched for by the annotation or the
// request object its controllers act on.
type item[T any, PT mapping.Object[T], M proto.Message] struct {
	settings[T, PT, M]
	media commonv1.MediaKind
	// query are the paths a list's query is looked for in, order the
	// list's order.
	query []string
	order []data.Order
	// parent is the path of the id of the item this one belongs to: what a
	// list of one parent's is picked by. selectable says the store indexes
	// it.
	parent     string
	selectable bool
	// name is the name of a new one that names no id.
	name func(msg M) (string, error)
	// searchOnAdd sets a new one to be searched for once it is added.
	searchOnAdd func(obj PT)
	// files are the names of the rows that are the object's files, and
	// join puts the files read into its message.
	files func(obj PT) []string
	join  func(obj PT, msg M, file func(name string) *pb.MediaFile)
}

// message is obj as its message, with its files when asked.
func (k item[T, PT, M]) message(ctx context.Context, s *Server, obj PT, withFiles bool) (M, error) {
	msg := k.Message(obj)
	if !withFiles || k.files == nil {
		return msg, nil
	}
	read := map[string]*pb.MediaFile{}
	for _, name := range k.files(obj) {
		f, err := s.file(ctx, &name)
		if err != nil {
			return msg, err
		}
		if f != nil {
			read[name] = mapping.MediaFile(f)
		}
	}
	k.join(obj, msg, func(name string) *pb.MediaFile { return read[name] })
	return msg, nil
}

func (k item[T, PT, M]) get(ctx context.Context, s *Server, id string) (M, error) {
	var none M
	obj := PT(new(T))
	if err := s.read(ctx, k.GVK, id, obj); err != nil {
		return none, refusal(err)
	}
	msg, err := k.message(ctx, s, obj, true)
	return msg, refusal(err)
}

// itemPage is a list request of items.
type itemPage interface {
	page
	GetQuery() string
	GetDescending() bool
	GetIncludeTotal() bool
}

// list reads a page of the items a request picks: the ones called what it
// asks, monitored or not, of one parent, and holding every further match.
func (k item[T, PT, M]) list(
	ctx context.Context, s *Server, req itemPage, monitored *bool, parent string, withFiles bool, where ...data.Match,
) (out []M, next string, total int64, err error) {
	q := data.Query{Namespace: s.namespace, Where: where}
	if text := req.GetQuery(); text != "" {
		q.Search, q.SearchPaths = text, k.query
	}
	if monitored != nil {
		q.Where = append(q.Where, boolMatch("spec.monitored", *monitored))
	}
	if parent != "" {
		if k.selectable {
			q.Fields = fields.OneTermEqualSelector(k.parent, parent)
		} else {
			q.Where = append(q.Where, data.Match{Path: k.parent, Values: []string{parent}})
		}
	}
	for _, o := range k.order {
		o.Descending = o.Descending != req.GetDescending()
		q.OrderBy = append(q.OrderBy, o)
	}
	if req.GetIncludeTotal() {
		if total, err = s.layer.Count(ctx, k.GVK, q); err != nil {
			return nil, "", 0, refusal(err)
		}
	}
	q.Limit, q.Continue = pageSize(req.GetPageSize()), req.GetPageToken()
	var objs []PT
	meta, err := s.layer.List(ctx, k.GVK, q, func(o data.Object) error {
		obj := PT(new(T))
		if err := decodeObject(o, obj); err != nil {
			return err
		}
		objs = append(objs, obj)
		return nil
	})
	if err != nil {
		return nil, "", 0, refusal(err)
	}
	// The files are read after the list, which holds a snapshot open.
	for _, obj := range objs {
		msg, err := k.message(ctx, s, obj, withFiles)
		if err != nil {
			return nil, "", 0, refusal(err)
		}
		out = append(out, msg)
	}
	return out, meta.Continue, total, nil
}

func (k item[T, PT, M]) create(ctx context.Context, s *Server, msg M, searchOnAdd bool) (M, error) {
	var none M
	if !msg.ProtoReflect().IsValid() {
		return none, status.Errorf(codes.InvalidArgument, "the request carries no %s", k.GVK.Kind)
	}
	name := mapping.ID(msg)
	if name == "" {
		var err error
		if name, err = k.name(msg); err != nil {
			return none, refusal(err)
		}
	}
	obj, err := k.Named(msg, s.namespace, name)
	if err != nil {
		return none, refusal(err)
	}
	if searchOnAdd && k.searchOnAdd != nil {
		k.searchOnAdd(obj)
	}
	if err := s.create(ctx, k.GVK, obj); err != nil {
		return none, refusal(err)
	}
	return k.Message(obj), nil
}

// requestDelete asks for the item's removal, which the library-delete
// controller carries out.
func (k item[T, PT, M]) requestDelete(ctx context.Context, s *Server, id string, files, addExclusion bool) error {
	patch, err := mapping.DeletePatch(files, addExclusion)
	_, err = k.patched(ctx, s, id, patch, err)
	return err
}

func (k item[T, PT, M]) refresh(ctx context.Context, s *Server, id string) (M, error) {
	patch, err := mapping.RefreshPatch(s.now())
	return k.patched(ctx, s, id, patch, err)
}

// search asks for a search for the item, once it is known to be there.
func (k item[T, PT, M]) search(ctx context.Context, s *Server, id string) (string, error) {
	obj := PT(new(T))
	if err := s.read(ctx, k.GVK, id, obj); err != nil {
		return "", refusal(err)
	}
	made, err := s.search(ctx, commonv1.MediaRef{Kind: k.media, Name: obj.GetName()}, nil)
	return made, refusal(err)
}

func one(ref *string) []string {
	if ref == nil || *ref == "" {
		return nil
	}
	return []string{*ref}
}

// inPartOrder are an audiobook's files in the order its parts play: the
// order the Audiobook controller and the naming give them
// (catalogctx.PartNumbers -- the numbered parts by their index, then the
// rest, ties by path), so every reader sees one order.
func inPartOrder(files []*pb.MediaFile) []*pb.MediaFile {
	if len(files) < 2 {
		return files
	}
	parts := make([]catalogctx.Part, len(files))
	for i, f := range files {
		parts[i] = catalogctx.Part{Index: f.GetPartIndex(), Path: f.GetPath()}
	}
	ordered := make([]*pb.MediaFile, len(files))
	for i, n := range catalogctx.PartNumbers(parts) {
		ordered[n-1] = files[i]
	}
	return ordered
}

// every are the files of names that were read, in their order.
func every(names []string, file func(string) *pb.MediaFile) []*pb.MediaFile {
	var out []*pb.MediaFile
	for _, n := range names {
		if f := file(n); f != nil {
			out = append(out, f)
		}
	}
	return out
}

// hasFile is a list request's has_file as a match: none when it is unset.
func hasFile(v *bool) []data.Match {
	if v == nil {
		return nil
	}
	return []data.Match{boolMatch("status.hasFile", *v)}
}

var (
	artists = item[catalogv1.Artist, *catalogv1.Artist, *pb.Artist]{
		settings: settingsOf(mapping.Artists), media: commonv1.MediaKindArtist,
		query: []string{"status.metadata.name"}, order: []data.Order{{Path: "status.metadata.sortName"}},
		name:        mapping.ArtistName,
		searchOnAdd: func(a *catalogv1.Artist) { a.Spec.AddOptions.SearchForMissing = ptr.To(true) },
	}
	// An album's files are its tracks': each track's is joined to it.
	albums = item[catalogv1.Album, *catalogv1.Album, *pb.Album]{
		settings: settingsOf(mapping.Albums), media: commonv1.MediaKindAlbum,
		query: []string{"status.metadata.title"}, order: []data.Order{{Path: "status.metadata.releaseDate"}},
		parent: "spec.artistRef", selectable: true,
		files: func(a *catalogv1.Album) []string {
			var out []string
			for _, t := range a.Status.Tracks {
				out = append(out, one(t.FileRef)...)
			}
			return out
		},
		join: func(a *catalogv1.Album, p *pb.Album, file func(string) *pb.MediaFile) {
			for i, t := range a.Status.Tracks {
				if t.FileRef != nil && i < len(p.GetTracks()) {
					p.Tracks[i].MediaFile = file(*t.FileRef)
				}
			}
		},
	}
	authors = item[catalogv1.Author, *catalogv1.Author, *pb.Author]{
		settings: settingsOf(mapping.Authors), media: commonv1.MediaKindAuthor,
		query: []string{"status.metadata.name"}, order: []data.Order{{Path: "status.metadata.sortName"}},
		name:        mapping.AuthorName,
		searchOnAdd: func(a *catalogv1.Author) { a.Spec.AddOptions.SearchForMissing = ptr.To(true) },
	}
	books = item[catalogv1.Book, *catalogv1.Book, *pb.Book]{
		settings: settingsOf(mapping.Books), media: commonv1.MediaKindBook,
		query: []string{"status.metadata.title"}, order: []data.Order{{Path: "status.metadata.title"}},
		parent: "spec.authorRef", name: mapping.BookName,
		files: func(b *catalogv1.Book) []string { return one(b.Status.FileRef) },
		join: func(b *catalogv1.Book, p *pb.Book, file func(string) *pb.MediaFile) {
			p.Files = every(one(b.Status.FileRef), file)
		},
	}
	audiobooks = item[catalogv1.Audiobook, *catalogv1.Audiobook, *pb.Audiobook]{
		settings: settingsOf(mapping.Audiobooks), media: commonv1.MediaKindAudiobook,
		query: []string{"status.metadata.title"}, order: []data.Order{{Path: "status.metadata.title"}},
		parent: "spec.authorRef", name: mapping.AudiobookName,
		searchOnAdd: func(a *catalogv1.Audiobook) { a.Spec.AddOptions.SearchForMissing = ptr.To(true) },
		files:       func(a *catalogv1.Audiobook) []string { return a.Status.FileRefs },
		join: func(a *catalogv1.Audiobook, p *pb.Audiobook, file func(string) *pb.MediaFile) {
			p.Files = inPartOrder(every(a.Status.FileRefs, file))
		},
	}
	comics = item[catalogv1.Comic, *catalogv1.Comic, *pb.Comic]{
		settings: settingsOf(mapping.Comics), media: commonv1.MediaKindComic,
		query: []string{"status.metadata.title"}, order: []data.Order{{Path: "status.metadata.sortTitle"}},
		name:        mapping.ComicName,
		searchOnAdd: func(c *catalogv1.Comic) { c.Spec.AddOptions.SearchForMissing = ptr.To(true) },
	}
	issues = item[catalogv1.Issue, *catalogv1.Issue, *pb.Issue]{
		settings: settingsOf(mapping.Issues), media: commonv1.MediaKindIssue,
		query: []string{"status.title"}, order: []data.Order{{Path: "spec.calculatedNumberCentis", Numeric: true}},
		parent: "spec.comicRef", selectable: true,
		files: func(i *catalogv1.Issue) []string { return one(i.Status.FileRef) },
		join: func(i *catalogv1.Issue, p *pb.Issue, file func(string) *pb.MediaFile) {
			p.Files = every(one(i.Status.FileRef), file)
		},
	}
)
