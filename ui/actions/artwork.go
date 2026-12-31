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

// ArtworkChange is one image a person changed: its type, of the item, of a
// season (Season set) or of an episode (both), and where it is now -- an
// address, an upload's own (UploadArtwork), or "" for the default again.
type ArtworkChange struct {
	Type            string
	Season, Episode *int32
	URL             string
	// DrawLogo has the title logo drawn on this poster.
	DrawLogo bool
}

// UploadArtwork has the data service store an image for an item and answers
// the address a change names it by. One no change names is removed later.
func (a *Actions) UploadArtwork(ctx context.Context, kind mediakind.Kind, name string, image []byte) (string, error) {
	if kind != mediakind.Movie && kind != mediakind.Series {
		return "", fmt.Errorf("%w: a %s takes no custom images", ErrInvalid, kind)
	}
	if name == "" || len(image) == 0 {
		return "", fmt.Errorf("%w: need an item and an image", ErrInvalid)
	}
	got, err := ask(ctx, a, "UploadArtwork", itemService, func(ctx context.Context, c pb.ItemServiceClient) (*pb.UploadArtworkResponse, error) {
		return c.UploadArtwork(ctx, &pb.UploadArtworkRequest{Kind: MediaKind(string(kind)), Id: name, Image: image})
	})
	if err != nil {
		return "", err
	}
	logging.FromContext(ctx).Info("ui action: image uploaded", "kind", kind, "item", name, "bytes", len(image))
	return got.GetUrl(), nil
}

// SetArtwork changes the images a person chose for an item, those changes
// alone, in one write.
func (a *Actions) SetArtwork(ctx context.Context, kind mediakind.Kind, name string, changes []ArtworkChange) error {
	if kind != mediakind.Movie && kind != mediakind.Series {
		return fmt.Errorf("%w: a %s takes no custom images", ErrInvalid, kind)
	}
	if name == "" || len(changes) == 0 {
		return fmt.Errorf("%w: need an item and an image to change", ErrInvalid)
	}
	req := &pb.SetArtworkRequest{Kind: MediaKind(string(kind)), Id: name}
	for _, c := range changes {
		req.Changes = append(req.Changes, &pb.ArtworkChange{Type: c.Type, Season: c.Season, Episode: c.Episode, Url: c.URL, DrawLogo: c.DrawLogo})
	}
	if _, err := ask(ctx, a, "SetArtwork", itemService, func(ctx context.Context, c pb.ItemServiceClient) (*pb.SetArtworkResponse, error) {
		return c.SetArtwork(ctx, req)
	}); err != nil {
		return err
	}
	logging.FromContext(ctx).Info("ui action: images set", "kind", kind, "item", name, "changes", len(changes))
	return nil
}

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
