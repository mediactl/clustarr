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
	"cmp"
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// lookupService is clustarr.v1.LookupService: the Plex provider's reads
// (the stateless ui design, 2026-12-03, phase 4). Each is a read by one of
// pkg/data/lookup's indexes -- a field index on the manager's cache for a
// custom resource, the store's index table for a library kind -- so it costs
// the items it answers, not the library.
type lookupService struct {
	pb.UnimplementedLookupServiceServer
	*Server
}

// lookupKind is a kind the lookups answer: its kind, how a new object of it
// is made, and how one is answered.
type lookupKind struct {
	gvk    schema.GroupVersionKind
	object func() client.Object
	answer func(client.Object, *pb.LookupItemResponse)
}

var (
	lookMovie = lookupKind{mapping.Movies.GVK, func() client.Object { return &catalogv1.Movie{} }, func(o client.Object, r *pb.LookupItemResponse) {
		r.Item = &pb.LookupItemResponse_Movie{Movie: mapping.Movies.Message(o.(*catalogv1.Movie))}
	}}
	lookSeries = lookupKind{mapping.Shows.GVK, func() client.Object { return &catalogv1.Series{} }, func(o client.Object, r *pb.LookupItemResponse) {
		r.Item = &pb.LookupItemResponse_Series{Series: mapping.Shows.Message(o.(*catalogv1.Series))}
	}}
	lookEpisode = lookupKind{mapping.Episodes.GVK, func() client.Object { return &catalogv1.Episode{} }, func(o client.Object, r *pb.LookupItemResponse) {
		r.Item = &pb.LookupItemResponse_Episode{Episode: mapping.Episodes.Message(o.(*catalogv1.Episode))}
	}}
	lookArtist = lookupKind{mapping.Artists.GVK, func() client.Object { return &catalogv1.Artist{} }, func(o client.Object, r *pb.LookupItemResponse) {
		r.Item = &pb.LookupItemResponse_Artist{Artist: mapping.Artists.Message(o.(*catalogv1.Artist))}
	}}
	lookAlbum = lookupKind{mapping.Albums.GVK, func() client.Object { return &catalogv1.Album{} }, func(o client.Object, r *pb.LookupItemResponse) {
		r.Item = &pb.LookupItemResponse_Album{Album: mapping.Albums.Message(o.(*catalogv1.Album))}
	}}
	lookAuthor = lookupKind{mapping.Authors.GVK, func() client.Object { return &catalogv1.Author{} }, func(o client.Object, r *pb.LookupItemResponse) {
		r.Item = &pb.LookupItemResponse_Author{Author: mapping.Authors.Message(o.(*catalogv1.Author))}
	}}
	lookAudiobook = lookupKind{mapping.Audiobooks.GVK, func() client.Object { return &catalogv1.Audiobook{} }, func(o client.Object, r *pb.LookupItemResponse) {
		r.Item = &pb.LookupItemResponse_Audiobook{Audiobook: mapping.Audiobooks.Message(o.(*catalogv1.Audiobook))}
	}}
	lookFile = lookupKind{mediaFileKind, func() client.Object { return &catalogv1.MediaFile{} }, func(o client.Object, r *pb.LookupItemResponse) {
		r.Item = &pb.LookupItemResponse_File{File: mapping.MediaFile(o.(*catalogv1.MediaFile))}
	}}
)

// lookupKinds are the kinds by the media kind that names them, and every
// kind a uid may name, in the order a uid is looked for.
var (
	lookupKinds = map[pb.MediaKind]lookupKind{
		pb.MediaKind_MEDIA_KIND_MOVIE: lookMovie, pb.MediaKind_MEDIA_KIND_SERIES: lookSeries, pb.MediaKind_MEDIA_KIND_EPISODE: lookEpisode,
		pb.MediaKind_MEDIA_KIND_ARTIST: lookArtist, pb.MediaKind_MEDIA_KIND_ALBUM: lookAlbum, pb.MediaKind_MEDIA_KIND_AUTHOR: lookAuthor,
		pb.MediaKind_MEDIA_KIND_AUDIOBOOK: lookAudiobook,
	}
	uidKinds = []lookupKind{lookMovie, lookSeries, lookEpisode, lookArtist, lookAlbum, lookAuthor, lookAudiobook, lookFile}
)

