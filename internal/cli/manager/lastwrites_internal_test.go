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

package manager

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/library/readwrite"
)

type countingFlusher struct {
	n   int
	err error
}

func (f *countingFlusher) Flush(context.Context) error { f.n++; return f.err }

// Once the manager has stopped, each of the loop's writers is flushed once
// more: what a pass still finishing told it after its own last flush is
// written, not lost with the process. A writer the manager never built is
// skipped, and one that fails does not keep the others from writing.
func TestTheLoopsWritersAreFlushedOnceTheManagerHasStopped(t *testing.T) {
	first, failing, last := &countingFlusher{}, &countingFlusher{err: errors.New("the store is away")}, &countingFlusher{}
	var never *readwrite.Progress
	assert.NotPanics(t, func() {
		lastWrites(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), first, never, nil, failing, last)
	})
	assert.Equal(t, []int{1, 1, 1}, []int{first.n, failing.n, last.n})
}
