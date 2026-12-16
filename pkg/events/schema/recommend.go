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

package schema

import "github.com/mediactl/clustarr/pkg/recommend"

// RecommendTask is one person's recommendation build (spec 2026-12-16): the
// manager's pass hands the recommend agent the person's recent watching and
// their candidates; the agent ranks them with the model and answers in
// clustarr-recommend under the account. It names no custom resource.
type RecommendTask struct {
	recommend.Task
}

// Schema implements Payload.
func (RecommendTask) Schema() string { return "catalog.RecommendTask.v1" }
