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

package users

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// againBuffer is how many passes asked for out of turn wait at most: one
// pass answers every ask of its namespace made before it began.
const againBuffer = 8

// Again asks for namespace's pass now instead of at its next turn: what
// was just changed on plex.tv outside a pass (SetAvatar) is in the
// statuses once it has run. It never waits: where nothing reads the asks
// (a replica that does not hold the lease, a reconciler not set up) the
// next turn's pass is the answer, at most Every later.
func (r *Reconciler) Again(namespace string) {
	if r.again == nil {
		return
	}
	ask := &catalogv1alpha1.PlexSharing{}
	ask.Namespace, ask.Name = namespace, passName
	select {
	case r.again <- event.GenericEvent{Object: ask}:
	default:
	}
}

// SetAvatar sets a profile image on plex.tv, on the owner's token: the
// owner's own when member is 0, else that of the managed member of the
// owner's Plex Home with that plex.tv id. It writes no object. plex.tv
// answers the image's new address only where it lists the account, so the
// namespace's pass is asked for at once: a PlexSharing's status.ownerThumb
// and a PlexUser's status.thumb carry it when that pass has run.
func (r *Reconciler) SetAvatar(ctx context.Context, namespace string, member int64, image []byte) (err error) {
	ctx = logging.Subsystem(ctx, "catalog.plexusers")
	ctx, span := tracing.Start(ctx, "plexusers.SetAvatar")
	defer func() {
		if err != nil {
			tracing.RecordError(span, err)
		}
		span.End()
	}()
	if err := r.TV.SetAvatar(ctx, member, image); err != nil {
		return err
	}
	logging.FromContext(ctx).Info("profile image set on plex.tv", "member", member, "bytes", len(image))
	r.Again(namespace)
	return nil
}
