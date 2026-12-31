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

package agent_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

type catalogOf []recommend.Title

func (c catalogOf) Titles(context.Context, time.Time) ([]recommend.Title, error) { return c, nil }

// wantsRig is a settler over a catalog in which three crime films, the
// cluster the person loves, are not on the server.
func wantsRig(t *testing.T, managed bool) (*agent.Settler, wants.Store, []string) {
	t.Helper()
	titles := rt.Catalog()
	var lacked []string
	for i := range titles {
		for _, n := range []int{20, 21, 22} {
			if titles[i].ID == rt.ID("crime", n) {
				titles[i].OnServer, titles[i].Section = false, ""
				titles[i].Rating = 9
				lacked = append(lacked, titles[i].ID)
			}
		}
	}
	require.Len(t, lacked, 3)
	prof := profile.Build(rt.Record(managed, titles, rt.Loved()...), titles, nil, rt.Now)
	clock := clockwork.NewFakeClockAt(rt.Now)
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	store := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	return &agent.Settler{
		Picks: bus.KV(events.BucketRecommend), Memory: memory.Store{KV: bus.KV(events.BucketRecommendMemory)},
		Profiles: settleProfiles{prof}, Clock: clock, Wants: store, Catalog: catalogOf(titles),
		Lists: bus.KV(events.BucketRecommendLists), Signals: bus.KV(events.BucketRecommendSignals), Models: running(t, bus),
	}, store, lacked
}

func TestASettleKeepsThePersonsWantsEvenWithNoCollection(t *testing.T) {
	s, store, lacked := wantsRig(t, true)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))

	rec, ok, err := store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "owner", rec.Username)
	var got []string
	for _, w := range rec.Wants {
		got = append(got, w.ID)
		assert.GreaterOrEqual(t, w.Score, wants.Floor)
	}
	assert.ElementsMatch(t, lacked, got, "the crime films the server lacks, and nothing it has")

	at := rec.UpdatedAt
	s.Clock.(*clockwork.FakeClock).Advance(time.Hour)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))
	again, _, err := store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	assert.Equal(t, at, again.UpdatedAt, "an unchanged record is not written again")
}

func TestASettleKeepsNoWantsForAPersonWhoIsNotManaged(t *testing.T) {
	s, store, _ := wantsRig(t, false)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))
	_, ok, err := store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	assert.False(t, ok)
}

// TestThePersonsWantsGoWhenTheyAreNoLongerManaged: a list that names them
// reads the record, and one left behind would go on adding for them.
func TestThePersonsWantsGoWhenTheyAreNoLongerManaged(t *testing.T) {
	s, store, _ := wantsRig(t, true)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))
	_, ok, err := store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	require.True(t, ok)

	un, _, _ := wantsRig(t, false)
	s.Profiles = un.Profiles
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))
	_, ok, err = store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	assert.False(t, ok, "the record is deleted")
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}), "and none to delete is no error")
}

// leadsOf answers the documents of titles outside the catalog, and counts
// the asks; an id it does not know is an error, and busy is the gateway
// answering "try later".
type leadsOf struct {
	docs  map[string]recommend.Title
	busy  bool
	asked []string
}

func (l *leadsOf) Title(_ context.Context, kind recommend.Kind, tmdb int64) (recommend.Title, error) {
	id := recommend.TitleID(kind, tmdb)
	l.asked = append(l.asked, id)
	if l.busy {
		return recommend.Title{}, media.ErrBusy
	}
	t, ok := l.docs[id]
	if !ok {
		return recommend.Title{}, errors.New("no such title")
	}
	return t, nil
}

// TestWantsAreAlsoChosenFromWhatTheProviderListsBesideWhatTheyLove: the
// catalog's own titles the server lacks are library rows some list already
// asked for (talos, 2026-12-29: 223 of them, and nothing else to want). A
// crime film no row holds, listed beside two they rated 10, is looked up
// and wanted; one the gateway does not know is left out.
func TestWantsAreAlsoChosenFromWhatTheProviderListsBesideWhatTheyLove(t *testing.T) {
	s, store, lacked := wantsRig(t, true)
	titles := []recommend.Title(s.Catalog.(catalogOf))
	outside := recommend.TitleID(recommend.KindMovie, 9001)
	unknown := recommend.TitleID(recommend.KindMovie, 9002)
	var like recommend.Title
	for i := range titles {
		switch titles[i].ID {
		case rt.ID("crime", 0), rt.ID("crime", 1):
			titles[i].Similar = append(titles[i].Similar, outside, unknown)
		case rt.ID("crime", 5):
			like = titles[i]
		}
	}
	// The document the gateway answers: a crime film like the others, held
	// by no library row.
	doc := like
	doc.ID, doc.TmdbID, doc.Title, doc.Name = outside, 9001, "crime outside", ""
	doc.Rating, doc.Votes, doc.Similar = 9, 50_000, nil
	doc.OnServer, doc.Section = true, "Movies" // the settler does not take the gateway's word for where it is
	leads := &leadsOf{docs: map[string]recommend.Title{outside: doc}}
	s.Leads = leads
	s.Profiles = settleProfiles{profile.Build(rt.Record(true, titles, rt.Loved()...), titles, nil, rt.Now)}

	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))
	rec, ok, err := store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	require.True(t, ok)
	var got []string
	for _, w := range rec.Wants {
		got = append(got, w.ID)
	}
	assert.ElementsMatch(t, append([]string{outside}, lacked...), got)
	assert.ElementsMatch(t, []string{outside, unknown}, leads.asked)

	// A busy gateway ends the round at its first answer, and the wants are
	// the catalog's alone until it answers again.
	leads.busy, leads.asked = true, nil
	s.Clock.(*clockwork.FakeClock).Advance(time.Hour)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))
	assert.Len(t, leads.asked, 1)
	rec, _, err = store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	got = nil
	for _, w := range rec.Wants {
		got = append(got, w.ID)
	}
	assert.ElementsMatch(t, lacked, got)
}

// TestTheWeeksCountStandsWhenAPersonIsNoLongerManaged: with no wants, so that
// no list adds for them, and gone once the week is over.
func TestTheWeeksCountStandsWhenAPersonIsNoLongerManaged(t *testing.T) {
	s, store, lacked := wantsRig(t, true)
	titles := s.Catalog.(catalogOf)
	prof, err := s.Profiles.Load(t.Context(), rt.Account, rt.Now)
	require.NoError(t, err)
	found := map[string]wants.Crowd{lacked[0]: {ID: lacked[0], Value: 1, Evidence: 10}}
	_, _, err = store.Replace(t.Context(), rt.Account, func(prev *wants.Record) wants.Record {
		return wants.WorkCrowd(prof, rt.Record(true, titles, rt.Loved()...), titles, found, prev, rt.Now)
	})
	require.NoError(t, err)
	first, _, err := store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	require.Len(t, first.CrowdNew, 1)

	un, _, _ := wantsRig(t, false)
	s.Profiles = un.Profiles
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))
	rec, ok, err := store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, rec.Wants)
	require.Len(t, rec.CrowdNew, 1)
	assert.Equal(t, lacked[0], rec.CrowdNew[0].ID)

	s.Clock.(*clockwork.FakeClock).Advance(wants.NewCrowdWindow)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: rt.Account}))
	_, ok, err = store.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	assert.False(t, ok)
}