// unindexed says once a kind was looked up without its index (a client
// that does not have it: a test's), by reading the kind whole.
var unindexed sync.Map

// find is the objects of k whose index holds value: through the index,
// else -- the client has it not -- by reading the kind and applying the
// index's own function.
func (s lookupService) find(ctx context.Context, k lookupKind, index, value string) ([]client.Object, error) {
	var out []client.Object
	visit := func(o data.Object) error {
		obj := k.object()
		if err := decodeObject(o, obj); err != nil {
			return err
		}
		out = append(out, obj)
		return nil
	}
	q := data.Query{Namespace: s.namespace, Fields: fields.OneTermEqualSelector(index, value)}
	_, err := s.layer.List(ctx, k.gvk, q, visit)
	if err == nil || !apierrors.IsBadRequest(err) {
		return out, err
	}
	extract := lookup.Extractor(k.gvk.Kind, index)
	if extract == nil {
		return nil, err
	}
	if _, warned := unindexed.LoadOrStore(k.gvk.Kind+"/"+index, true); !warned {
		logging.FromContext(ctx).Warn("a lookup reads a kind whole: its index is not registered", "kind", k.gvk.Kind, "index", index, "err", err)
	}
	out = nil
	_, err = s.layer.List(ctx, k.gvk, data.Query{Namespace: s.namespace}, func(o data.Object) error {
		obj := k.object()
		if err := decodeObject(o, obj); err != nil {
			return err
		}
		if slices.Contains(extract(obj), value) {
			out = append(out, obj)
		}
		return nil
	})
	return out, err
}

// first is the one object of k whose index holds value, by name when
// several do; false for none.
func (s lookupService) first(ctx context.Context, k lookupKind, index, value string) (client.Object, bool, error) {
	objs, err := s.find(ctx, k, index, value)
	if err != nil || len(objs) == 0 {
		return nil, false, err
	}
	slices.SortFunc(objs, func(a, b client.Object) int { return cmp.Compare(a.GetName(), b.GetName()) })
	return objs[0], true, nil
}

// LookupItem implements clustarr.v1.LookupService.
func (s lookupService) LookupItem(ctx context.Context, req *pb.LookupItemRequest) (*pb.LookupItemResponse, error) {
	resp := &pb.LookupItemResponse{}
	switch key := req.GetKey().(type) {
	case *pb.LookupItemRequest_Uid:
		kinds := uidKinds
		if req.GetKind() != pb.MediaKind_MEDIA_KIND_UNSPECIFIED {
			k, ok := lookupKinds[req.GetKind()]
			if !ok {
				return nil, status.Errorf(codes.InvalidArgument, "a %s is not looked up", req.GetKind())
			}
			kinds = []lookupKind{k}
		}
		for _, k := range kinds {
			obj, ok, err := s.first(ctx, k, lookup.UID, key.Uid)
			if err != nil {
				return nil, refusal(err)
			}
			if ok {
				k.answer(obj, resp)
				return resp, nil
			}
		}
	case *pb.LookupItemRequest_External:
		k, ok := lookupKinds[key.External.GetKind()]
		if !ok {
			return nil, status.Errorf(codes.InvalidArgument, "a %s is not looked up", key.External.GetKind())
		}
		obj, ok, err := s.first(ctx, k, lookup.External, lookup.ExternalKey(key.External.GetSource(), key.External.GetId()))
		if err != nil {
			return nil, refusal(err)
		}
		if ok {
			k.answer(obj, resp)
			return resp, nil
		}
	case *pb.LookupItemRequest_PlexId:
		found, err := s.byPlexID(ctx, key.PlexId, resp)
		if err != nil {
			return nil, refusal(err)
		}
		if found {
			return resp, nil
		}
	case *pb.LookupItemRequest_Name:
		k := lookFile
		if key.Name.GetKind() != pb.MediaKind_MEDIA_KIND_UNSPECIFIED {
			var ok bool
			if k, ok = lookupKinds[key.Name.GetKind()]; !ok {
				return nil, status.Errorf(codes.InvalidArgument, "a %s is not looked up", key.Name.GetKind())
			}
		}
		obj := k.object()
		if err := s.read(ctx, k.gvk, key.Name.GetName(), obj); err != nil {
			return nil, refusal(err)
		}
		k.answer(obj, resp)
		return resp, nil
	default:
		return nil, status.Error(codes.InvalidArgument, "a lookup names a key")
	}
	return nil, status.Error(codes.NotFound, "no item has that key")
}

