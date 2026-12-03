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

package ui_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/ui"
)

// artEventsFixture is a stream of GET /events/art for movie/u1/poster over a
// store holding that poster's original and overlay, with put and key helpers.
type artEventsFixture struct {
	store events.ObjectStore
	put   func(name, contentType, body string) events.ObjectInfo
	key   func(variant string) string
}

func newArtEventsFixture(t *testing.T) (artEventsFixture, func() (string, string)) {
	t.Helper()
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	f := artEventsFixture{store: bus.ObjectStore(events.BucketArtwork)}
	f.key = func(variant string) string {
		return events.ArtworkKey(commonv1.MediaKindMovie, "u1", string(catalogv1.ImageTypePoster), variant)
	}
	f.put = func(variant, contentType, body string) events.ObjectInfo {
		t.Helper()
		info, err := f.store.Put(t.Context(), f.key(variant), strings.NewReader(body),
			events.ObjectMeta{Headers: map[string]string{events.HeaderContentType: contentType}})
		require.NoError(t, err)
		return info
	}
	f.put(events.ArtworkVariantOriginal, "image/png", "original-1")
	f.put(events.ArtworkVariantOverlay, "image/png", "overlay-1")

	srv := httptest.NewServer(ui.NewServer(t.Context(), ui.Options{Artwork: f.store}).Handler())
	t.Cleanup(srv.Close)
	r := openStream(t, srv, "/events/art?key=movie/u1/poster")
	return f, func() (string, string) { return readArtEvent(t, r) }
}

// TestArtEventOnlyForServedDigestChanges: the SSE art event follows the
// digest /art serves -- the overlay if present, else the original (artwork
// design §B.8 as amended 2026-10-07, step 4), read with Info per change. An
// original re-Put under an existing overlay serves nothing new and emits
// nothing; the renderer's overlay Put then emits once; deleting the overlay
// emits the original's digest, which /art falls back to. Each silent change
// is followed by one that speaks, and the first event read must be that one.
func TestArtEventOnlyForServedDigestChanges(t *testing.T) {
	f, next := newArtEventsFixture(t)

	newOriginal := f.put(events.ArtworkVariantOriginal, "image/png", "original-2")
	newOverlay := f.put(events.ArtworkVariantOverlay, "image/png", "overlay-2")
	key, v := next()
	require.Equal(t, "movie/u1/poster", key)
	require.Equal(t, newOverlay.Digest, v, "the original under an overlay said nothing; the overlay's Put did")

	require.NoError(t, f.store.Delete(t.Context(), f.key(events.ArtworkVariantOverlay)))
	key, v = next()
	require.Equal(t, "movie/u1/poster", key)
	require.Equal(t, newOriginal.Digest, v, "the overlay went: /art serves the original, and the event names its digest")
}

// A compact twin (the compact-posters design, 2026-11-27) is not what a page
// of the ui shows: its being stored, redrawn or deleted raises no art event
// and leaves what the page was last told alone, so the next change of the
// regular poster is the first event, and reported once.
func TestACompactObjectRaisesNoArtEvent(t *testing.T) {
	f, next := newArtEventsFixture(t)

	f.put(events.ArtworkVariantCompact, "image/jpeg", "compact-1")
	f.put(events.ArtworkVariantCompact, "image/jpeg", "compact-2")
	f.put(events.ArtworkVariantOverlayCompact, "image/jpeg", "overlay-compact-1")
	f.put(events.ArtworkVariantOverlayCompact, "image/jpeg", "overlay-compact-2")
	require.NoError(t, f.store.Delete(t.Context(), f.key(events.ArtworkVariantOverlayCompact)))
	require.NoError(t, f.store.Delete(t.Context(), f.key(events.ArtworkVariantCompact)))

	newOverlay := f.put(events.ArtworkVariantOverlay, "image/png", "overlay-2")
	key, v := next()
	require.Equal(t, "movie/u1/poster", key)
	require.Equal(t, newOverlay.Digest, v, "the first event is the regular overlay's")
}
