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
	"slices"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// libraryService is clustarr.v1.LibraryService: the library page's query
// (the stateless ui design, 2026-12-03). A tab's items are read whole --
// the custom resources from the manager's cache, never copied, the books
// and audiobooks from the store's rows -- each item's card built once per
// resource version (cardMemo), and the view's preset, conditions and sort
// applied to the cards here, so the ui holds and computes nothing over the
// library.
type libraryService struct {
	pb.UnimplementedLibraryServiceServer
	*Server
}

// maxLibraryPage bounds a page of cards: more than any tab holds, so a
// page asking for every card still gets them.
const maxLibraryPage = 20000

// QueryLibrary implements clustarr.v1.LibraryService.
func (s libraryService) QueryLibrary(ctx context.Context, req *pb.QueryLibraryRequest) (*pb.QueryLibraryResponse, error) {
	q, err := libraryQuery(req)
	if err != nil {
		return nil, err
	}
	var facets []cards.Field
	for _, key := range req.GetFacets() {
		f, ok := cards.LookupField(q.Tab, key)
		if !ok {
			return nil, status.Errorf(codes.InvalidArgument, "%q is no field of the %s tab", key, q.Tab)
		}
		facets = append(facets, f)
	}
	if req.GetPageSize() < 0 || req.GetPageSize() > maxLibraryPage {
		return nil, status.Errorf(codes.InvalidArgument, "page_size %d is out of range", req.GetPageSize())
	}
	all, err := s.tab(ctx, q.Tab)
	if err != nil {
		return nil, refusal(err)
	}
	q.Now = s.now()
	kept := cards.Arrange(all, q)
	resp := &pb.QueryLibraryResponse{Total: int32(len(all)), Kept: int32(len(kept))} //nolint:gosec // a tab's count
	if names := req.GetNames(); len(names) > 0 {
		byName := make(map[string]cards.LibraryItem, len(all))
		for _, li := range all {
			byName[li.Ref.Name] = li
		}
		for _, name := range names {
			if li, ok := byName[name]; ok {
				resp.Cards = append(resp.Cards, cards.Message(li))
			}
		}
	} else if size := int(req.GetPageSize()); size > 0 {
		from, err := libraryOffset(req.GetPageToken())
		if err != nil {
			return nil, err
		}
		from = min(from, len(kept))
		to := min(from+size, len(kept))
		for _, li := range kept[from:to] {
			resp.Cards = append(resp.Cards, cards.Message(li))
		}
		if to < len(kept) {
			resp.NextPageToken = "o" + strconv.Itoa(to)
		}
	}
	if req.GetIncludeManifest() {
		resp.Manifest = make([]*pb.LibraryManifestEntry, len(kept))
		for i, li := range kept {
			resp.Manifest[i] = &pb.LibraryManifestEntry{Name: li.Ref.Name, Kind: cards.KindEnum(li.Kind), Fingerprint: cards.Fingerprint(li)}
		}
	}
	if q.Sort == cards.SortTitle && !q.Desc {
		resp.Jumps = jumpsOf(kept)
	}
	for _, f := range facets {
		resp.Facets = append(resp.Facets, &pb.LibraryFacet{Field: f.Key, Values: f.FieldValues(all)})
	}
	return resp, nil
}

// libraryQuery is a request's view, every word checked against its tab.
func libraryQuery(req *pb.QueryLibraryRequest) (cards.LibraryQuery, error) {
	tab, ok := cards.ParseTab(req.GetTab())
	if !ok {
		return cards.LibraryQuery{}, status.Errorf(codes.InvalidArgument, "%q is no library tab", req.GetTab())
	}
	q := cards.LibraryQuery{Tab: tab, Sort: cards.SortTitle, Desc: req.GetDescending(), Filter: cards.FilterAll}
	if v := req.GetSort(); v != "" {
		if q.Sort, ok = cards.ParseLibrarySort(tab, v); !ok {
			return q, status.Errorf(codes.InvalidArgument, "%q is no sort of the %s tab", v, tab)
		}
	}
	if v := req.GetFilter(); v != "" {
		if q.Filter, ok = cards.ParseLibraryFilter(tab, v); !ok {
			return q, status.Errorf(codes.InvalidArgument, "%q is no filter of the %s tab", v, tab)
		}
	}
	for _, c := range req.GetConditions() {
		cond, ok := cards.NewCondition(tab, c.GetField(), cards.Op(c.GetOp()), c.GetValues())
		if !ok {
			return q, status.Errorf(codes.InvalidArgument, "%s %s %v is no condition of the %s tab", c.GetField(), c.GetOp(), c.GetValues(), tab)
		}
		q.Conditions = append(q.Conditions, cond)
	}
	return q, nil
}

