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

package mapping

import (
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// Model.
var (
	_ = enum[clustarrv1.ModelEngine, pb.ModelEngine](clustarrv1.ModelEngineLlamaCpp)
	_ = enum[clustarrv1.ModelMode, pb.ModelMode](clustarrv1.ModelModeAuto, clustarrv1.ModelModeAwake, clustarrv1.ModelModeAsleep)
	_ = enum[clustarrv1.ModelPhase, pb.ModelPhase](
		clustarrv1.ModelPhaseAsleep, clustarrv1.ModelPhaseWaking, clustarrv1.ModelPhaseReady, clustarrv1.ModelPhaseFailed)

	// A pod's resource claims are no setting of a model.
	Models = Kind[clustarrv1.Model, *clustarrv1.Model, *pb.Model]{
		GVK: clustarrv1.GroupVersion.WithKind("Model"), Unexposed: []string{"spec.resources.claims"},
	}
)
