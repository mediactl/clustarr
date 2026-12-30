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
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// CreateManaged makes a managed member of the owner's Plex Home on plex.tv,
// on the owner's token: a profile with no Plex account of its own, under
// the restriction profile (empty for none). It writes no object: a
// PlexUser that declares the member (home) is the caller's to create, and
// the member is in the PlexSharing's state once the namespace's pass,
// asked for at once, has read plex.tv again.
//
// The call to plex.tv is not idempotent and what it answers for a name the
// Home already has was not seen, so the Home is read first and a member of
// that name (any case; the owner and the guest included) is
// sharing.ErrMemberExists, with nothing sent. A Home that cannot be read
// creates nothing; an account with no Home yet reads as no members.
func (r *Reconciler) CreateManaged(ctx context.Context, namespace, name, profile string) (_ sharing.HomeMember, err error) {
	ctx = logging.Subsystem(ctx, "catalog.plexusers")
	ctx, span := tracing.Start(ctx, "plexusers.CreateManaged")
	defer func() {
		if err != nil {
			tracing.RecordError(span, err)
		}
		span.End()
	}()
	name = strings.TrimSpace(name)
	home, err := r.TV.ListHome(ctx)
	if err != nil {
		return sharing.HomeMember{}, err
	}
	for _, m := range home {
		if strings.EqualFold(m.Title, name) {
			return sharing.HomeMember{}, fmt.Errorf("%w: %s", sharing.ErrMemberExists, name)
		}
	}
	m, err := r.TV.CreateManaged(ctx, name, profile)
	if err != nil {
		return sharing.HomeMember{}, err
	}
	logging.FromContext(ctx).InfoContext(ctx, "managed Home member made on plex.tv", "member", m.ID)
	r.Again(namespace)
	return m, nil
}
