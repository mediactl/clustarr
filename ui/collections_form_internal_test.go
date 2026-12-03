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
