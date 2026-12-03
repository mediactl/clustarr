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
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// ApplyImageSet sets an item's artwork from an image set
// (docs/superpowers/specs/2026-10-21-image-sets-design.md), a MediUX or
// ThePosterDB set as Kometa exports it: asked of the data service, which
// takes the set's entry for the item and keeps the overrides the set
// leaves alone. A movie or a series only: the kinds with a Plex provider.
func (a *Actions) ApplyImageSet(ctx context.Context, kind mediakind.Kind, name, yaml string) error {
	if kind != mediakind.Movie && kind != mediakind.Series {
		return fmt.Errorf("%w: a %s takes no image set", ErrInvalid, kind)
	}
	if name == "" || strings.TrimSpace(yaml) == "" {
		return fmt.Errorf("%w: need an item and a set", ErrInvalid)
	}
	got, err := ask(ctx, a, "ApplyImageSet", itemService, func(ctx context.Context, c pb.ItemServiceClient) (*pb.ApplyImageSetResponse, error) {
		return c.ApplyImageSet(ctx, &pb.ApplyImageSetRequest{Kind: MediaKind(string(kind)), Id: name, Yaml: yaml})
	})
	if err != nil {
		return err
	}
	logging.FromContext(ctx).Info("ui action: image set applied",
		"kind", kind, "item", name, "images", got.GetImages(), "seasonImages", got.GetSeasonImages())
	return nil
}
