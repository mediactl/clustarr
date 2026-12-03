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
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/test/librarytest"
)

// A provider's playlist and guide are paged from the rows the executor
// writes (the Live TV rows design, 2026-12-03).
func TestThePlaylistAndGuideArePagedFromTheirRows(t *testing.T) {
	db, err := sql.Open("pgx", librarytest.Start(t).DSN(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	require.NoError(t, tables.Migrate(ctx, db, ""))
	w := tables.NewWriter(db)
	argon := tables.Provider{Namespace: ns, Name: "argon"}
	at := func(h int) time.Time { return time.Date(2026, 12, 3, h, 0, 0, 0, time.UTC) }
	_, err = w.ReplacePlaylist(ctx, argon, "p1", livetvstore.Playlist{Account: "a", FetchedAt: at(0), Entries: []livetvstore.PlaylistEntry{
		{Key: "k1", Name: "BBC One", Group: "UK", URL: "http://x/{username}/1"},
		{Key: "k2", Name: "CNN", Group: "US", URL: "http://x/{username}/2"},
	}})
	require.NoError(t, err)
	_, err = w.ReplaceGuide(ctx, argon, "g1", livetvstore.GuideIndex{
		From: at(0), Channels: []livetvstore.IndexChannel{{Number: "1", Name: "One"}},
		Programmes: []livetvstore.IndexProgramme{{Channel: "1", Start: at(1), Stop: at(2), Title: "News"}},
	})
	require.NoError(t, err)

	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	dc := datatest.Serve(t, fake.NewClientBuilder().WithScheme(scheme).Build(), datatest.Options{Namespace: ns, Guides: tables.NewReader(db)})

	page, err := dc.LiveTVGuide.ListPlaylistEntries(ctx, &pb.ListPlaylistEntriesRequest{Provider: "argon", Group: "US", IncludeGroups: true})
	require.NoError(t, err)
	assert.EqualValues(t, 1, page.GetTotal())
	require.Len(t, page.GetEntries(), 1)
	assert.Equal(t, "CNN", page.GetEntries()[0].GetName())
	require.Len(t, page.GetGroups(), 2)
	keys, err := dc.LiveTVGuide.GetPlaylistEntries(ctx, &pb.GetPlaylistEntriesRequest{Provider: "argon", Keys: []string{"k2", "nope", "k1"}})
	require.NoError(t, err)
	require.Len(t, keys.GetEntries(), 2)
	assert.Equal(t, "k2", keys.GetEntries()[0].GetKey(), "in the order asked")

	win, err := dc.LiveTVGuide.GetGuideWindow(ctx, &pb.GetGuideWindowRequest{Provider: "argon", From: timestamppb.New(at(0)), To: timestamppb.New(at(3))})
	require.NoError(t, err)
	assert.EqualValues(t, 1, win.GetTotal())
	require.Len(t, win.GetProgrammes(), 1)
	assert.Equal(t, "News", win.GetProgrammes()[0].GetTitle())
	assert.True(t, win.GetGuideFrom().AsTime().Equal(at(0)))

	src, err := dc.LiveTVGuide.GetSources(ctx, &pb.GetSourcesRequest{Provider: "argon"})
	require.NoError(t, err)
	require.Len(t, src.GetSources(), 2)
	assert.Equal(t, "p1", src.GetSources()[0].GetDigest())

	_, err = dc.LiveTVGuide.GetGuideWindow(ctx, &pb.GetGuideWindowRequest{Provider: "argon", From: timestamppb.New(at(3)), To: timestamppb.New(at(1))})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "a window ends after it starts")
	none := datatest.Serve(t, fake.NewClientBuilder().WithScheme(scheme).Build(), datatest.Options{Namespace: ns})
	_, err = none.LiveTVGuide.GetSources(ctx, &pb.GetSourcesRequest{Provider: "argon"})
	assert.Equal(t, codes.Unavailable, status.Code(err), "no rows served here")
}