// byPlexID answers the movie, series (or one of its seasons) or episode a
// Plex id names; false for none, and for an id two items claim: the
// provider never guesses.
func (s lookupService) byPlexID(ctx context.Context, id string, resp *pb.LookupItemResponse) (bool, error) {
	var hits []client.Object
	var kinds []lookupKind
	for _, k := range []lookupKind{lookMovie, lookSeries, lookEpisode} {
		objs, err := s.find(ctx, k, lookup.PlexID, id)
		if err != nil {
			return false, err
		}
		for _, o := range objs {
			hits, kinds = append(hits, o), append(kinds, k)
		}
	}
	if len(hits) != 1 {
		return false, nil
	}
	kinds[0].answer(hits[0], resp)
	if series, ok := resp.GetItem().(*pb.LookupItemResponse_Series); ok && series.Series.GetMetadata().GetExternalIds()["plex"] != id {
		for _, ps := range series.Series.GetMetadata().GetPlexSeasons() {
			if ps.GetId() == id {
				resp.Season, resp.IsSeason = ps.GetNumber(), true
			}
		}
	}
	return true, nil
}

// ListChildren implements clustarr.v1.LookupService.
func (s lookupService) ListChildren(ctx context.Context, req *pb.ListChildrenRequest) (*pb.ListChildrenResponse, error) {
	resp := &pb.ListChildrenResponse{}
	for _, parent := range []struct {
		k     lookupKind
		child lookupKind
		path  string
	}{{lookSeries, lookEpisode, "spec.seriesRef"}, {lookArtist, lookAlbum, "spec.artistRef"}, {lookAuthor, lookAudiobook, "spec.authorRef"}} {
		obj, ok, err := s.first(ctx, parent.k, lookup.UID, req.GetParentUid())
		if err != nil {
			return nil, refusal(err)
		}
		if !ok {
			continue
		}
		children, err := s.children(ctx, parent.child, parent.path, obj.GetName())
		if err != nil {
			return nil, refusal(err)
		}
		for _, c := range children {
			switch v := c.(type) {
			case *catalogv1.Episode:
				resp.Episodes = append(resp.Episodes, mapping.Episodes.Message(v))
			case *catalogv1.Album:
				resp.Albums = append(resp.Albums, mapping.Albums.Message(v))
			case *catalogv1.Audiobook:
				resp.Audiobooks = append(resp.Audiobooks, mapping.Audiobooks.Message(v))
			}
		}
		slices.SortFunc(resp.Episodes, func(a, b *pb.Episode) int { return cmp.Compare(a.GetId(), b.GetId()) })
		slices.SortFunc(resp.Albums, func(a, b *pb.Album) int {
			return byRelease(a.GetMetadata().GetReleaseDate(), b.GetMetadata().GetReleaseDate(), a.GetMetadata().GetTitle(), b.GetMetadata().GetTitle(), a.GetId(), b.GetId())
		})
		slices.SortFunc(resp.Audiobooks, func(a, b *pb.Audiobook) int {
			return byRelease(a.GetMetadata().GetReleaseDate(), b.GetMetadata().GetReleaseDate(), a.GetMetadata().GetTitle(), b.GetMetadata().GetTitle(), a.GetId(), b.GetId())
		})
		return resp, nil
	}
	return nil, status.Error(codes.NotFound, "no series, artist or author has that uid")
}

