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
	"context"
	"fmt"

	"github.com/mediactl/clustarr/pkg/events"
)

// A task the loop published is published again only on evidence it is
// lost (the architect's ruling on set 16b's start, 2026-11-29): the work
// stream holds it no more, and the stream gave up on it nowhere. A task the
// stream holds is pending or being delivered; one a worker answered moved
// its record past requested; one dead-lettered failed for a reason and
// follows the planner's failure path (its timeout), never a republish that
// would run it again forever. Memory of the last publish -- a book, a tick
// -- is empty at every start, and republished every request in flight.

// SubjectReader reads which subjects a stream holds (events.StreamAdmin's
// Subjects): the evidence read.
type SubjectReader interface {
	Subjects(ctx context.Context, stream, filter string) ([]string, error)
}

// TaskHeld reports whether the task published on subject (a filter may
// match it on every lane or pool) is held: stored in stream, or, with its
// msgID, dead-lettered. ok is false when bus reads no stream: no evidence,
// and so no republish.
func TaskHeld(ctx context.Context, bus any, stream, subject, msgID string) (held, ok bool, err error) {
	r, ok := bus.(SubjectReader)
	if !ok {
		return false, false, nil
	}
	stored, err := r.Subjects(ctx, stream, subject)
	if err != nil {
		return false, true, fmt.Errorf("read the stored tasks on %s: %w", subject, err)
	}
	if len(stored) > 0 || msgID == "" {
		return len(stored) > 0, true, nil
	}
	dlq, _ := events.DeadLetterEnvelope(&events.Envelope{ID: msgID}, subject, 0, "", "")
	dead, err := r.Subjects(ctx, events.StreamDLQ, dlq)
	if err != nil {
		return false, true, fmt.Errorf("read the dead letters of %s: %w", msgID, err)
	}
	return len(dead) > 0, true, nil
}

// TaskStored is TaskHeld as the planners take it: nil when not read, else
// whether the task is held (not lost).
func TaskStored(ctx context.Context, bus any, stream, subject, msgID string) (*bool, error) {
	held, ok, err := TaskHeld(ctx, bus, stream, subject, msgID)
	if err != nil || !ok {
		return nil, err
	}
	return &held, nil
}
