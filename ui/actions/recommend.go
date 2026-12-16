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


package actions

import (
	"context"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

func recommendationService(d Data) pb.RecommendationServiceClient { return d.Recommendations }

// DismissRecommendation keeps the title key out of account's
// recommendations (the recommendations design, 2026-12-16). It writes no
// Kubernetes object: the data service keeps the dismissals in their bucket.
func (a *Actions) DismissRecommendation(ctx context.Context, account int64, key string) error {
	_, err := ask(ctx, a, "DismissRecommendation", recommendationService,
		func(ctx context.Context, s pb.RecommendationServiceClient) (*pb.DismissRecommendationResponse, error) {
			return s.Dismiss(ctx, &pb.DismissRecommendationRequest{PlexAccountId: account, Key: key})
		})
	if err == nil {
		logging.FromContext(ctx).InfoContext(ctx, "ui action: a recommendation dismissed", "account", account, "key", key)
	}
	return err
}