// children are the objects of k whose parent reference at path is parent:
// by the kind's selectable field where it has one, else by the path.
func (s lookupService) children(ctx context.Context, k lookupKind, path, parent string) ([]client.Object, error) {
	var out []client.Object
	visit := func(o data.Object) error {
		obj := k.object()
		if err := decodeObject(o, obj); err != nil {
			return err
		}
		out = append(out, obj)
		return nil
	}
	_, err := s.layer.List(ctx, k.gvk, data.Query{Namespace: s.namespace, Fields: fields.OneTermEqualSelector(path, parent)}, visit)
	if err == nil || !apierrors.IsBadRequest(err) {
		return out, err
	}
	out = nil
	_, err = s.layer.List(ctx, k.gvk, data.Query{Namespace: s.namespace, Where: []data.Match{{Path: path, Values: []string{parent}}}}, visit)
	return out, err
}

// byRelease orders by release date (none last), then title, then id.
func byRelease(a, b *timestamppb.Timestamp, at, bt, aid, bid string) int {
	switch {
	case a == nil && b != nil:
		return 1
	case a != nil && b == nil:
		return -1
	case a != nil && b != nil:
		if c := a.AsTime().Compare(b.AsTime()); c != 0 {
			return c
		}
	}
	return cmp.Or(cmp.Compare(at, bt), cmp.Compare(aid, bid))
}

// FindFiles implements clustarr.v1.LookupService.
func (s lookupService) FindFiles(ctx context.Context, req *pb.FindFilesRequest) (*pb.FindFilesResponse, error) {
	tail := strings.TrimPrefix(path.Clean("/"+req.GetTail()), "/")
	if tail == "" || tail == "." {
		return nil, status.Error(codes.InvalidArgument, "a find names a path's tail")
	}
	objs, err := s.find(ctx, lookFile, lookup.Base, path.Base(tail))
	if err != nil {
		return nil, refusal(err)
	}
	resp := &pb.FindFilesResponse{}
	for _, o := range objs {
		f := mapping.MediaFile(o.(*catalogv1.MediaFile))
		if p := f.GetPath(); p != tail && !strings.HasSuffix(p, "/"+tail) {
			continue
		}
		if len(req.GetKinds()) > 0 && !slices.Contains(req.GetKinds(), f.GetMedia().GetKind()) {
			continue
		}
		resp.Files = append(resp.Files, f)
	}
	slices.SortFunc(resp.Files, func(a, b *pb.MediaFile) int { return cmp.Compare(a.GetId(), b.GetId()) })
	return resp, nil
}

// MatchTitle implements clustarr.v1.LookupService.
func (s lookupService) MatchTitle(ctx context.Context, req *pb.MatchTitleRequest) (*pb.MatchTitleResponse, error) {
	k, ok := lookupKinds[req.GetKind()]
	if !ok || k.gvk == lookEpisode.gvk {
		return nil, status.Errorf(codes.InvalidArgument, "a %s is not matched by title", req.GetKind())
	}
	resp := &pb.MatchTitleResponse{}
	if req.GetKey() == "" {
		return resp, nil
	}
	objs, err := s.find(ctx, k, lookup.Title, req.GetKey())
	if err != nil {
		return nil, refusal(err)
	}
	slices.SortFunc(objs, func(a, b client.Object) int { return cmp.Compare(a.GetName(), b.GetName()) })
	for _, o := range objs {
		switch v := o.(type) {
		case *catalogv1.Movie:
			resp.Movies = append(resp.Movies, mapping.Movies.Message(v))
		case *catalogv1.Series:
			resp.Series = append(resp.Series, mapping.Shows.Message(v))
		case *catalogv1.Artist:
			resp.Artists = append(resp.Artists, mapping.Artists.Message(v))
		case *catalogv1.Album:
			resp.Albums = append(resp.Albums, mapping.Albums.Message(v))
		case *catalogv1.Author:
			resp.Authors = append(resp.Authors, mapping.Authors.Message(v))
		case *catalogv1.Audiobook:
			resp.Audiobooks = append(resp.Audiobooks, mapping.Audiobooks.Message(v))
		}
	}
	return resp, nil
}

