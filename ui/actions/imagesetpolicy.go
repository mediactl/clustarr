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
	"regexp"

	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// setIDRE is a MediUX set id: its digits.
var setIDRE = regexp.MustCompile(`^[0-9]{1,64}$`)

// SetImageSetPolicy sets how the mediux provider treats an item (spec
// 2026-10-22): auto lets it choose an image set, its absence opts the item
// out; setID pins a set, "" unpins it. One update of the movie's or
// series' imageSet and imageSetID, asked of the data service.
func (a *Actions) SetImageSetPolicy(ctx context.Context, kind mediakind.Kind, name string, auto bool, setID string) error {
	if kind != mediakind.Movie && kind != mediakind.Series {
		return fmt.Errorf("%w: a %s takes no image set", ErrInvalid, kind)
	}
	if name == "" {
		return fmt.Errorf("%w: need a name", ErrInvalid)
	}
	if setID != "" && !setIDRE.MatchString(setID) {
		return fmt.Errorf("%w: %q is not a MediUX set id", ErrInvalid, setID)
	}
	// Automatic is the setting unset, its default; a pin unset is none.
	spec := map[string]any{"imageSet": nil, "imageSetID": nil}
	if !auto {
		spec["imageSet"] = imageSetNone
	}
	if setID != "" {
		spec["imageSetID"] = setID
	}
	if err := a.update(ctx, kind, name, spec); err != nil {
		return err
	}
	logging.FromContext(ctx).Info("ui action: image set policy set", "kind", kind, "item", name, "auto", auto, "setID", setID)
	return nil
}

// imageSetNone is the image set setting that opts an item out, as the
// custom resource spells it.
const imageSetNone = "none"
