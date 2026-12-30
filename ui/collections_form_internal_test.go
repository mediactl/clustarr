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
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The editor's form reads as the collection it says: a collection that
// names no item type holds movies; "Keep Plex's" sends no mode and no
// order; an order belongs to a normal or TMDB collection, never a smart
// one, which its sort orders.
func TestTheCollectionFormReadsAsTheCollectionItSays(t *testing.T) {
	c, err := parseCollectionForm(url.Values{"library": {"Movies"}, "title": {"UP"}})
	require.NoError(t, err)
	assert.Equal(t, pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE, c.GetItemType())
	assert.Nil(t, c.GetSettings())

	c, err = parseCollectionForm(url.Values{"kind": {"normal"}, "itemType": {"show"}, "settings.mode": {"keep"}, "settings.order": {"keep"}})
	require.NoError(t, err)
	assert.Equal(t, pb.PlexItemType_PLEX_ITEM_TYPE_SHOW, c.GetItemType())
	assert.Nil(t, c.GetSettings(), "Plex's own mode and order kept")

	c, err = parseCollectionForm(url.Values{"kind": {"normal"}, "settings.mode": {"hideItems"}, "settings.order": {"alphabetical"}})
	require.NoError(t, err)
	assert.Equal(t, pb.PlexCollectionMode_PLEX_COLLECTION_MODE_HIDE_ITEMS, c.GetSettings().GetMode())
	assert.Equal(t, pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_ALPHABETICAL, c.GetSettings().GetOrder())

	c, err = parseCollectionForm(url.Values{"settings.order": {"alphabetical"}})
	require.NoError(t, err)
	assert.Nil(t, c.GetSettings(), "a smart collection's order is its sort's")
}

// Settling the operators after a field changed reaches a group's
// conditions too: a field the item type lacks becomes its first field.
func TestSettlingReachesAGroupsConditions(t *testing.T) {
	c := &pb.PlexCollection{ItemType: pb.PlexItemType_PLEX_ITEM_TYPE_SHOW, Filter: &pb.PlexFilter{Rules: []*pb.PlexFilterRule{
		{Match: pb.PlexMatch_PLEX_MATCH_ALL, Rules: []*pb.PlexCondition{{Field: "genre", Operator: pb.PlexOperator_PLEX_OPERATOR_CONTAINS}}},
	}}}
	require.NoError(t, editorOp(c, "refresh", ""))
	blank := blankCondition(pb.PlexItemType_PLEX_ITEM_TYPE_SHOW)
	got := c.GetFilter().GetRules()[0].GetRules()[0]
	assert.Equal(t, blank.GetField(), got.GetField(), "a movie's field in a show collection")
	assert.Equal(t, blank.GetOperator(), got.GetOperator())
}

// Topics are one a line, a comma parting two too, each once; a recommended
// collection reads none (the CRD refuses them on one).
func TestTheCollectionFormReadsTopics(t *testing.T) {
	c, err := parseCollectionForm(url.Values{"kind": {"normal"}, "topics": {"westerns\n horror , westerns\n\n"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"westerns", "horror"}, c.GetTopics())

	c, err = parseCollectionForm(url.Values{"kind": {"recommended"}, "itemType": {"movie"}, "topics": {"westerns"}})
	require.NoError(t, err)
	assert.Empty(t, c.GetTopics())
}

// A smart collection of members keeps its switch, unwatched and sort, and
// is ordered by its sort alone; off, none of them is read.
func TestTheCollectionFormReadsASmartCollectionOfMembers(t *testing.T) {
	c, err := parseCollectionForm(url.Values{
		"kind": {"normal"}, "members.smart": {"1"}, "members.smart.unwatched": {"1"},
		"sort.field": {"random"}, "sort.descending": {"1"}, "settings.order": {"alphabetical"},
		"member.0.kind": {"Movie"}, "member.0.name": {"up-2009"},
	})
	require.NoError(t, err)
	assert.Equal(t, &pb.PlexSmart{Unwatched: true}, c.GetMembers().GetSmart())
	assert.Equal(t, &pb.PlexSort{Field: "random", Descending: true}, c.GetSort())
	assert.Nil(t, c.GetSettings(), "an order is refused beside smart: the sort orders it")

	c, err = parseCollectionForm(url.Values{
		"kind": {"normal"}, "members.smart.unwatched": {"1"}, "sort.field": {"random"}, "settings.order": {"alphabetical"},
	})
	require.NoError(t, err)
	assert.Nil(t, c.GetMembers().GetSmart())
	assert.Nil(t, c.GetSort(), "a collection that is not smart has no sort")
	assert.Equal(t, pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_ALPHABETICAL, c.GetSettings().GetOrder())

	c, err = parseCollectionForm(url.Values{
		"kind": {"recommended"}, "itemType": {"show"}, "recommended.smart": {"1"}, "sort.field": {"keep"},
	})
	require.NoError(t, err)
	assert.Equal(t, &pb.PlexSmart{}, c.GetRecommended().GetSmart())
	assert.Nil(t, c.GetSort(), "Plex's own sort is no sort")

	_, err = parseCollectionForm(url.Values{"kind": {"recommended"}, "itemType": {"show"}, "recommended.smart": {"1"}, "sort.descending": {"1"}})
	require.Error(t, err)
}

// The title a smart declaration for everyone is offered: without its
// {name} and the "for" that led to it.
func TestDroppingTheNameFromADeclarationsTitle(t *testing.T) {
	for title, want := range map[string]string{
		"Recommended Movies for {name}": "Recommended Movies",
		"Recommended for {name}":        "Recommended",
		"Picks, {name}":                 "Picks,",
		"{name}'s picks":                "'s picks",
		"{name}":                        "{name}",
	} {
		got, ok := dropName(title)
		assert.Equal(t, want, got, title)
		assert.Equal(t, title != "{name}", ok, title)
	}
	_, ok := dropName("Recommended Movies")
	assert.False(t, ok, "no name to drop")

	c := &pb.PlexCollection{Title: "Recommended Movies for {name}"}
	require.NoError(t, editorOp(c, "drop-name", ""))
	assert.Equal(t, "Recommended Movies", c.GetTitle())
	require.ErrorIs(t, editorOp(c, "drop-name", ""), errEditorOp)
}

// What the page says of a person is a count, never a title or a profile.
func TestWhatThePageSaysOfAPerson(t *testing.T) {
	for name, tc := range map[string]struct {
		p    *pb.PlexRecommendedPerson
		want string
	}{
		"waiting":      {&pb.PlexRecommendedPerson{State: "Waiting", Evidence: 1}, "Waiting: 1 of 3 titles of evidence"},
		"waiting none": {&pb.PlexRecommendedPerson{State: "Waiting"}, "Waiting: 0 of 3 titles of evidence"},
		"too few":      {&pb.PlexRecommendedPerson{State: "Listed", Picks: 3}, "Listed, too few titles that suit them"},
		"listed":       {&pb.PlexRecommendedPerson{State: "Listed", Picks: 4}, "Listed: 4 titles"},
		"unknown":      {&pb.PlexRecommendedPerson{}, ""},
	} {
		assert.Equal(t, tc.want, personStatus(tc.p), name)
	}
}
