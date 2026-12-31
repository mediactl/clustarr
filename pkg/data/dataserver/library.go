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
	"time"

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
	"github.com/mediactl/clustarr/pkg/events"
	eventschema "github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/recommend"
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

// tab is the cards tab shows, in title order (then name): every item of
// the tab but those filed under another's card (cards.Filed).
func (s libraryService) tab(ctx context.Context, tab cards.Tab) ([]cards.LibraryItem, error) {
	all, err := s.every(ctx, tab)
	if err != nil {
		return nil, err
	}
	return cards.Filed(all), nil
}

// every is every item of tab as its card, in title order (then name),
// those the tab files under another's card among them: what an item's own
// page and the in-library answer read.
func (s libraryService) every(ctx context.Context, tab cards.Tab) ([]cards.LibraryItem, error) {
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
	if tab == cards.TabBooks || tab == cards.TabAudiobooks {
		audio, err := s.roots(ctx, func(rf *catalogv1.RootFolder) bool { return rf.Spec.Kind == catalogv1.RootFolderKindAudiobook })
		if err != nil {
			return nil, err
		}
		// An author's tab is its root folder's too (2026-12-13): the
		// author of an audiobook root is the audiobooks' artist, whose
		// card holds them (cards.Filed), and an author of books stays
		// with the books.
		kept := out[:0]
		for _, li := range out {
			if li.Kind == mediakind.Author && audio[li.RootFolder] {
				li.Tab = cards.TabAudiobooks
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
	return s.roots(ctx, func(rf *catalogv1.RootFolder) bool { return rf.Spec.AnimeRoot() })
}

// roots are the names of the root folders is picks.
func (s libraryService) roots(ctx context.Context, is func(*catalogv1.RootFolder) bool) (map[string]bool, error) {
	out := map[string]bool{}
	err := s.layer.Cached(ctx, rootFolderKind, s.namespace, func(o client.Object) error {
		if rf, ok := o.(*catalogv1.RootFolder); ok && is(rf) {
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
	{gvk: mapping.Authors.GVK, object: objectOf(mapping.Authors), tabs: []cards.Tab{cards.TabBooks, cards.TabAudiobooks}, build: cardOf(mapping.Authors, cards.Author)},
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
	// feeds are the library kinds' cards, kept by their change feeds
	// (cardFeed): a read of one reads none of its rows.
	feeds map[schema.GroupVersionKind]*cardFeed
}

type memoCard struct {
	version string
	item    cards.LibraryItem
	carded  bool
}

// of is every card of k's objects in the server's namespace: a library
// kind's from its feed-kept cards, a custom resource's from the manager's
// cache, built again for what changed since the last read.
func (m *cardMemo) of(ctx context.Context, s *Server, k cardKind) ([]cards.LibraryItem, error) {
	if s.layer.InStore(k.gvk) {
		m.mu.Lock()
		if m.feeds == nil {
			m.feeds = map[schema.GroupVersionKind]*cardFeed{}
		}
		f := m.feeds[k.gvk]
		if f == nil {
			f = newCardFeed()
			m.feeds[k.gvk] = f
		}
		m.mu.Unlock()
		return f.of(ctx, s, k)
	}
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
	if err := s.eachItem(ctx, k.gvk, k.object, itemRead{where: k.where}, keep); err != nil {
		return nil, err
	}
	m.byKind[k.gvk] = next
	return out, nil
}

// tabsOf are the tabs an item of kind may be carded on: a series' are TV
// and Anime, by its root folder.
func tabsOf(kind pb.MediaKind) []cards.Tab {
	switch kind {
	case pb.MediaKind_MEDIA_KIND_MOVIE:
		return []cards.Tab{cards.TabMovies}
	case pb.MediaKind_MEDIA_KIND_SERIES:
		return []cards.Tab{cards.TabTV, cards.TabAnime}
	case pb.MediaKind_MEDIA_KIND_ARTIST:
		return []cards.Tab{cards.TabMusic}
	case pb.MediaKind_MEDIA_KIND_AUTHOR:
		return []cards.Tab{cards.TabBooks, cards.TabAudiobooks}
	case pb.MediaKind_MEDIA_KIND_BOOK:
		return []cards.Tab{cards.TabBooks}
	case pb.MediaKind_MEDIA_KIND_AUDIOBOOK:
		return []cards.Tab{cards.TabAudiobooks}
	case pb.MediaKind_MEDIA_KIND_COMIC:
		return []cards.Tab{cards.TabComics}
	}
	return nil
}

// GetLibraryItems implements clustarr.v1.LibraryService.
func (s libraryService) GetLibraryItems(ctx context.Context, req *pb.GetLibraryItemsRequest) (*pb.GetLibraryItemsResponse, error) {
	if req.GetNeighbours() && len(req.GetItems()) != 1 {
		return nil, status.Error(codes.InvalidArgument, "neighbours are asked of one item")
	}
	// An item is read among every item of its tab; its neighbours are the
	// cards beside its own, and an item filed under another's card has
	// none.
	read := map[cards.Tab][]cards.LibraryItem{}
	resp := &pb.GetLibraryItemsResponse{}
	for _, ref := range req.GetItems() {
		tabs := tabsOf(ref.GetKind())
		if len(tabs) == 0 {
			return nil, status.Errorf(codes.InvalidArgument, "a %s has no card", ref.GetKind())
		}
		kind := cards.KindOf(ref.GetKind())
		for _, tab := range tabs {
			items, ok := read[tab]
			if !ok {
				var err error
				if items, err = s.every(ctx, tab); err != nil {
					return nil, refusal(err)
				}
				read[tab] = items
			}
			is := func(li cards.LibraryItem) bool { return li.Kind == kind && li.Ref.Name == ref.GetName() }
			i := slices.IndexFunc(items, is)
			if i < 0 {
				continue
			}
			resp.Items = append(resp.Items, cards.ItemMessage(items[i]))
			if req.GetNeighbours() {
				shown := cards.Filed(items)
				if i := slices.IndexFunc(shown, is); i >= 0 {
					if i > 0 {
						resp.Previous = &pb.LibraryItemRef{Kind: cards.KindEnum(shown[i-1].Kind), Name: shown[i-1].Ref.Name}
					}
					if i+1 < len(shown) {
						resp.Next = &pb.LibraryItemRef{Kind: cards.KindEnum(shown[i+1].Kind), Name: shown[i+1].Ref.Name}
					}
				}
			}
			break
		}
	}
	return resp, nil
}

// CountLibrary implements clustarr.v1.LibraryService.
func (s libraryService) CountLibrary(ctx context.Context, _ *pb.CountLibraryRequest) (*pb.CountLibraryResponse, error) {
	resp := &pb.CountLibraryResponse{Tabs: map[string]int32{}}
	for _, tab := range cards.Tabs() {
		items, err := s.tab(ctx, tab)
		if err != nil {
			return nil, refusal(err)
		}
		resp.Tabs[string(tab)] = int32(len(items)) //nolint:gosec // a tab's count
	}
	return resp, nil
}

// InLibrary implements clustarr.v1.LibraryService.
func (s libraryService) InLibrary(ctx context.Context, req *pb.InLibraryRequest) (*pb.InLibraryResponse, error) {
	tabs := tabsOf(req.GetKind())
	if len(tabs) == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "a %s has no card", req.GetKind())
	}
	want := map[string]bool{}
	for _, id := range req.GetProviderIds() {
		want[id] = true
	}
	kind := cards.KindOf(req.GetKind())
	resp := &pb.InLibraryResponse{Items: map[string]string{}}
	for _, tab := range tabs {
		// Every item: one filed under another's card is in the library.
		items, err := s.every(ctx, tab)
		if err != nil {
			return nil, refusal(err)
		}
		for _, li := range items {
			if li.Kind == kind && li.ProviderID != "" && want[li.ProviderID] {
				resp.Items[li.ProviderID] = li.Ref.Name
			}
		}
	}
	return resp, nil
}

// findLimit is a find's limit when the request names none.
const findLimit = 20

// FindLibrary implements clustarr.v1.LibraryService.
func (s libraryService) FindLibrary(ctx context.Context, req *pb.FindLibraryRequest) (*pb.FindLibraryResponse, error) {
	tabs := cards.Tabs()
	if req.GetTab() != "" {
		tab, ok := cards.ParseTab(req.GetTab())
		if !ok {
			return nil, status.Errorf(codes.InvalidArgument, "%q is no library tab", req.GetTab())
		}
		tabs = []cards.Tab{tab}
	}
	limit := int(req.GetLimit())
	if limit <= 0 {
		limit = findLimit
	}
	var kinds []mediakind.Kind
	for _, k := range req.GetKinds() {
		kinds = append(kinds, cards.KindOf(k))
	}
	var pool []cards.LibraryItem
	// The items as they are, by kind and name: what is answered, an
	// unmonitored one as unmonitored though it was found.
	as := map[string]cards.LibraryItem{}
	for _, tab := range tabs {
		// Every item: an audiobook is found by its title though its
		// author's card holds it.
		items, err := s.every(ctx, tab)
		if err != nil {
			return nil, refusal(err)
		}
		for _, li := range items {
			if len(kinds) > 0 && !slices.Contains(kinds, li.Kind) {
				continue
			}
			as[string(li.Kind)+"/"+li.Ref.Name] = li
			if req.GetUnmonitored() {
				// Find answers monitored items only; asked for every one,
				// each is found as if it were.
				li.Monitored = true
			}
			pool = append(pool, li)
		}
	}
	resp := &pb.FindLibraryResponse{}
	for _, li := range cards.Find(pool, req.GetQuery(), limit) {
		resp.Items = append(resp.Items, cards.ItemMessage(as[string(li.Kind)+"/"+li.Ref.Name]))
	}
	return resp, nil
}

const (
	// describeLimit is a description's limit when the request names none, and
	// describeMost the most.
	describeLimit = 10
	describeMost  = 50
	// describeAsk is how many more titles than the limit are asked of the
	// agent, which knows no tab: anime and other series are one kind to it.
	describeAsk = 4
	// describeWait is the longest a description waits for the agent.
	describeWait = time.Second
)

// DescribeLibrary implements clustarr.v1.LibraryService. The description is a
// person's text: no log line or error repeats it.
func (s libraryService) DescribeLibrary(ctx context.Context, req *pb.DescribeLibraryRequest) (*pb.DescribeLibraryResponse, error) {
	limit := int(req.GetLimit())
	if limit <= 0 {
		limit = describeLimit
	}
	limit = min(limit, describeMost)
	ask := eventschema.RecommendSearchRequest{Query: strings.TrimSpace(req.GetDescription()), Limit: limit}
	tabs := []cards.Tab{cards.TabMovies, cards.TabTV, cards.TabAnime}
	if req.GetTab() != "" {
		tab, ok := cards.ParseTab(req.GetTab())
		if !ok {
			return nil, status.Errorf(codes.InvalidArgument, "%q is no library tab", req.GetTab())
		}
		if !slices.Contains(tabs, tab) {
			return &pb.DescribeLibraryResponse{}, nil
		}
		tabs, ask.Kind = []cards.Tab{tab}, recommend.KindMovie
		if tab != cards.TabMovies {
			ask.Kind, ask.Limit = recommend.KindSeries, describeAsk*limit
		}
	}
	if ask.Query == "" {
		return &pb.DescribeLibraryResponse{}, nil
	}
	if s.recommend == nil || s.recommend.Search == nil {
		return nil, status.Error(codes.Unavailable, "descriptions are not answered here")
	}
	wait, cancel := context.WithTimeout(ctx, describeWait)
	defer cancel()
	var found eventschema.RecommendSearchResponse
	if err := s.recommend.Search.Request(wait, events.RPCRecommendSearch, ask, &found); err != nil {
		return nil, status.Errorf(codes.Unavailable, "the recommend agent did not answer: %s", events.ClassifyRequestError(err).Reason())
	}
	held := map[string]cards.LibraryItem{}
	for _, tab := range tabs {
		items, err := s.every(ctx, tab)
		if err != nil {
			return nil, refusal(err)
		}
		for _, li := range items {
			held[string(li.Kind)+"/"+li.Ref.Name] = li
		}
	}
	resp := &pb.DescribeLibraryResponse{}
	for _, t := range found.Titles {
		if li, ok := held[string(t.Kind)+"/"+t.Name]; ok && len(resp.Items) < limit {
			resp.Items = append(resp.Items, cards.ItemMessage(li))
		}
	}
	return resp, nil
}
