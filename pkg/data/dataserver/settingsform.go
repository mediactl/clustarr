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

package dataserver

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

type settingsFormService struct {
	pb.UnimplementedSettingsFormServiceServer
	*Server
}

// GetSettingsForm implements clustarr.v1.SettingsFormService.
func (s settingsFormService) GetSettingsForm(_ context.Context, req *pb.GetSettingsFormRequest) (*pb.SettingField, error) {
	form, ok := mapping.SettingsForms[req.GetKind()]
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "%q is no settings kind", req.GetKind())
	}
	f, err := form()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return f, nil
}
