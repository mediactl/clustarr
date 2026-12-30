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

package prompt_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/recommend/prompt"
)

func TestStandingIsTheVersionedSystemPrompt(t *testing.T) {
	assert.Equal(t, "P3", prompt.Version, "a changed Standing raises the version")
	assert.True(t, strings.HasPrefix(prompt.Standing, "You are the film and television recommender"))
	assert.True(t, strings.HasSuffix(strings.TrimSpace(prompt.Standing), "Answer only in the JSON the request asks for."))
	for _, brand := range []string{"Sonarr", "Radarr", "Lidarr"} {
		assert.NotContains(t, prompt.Standing, brand)
	}
}

func TestStandingTellsTheModelWhatToDoWithAProfile(t *testing.T) {
	flat := strings.Join(strings.Fields(prompt.Standing), " ")
	for _, want := range []string{
		"What they like is what they are for",
		"What they avoid is never shown to you",
		"Their birth year, sex, region and politics are context for the order of what is already eligible: never a reason to choose or refuse a title, and never named, or hinted at, in a reason",
		"wanted on their watchlist, not yet watched",
		"Their profile: one paragraph",
	} {
		assert.Contains(t, flat, want)
	}
}
