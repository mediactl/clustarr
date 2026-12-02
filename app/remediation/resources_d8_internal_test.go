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

package remediation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestAGoneResourceIsForgottenAfterItsReplayedKeysPass (the ADR-0025 batch,
// D8): a resumed start forgets the objects its reckoning found recorded and
// gone once it settles -- after the passes of the keys their replay named,
// which its plan queued -- and writes no handled version or resources
// cursor (its replay records each as it goes); left unforgotten, a gone
// object would be woken again at every start.
func TestAGoneResourceIsForgottenAfterItsReplayedKeysPass(t *testing.T) {
	w, _, p, _ := floorHarness(t)
	w.passesAll = false // a resumed start
	w.resources = []resourceAt{{resourceName: resourceName{"Movie", "media", "kept"}, version: "7"}}
	w.gone = []resourceName{{"Movie", "media", "deleted"}}
	p.take()
	w.settledResources()
	assert.Equal(t, []string{"forget Movie/deleted"}, p.take())
}
