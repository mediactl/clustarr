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

// Package mirror keeps the ui's copy of the data service's objects of the
// kinds it is given (ADR-0028, the design's §6 item 4): each kind listed
// once, then followed by one watch, so the pages that need the whole
// catalogue -- the library, activity, the dashboard -- are computed in the
// ui from the messages it holds, and the manager only lists once and
// streams the changes. Where no watch can be had, a [Mirror.Refresh] lists
// every kind again.
package mirror

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// page is how many objects one list call asks for: the most the service
// answers.
const page = 500

// Kind is one kind a mirror holds: what a watch names it, and its list.
type Kind struct {
	Resource pb.ResourceKind
	// list reads one page of the kind after token: the page's messages and
	// the next token, "" after the last.
	list func(ctx context.Context, c *dataclient.Client, token string) ([]proto.Message, string, error)
}

// kindOf is a Kind over one of the service's list calls.
func kindOf[Req any, Resp interface{ GetNextPageToken() string }, T proto.Message](
	resource pb.ResourceKind,
	call func(c *dataclient.Client) func(context.Context, Req, ...grpc.CallOption) (Resp, error),
	request func(token string) Req,
	items func(Resp) []T,
) Kind {
	return Kind{Resource: resource, list: func(ctx context.Context, c *dataclient.Client, token string) ([]proto.Message, string, error) {
		resp, err := call(c)(ctx, request(token))
		if err != nil {
			return nil, "", err
		}
		got := items(resp)
		out := make([]proto.Message, len(got))
		for i, m := range got {
			out[i] = m
		}
		return out, resp.GetNextPageToken(), nil
	}}
}