// ListCollection implements clustarr.v1.LookupService.
func (s lookupService) ListCollection(ctx context.Context, req *pb.ListCollectionRequest) (*pb.ListCollectionResponse, error) {
	var key string
	switch k := req.GetKey().(type) {
	case *pb.ListCollectionRequest_TmdbId:
		key = "tmdb:" + strconv.FormatInt(k.TmdbId, 10)
	case *pb.ListCollectionRequest_PlexId:
		key = "plex:" + k.PlexId
	case *pb.ListCollectionRequest_NameKey:
		key = "name:" + k.NameKey
	default:
		return nil, status.Error(codes.InvalidArgument, "a collection is named by a key")
	}
	objs, err := s.find(ctx, lookMovie, lookup.Collection, key)
	if err != nil {
		return nil, refusal(err)
	}
	byID := map[int64]*pb.MovieCollection{}
	resp := &pb.ListCollectionResponse{}
	for _, o := range objs {
		m := mapping.Movies.Message(o.(*catalogv1.Movie))
		c := m.GetMetadata().GetCollection()
		mc, ok := byID[c.GetTmdbId()]
		if !ok {
			mc = &pb.MovieCollection{TmdbId: c.GetTmdbId(), Name: c.GetName()}
			byID[c.GetTmdbId()] = mc
			resp.Collections = append(resp.Collections, mc)
		}
		mc.Movies = append(mc.Movies, m)
	}
	if _, byPlex := req.GetKey().(*pb.ListCollectionRequest_PlexId); byPlex && len(resp.Collections) > 1 {
		// A Plex id two collections claim names neither.
		return &pb.ListCollectionResponse{}, nil
	}
	slices.SortFunc(resp.Collections, func(a, b *pb.MovieCollection) int { return cmp.Compare(a.GetTmdbId(), b.GetTmdbId()) })
	for _, mc := range resp.Collections {
		slices.SortFunc(mc.Movies, func(a, b *pb.Movie) int {
			return cmp.Or(cmp.Compare(a.GetMetadata().GetYear(), b.GetMetadata().GetYear()), cmp.Compare(a.GetId(), b.GetId()))
		})
	}
	return resp, nil
}

// maxPosters bounds a page of posters.
const maxPosters = 1000

// ListPosters implements clustarr.v1.LookupService: the movies' and the
// series' posters by uid, from the manager's cache, a page decoded.
func (s lookupService) ListPosters(ctx context.Context, req *pb.ListPostersRequest) (*pb.ListPostersResponse, error) {
	size := int(req.GetPageSize())
	if size <= 0 || size > maxPosters {
		size = maxPosters
	}
	from, err := libraryOffset(req.GetPageToken())
	if err != nil {
		return nil, err
	}
	type held struct {
		uid string
		obj client.Object
	}
	var all []held
	for _, k := range []lookupKind{lookMovie, lookSeries} {
		keep := func(o client.Object) { all = append(all, held{string(o.GetUID()), o}) }
		var err error
		if s.layer.InStore(k.gvk) {
			// A row is read cut to its poster, in uid order, no further than
			// the page reaches.
			err = s.posterRows(ctx, k, from+size, keep)
		} else {
			err = s.eachItem(ctx, k.gvk, k.object, itemRead{}, func(_, _ string, decode func() (client.Object, error)) error {
				o, err := decode()
				if err != nil {
					return err
				}
				keep(o)
				return nil
			})
		}
		if err != nil {
			return nil, refusal(err)
		}
	}
	slices.SortFunc(all, func(a, b held) int { return cmp.Compare(a.uid, b.uid) })
	resp := &pb.ListPostersResponse{}
	for _, h := range window(all, from, size) {
		switch v := h.obj.(type) {
		case *catalogv1.Movie:
			m := mapping.Movies.Message(v)
			resp.Posters = append(resp.Posters, &pb.ItemPoster{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Uid: m.GetUid(), Artwork: m.GetState().GetArtwork(), Overlay: m.GetState().GetOverlay()})
		case *catalogv1.Series:
			m := mapping.Shows.Message(v)
			resp.Posters = append(resp.Posters, &pb.ItemPoster{Kind: pb.MediaKind_MEDIA_KIND_SERIES, Uid: m.GetUid(), Artwork: m.GetState().GetArtwork(), Overlay: m.GetState().GetOverlay()})
		}
	}
	if to := from + len(resp.Posters); to < len(all) {
		resp.NextPageToken = "o" + strconv.Itoa(to)
	}
	return resp, nil
}

