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
	"cmp"
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// accessService answers what a plex.tv account may do in clustarr
// (docs/superpowers/specs/2026-12-15-plex-sign-in-and-opds-design.md §2.2),
// from the PlexSharings and PlexUsers the manager keeps in step with
// plex.tv.
type accessService struct {
	pb.UnimplementedAccessServiceServer
	*Server
}

// Authorize is one account's principal. The owner is matched by the account
// id its PlexSharing's status carries, or by its username; a PlexUser by
// the id, username or email plex.tv reported, or by the account its spec
// names. An account matched nowhere, or whose share grants nothing, is
// ROLE_UNSPECIFIED with the reason.
func (s accessService) Authorize(ctx context.Context, req *pb.AuthorizeRequest) (*pb.Principal, error) {
	id, login := req.GetPlexAccountId(), strings.TrimSpace(req.GetLogin())
	if id == 0 && login == "" {
		return nil, status.Error(codes.InvalidArgument, "the request names no account")
	}
	same := func(accountID int64, names ...string) bool {
		if id != 0 {
			return accountID != 0 && accountID == id
		}
		for _, n := range names {
			if n != "" && strings.EqualFold(n, login) {
				return true
			}
		}
		return false
	}

	var owner *pb.Principal
	if err := eachOf(ctx, s.Server, catalogv1alpha1.GroupVersion.WithKind("PlexSharing"), func(ps *catalogv1alpha1.PlexSharing) bool {
		if !same(ps.Status.OwnerID, ps.Status.Owner) || ps.Status.OwnerID == 0 {
			return true
		}
		owner = &pb.Principal{
			Role: pb.Role_ROLE_ADMIN, PlexAccountId: ps.Status.OwnerID, Username: ps.Status.Owner,
			OpdsGeneration: ps.Spec.OPDSGeneration, Reason: "the Plex server's owner",
			Title: ps.Status.OwnerTitle, Thumb: ps.Status.OwnerThumb,
		}
		return false
	}); err != nil {
		return nil, err
	}
	if owner != nil {
		return owner, nil
	}

	var user *pb.Principal
	if err := eachOf(ctx, s.Server, catalogv1alpha1.GroupVersion.WithKind("PlexUser"), func(u *catalogv1alpha1.PlexUser) bool {
		if !same(u.Status.ID, u.Status.Username, u.Status.Email, u.Spec.Account) {
			return true
		}
		user = principalOf(u)
		return false
	}); err != nil {
		return nil, err
	}
	if user != nil {
		return user, nil
	}
	return &pb.Principal{
		PlexAccountId: id,
		Reason:        "the account is neither the Plex server's owner nor a user it is shared with",
	}, nil
}

// principalOf is what a PlexUser's share lets its account do.
func principalOf(u *catalogv1alpha1.PlexUser) *pb.Principal {
	p := &pb.Principal{
		PlexAccountId: u.Status.ID, Username: u.Status.Username, OpdsGeneration: u.Spec.OPDSGeneration,
		PlexUser: u.Namespace + "/" + u.Name,
		Title:    u.Status.Title, Thumb: u.Status.Thumb,
	}
	switch {
	case u.Status.ID == 0:
		p.Reason = "plex.tv has not yet reported the user's account"
	case u.Status.State != catalogv1alpha1.PlexUserActive:
		p.Reason = "the user's share is " + cmp.Or(string(u.Status.State), "not yet synced") + ", not Active"
	case u.Spec.Admin:
		p.Role, p.Reason = pb.Role_ROLE_ADMIN, "a user marked admin"
	case u.Spec.Share.AllowDownloads:
		p.Role, p.Reason = pb.Role_ROLE_READER, "a user whose share allows downloads"
	default:
		p.Reason = "the user's share does not allow downloads"
	}
	return p
}

// eachOf visits every object of a settings kind in the server's namespace,
// page by page, until visit answers false.
func eachOf[T any, PT interface {
	*T
	client.Object
}](ctx context.Context, s *Server, gvk schema.GroupVersionKind, visit func(PT) bool) error {
	q := data.Query{Namespace: s.namespace, OrderBy: []data.Order{{Path: "metadata.name"}}, Limit: MaxPageSize}
	for {
		more := true
		meta, err := s.layer.List(ctx, gvk, q, func(o data.Object) error {
			if !more {
				return nil
			}
			obj := PT(new(T))
			if err := decodeObject(o, obj); err != nil {
				return err
			}
			more = visit(obj)
			return nil
		})
		if err != nil {
			return refusal(err)
		}
		if !more || meta.Continue == "" {
			return nil
		}
		q.Continue = meta.Continue
	}
}