// The kinds the ui's pages are computed from.
var (
	Movies = kindOf(pb.ResourceKind_RESOURCE_KIND_MOVIE,
		func(c *dataclient.Client) func(context.Context, *pb.ListMoviesRequest, ...grpc.CallOption) (*pb.ListMoviesResponse, error) {
			return c.Movies.ListMovies
		},
		func(t string) *pb.ListMoviesRequest { return &pb.ListMoviesRequest{PageSize: page, PageToken: t} },
		(*pb.ListMoviesResponse).GetMovies)
	Series = kindOf(pb.ResourceKind_RESOURCE_KIND_SERIES,
		func(c *dataclient.Client) func(context.Context, *pb.ListSeriesRequest, ...grpc.CallOption) (*pb.ListSeriesResponse, error) {
			return c.Series.ListSeries
		},
		func(t string) *pb.ListSeriesRequest { return &pb.ListSeriesRequest{PageSize: page, PageToken: t} },
		(*pb.ListSeriesResponse).GetSeries)
	Episodes = kindOf(pb.ResourceKind_RESOURCE_KIND_EPISODE,
		func(c *dataclient.Client) func(context.Context, *pb.ListEpisodesRequest, ...grpc.CallOption) (*pb.ListEpisodesResponse, error) {
			return c.Series.ListEpisodes
		},
		func(t string) *pb.ListEpisodesRequest { return &pb.ListEpisodesRequest{PageSize: page, PageToken: t} },
		(*pb.ListEpisodesResponse).GetEpisodes)
	Artists = kindOf(pb.ResourceKind_RESOURCE_KIND_ARTIST,
		func(c *dataclient.Client) func(context.Context, *pb.ListArtistsRequest, ...grpc.CallOption) (*pb.ListArtistsResponse, error) {
			return c.Artists.ListArtists
		},
		func(t string) *pb.ListArtistsRequest { return &pb.ListArtistsRequest{PageSize: page, PageToken: t} },
		(*pb.ListArtistsResponse).GetArtists)
	Albums = kindOf(pb.ResourceKind_RESOURCE_KIND_ALBUM,
		func(c *dataclient.Client) func(context.Context, *pb.ListAlbumsRequest, ...grpc.CallOption) (*pb.ListAlbumsResponse, error) {
			return c.Albums.ListAlbums
		},
		func(t string) *pb.ListAlbumsRequest { return &pb.ListAlbumsRequest{PageSize: page, PageToken: t} },
		(*pb.ListAlbumsResponse).GetAlbums)
	Authors = kindOf(pb.ResourceKind_RESOURCE_KIND_AUTHOR,
		func(c *dataclient.Client) func(context.Context, *pb.ListAuthorsRequest, ...grpc.CallOption) (*pb.ListAuthorsResponse, error) {
			return c.Authors.ListAuthors
		},
		func(t string) *pb.ListAuthorsRequest { return &pb.ListAuthorsRequest{PageSize: page, PageToken: t} },
		(*pb.ListAuthorsResponse).GetAuthors)
	Books = kindOf(pb.ResourceKind_RESOURCE_KIND_BOOK,
		func(c *dataclient.Client) func(context.Context, *pb.ListBooksRequest, ...grpc.CallOption) (*pb.ListBooksResponse, error) {
			return c.Books.ListBooks
		},
		func(t string) *pb.ListBooksRequest { return &pb.ListBooksRequest{PageSize: page, PageToken: t} },
		(*pb.ListBooksResponse).GetBooks)
	Audiobooks = kindOf(pb.ResourceKind_RESOURCE_KIND_AUDIOBOOK,
		func(c *dataclient.Client) func(context.Context, *pb.ListAudiobooksRequest, ...grpc.CallOption) (*pb.ListAudiobooksResponse, error) {
			return c.Audiobooks.ListAudiobooks
		},
		func(t string) *pb.ListAudiobooksRequest {
			return &pb.ListAudiobooksRequest{PageSize: page, PageToken: t}
		},
		(*pb.ListAudiobooksResponse).GetAudiobooks)
	Comics = kindOf(pb.ResourceKind_RESOURCE_KIND_COMIC,
		func(c *dataclient.Client) func(context.Context, *pb.ListComicsRequest, ...grpc.CallOption) (*pb.ListComicsResponse, error) {
			return c.Comics.ListComics
		},
		func(t string) *pb.ListComicsRequest { return &pb.ListComicsRequest{PageSize: page, PageToken: t} },
		(*pb.ListComicsResponse).GetComics)
	Issues = kindOf(pb.ResourceKind_RESOURCE_KIND_ISSUE,
		func(c *dataclient.Client) func(context.Context, *pb.ListIssuesRequest, ...grpc.CallOption) (*pb.ListIssuesResponse, error) {
			return c.Issues.ListIssues
		},
		func(t string) *pb.ListIssuesRequest { return &pb.ListIssuesRequest{PageSize: page, PageToken: t} },
		(*pb.ListIssuesResponse).GetIssues)
	Files = kindOf(pb.ResourceKind_RESOURCE_KIND_FILE,
		func(c *dataclient.Client) func(context.Context, *pb.ListFilesRequest, ...grpc.CallOption) (*pb.ListFilesResponse, error) {
			return c.Files.ListFiles
		},
		func(t string) *pb.ListFilesRequest { return &pb.ListFilesRequest{PageSize: page, PageToken: t} },
		(*pb.ListFilesResponse).GetFiles)
	Searches = kindOf(pb.ResourceKind_RESOURCE_KIND_SEARCH,
		func(c *dataclient.Client) func(context.Context, *pb.ListSearchesRequest, ...grpc.CallOption) (*pb.ListSearchesResponse, error) {
			return c.Searches.ListSearches
		},
		func(t string) *pb.ListSearchesRequest { return &pb.ListSearchesRequest{PageSize: page, PageToken: t} },
		(*pb.ListSearchesResponse).GetSearches)
	LibraryScans = kindOf(pb.ResourceKind_RESOURCE_KIND_LIBRARY_SCAN,
		func(c *dataclient.Client) func(context.Context, *pb.ListLibraryScansRequest, ...grpc.CallOption) (*pb.ListLibraryScansResponse, error) {
			return c.LibraryScans.ListLibraryScans
		},
		func(t string) *pb.ListLibraryScansRequest {
			return &pb.ListLibraryScansRequest{PageSize: page, PageToken: t}
		},
		(*pb.ListLibraryScansResponse).GetLibraryScans)
	ImportLists = kindOf(pb.ResourceKind_RESOURCE_KIND_IMPORT_LIST,
		func(c *dataclient.Client) func(context.Context, *pb.ListImportListsRequest, ...grpc.CallOption) (*pb.ListImportListsResponse, error) {
			return c.ImportLists.ListImportLists
		},
		func(t string) *pb.ListImportListsRequest {
			return &pb.ListImportListsRequest{PageSize: page, PageToken: t}
		},
		(*pb.ListImportListsResponse).GetImportLists)
	RootFolders = kindOf(pb.ResourceKind_RESOURCE_KIND_ROOT_FOLDER,
		func(c *dataclient.Client) func(context.Context, *pb.ListRootFoldersRequest, ...grpc.CallOption) (*pb.ListRootFoldersResponse, error) {
			return c.RootFolders.ListRootFolders
		},
		func(t string) *pb.ListRootFoldersRequest {
			return &pb.ListRootFoldersRequest{PageSize: page, PageToken: t}
		},
		(*pb.ListRootFoldersResponse).GetRootFolders)
)

