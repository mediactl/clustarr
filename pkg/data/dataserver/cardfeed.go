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
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// cardFeed is a library kind's cards in the server's namespace, kept by the
// kind's change feed (the data layer's Subscribe): the kind is read whole
// once, then each object is carded again as its change arrives, so a read
// of the library reads none of the kind's rows (owner, 2026-12-03, as
// Movie, Series, Artist, Author and Comic become rows, ADR-0030). A read
// waits until the cards are current to the kind's head -- what was written
// before it is shown -- and the kind is read whole again when the feed fell
// behind (data.ErrSlow), was trimmed past (data.ErrExpired) or ended.
type cardFeed struct {
	mu   sync.Mutex
	cond *sync.Cond
	// gen counts the whole reads; the follower of an older one changes
	// nothing.
	gen   int
	live  bool
	sub   *data.Subscription
	cards map[string]feedCard
	// applied is the kind's sequence the cards are current to.
	applied int64
}

type feedCard struct {
	seq    int64
	item   cards.LibraryItem
	carded bool
}

// feedLag is how long a read waits for the cards to reach the kind's head
// before it reads the kind whole. The layer's follower wakes at each write
// the manager commits, so the cards are a moment behind at most.
var feedLag = 2 * time.Second

func newCardFeed() *cardFeed {
	f := &cardFeed{}
	f.cond = sync.NewCond(&f.mu)
	return f
}

// of is every card of k's objects, current to the kind's head as it was
// when asked.
func (f *cardFeed) of(ctx context.Context, s *Server, k cardKind) ([]cards.LibraryItem, error) {
	head, err := s.layer.Head(ctx, k.gvk)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.live && f.applied < head && !f.await(ctx, head) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		logging.FromContext(ctx).WarnContext(ctx, "the library's cards did not reach the kind's head in time; reading the kind whole",
			"kind", k.gvk.Kind, "applied", f.applied, "head", head)
		f.end()
	}
	if !f.live {
		if err := f.start(ctx, s, k); err != nil {
			return nil, err
		}
	}
	out := make([]cards.LibraryItem, 0, len(f.cards))
	for _, c := range f.cards {
		if c.carded {
			out = append(out, c.item)
		}
	}
	return out, nil
}

// await waits, with f.mu held, until the cards reach head, feedLag passes,
// ctx ends or the feed ends; it reports whether they reached it.
func (f *cardFeed) await(ctx context.Context, head int64) bool {
	gen := f.gen
	wake := func() {
		f.mu.Lock()
		f.cond.Broadcast()
		f.mu.Unlock()
	}
	timer := time.AfterFunc(feedLag, wake)
	defer timer.Stop()
	stop := context.AfterFunc(ctx, wake)
	defer stop()
	deadline := time.Now().Add(feedLag)
	for f.live && f.gen == gen && f.applied < head && ctx.Err() == nil && time.Now().Before(deadline) {
		f.cond.Wait()
	}
	return f.live && f.gen == gen && f.applied >= head
}

// start reads the kind whole, with f.mu held, and follows its changes from
// before the read: a change the read already holds is passed by, by the
// object's version.
func (f *cardFeed) start(ctx context.Context, s *Server, k cardKind) error {
	sub, err := s.layer.Subscribe(ctx, []data.Selector{{GVK: k.gvk}})
	if err != nil {
		return err
	}
	read := map[string]feedCard{}
	meta, err := s.layer.List(ctx, k.gvk, data.Query{Namespace: s.namespace, Where: k.where}, func(o data.Object) error {
		c, err := feedCardOf(s, k, o)
		if err != nil {
			return err
		}
		read[o.Name] = c
		return nil
	})
	if err != nil {
		sub.Close()
		return err
	}
	applied, err := strconv.ParseInt(meta.ResourceVersion, 10, 64)
	if err != nil {
		sub.Close()
		return status.Errorf(codes.Internal, "the %s list's version %q: %v", k.gvk.Kind, meta.ResourceVersion, err)
	}
	f.gen++
	f.live, f.sub, f.cards, f.applied = true, sub, read, applied
	go f.follow(logging.Subsystem(context.Background(), "data.server"), s, k, sub, f.gen)
	return nil
}

// end stops following, with f.mu held: the next read reads the kind whole.
func (f *cardFeed) end() {
	if f.sub != nil {
		f.sub.Close()
	}
	f.gen++
	f.live, f.sub, f.cards = false, nil, nil
	f.cond.Broadcast()
}

// follow applies sub's changes to the cards of generation gen until the
// subscription ends. Every change, of any namespace, moves the cards'
// sequence on; a change of the server's namespace cards its object again,
// or drops it when it is deleted.
func (f *cardFeed) follow(ctx context.Context, s *Server, k cardKind, sub *data.Subscription, gen int) {
	for ev := range sub.Events() {
		seq, err := strconv.ParseInt(ev.Object.ResourceVersion, 10, 64)
		mine := ev.Object.Namespace == s.namespace
		var c feedCard
		held := false
		if err == nil && mine && ev.Type != data.Deleted {
			// The card is the build's to decline: the kind's match only
			// spares the whole read the objects with none (an author's book).
			c, err = feedCardOf(s, k, ev.Object)
			held = err == nil
		}
		f.mu.Lock()
		if f.gen != gen {
			f.mu.Unlock()
			return
		}
		if err != nil {
			// A change the cards cannot take: they are read whole again.
			logging.FromContext(ctx).WarnContext(ctx, "a change of the library's cards could not be applied; reading the kind whole at the next read",
				"kind", k.gvk.Kind, "name", ev.Object.Name, "err", err)
			f.end()
			f.mu.Unlock()
			return
		}
		if mine {
			if cur, ok := f.cards[ev.Object.Name]; !ok || cur.seq < seq {
				if held {
					f.cards[ev.Object.Name] = c
				} else {
					delete(f.cards, ev.Object.Name)
				}
			}
		}
		if seq > f.applied {
			f.applied = seq
		}
		f.cond.Broadcast()
		f.mu.Unlock()
	}
	f.mu.Lock()
	if f.gen == gen {
		f.end()
	}
	f.mu.Unlock()
}

// feedCardOf is a row's card.
func feedCardOf(s *Server, k cardKind, o data.Object) (feedCard, error) {
	seq, err := strconv.ParseInt(o.ResourceVersion, 10, 64)
	if err != nil {
		return feedCard{}, status.Errorf(codes.Internal, "%s %s's version %q: %v", k.gvk.Kind, o.Name, o.ResourceVersion, err)
	}
	obj := k.object()
	if err := decodeObject(o, obj); err != nil {
		return feedCard{}, err
	}
	c := feedCard{seq: seq}
	c.item, c.carded = k.build(s.namespace, obj)
	return c, nil
}
