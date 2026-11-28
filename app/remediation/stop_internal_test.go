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
	"github.com/stretchr/testify/require"
)

// A stopping loop begins no pass, and says it has stopped once the passes
// that were running have ended.
func TestAStoppingLoopBeginsNoPassAndSaysWhenTheLastEnded(t *testing.T) {
	open := func(c <-chan struct{}) bool {
		select {
		case <-c:
			return false
		default:
			return true
		}
	}
	g := &passGate{}
	require.True(t, g.enter())
	require.True(t, g.enter())
	stopped := g.stop()
	assert.True(t, open(stopped), "the loop said it had stopped with two passes running")
	assert.False(t, g.enter(), "a pass began after the loop was stopped")
	g.leave()
	assert.True(t, open(stopped), "the loop said it had stopped with a pass running")
	g.leave()
	assert.False(t, open(stopped), "the last pass ended and the loop did not say so")
	assert.False(t, open(g.stop()), "a second Stop is the first's answer")
	assert.False(t, g.enter())

	idle := &passGate{}
	assert.False(t, open(idle.stop()), "a loop with no pass running has stopped at once")
}