// Mirror holds the objects of its kinds as the data service last said
// them, by kind and id. A message it holds is never changed: a change
// replaces it, so a caller may keep what it read.
type Mirror struct {
	c        *dataclient.Client
	kinds    []Kind
	onChange func()

	// watched is set while the watch is in place and every kind has been
	// listed after it: from then on the mirror follows every change, and
	// is unset when the watch ends.
	watched atomic.Bool
	// listed is set once every kind has been listed.
	listed atomic.Bool
	// following is set while Run keeps the mirror, unless the service
	// refused its watch: the mirror lists, and a reader that would list
	// too waits for it instead (one copy of the library decoded at a time,
	// and one listing asked of the manager). refused is set while the
	// service refuses the watch: a reader then lists for itself.
	following, refused atomic.Bool

	mu   sync.RWMutex
	objs map[pb.ResourceKind]map[string]proto.Message
	// sorted is a kind's objects in id order, built by the first All after
	// the kind last changed and dropped by its next change. A projection
	// round reads every kind, and most kinds have not changed since the
	// last round. On talos (2026-12-03) re-sorting every kind on every
	// call, comparing ids through reflection, was a third of the ui's CPU.
	sorted map[pb.ResourceKind][]proto.Message
}

// New is a mirror of kinds over c; onChange, which may be nil, is called
// after every change it applies (an event, or a whole list). Nothing is
// read until [Mirror.Run] or [Mirror.Refresh].
func New(c *dataclient.Client, onChange func(), kinds ...Kind) *Mirror {
	if onChange == nil {
		onChange = func() {}
	}
	return &Mirror{
		c: c, kinds: kinds, onChange: onChange,
		objs:   map[pb.ResourceKind]map[string]proto.Message{},
		sorted: map[pb.ResourceKind][]proto.Message{},
	}
}

// Watched reports whether the mirror follows every change: its watch in
// place and every kind listed after it.
func (m *Mirror) Watched() bool { return m.watched.Load() }

// Listed reports whether every kind has been listed once.
func (m *Mirror) Listed() bool { return m.listed.Load() }

// Following reports whether the mirror is kept by its watch -- being set
// up, listing under it, followed, or opened again after it ended -- rather
// than read by a reader's own Refresh: Run keeps it and the service has not
// refused the watch.
func (m *Mirror) Following() bool { return m.following.Load() && !m.refused.Load() }

// Start marks the mirror followed and runs [Mirror.Run] until ctx ends, so a
// reader asking [Mirror.Following] the moment Start returns is answered as
// Run will.
func (m *Mirror) Start(ctx context.Context) {
	if m.c == nil {
		return
	}
	m.following.Store(true)
	go func() { _ = m.Run(ctx) }()
}

// Run keeps the mirror until ctx ends: it opens the watch, lists every
// kind, then applies each change the watch sends; when the watch ends --
// the service away, the watch fallen behind -- it starts again after a
// pause. A nil client runs nothing.
func (m *Mirror) Run(ctx context.Context) error {
	if m.c == nil {
		<-ctx.Done()
		return nil
	}
	ctx = logging.Subsystem(ctx, "ui.mirror")
	m.following.Store(true)
	defer m.following.Store(false)
	pause := time.Second
	for {
		err := m.follow(ctx)
		m.watched.Store(false)
		m.refused.Store(errors.Is(err, errNoHeader))
		if ctx.Err() != nil {
			return nil
		}
		logging.FromContext(ctx).Warn("the data service's watch ended; following again", "err", err, "after", pause)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
		pause = min(2*pause, 30*time.Second)
	}
}

// follow opens the watch, lists every kind once it is in place, and
// applies its changes until it ends.
func (m *Mirror) follow(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sels := make([]*pb.WatchSelector, len(m.kinds))
	for i, k := range m.kinds {
		sels[i] = &pb.WatchSelector{Kind: k.Resource}
	}
	stream, err := m.c.Events.Watch(ctx, &pb.WatchRequest{Selectors: sels})
	if err != nil {
		return err
	}
	// The header says the watch is in place: what is read after it is no
	// older than what the watch sends. A stream that ends with no header --
	// the service refused the watch -- says why in its status.
	md, err := stream.Header()
	if err != nil {
		return err
	}
	if md == nil {
		if _, err := stream.Recv(); err != nil {
			return fmt.Errorf("%w: %w", errNoHeader, err)
		}
		return errNoHeader
	}
	// The events are taken off the stream while the kinds are listed, so
	// the service is not held up; they are applied after the list.
	events := make(chan *pb.Event, 1024)
	ended := make(chan error, 1)
	go func() {
		defer close(events)
		for {
			ev, err := stream.Recv()
			if err != nil {
				ended <- err
				return
			}
			select {
			case events <- ev:
			case <-ctx.Done():
				ended <- ctx.Err()
				return
			}
		}
	}()
	if err := m.Refresh(ctx); err != nil {
		return err
	}
	m.refused.Store(false)
	m.watched.Store(true)
	for ev := range events {
		m.apply(ev)
		m.onChange()
	}
	return <-ended
}

