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

package schema_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/schema"
)

// A spec as the form holds it goes into the kind's message by the served
// form -- an enumerated setting's word as the message's value, a
// reference as the name it names, an object's parts, a list's items with
// their own references, a map, a number, a duration -- and back out of it
// unchanged.
func TestASpecGoesIntoItsMessageAndBack(t *testing.T) {
	dc := root(t, "DownloadClient")
	spec := map[string]any{
		"protocol":   "usenet",
		"enabled":    true,
		"priority":   int64(5),
		"categories": map[string]any{"movie": "films"},
		"usenet": map[string]any{
			"providers": []any{
				map[string]any{"name": "eweka", "host": "news.eweka.nl", "port": int64(563), "tls": true, "secretRef": map[string]any{"name": "eweka-credentials"}},
				map[string]any{"name": "backup", "host": "news.backup.example", "backup": true},
			},
		},
	}
	var m pb.DownloadClient
	require.NoError(t, schema.FromSpec(dc, spec, m.ProtoReflect()))
	assert.Equal(t, pb.Protocol_PROTOCOL_USENET, m.GetProtocol())
	assert.True(t, m.GetEnabled())
	assert.EqualValues(t, 5, m.GetPriority())
	assert.Equal(t, map[string]string{"movie": "films"}, m.GetCategories())
	require.Len(t, m.GetUsenet().GetProviders(), 2)
	assert.Equal(t, "eweka-credentials", m.GetUsenet().GetProviders()[0].GetSecret(), "a reference is the name it names")
	assert.EqualValues(t, 563, m.GetUsenet().GetProviders()[0].GetPort())
	assert.True(t, m.GetUsenet().GetProviders()[1].GetBackup())
	assert.Equal(t, spec, schema.ToSpec(dc, m.ProtoReflect()), "what went in comes out")

	il := root(t, "ImportList")
	list := map[string]any{"refreshInterval": "12h0m0s", "syncLevel": "logOnly", "secretRef": map[string]any{"name": "trakt"}}
	var l pb.ImportList
	require.NoError(t, schema.FromSpec(il, list, l.ProtoReflect()))
	assert.Equal(t, 12*time.Hour, l.GetRefreshInterval().AsDuration())
	assert.Equal(t, "trakt", l.GetSecret())
	assert.Equal(t, list, schema.ToSpec(il, l.ProtoReflect()))
}

// A value its setting cannot take is an error naming the setting, and an
// unset message is an empty spec.
func TestFromSpecRefusesWhatItsSettingCannotTake(t *testing.T) {
	dc := root(t, "DownloadClient")
	for name, spec := range map[string]map[string]any{
		"a word of no value":    {"protocol": "ftp"},
		"a fraction":            {"priority": 1.5},
		"a number out of range": {"torrent": map[string]any{"listenPort": float64(1 << 40)}},
		"a switch of a word":    {"enabled": "yes"},
		"a list of one":         {"usenet": map[string]any{"providers": map[string]any{}}},
		"a map of a list":       {"categories": []any{"films"}},
		"an object of a word":   {"usenet": "eweka"},
		"a reference of a word": {"usenet": map[string]any{"providers": []any{map[string]any{"secretRef": "eweka"}}}},
	} {
		var m pb.DownloadClient
		assert.Error(t, schema.FromSpec(dc, spec, m.ProtoReflect()), name)
	}
	var l pb.ImportList
	err := schema.FromSpec(root(t, "ImportList"), map[string]any{"refreshInterval": "twelve hours"}, l.ProtoReflect())
	require.ErrorContains(t, err, "refreshInterval")

	assert.Empty(t, schema.ToSpec(dc, (&pb.DownloadClient{}).ProtoReflect()))
}

// Mask names each setting an edit's patch changes by its message field: a
// part of an object by a dotted path; a list, a map and a reference
// whole; a setting the form does not know not at all.
func TestMaskNamesWhatThePatchChangesByItsMessageFields(t *testing.T) {
	dc := root(t, "DownloadClient")
	patch := map[string]any{
		"priority":   nil,
		"categories": map[string]any{"movie": "films"},
		"torrent":    map[string]any{"listenPort": int64(6881), "seed": map[string]any{"ratio": "2"}},
		"usenet":     map[string]any{"providers": []any{}},
		"unknown":    true,
	}
	assert.Equal(t, []string{"categories", "priority", "torrent.listen_port", "torrent.seed.ratio", "usenet.providers"}, schema.Mask(dc, patch))
	assert.Equal(t, []string{"secret"}, schema.Mask(root(t, "ImportList"), map[string]any{"secretRef": map[string]any{"name": "trakt"}}))
	assert.Empty(t, schema.Mask(dc, nil))
}
