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

package artwork_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// storeReap is a library store with an Album, its artwork in the bucket,
// and a reaper that follows the Albums' feed.
type storeReap struct {
	*reapFixture
	st        *library.Store
	sch       *library.Schema
	c         *readwrite.Client
	positions *readwrite.Progress
	uid       types.UID
	objects   []string
}

func newStoreReap(t *testing.T) *storeReap {
	t.Helper()
	fx := newReapFixture(t)
	fx.ctx = t.Context()
	st := librarytest.Start(t).Store(t, nil)
	c := readwrite.NewClient(fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build(), st, false, string(k8s.DefaultFieldOwner))
	al := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Namespace: "music", Name: "ok-computer"},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "radiohead", Monitored: ptr.To(true)},
	}
	require.NoError(t, c.Create(fx.ctx, al))
	r := &storeReap{
		reapFixture: fx, st: st, sch: st.Schemas().For(catalogv1alpha1.GroupVersion.WithKind("Album")), c: c,
		positions: &readwrite.Progress{DB: st.DB()}, uid: al.UID,
	}
	for _, v := range []string{events.ArtworkVariantOriginal, events.ArtworkVariantCompact} {
		r.objects = append(r.objects, fx.put(t, commonv1.MediaKindAlbum, al.UID, "poster", v))
	}
	return r
}

// start runs a reaper over the store until the answer is called.
func (r *storeReap) start(t *testing.T) (stop func()) {
	t.Helper()
	return r.startWith(t, nil)
}

// startWith is start with the reaper's Cache, the reader of its start check.
func (r *storeReap) startWith(t *testing.T, cache client.Reader) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(r.ctx)
	reaper := &artwork.Reaper{Store: r.store, Client: r.c, Cache: cache, Grace: grace, Clock: r.clock, Library: r.st, Positions: r.positions}
	done := make(chan error, 1)
	go func() { done <- reaper.Start(ctx) }()
	return func() {
		cancel()
		require.NoError(t, <-done)
	}
}

func (r *storeReap) present(t *testing.T) bool {
	names := r.names(t)
	for _, o := range r.objects {
		if !slices.Contains(names, o) {
			return false
		}
	}
	return true
}

func (r *storeReap) gone(t *testing.T) bool {
	names := r.names(t)
	for _, o := range r.objects {
		if slices.Contains(names, o) {
			return false
		}
	}
	return true
}

func (r *storeReap) deleteAlbum(t *testing.T) int64 {
	t.Helper()
	require.NoError(t, r.c.Delete(r.ctx, &catalogv1alpha1.Album{ObjectMeta: metav1.ObjectMeta{Namespace: "music", Name: "ok-computer"}}))
	seq, err := r.st.Head(r.ctx, r.sch)
	require.NoError(t, err)
	return seq
}

func (r *storeReap) position(t *testing.T) int64 {
	t.Helper()
	pos, ok, err := r.positions.Position(r.ctx, libfeed.DeleteSource("artwork", "Album"))
	require.NoError(t, err)
	require.True(t, ok, "the first start records a position")
	return pos
}

// TestAnItemsDeleteRemovesItsArtwork (the ADR-0025 batch, E7): a library
// item's row deleted, its artwork goes once the grace has passed -- from
// the kind's change feed, with no sweep -- and not before.
func TestAnItemsDeleteRemovesItsArtwork(t *testing.T) {
	r := newStoreReap(t)
	defer r.start(t)()
	// The first start's sweep is over once its position is recorded: the
	// album is live, its artwork stays.
	require.Eventually(t, func() bool {
		_, ok, _ := r.positions.Position(r.ctx, libfeed.DeleteSource("artwork", "Album"))
		return ok
	},
		10*time.Second, 10*time.Millisecond)
	assert.True(t, r.present(t), "a live item's artwork stays")

	r.deleteAlbum(t)
	require.Never(t, func() bool { return !r.present(t) }, 300*time.Millisecond, 20*time.Millisecond, "nothing goes inside the grace")
	require.Eventually(t, func() bool {
		r.clock.Advance(grace + time.Minute)
		return r.gone(t)
	}, 10*time.Second, 20*time.Millisecond, "the deleted album's artwork goes once its grace has passed")
}

// TestADeleteInItsGraceSurvivesARestart (E7; the architect's condition 2):
// the recorded position holds below a delete still in its grace, so a
// manager that stops inside it replays the delete at its next start, and
// the artwork goes.
func TestADeleteInItsGraceSurvivesARestart(t *testing.T) {
	r := newStoreReap(t)
	stop := r.start(t)
	require.Eventually(t, func() bool {
		_, ok, _ := r.positions.Position(r.ctx, libfeed.DeleteSource("artwork", "Album"))
		return ok
	},
		10*time.Second, 10*time.Millisecond)
	seq := r.deleteAlbum(t)
	// Another write moves the feed's cursor past the delete.
	require.NoError(t, r.c.Create(r.ctx, &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Namespace: "music", Name: "kid-a"},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "radiohead", Monitored: ptr.To(true)},
	}))
	// Record after record, well inside the grace, while the follow reads
	// past the delete: the position never passes it.
	require.Never(t, func() bool {
		r.clock.Advance(11 * time.Second)
		return r.position(t) > seq-1
	}, time.Second, 50*time.Millisecond, "the position passed a delete still in its grace")
	stop()
	assert.True(t, r.present(t), "stopped inside the grace: the artwork is still there")

	defer r.start(t)()
	require.Eventually(t, func() bool {
		r.clock.Advance(grace + time.Minute)
		return r.gone(t)
	}, 10*time.Second, 20*time.Millisecond, "the next start replays the delete")
}

// failingList refuses every list: a start check that never completes.
type failingList struct{ client.Reader }

func (failingList) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("the start check's reader is away")
}

// TestALibraryDeleteIsReapedWhileTheStartCheckFails (the architect,
// 2026-12-02): the library kinds' delete followers do not wait for the
// custom resources' start check, so a check that keeps failing -- as it did
// on talos from rev 340 -- holds no follower back. Falsify by starting the
// followers after the check.
func TestALibraryDeleteIsReapedWhileTheStartCheckFails(t *testing.T) {
	r := newStoreReap(t)
	// A custom resource's artwork past its grace: the start check must list
	// the Movies to judge it, and its reader refuses.
	r.put(t, commonv1.MediaKindMovie, "some-movie", "poster", events.ArtworkVariantOriginal)
	r.clock.Advance(grace + time.Minute)
	defer r.startWith(t, failingList{Reader: r.c})()
	require.Eventually(t, func() bool {
		_, ok, _ := r.positions.Position(r.ctx, libfeed.DeleteSource("artwork", "Album"))
		return ok
	},
		10*time.Second, 10*time.Millisecond, "the Album follower never started while the start check failed")
	r.deleteAlbum(t)
	require.Eventually(t, func() bool {
		r.clock.Advance(grace + time.Minute)
		return r.gone(t)
	}, 10*time.Second, 20*time.Millisecond, "the deleted album's artwork stayed while the start check failed")
}
