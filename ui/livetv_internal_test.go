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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/iptv/filter"
)

// A provider's filters are the tuner's rules (pkg/iptv/filter), in the
// words the tuner matches on: a filter that says nothing of itself is on.
func TestAProvidersFiltersAreTheTunersRules(t *testing.T) {
	p := &clustarrv1.IPTVProvider{Spec: clustarrv1.IPTVProviderSpec{Filters: []clustarrv1.ChannelFilter{
		{Name: "sports", Type: clustarrv1.FilterType(filter.TypeGroupTitle), Match: "USA: SPORTS"},
		{Name: "hd", Type: clustarrv1.FilterType(filter.TypeCustom), Match: "HD", Enabled: new(false), CaseSensitive: true},
	}}}
	rules := filterRules(mapping.IptvProviders.Message(p))
	require.Len(t, rules, 2)
	assert.Equal(t, filter.Rule{Name: "sports", Type: filter.TypeGroupTitle, Match: "USA: SPORTS", Enabled: true}, rules[0])
	assert.Equal(t, filter.Rule{Name: "hd", Type: filter.TypeCustom, Match: "HD", CaseSensitive: true}, rules[1])
}

// A channel redrawn after an edit has the settings the edit answered and,
// when the answer carries no state, the state the page read.
func TestAnEditedChannelKeepsTheStateThePageRead(t *testing.T) {
	read := &pb.IptvChannel{Id: "espn", Number: "1001", State: &pb.IptvChannelState{Guide: "xmltv/US-ESPN"}}
	got := withSettings(read, &pb.IptvChannel{Id: "espn", Number: "2001"})
	assert.Equal(t, "2001", got.GetNumber())
	assert.Equal(t, "xmltv/US-ESPN", got.GetState().GetGuide())
	got = withSettings(read, &pb.IptvChannel{Id: "espn", State: &pb.IptvChannelState{Guide: "dummy/60"}})
	assert.Equal(t, "dummy/60", got.GetState().GetGuide())
	assert.Equal(t, "1001", read.GetNumber(), "the read is not changed")
}
