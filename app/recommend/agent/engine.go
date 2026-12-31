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

package agent

import (
	"context"
	"fmt"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// Engine is the handler of events.ConsumerRecommendTrain: the recommendation
// engine's two tasks (ADR-0034), one at a time.
type Engine struct {
	Ratings *Ratings
	Trainer *Trainer
}

// Handle is the consumer's handler. Both tasks take minutes, so it
// heartbeats.
func (e *Engine) Handle(ctx context.Context, m events.Message) error {
	ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.agent"), "recommend.agent.Engine")
	defer span.End()
	env := m.Envelope()
	var err error
	switch env.Schema {
	case (schema.RecommendRatingsTask{}).Schema():
		var task schema.RecommendRatingsTask
		if derr := schema.Decode(env.Schema, env.Data, &task); derr != nil {
			return events.Discard("undecodable ratings task", derr)
		}
		defer keepAlive(ctx, m)()
		err = e.Ratings.Fetch(ctx, task.Dataset)
	case (schema.RecommendTrainTask{}).Schema():
		var task schema.RecommendTrainTask
		if derr := schema.Decode(env.Schema, env.Data, &task); derr != nil {
			return events.Discard("undecodable training", derr)
		}
		defer keepAlive(ctx, m)()
		err = e.Trainer.handle(ctx, task)
	default:
		return events.Discard("not a recommendation engine task", fmt.Errorf("schema %q", env.Schema))
	}
	tracing.RecordError(span, err)
	return err
}
