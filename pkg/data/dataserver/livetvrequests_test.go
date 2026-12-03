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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// TestChannelsAreEditedAndRemovedAsAPageReadThem (the Live TV channels
// page, direct-tuners and ui design §5): an edit of several channels sets
// on each only what it names -- a setting named empty goes back to what
// the playlist or the lineup gives the channel, and the guide's three
// modes and the Plex station's each clear the others -- and is held to the
// generation the page read every channel at: one whose settings changed
// since refuses the whole edit before anything is written, where a change
// of a channel's status refuses nothing. A removal is held the same way.
func TestChannelsAreEditedAndRemovedAsAPageReadThem(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	channels := r.c.IptvChannels
	add := func(name, number string, spec clustarrv1.IPTVChannelSpec) int64 {
		t.Helper()
		spec.ProviderRef, spec.Key, spec.Number = "argon", name, number
		ch := &clustarrv1.IPTVChannel{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Generation: 3}, Spec: spec}
		require.NoError(t, r.api.Create(ctx, ch))
		return ch.Generation
	}
	stored := func(name string) *clustarrv1.IPTVChannel {
		t.Helper()
		var ch clustarrv1.IPTVChannel
		r.get(name, &ch)
		return &ch
	}
	espn := add("espn", "7", clustarrv1.IPTVChannelSpec{
		Active: true, Name: "ESPN HD", Group: "Sports", Logo: "https://logos/espn.png",
		Category: ptr.To("Sports"), EPG: &clustarrv1.ChannelEPG{
			Dummy: true, DummyMinutes: ptr.To(int32(30)),
			Plex: &clustarrv1.ChannelPlex{Off: true},
		},
	})
	cnn := add("cnn", "9", clustarrv1.IPTVChannelSpec{Active: true, EPG: &clustarrv1.ChannelEPG{ChannelID: "cnn.us"}})
	require.Equal(t, int64(3), espn, "the test's channels stand at the generation it gave them")

	// The page reads a channel's generation with it.
	read, err := channels.GetIptvChannel(ctx, &pb.GetIptvChannelRequest{Id: "espn"})
	require.NoError(t, err)
	assert.Equal(t, espn, read.GetGeneration())

	// One edit of two channels: each gets what its edit names and keeps
	// the rest.
	station := strings.Repeat("0123456789abcdef", 2)[:24]
	got, err := channels.EditIptvChannels(ctx, &pb.EditIptvChannelsRequest{Edits: []*pb.IptvChannelEdit{
		{
			Id: "espn", Generation: espn, Active: ptr.To(false), Number: ptr.To("1001"), Name: ptr.To(""), Logo: ptr.To("https://logos/new.png"),
			Guide: ptr.To("espn.us"), Plex: ptr.To(station), Category: ptr.To("Off"),
		},
		{Id: "cnn", Generation: cnn, Guide: ptr.To("dummy"), Plex: ptr.To("off"), Category: ptr.To("News")},
	}})
	require.NoError(t, err)
	require.Len(t, got.GetChannels(), 2)
	assert.Equal(t, "1001", got.GetChannels()[0].GetNumber(), "the channels are answered as the edits left them")
	e := stored("espn").Spec
	assert.False(t, e.Active)
	assert.Equal(t, "1001", e.Number)
	assert.Empty(t, e.Name, "named empty, it is the playlist's again")
	assert.Equal(t, "Sports", e.Group, "what the edit does not name is kept")
	assert.Equal(t, "https://logos/new.png", e.Logo)
	assert.Equal(t, ptr.To(""), e.Category, "Off files it under no category")
	require.NotNil(t, e.EPG)
	assert.Equal(t, "espn.us", e.EPG.ChannelID)
	assert.False(t, e.EPG.Dummy, "a guide channel clears the made-up schedule")
	assert.Nil(t, e.EPG.DummyMinutes)
	require.NotNil(t, e.EPG.Plex)
	assert.Equal(t, station, e.EPG.Plex.Station)
	assert.False(t, e.EPG.Plex.Off, "a station clears off")
	c := stored("cnn").Spec
	assert.True(t, c.Active)
	assert.Equal(t, ptr.To("News"), c.Category)
	require.NotNil(t, c.EPG)
	assert.True(t, c.EPG.Dummy)
	assert.Empty(t, c.EPG.ChannelID, "a made-up schedule clears the guide channel")
	require.NotNil(t, c.EPG.Plex)
	assert.True(t, c.EPG.Plex.Off)

	// The words that hand a setting back: to the playlist's guide channel,
	// to a matched station, to the lineup's rules.
	espn, cnn = stored("espn").Generation, stored("cnn").Generation
	_, err = channels.EditIptvChannels(ctx, &pb.EditIptvChannelsRequest{Edits: []*pb.IptvChannelEdit{
		{Id: "espn", Generation: espn, Guide: ptr.To(""), Plex: ptr.To(""), Category: ptr.To("Automatic")},
	}})
	require.NoError(t, err)
	e = stored("espn").Spec
	assert.Nil(t, e.Category)
	if e.EPG != nil {
		assert.Empty(t, e.EPG.ChannelID)
		assert.Nil(t, e.EPG.Plex)
	}

	// A change of a channel's status moves no generation and refuses
	// nothing; a change of its settings refuses the whole edit, the other
	// channel's part with it.
	espn = stored("espn").Generation
	st := stored("cnn")
	st.Status.Guide = "argon"
	require.NoError(t, r.api.Status().Update(ctx, st))
	other := stored("espn")
	other.Spec.Group = "Moved"
	other.Generation++
	require.NoError(t, r.api.Update(ctx, other))
	require.NotEqual(t, espn, stored("espn").Generation, "the test moved the channel's generation as an apiserver does")
	_, err = channels.EditIptvChannels(ctx, &pb.EditIptvChannelsRequest{Edits: []*pb.IptvChannelEdit{
		{Id: "cnn", Generation: cnn, Number: ptr.To("10")},
		{Id: "espn", Generation: espn, Number: ptr.To("11")},
	}})
	assert.Equal(t, codes.Aborted, status.Code(err), "%v", err)
	assert.Contains(t, status.Convert(err).Message(), "reload")
	assert.Equal(t, "9", stored("cnn").Spec.Number, "refused whole: nothing is written")
	_, err = channels.RemoveIptvChannels(ctx, &pb.RemoveIptvChannelsRequest{Channels: []*pb.IptvChannelRef{
		{Id: "cnn", Generation: cnn}, {Id: "espn", Generation: espn},
	}})
	assert.Equal(t, codes.Aborted, status.Code(err), "%v", err)
	stored("cnn")

	// What an edit cannot say is refused before anything is read.
	for name, bad := range map[string]*pb.IptvChannelEdit{
		"no channel":               {Generation: 1},
		"no generation":            {Id: "cnn"},
		"a number that is none":    {Id: "cnn", Generation: cnn, Number: ptr.To("ten")},
		"a station that is no id":  {Id: "cnn", Generation: cnn, Plex: ptr.To("espn")},
		"an empty category":        {Id: "cnn", Generation: cnn, Category: ptr.To("")},
		"a category too long":      {Id: "cnn", Generation: cnn, Category: ptr.To(strings.Repeat("c", 65))},
		"a guide channel too long": {Id: "cnn", Generation: cnn, Guide: ptr.To(strings.Repeat("g", 257))},
	} {
		_, err := channels.EditIptvChannels(ctx, &pb.EditIptvChannelsRequest{Edits: []*pb.IptvChannelEdit{
			{Id: "cnn", Generation: cnn, Number: ptr.To("12")}, bad,
		}})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", name, err)
	}
	assert.Equal(t, "9", stored("cnn").Spec.Number)
	_, err = channels.EditIptvChannels(ctx, &pb.EditIptvChannelsRequest{Edits: []*pb.IptvChannelEdit{{Id: "gone", Generation: 1, Active: ptr.To(true)}}})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// A removal, of the channels as read.
	removed, err := channels.RemoveIptvChannels(ctx, &pb.RemoveIptvChannelsRequest{Channels: []*pb.IptvChannelRef{
		{Id: "cnn", Generation: cnn}, {Id: "espn", Generation: stored("espn").Generation},
	}})
	require.NoError(t, err)
	assert.Equal(t, int32(2), removed.GetRemoved())
	err = r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: "cnn"}, &clustarrv1.IPTVChannel{})
	assert.True(t, apierrors.IsNotFound(err), "%v", err)
	_, err = channels.RemoveIptvChannels(ctx, &pb.RemoveIptvChannelsRequest{Channels: []*pb.IptvChannelRef{{Id: "cnn"}}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}