// libraryOffset reads a page token: the number of cards before the page.
func libraryOffset(token string) (int, error) {
	if token == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimPrefix(token, "o"))
	if err != nil || n < 0 || !strings.HasPrefix(token, "o") {
		return 0, status.Error(codes.InvalidArgument, "the page token is not one this query answered")
	}
	return n, nil
}

// jumpsOf is the A-Z bar over kept, in title order: each letter a title
// files under, with its first card.
func jumpsOf(kept []cards.LibraryItem) []*pb.LibraryJump {
	var out []*pb.LibraryJump
	seen := map[string]bool{}
	for i, li := range kept {
		letter := cards.JumpLetter(li.Title)
		if seen[letter] {
			continue
		}
		seen[letter] = true
		out = append(out, &pb.LibraryJump{Letter: letter, Index: int32(i), Name: li.Ref.Name, Kind: cards.KindEnum(li.Kind)}) //nolint:gosec // a tab's index
	}
	return out
}

// tab is every card of tab, in title order (then name).
func (s libraryService) tab(ctx context.Context, tab cards.Tab) ([]cards.LibraryItem, error) {
	var out []cards.LibraryItem
	for _, k := range cardKinds {
		if !k.carded(tab) {
			continue
		}
		items, err := s.cards.of(ctx, s.Server, k)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	if tab == cards.TabTV || tab == cards.TabAnime {
		anime, err := s.animeRoots(ctx)
		if err != nil {
			return nil, err
		}
		// A series' tab is its root folder's, read now: a root folder made
		// an anime root moves its series without their changing.
		kept := out[:0]
		for _, li := range out {
			if anime[li.RootFolder] {
				li.Tab = cards.TabAnime
			}
			if li.Tab == tab {
				kept = append(kept, li)
			}
		}
		out = kept
	}
	cards.SortByTitle(out)
	return out, nil
}

// animeRoots are the root folders whose series are carded on Anime.
func (s libraryService) animeRoots(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	err := s.layer.Cached(ctx, rootFolderKind, s.namespace, func(o client.Object) error {
		if rf, ok := o.(*catalogv1.RootFolder); ok && rf.Spec.AnimeRoot() {
			out[rf.Name] = true
		}
		return nil
	})
	return out, err
}

var rootFolderKind = catalogv1.GroupVersion.WithKind("RootFolder")

// cardKind is a kind with a card: how its objects are read and built.
type cardKind struct {
	gvk  schema.GroupVersionKind
	tabs []cards.Tab
	// where narrows a library kind's rows: an author's book has no card.
	where []data.Match
	// object is a new object of the kind, to decode a row into.
	object func() client.Object
	// build is an object's card, false for an object that has none.
	build func(ns string, obj client.Object) (cards.LibraryItem, bool)
}

func (k cardKind) carded(tab cards.Tab) bool { return slices.Contains(k.tabs, tab) }

// objectOf makes new objects of one kind.
func objectOf[T any, PT interface {
	*T
	client.Object
}, M proto.Message](mapping.Kind[T, PT, M]) func() client.Object {
	return func() client.Object { return PT(new(T)) }
}

// cardOf adapts a builder of one kind's message.
func cardOf[T any, PT interface {
	*T
	client.Object
}, M proto.Message](kind mapping.Kind[T, PT, M], build func(ns string, m M) cards.LibraryItem,
) func(string, client.Object) (cards.LibraryItem, bool) {
	return func(ns string, obj client.Object) (cards.LibraryItem, bool) {
		o, ok := obj.(PT)
		if !ok {
			return cards.LibraryItem{}, false
		}
		return build(ns, kind.Message(o)), true
	}
}

// cardKinds are the kinds carded on the library's tabs. A series is built
// for TV; its tab is read from its root folder at each query.
var cardKinds = []cardKind{
	{gvk: mapping.Movies.GVK, object: objectOf(mapping.Movies), tabs: []cards.Tab{cards.TabMovies}, build: cardOf(mapping.Movies, cards.Movie)},
	{gvk: mapping.Shows.GVK, object: objectOf(mapping.Shows), tabs: []cards.Tab{cards.TabTV, cards.TabAnime}, build: cardOf(mapping.Shows, func(ns string, m *pb.Series) cards.LibraryItem {
		return cards.Series(ns, m, nil)
	})},
	{gvk: mapping.Artists.GVK, object: objectOf(mapping.Artists), tabs: []cards.Tab{cards.TabMusic}, build: cardOf(mapping.Artists, cards.Artist)},
	{gvk: mapping.Authors.GVK, object: objectOf(mapping.Authors), tabs: []cards.Tab{cards.TabBooks}, build: cardOf(mapping.Authors, cards.Author)},
	{
		gvk: mapping.Books.GVK, object: objectOf(mapping.Books), tabs: []cards.Tab{cards.TabBooks},
		where: []data.Match{{Path: "spec.authorRef", Values: []string{""}, OrAbsent: true}},
		build: func(ns string, obj client.Object) (cards.LibraryItem, bool) {
			b, ok := obj.(*catalogv1.Book)
			if !ok {
				return cards.LibraryItem{}, false
			}
			return cards.Book(ns, mapping.Books.Message(b))
		},
	},
	{gvk: mapping.Audiobooks.GVK, object: objectOf(mapping.Audiobooks), tabs: []cards.Tab{cards.TabAudiobooks}, build: cardOf(mapping.Audiobooks, cards.Audiobook)},
	{gvk: mapping.Comics.GVK, object: objectOf(mapping.Comics), tabs: []cards.Tab{cards.TabComics}, build: cardOf(mapping.Comics, cards.Comic)},
}

// cardMemo keeps each item's card by its resource version, so a query
// maps and builds only the items changed since the last one; a card whose
// item is gone is dropped at its kind's next read.
type cardMemo struct {
	mu     sync.Mutex
	byKind map[schema.GroupVersionKind]map[string]memoCard
}

type memoCard struct {
	version string
	item    cards.LibraryItem
	carded  bool
}

// of is every card of k's objects in the server's namespace.
func (m *cardMemo) of(ctx context.Context, s *Server, k cardKind) ([]cards.LibraryItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byKind == nil {
		m.byKind = map[schema.GroupVersionKind]map[string]memoCard{}
	}
	prev := m.byKind[k.gvk]
	next := make(map[string]memoCard, len(prev))
	var out []cards.LibraryItem
	keep := func(name, version string, decode func() (client.Object, error)) error {
		c, ok := prev[name]
		if !ok || version == "" || c.version != version {
			obj, err := decode()
			if err != nil {
				return err
			}
			c = memoCard{version: version}
			c.item, c.carded = k.build(s.namespace, obj)
		}
		next[name] = c
		if c.carded {
			out = append(out, c.item)
		}
		return nil
	}
	var err error
	if s.layer.InStore(k.gvk) {
		_, err = s.layer.List(ctx, k.gvk, data.Query{Namespace: s.namespace, Where: k.where}, func(o data.Object) error {
			return keep(o.Name, o.ResourceVersion, func() (client.Object, error) {
				obj := k.object()
				return obj, decodeObject(o, obj)
			})
		})
	} else {
		err = s.layer.Cached(ctx, k.gvk, s.namespace, func(o client.Object) error {
			return keep(o.GetName(), o.GetResourceVersion(), func() (client.Object, error) { return o, nil })
		})
	}
	if err != nil {
		return nil, err
	}
	m.byKind[k.gvk] = next
	return out, nil
}
