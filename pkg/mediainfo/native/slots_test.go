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

package native

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Probes of one kind wait for each other, within their own time, and a probe
// that has answered or failed gives its place back.
func TestAProbeWaitsForItsPlace(t *testing.T) {
	p := &Prober{}
	probe := map[string]struct {
		slots chan struct{}
		run   func(context.Context) error
	}{
		"video": {videoProbes, func(ctx context.Context) error { _, _, err := p.Probe(ctx, t.TempDir()+"/none.mkv"); return err }},
		"audio": {audioProbes, func(ctx context.Context) error { _, err := p.ProbeAudio(ctx, t.TempDir()+"/none.flac"); return err }},
	}
	for kind, pr := range probe {
		t.Run(kind, func(t *testing.T) {
			for range cap(pr.slots) {
				pr.slots <- struct{}{}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			require.ErrorIs(t, pr.run(ctx), context.DeadlineExceeded, "the places are taken")
			for other, o := range probe {
				if other != kind {
					require.NotErrorIs(t, o.run(t.Context()), context.DeadlineExceeded, "the other kind has its own")
				}
			}

			<-pr.slots
			for range 3 {
				require.ErrorContains(t, pr.run(t.Context()), "no such file")
			}
			for range cap(pr.slots) - 1 {
				<-pr.slots
			}
			assert.Empty(t, pr.slots, "every probe gave its place back")
		})
	}
}
