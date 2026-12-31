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

package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// artEvent is one SSE art event (artwork design §B.8 as amended 2026-10-07,
// step 4; owner decision (b)): the image key "<kind>/<uid>/<type>" now
// serves digest V, so ui/assets/js/art.js points every img[data-art=Key] at
// /art/<Key>?v=<V>.
type artEvent struct {
	Key string `json:"key"`
	V   string `json:"v"`
}

// artWatchRetry is the pause before a stream's artwork watch that ended is
// opened again.
const artWatchRetry = 2 * time.Second

// watchArt follows a Watch of the artwork store's changes for one SSE
// stream until ctx ends, and answers the events for the images wants names
// -- the stream's page's own keys (the stateless ui design, phase 5). The
// watch is opened before watchArt returns, so a change made once the caller
// holds its response is on the channel. A change of one of those images'
// objects costs Info reads of the digest /art now serves -- the overlay if
// present, else the original -- and an event only when that digest is not
// the one last sent. Nothing is kept beyond the stream's own set of
// last-sent digests: no index, and no copy shared between streams. A change
// no key of the stream names is dropped before any read. A watch that ends
// is opened again after a pause.
//
// A nil Options.Artwork answers a channel that never delivers.
func (s *Server) watchArt(ctx context.Context, wants func(key string) bool) <-chan artEvent {
	if s.opts.Artwork == nil {
		return nil
	}
	out := make(chan artEvent, 16)
	changes, err := s.opts.Artwork.Watch(ctx, events.WatchUpdatesOnly())
	if err != nil {
		logging.FromContext(ctx).Warn("watch the artwork store", "err", err)
		changes = nil
	}
	go func() {
		last := map[string]string{}
		for {
			if changes == nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(artWatchRetry):
				}
				if changes, err = s.opts.Artwork.Watch(ctx, events.WatchUpdatesOnly()); err != nil {
					changes = nil
					continue
				}
			}
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-changes:
				if !ok {
					changes = nil
					continue
				}
				if ev.Synced {
					continue
				}
				e, send := s.artChanged(ctx, ev, wants, last)
				if !send {
					continue
				}
				select {
				case out <- e:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out
}

// artChanged turns one change of the store into the event it owes the
// stream, if it owes one, and updates last.
func (s *Server) artChanged(ctx context.Context, ev events.ObjectEvent, wants func(string) bool, last map[string]string) (artEvent, bool) {
	kind, uid, t, variant, ok := parseArtName(ev.Info.Name)
	if !ok {
		return artEvent{}, false
	}
	key := string(kind) + "/" + uid + "/" + t
	if !wants(key) {
		return artEvent{}, false
	}
	served, hidden := "", false
	switch {
	case variant == events.ArtworkVariantOverlay && !ev.Deleted:
		// The overlay /art serves is the one this change wrote.
		served = ev.Info.Digest
	default:
		if overlaid(kind, t) {
			info, err := s.opts.Artwork.Info(ctx, events.ArtworkKeyOf(string(kind), uid, t, events.ArtworkVariantOverlay))
			if err == nil {
				served, hidden = info.Digest, variant == events.ArtworkVariantOriginal
			} else if !errors.Is(err, events.ErrObjectNotFound) {
				return artEvent{}, false
			}
		}
		if served == "" {
			info, err := s.opts.Artwork.Info(ctx, events.ArtworkKeyOf(string(kind), uid, t, events.ArtworkVariantOriginal))
			if err != nil {
				delete(last, key)
				return artEvent{}, false // nothing to point an img at: the next render shows the placeholder
			}
			served = info.Digest
		}
	}
	before, known := last[key]
	if !known && hidden {
		// An original changed under an overlay serves nothing new, and
		// the stream has told the page nothing about this image yet.
		return artEvent{}, false
	}
	last[key] = served
	return artEvent{Key: key, V: served}, !known || served != before
}

// parseArtName reads an ArtworkKey back: "<kind>/<uid>/<type>/<variant>".
func parseArtName(name string) (mediakind.Kind, string, string, string, bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[1] == "" {
		return "", "", "", "", false
	}
	kind, t, variant := mediakind.Kind(parts[0]), parts[2], parts[3]
	if !validArtKinds[kind] || !validArtTypes[t] ||
		(variant != events.ArtworkVariantOriginal && variant != events.ArtworkVariantOverlay) {
		return "", "", "", "", false
	}
	return kind, parts[1], t, variant, true
}

// parseArtKey validates an image key, "<kind>/<uid>/<type>", as /art
// validates its path.
func parseArtKey(key string) bool {
	parts := strings.Split(key, "/")
	return len(parts) == 3 && validArtKinds[mediakind.Kind(parts[0])] && parts[1] != "" &&
		validArtTypes[parts[2]]
}