// Refresh lists every kind and holds what the lists say in place of what
// it held.
func (m *Mirror) Refresh(ctx context.Context) error {
	if m.c == nil {
		return ErrNoClient
	}
	fresh := make(map[pb.ResourceKind]map[string]proto.Message, len(m.kinds))
	for _, k := range m.kinds {
		byID := map[string]proto.Message{}
		token := ""
		for {
			got, next, err := k.list(ctx, m.c, token)
			if err != nil {
				return fmt.Errorf("mirror: list %s: %w", k.Resource, err)
			}
			for _, msg := range got {
				byID[idOf(msg)] = msg
			}
			if token = next; token == "" {
				break
			}
		}
		fresh[k.Resource] = byID
	}
	m.mu.Lock()
	m.objs = fresh
	m.sorted = map[pb.ResourceKind][]proto.Message{}
	m.mu.Unlock()
	m.listed.Store(true)
	m.onChange()
	return nil
}

// apply holds one event's object, or lets it go for a deletion.
func (m *Mirror) apply(ev *pb.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sorted, ev.GetKind())
	byID := m.objs[ev.GetKind()]
	if byID == nil {
		byID = map[string]proto.Message{}
		m.objs[ev.GetKind()] = byID
	}
	if ev.GetType() == pb.EventType_EVENT_TYPE_DELETED {
		delete(byID, ev.GetId())
		return
	}
	if msg := objectOf(ev); msg != nil {
		byID[ev.GetId()] = msg
	}
}

// objectOf is the object an event carries.
func objectOf(ev *pb.Event) proto.Message {
	r := ev.ProtoReflect()
	fd := r.WhichOneof(r.Descriptor().Oneofs().ByName("object"))
	if fd == nil {
		return nil
	}
	return r.Get(fd).Message().Interface()
}

// idOf is a message's id.
func idOf(msg proto.Message) string {
	r := msg.ProtoReflect()
	if fd := r.Descriptor().Fields().ByName("id"); fd != nil && fd.Kind() == protoreflect.StringKind {
		return r.Get(fd).String()
	}
	return ""
}

// All is every object of kind k the mirror holds, by id. A message of
// another type than T is passed over.
func All[T proto.Message](m *Mirror, k Kind) []T {
	msgs := m.inOrder(k.Resource)
	out := make([]T, 0, len(msgs))
	for _, msg := range msgs {
		if t, ok := msg.(T); ok {
			out = append(out, t)
		}
	}
	return out
}

// inOrder is kind r's objects in id order: the slice the last call built,
// unless the kind changed since. The ids are the keys the objects are held
// under (idOf at a list, the event's id at a change), so no message is read
// to sort them. The slice is shared: callers copy, never write it.
func (m *Mirror) inOrder(r pb.ResourceKind) []proto.Message {
	m.mu.RLock()
	msgs, ok := m.sorted[r]
	m.mu.RUnlock()
	if ok {
		return msgs
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if msgs, ok := m.sorted[r]; ok {
		return msgs
	}
	byID := m.objs[r]
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	msgs = make([]proto.Message, len(ids))
	for i, id := range ids {
		msgs[i] = byID[id]
	}
	m.sorted[r] = msgs
	return msgs
}

// Get is the object of kind k with id, and false when the mirror holds
// none.
func Get[T proto.Message](m *Mirror, k Kind, id string) (T, bool) {
	m.mu.RLock()
	msg, ok := m.objs[k.Resource][id]
	m.mu.RUnlock()
	t, isT := msg.(T)
	return t, ok && isT
}

// errNoHeader is a watch that sent an event before it said it was in
// place, which the service never does.
var errNoHeader = errors.New("mirror: the watch sent no header")

// ErrNoClient is a refresh of a mirror with no client.
var ErrNoClient = errors.New("mirror: no data service")
