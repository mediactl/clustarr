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

package tuner

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// changedFields walks every field of Config by reflection, which panics on
// one that is unexported: this holds that it names what moved and survives
// the whole struct.
func TestChangedFieldsNamesWhatMoved(t *testing.T) {
	var was, is Config
	require.Empty(t, changedFields(was, is))
	is.Tuners, is.Password = 3, "secret"
	require.Equal(t, []string{"Password", "Tuners"}, sorted(changedFields(was, is)), "names only: never a value")
}

// changedChannels says how a channel list moved, in counts and field names
// alone: a channel added, one removed, and each field that differs in a
// channel both lists hold.
func TestChangedChannelsCountsWhatMoved(t *testing.T) {
	was := []ChannelConfig{{Object: "a", Number: "1", Name: "A"}, {Object: "b", Number: "2"}, {Object: "c", Number: "3"}}
	require.Empty(t, changedChannels(was, was))
	is := []ChannelConfig{{Object: "a", Number: "1", Name: "A One", Category: "News"}, {Object: "b", Number: "2", Category: "News"}, {Object: "d", Number: "4"}}
	require.Equal(t, map[string]int{"Name": 1, "Category": 2, "added": 1, "removed": 1}, changedChannels(was, is))
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
