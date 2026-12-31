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

package custom

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"

	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// plexFeedHost serves a Plex account's and its friends' watchlists as RSS.
const plexFeedHost = "rss.plex.tv"

// IsPlexFeed reports whether feed is a Plex watchlist's.
func IsPlexFeed(feed string) bool {
	u, err := url.Parse(feed)
	return err == nil && u.Hostname() == plexFeedHost
}

// Watch tells whether a feed changed. It asks with the validators of the
// last answer, which a feed that has any answers 304 with no body when it is
// unchanged (Plex's feeds, mdblist's JSON); one that has none (mdblist's RSS)
// is read whole and compared. It is not safe for concurrent use.
type Watch struct {
	list   *List
	last   validators
	digest string
}

// NewWatch returns a Watch of cfg's feed.
func NewWatch(cfg importlist.CustomConfig, opts ...Option) *Watch {
	return &Watch{list: New("", "", cfg, opts...)}
}

// Look returns a digest of the feed: the same one means it has not changed.
func (w *Watch) Look(ctx context.Context) (string, error) {
	ctx, span := tracing.Start(ctx, "importlist.custom.watch.look")
	defer span.End()
	body, v, err := w.list.get(ctx, w.last)
	switch {
	case errors.Is(err, errUnchanged):
		return w.digest, nil
	case err != nil:
		tracing.RecordError(span, err)
		return "", err
	}
	sum := sha256.Sum256(body)
	w.digest, w.last = hex.EncodeToString(sum[:]), v
	return w.digest, nil
}
