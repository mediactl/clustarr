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

package actions_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	clustarrv1alpha1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/names"
	"github.com/mediactl/clustarr/ui/actions"
)

// TestTheLiveTVPagesWritesAreAskedOfTheDataService (the direct-tuners and
// ui design §5.2, §5.4): the Channels page's quick writes -- an edit in
// place or in bulk, a removal, a playlist entry added as a channel, a
// provider's "Refresh now" -- are asked of the manager's data service
// (ADR-0028), each field of an edit as the setting it names, and what the
// service refuses is the handler's to tell apart: an edit made over
// settings that changed since the page read them is a conflict, and
// nothing of it is written. What every setting's edit makes of a channel
// is held by pkg/data/dataserver's own test.
func TestTheLiveTVPagesWritesAreAskedOfTheDataService(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_796_000_000, 0)
	scheme := runtime.NewScheme()
	require.NoError(t, clustarrv1alpha1.AddToScheme(scheme))
	channel := func(name, number string) *clustarrv1alpha1.IPTVChannel {
		return &clustarrv1alpha1.IPTVChannel{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media", Generation: 2},
			Spec:       clustarrv1alpha1.IPTVChannelSpec{ProviderRef: "argon", Key: name, Number: number, Active: true, Name: "was"},
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&clustarrv1alpha1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Name: "argon", Namespace: "media"}},
		channel("espn", "7"), channel("cnn", "9"), channel("bbc", "11"),
	).Build()
	a := (*actions.Actions)(nil).WithData(actions.DataOf(datatest.Serve(t, c, datatest.Options{
		Namespace: "media", Origin: actions.OriginUI, Now: func() time.Time { return now },
	})))
	stored := func(name string) *clustarrv1alpha1.IPTVChannel {
		t.Helper()
		var ch clustarrv1alpha1.IPTVChannel
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "media", Name: name}, &ch))
		return &ch
	}
	assert.Equal(t, mapping.CategoryAutomatic, actions.CategoryAutomatic)
	assert.Equal(t, mapping.CategoryOff, actions.CategoryOff)

	// Two channels in one edit; each field is the setting it names.
	station := "0123456789abcdef01234567"
	edited, err := a.EditChannels(ctx, []actions.ChannelEdit{
		{
			Name: "espn", Generation: 2, Active: new(false), Number: new("1001"), DisplayName: new("ESPN"), Group: new("Sports"),
			Logo: new("https://logos/espn.png"), EPG: new("espn.us"), Plex: new(station), Category: new("Sports"),
		},
		{Name: "cnn", Generation: 2, DisplayName: new(""), EPG: new("dummy"), Plex: new("off"), Category: new(actions.CategoryOff)},
	})
	require.NoError(t, err)
	require.Len(t, edited, 2)
	assert.Equal(t, "espn", edited[0].GetId())
	assert.Equal(t, "1001", edited[0].GetNumber(), "answered as the edit left it")
	espn := stored("espn").Spec
	assert.Equal(t, clustarrv1alpha1.IPTVChannelSpec{
		ProviderRef: "argon", Key: "espn", Active: false, Number: "1001", Name: "ESPN", Group: "Sports", Logo: "https://logos/espn.png",
		Category: new("Sports"), EPG: &clustarrv1alpha1.ChannelEPG{ChannelID: "espn.us", Plex: &clustarrv1alpha1.ChannelPlex{Station: station}},
	}, espn)
	cnn := stored("cnn").Spec
	assert.Empty(t, cnn.Name, "named empty, the override is removed")
	assert.True(t, cnn.Active, "what an edit does not name is kept")
	assert.Equal(t, new(""), cnn.Category)
	assert.Equal(t, &clustarrv1alpha1.ChannelEPG{Dummy: true, Plex: &clustarrv1alpha1.ChannelPlex{Off: true}}, cnn.EPG)
	_, err = a.EditChannels(ctx, []actions.ChannelEdit{{Name: "cnn", Generation: stored("cnn").Generation, Category: new(actions.CategoryAutomatic)}})
	require.NoError(t, err)
	assert.Nil(t, stored("cnn").Spec.Category)

	// An edit made of settings that changed since the page read them is a
	// conflict, and the channel beside it is not written either.
	moved := stored("bbc")
	moved.Generation++
	moved.Spec.Group = "News"
	require.NoError(t, c.Update(ctx, moved))
	_, err = a.EditChannels(ctx, []actions.ChannelEdit{
		{Name: "cnn", Generation: stored("cnn").Generation, Number: new("10")}, {Name: "bbc", Generation: 2, Number: new("12")},
	})
	require.ErrorIs(t, err, actions.ErrConflict)
	assert.Equal(t, "9", stored("cnn").Spec.Number)
	_, err = a.DeleteChannels(ctx, []actions.ChannelRef{{Name: "bbc", Generation: 2}})
	require.ErrorIs(t, err, actions.ErrConflict)
	stored("bbc")

	// What cannot be an edit, and a channel that is not there.
	_, err = a.EditChannels(ctx, []actions.ChannelEdit{{Name: "cnn", Generation: stored("cnn").Generation, Number: new("ten")}})
	require.ErrorIs(t, err, actions.ErrInvalid)
	_, err = a.EditChannels(ctx, []actions.ChannelEdit{{Name: "cnn", Active: new(false)}})
	require.ErrorIs(t, err, actions.ErrInvalid, "an edit names the generation the page read")
	_, err = a.EditChannels(ctx, []actions.ChannelEdit{{Name: "gone", Generation: 1, Active: new(false)}})
	require.ErrorIs(t, err, actions.ErrNotFound)

	// A removal, of the channels as the page read them.
	n, err := a.DeleteChannels(ctx, []actions.ChannelRef{{Name: "bbc", Generation: stored("bbc").Generation}, {Name: "espn", Generation: stored("espn").Generation}})
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.True(t, apierrors.IsNotFound(c.Get(ctx, types.NamespacedName{Namespace: "media", Name: "bbc"}, &clustarrv1alpha1.IPTVChannel{})))

	// A playlist entry added as a channel, once.
	added, err := a.AddChannel(ctx, "argon", "fox.us", "42", "FOX")
	require.NoError(t, err)
	assert.Equal(t, names.ChannelObjectName("argon", "fox.us"), added.GetId())
	fox := stored(added.GetId())
	assert.Equal(t, clustarrv1alpha1.IPTVChannelSpec{ProviderRef: "argon", Key: "fox.us", Number: "42", Name: "FOX", Active: true}, fox.Spec)
	assert.Equal(t, actions.OriginUI, fox.Labels[actions.LabelOrigin], "a channel a person added is not the lineup's to remove")
	_, err = a.AddChannel(ctx, "argon", "fox.us", "43", "FOX")
	require.ErrorIs(t, err, actions.ErrConflict, "a key has one channel")
	_, err = a.AddChannel(ctx, "argon", "abc.us", "forty", "ABC")
	require.ErrorIs(t, err, actions.ErrInvalid)

	// Refresh now is the annotation the provider's controller hands the
	// tuner.
	require.NoError(t, a.RefreshLiveTV(ctx, "argon"))
	var p clustarrv1alpha1.IPTVProvider
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "media", Name: "argon"}, &p))
	assert.Equal(t, strconv.FormatInt(now.Unix(), 10), p.Annotations[clustarrv1alpha1.AnnotationLiveTVRefresh])
	require.ErrorIs(t, a.RefreshLiveTV(ctx, "nothing"), actions.ErrNotFound)

	// With no data service there is nothing to ask.
	for name, none := range map[string]*actions.Actions{"nil": nil, "no data service": actions.New(actions.Data{})} {
		_, err := none.EditChannels(ctx, []actions.ChannelEdit{{Name: "cnn", Generation: 1}})
		require.ErrorIs(t, err, actions.ErrNoWriter, name)
		_, err = none.DeleteChannels(ctx, []actions.ChannelRef{{Name: "cnn", Generation: 1}})
		require.ErrorIs(t, err, actions.ErrNoWriter, name)
		_, err = none.AddChannel(ctx, "argon", "k", "1", "n")
		require.ErrorIs(t, err, actions.ErrNoWriter, name)
		require.ErrorIs(t, none.RefreshLiveTV(ctx, "argon"), actions.ErrNoWriter, name)
	}
}
