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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// The Collections page's writes
// (docs/superpowers/specs/2026-11-10-plex-collections-design.md), asked of
// the data service (ADR-0028): a PlexCollection's settings are created,
// replaced whole and deleted, never its state, which cluster-plex alone
// writes. The page checks the settings first (pkg/plexfilter.Validate);
// the CRD's CEL rules check them again.

// resourceName is a name an object of the cluster takes: a DNS-1123
// subdomain.
var resourceName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

func validName(name string) error {
	if len(name) > 253 || !resourceName.MatchString(name) {
		return fmt.Errorf("%w: name %q", ErrInvalid, name)
	}
	return nil
}

func plexCollectionService(d Data) pb.PlexCollectionServiceClient { return d.PlexCollections }

// CreatePlexCollection creates a PlexCollection named name with the
// settings c carries; one of the name is [ErrConflict].
func (a *Actions) CreatePlexCollection(ctx context.Context, name string, c *pb.PlexCollection) (*pb.PlexCollection, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	msg := proto.Clone(c).(*pb.PlexCollection)
	msg.Id = name
	got, err := ask(ctx, a, "CreatePlexCollection", plexCollectionService, func(ctx context.Context, s pb.PlexCollectionServiceClient) (*pb.PlexCollection, error) {
		return s.CreatePlexCollection(ctx, &pb.CreatePlexCollectionRequest{PlexCollection: msg})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: collection created", "name", name)
	}
	return got, err
}

// UpdatePlexCollection replaces a PlexCollection's settings whole -- a
// poster or a summary the editor cleared is cleared -- as long as they are
// still at generation, the one the editor read: one edited since is
// [ErrConflict], never overwritten.
func (a *Actions) UpdatePlexCollection(ctx context.Context, name string, generation int64, c *pb.PlexCollection) error {
	if err := validName(name); err != nil {
		return err
	}
	if generation < 1 {
		return fmt.Errorf("%w: no generation read", ErrInvalid)
	}
	msg := proto.Clone(c).(*pb.PlexCollection)
	msg.Id, msg.Generation = name, generation
	_, err := ask(ctx, a, "UpdatePlexCollection", plexCollectionService, func(ctx context.Context, s pb.PlexCollectionServiceClient) (*pb.PlexCollection, error) {
		return s.UpdatePlexCollection(ctx, &pb.UpdatePlexCollectionRequest{PlexCollection: msg, UpdateMask: updateMaskOf(msg)})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: collection updated", "name", name)
	}
	return err
}

// editedMask is every setting the editor's form shows. Never named, so an
// update leaves them as they stand: labels and a recommended collection's
// rows, which the form does not render (a whole-spec replace would erase
// them), and a recommended collection's members, which the manager writes.
// Topics are the form's on every collection; a recommended one is refused
// them, so naming them there only clears what cannot be.
var editedMask = []string{
	"library", "title", "item_type", "filter", "sort", "limit", "tmdb_collection",
	"summary", "sort_title", "poster", "background", "settings", "visibility", "topics",
}

// recommendedParts are the parts of a recommended collection's setting the
// form shows: every one but rows and everyone, and smart whole (the switch
// and its unwatched).
var recommendedParts = []string{
	"recommended.users", "recommended.prompt", "recommended.limit", "recommended.url", "recommended.model",
	"recommended.smart",
}

// updateMaskOf is the settings an update of c writes: those the form shows.
// A recommended collection names its parts but rows and leaves its members
// (the manager's); any other names members whole -- so members.smart, which
// the form shows beside them, is written with them and never erased --
// and recommended whole, so a collection that stops being one loses both.
func updateMaskOf(c *pb.PlexCollection) *fieldmaskpb.FieldMask {
	paths := slices.Clone(editedMask)
	if c.GetRecommended() != nil {
		return &fieldmaskpb.FieldMask{Paths: append(paths, recommendedParts...)}
	}
	return &fieldmaskpb.FieldMask{Paths: append(paths, "members", "recommended")}
}

// DeletePlexCollection deletes a PlexCollection; cluster-plex's finalizer
// deletes the Plex collection first.
func (a *Actions) DeletePlexCollection(ctx context.Context, name string) error {
	if err := validName(name); err != nil {
		return err
	}
	_, err := ask(ctx, a, "DeletePlexCollection", plexCollectionService, func(ctx context.Context, s pb.PlexCollectionServiceClient) (*pb.DeletePlexCollectionResponse, error) {
		return s.DeletePlexCollection(ctx, &pb.DeletePlexCollectionRequest{Id: name})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: collection deleted", "name", name)
	}
	return err
}

// PlexCollectionName is a new collection's resource name from its title:
// lower case, accents dropped, every other run of characters one dash, at
// most 63 characters. A title with no Latin letter or digit (ポケモン) is
// named collection-<the first 10 hex of its SHA-256>, the same name for
// the same title.
func PlexCollectionName(title string) string {
	return titleName(title, "collection-")
}

// titleName is a resource name from a title: lower case, accents dropped,
// every other run of characters one dash, at most 63 characters; a title
// with no Latin letter or digit is prefix and the first 10 hex of its
// SHA-256.
func titleName(title, prefix string) string {
	folded, _, err := transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), title)
	if err != nil {
		folded = title
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(folded) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			continue
		}
		dash = true
	}
	name := b.String()
	if name == "" {
		sum := sha256.Sum256([]byte(title))
		return prefix + hex.EncodeToString(sum[:5])
	}
	if len(name) > 63 {
		name = strings.TrimRight(name[:63], "-")
	}
	return name
}
