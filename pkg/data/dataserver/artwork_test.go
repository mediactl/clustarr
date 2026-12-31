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

package dataserver_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
)

func pngOf(t *testing.T, side int) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, side, side))))
	return b.Bytes()
}

// artworkRig is the data service over a film and a show, with an artwork
// store whose clock the test turns.
func artworkRig(t *testing.T, st *dataserver.Artwork, now func() time.Time) (client.Client, *dataclient.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.SchemeBuilder.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: ns, UID: "heat-uid"}, Spec: catalogv1.MovieSpec{TmdbID: 949}},
		&catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Name: "wire", Namespace: ns, UID: "wire-uid"}, Spec: catalogv1.SeriesSpec{TvdbID: 79126}},
	).Build()
	return c, datatest.Serve(t, c, datatest.Options{Namespace: ns, Artwork: st, Now: now})
}

// An uploaded image is stored whole under its digest in the item's own part
// of the artwork store, named by an address only that item's changes may
// give; what a change stops naming is removed once an hour old.
func TestAnUploadIsKeptWhileAnImageNamesIt(t *testing.T) {
	ctx := t.Context()
	clock := clockwork.NewFakeClockAt(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(ctx, events.Default()))
	store := bus.ObjectStore(events.BucketArtwork)
	c, dc := artworkRig(t, &dataserver.Artwork{Store: store}, clock.Now)
	movie, series := pb.MediaKind_MEDIA_KIND_MOVIE, pb.MediaKind_MEDIA_KIND_SERIES
	film := func() []catalogv1.ArtworkOverride {
		var m catalogv1.Movie
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "heat"}, &m))
		return m.Spec.Artwork
	}
	upload := func(body []byte) string {
		got, err := dc.Items.UploadArtwork(ctx, &pb.UploadArtworkRequest{Kind: movie, Id: "heat", Image: body})
		require.NoError(t, err)
		return got.GetUrl()
	}
	set := func(kind pb.MediaKind, id string, changes ...*pb.ArtworkChange) error {
		_, err := dc.Items.SetArtwork(ctx, &pb.SetArtworkRequest{Kind: kind, Id: id, Changes: changes})
		return err
	}

	first, second := pngOf(t, 2), pngOf(t, 3)
	one := upload(first)
	key, ok := events.ParseArtworkUpload(one)
	require.True(t, ok, one)
	info, rc, err := store.Get(ctx, key)
	require.NoError(t, err)
	body, err := io.ReadAll(rc)
	require.NoError(t, err)
	assert.Equal(t, first, body)
	assert.Equal(t, "image/png", info.Headers[events.HeaderContentType])
	assert.Equal(t, "heat-uid", info.Metadata[events.ArtworkMetaKeyUID])

	require.NoError(t, set(movie, "heat", &pb.ArtworkChange{Type: "poster", Url: one, DrawLogo: true}, &pb.ArtworkChange{Type: "logo", Url: "https://x.example/logo.png"}))
	assert.ElementsMatch(t, []catalogv1.ArtworkOverride{
		{Type: catalogv1.ImageTypePoster, URL: one, DrawLogo: true}, {Type: catalogv1.ImageTypeLogo, URL: "https://x.example/logo.png"},
	}, film())

	// The second takes its place; the first is young, so it stays yet.
	two := upload(second)
	require.NoError(t, set(movie, "heat", &pb.ArtworkChange{Type: "poster", Url: two}))
	_, err = store.Info(ctx, key)
	require.NoError(t, err)
	clock.Advance(2 * time.Hour)
	require.NoError(t, set(movie, "heat", &pb.ArtworkChange{Type: "logo"}))
	_, err = store.Info(ctx, key)
	require.ErrorIs(t, err, events.ErrObjectNotFound, "no image names it")
	kept, _ := events.ParseArtworkUpload(two)
	_, err = store.Info(ctx, kept)
	require.NoError(t, err, "the poster names it")
	assert.Equal(t, []catalogv1.ArtworkOverride{{Type: catalogv1.ImageTypePoster, URL: two}}, film(), "the logo is the default again")

	// A series' seasons and episodes.
	n := func(i int32) *int32 { return &i }
	require.NoError(t, set(series, "wire",
		&pb.ArtworkChange{Type: "squareart", Season: n(0), Url: "https://x.example/s0.jpg"},
		&pb.ArtworkChange{Type: "screenshot", Season: n(1), Episode: n(2), Url: "https://x.example/e2.jpg"}))
	require.NoError(t, set(series, "wire", &pb.ArtworkChange{Type: "squareart", Season: n(0)}))
	var sr catalogv1.Series
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "wire"}, &sr))
	assert.Equal(t, []catalogv1.SeasonArtworkOverride{{Season: 1, Episode: n(2), Type: catalogv1.ImageTypeScreenshot, URL: "https://x.example/e2.jpg"}}, sr.Spec.SeasonArtwork)

	for name, tc := range map[string]struct {
		kind   pb.MediaKind
		id     string
		change *pb.ArtworkChange
	}{
		"another item's upload":   {series, "wire", &pb.ArtworkChange{Type: "poster", Url: two}},
		"an upload that is gone":  {movie, "heat", &pb.ArtworkChange{Type: "poster", Url: one}},
		"no such address":         {movie, "heat", &pb.ArtworkChange{Type: "poster", Url: "file:///etc/passwd"}},
		"no such upload":          {movie, "heat", &pb.ArtworkChange{Type: "poster", Url: "upload:movie/heat-uid/../x"}},
		"no such type":            {movie, "heat", &pb.ArtworkChange{Type: "headshot", Url: "https://x.example/p.jpg"}},
		"a film's season":         {movie, "heat", &pb.ArtworkChange{Type: "poster", Season: n(1), Url: "https://x.example/p.jpg"}},
		"a season's logo":         {series, "wire", &pb.ArtworkChange{Type: "logo", Season: n(1), Url: "https://x.example/p.jpg"}},
		"an episode's poster":     {series, "wire", &pb.ArtworkChange{Type: "poster", Season: n(1), Episode: n(1), Url: "https://x.example/p.jpg"}},
		"an episode of no season": {series, "wire", &pb.ArtworkChange{Type: "screenshot", Episode: n(1), Url: "https://x.example/p.jpg"}},
	} {
		assert.Equal(t, codes.InvalidArgument, status.Code(set(tc.kind, tc.id, tc.change)), name)
	}
	assert.Equal(t, codes.InvalidArgument, status.Code(set(movie, "heat")), "nothing to change")
	assert.Equal(t, codes.InvalidArgument, status.Code(set(pb.MediaKind_MEDIA_KIND_ALBUM, "x", &pb.ArtworkChange{Type: "poster"})))
	for name, body := range map[string][]byte{"a page": []byte("<html>"), "nothing": nil, "too large": append(pngOf(t, 1), make([]byte, dataserver.MaxArtworkUpload)...)} {
		_, err := dc.Items.UploadArtwork(ctx, &pb.UploadArtworkRequest{Kind: movie, Id: "heat", Image: body})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), name)
	}
	_, err = dc.Items.UploadArtwork(ctx, &pb.UploadArtworkRequest{Kind: movie, Id: "gone", Image: first})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// Before the bus is connected an upload waits, and an address does not.
func TestUploadsNeedTheStore(t *testing.T) {
	_, dc := artworkRig(t, &dataserver.Artwork{}, nil)
	movie := pb.MediaKind_MEDIA_KIND_MOVIE
	_, err := dc.Items.UploadArtwork(context.Background(), &pb.UploadArtworkRequest{Kind: movie, Id: "heat", Image: pngOf(t, 2)})
	assert.Equal(t, codes.Unavailable, status.Code(err))
	_, err = dc.Items.SetArtwork(context.Background(), &pb.SetArtworkRequest{Kind: movie, Id: "heat", Changes: []*pb.ArtworkChange{{Type: "poster", Url: "https://x.example/p.jpg"}}})
	assert.NoError(t, err)
}