// posterMask is what a poster reads of a row: its lasting id, and its
// artwork as chosen, fetched and overlaid.
var posterMask = []string{"metadata.name", "metadata.uid", "spec.artwork", "status.artwork", "status.overlay"}

// posterRows hands visit the first limit of a library kind's objects in
// uid order, each cut to posterMask.
func (s lookupService) posterRows(ctx context.Context, k lookupKind, limit int, visit func(client.Object)) error {
	q := data.Query{Namespace: s.namespace, Mask: posterMask, OrderBy: []data.Order{{Path: "metadata.uid"}}, Limit: int64(limit)}
	_, err := s.layer.List(ctx, k.gvk, q, func(o data.Object) error {
		obj := k.object()
		if err := decodeObject(o, obj); err != nil {
			return err
		}
		visit(obj)
		return nil
	})
	return err
}

// ListUnlinkedAudiobooks implements clustarr.v1.LookupService: the
// audiobooks whose author reference names no author, under their first
// author's name.
func (s lookupService) ListUnlinkedAudiobooks(ctx context.Context, req *pb.ListUnlinkedAudiobooksRequest) (*pb.ListUnlinkedAudiobooksResponse, error) {
	authors := map[string]bool{}
	err := s.eachItem(ctx, lookAuthor.gvk, lookAuthor.object, itemRead{mask: []string{"metadata.name"}}, func(name, _ string, _ func() (client.Object, error)) error {
		authors[name] = true
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	byName := map[string]*pb.UnlinkedAuthor{}
	resp := &pb.ListUnlinkedAudiobooksResponse{}
	_, err = s.layer.List(ctx, lookAudiobook.gvk, data.Query{Namespace: s.namespace}, func(o data.Object) error {
		var ab catalogv1.Audiobook
		if err := decodeObject(o, &ab); err != nil {
			return err
		}
		m := mapping.Audiobooks.Message(&ab)
		if ref := m.GetAuthor(); ref != "" && authors[ref] {
			return nil
		}
		name := ""
		if as := m.GetMetadata().GetAuthors(); len(as) > 0 {
			name = as[0].GetName()
		}
		if req.GetAuthor() != "" && name != req.GetAuthor() {
			return nil
		}
		ua, ok := byName[name]
		if !ok {
			ua = &pb.UnlinkedAuthor{Name: name}
			byName[name] = ua
			resp.Authors = append(resp.Authors, ua)
		}
		ua.Audiobooks = append(ua.Audiobooks, m)
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	slices.SortFunc(resp.Authors, func(a, b *pb.UnlinkedAuthor) int { return cmp.Compare(a.GetName(), b.GetName()) })
	for _, ua := range resp.Authors {
		slices.SortFunc(ua.Audiobooks, func(a, b *pb.Audiobook) int {
			return byRelease(a.GetMetadata().GetReleaseDate(), b.GetMetadata().GetReleaseDate(), a.GetMetadata().GetTitle(), b.GetMetadata().GetTitle(), a.GetId(), b.GetId())
		})
	}
	return resp, nil
}
