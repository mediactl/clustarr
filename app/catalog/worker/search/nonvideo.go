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

package search

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/identity"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// The non-video half of the snapshot: an album, a book, an audiobook or a
// comic issue, each read with the container it belongs to (the Artist, the
// Author, the Comic), because that is where its creator's name -- and, when
// the item does not override it, its QualityProfile -- lives.
//
// None of these has an id an indexer takes, so each is searched by text
// (BuildSearchRequest's "<creator> <title>" and "<series> <issue>") and
// identified by what a release's title names (pkg/decision's
// identity_nonvideo.go). Every year is read in UTC: metav1.Time decodes into
// the local zone, and a year read locally is wrong by one near New Year
// (CLAUDE.md).

// AlbumIdentity is identity.Album: the Album's identity, which the RSS
// matcher's index keys share (app/catalog/identity).
func AlbumIdentity(a *catalogv1alpha1.Album, artist *catalogv1alpha1.Artist) decision.Identity {
	return identity.Album(a, artist)
}

// BookIdentity is identity.Book.
func BookIdentity(b *catalogv1alpha1.Book, author *catalogv1alpha1.Author) decision.Identity {
	return identity.Book(b, author)
}

// AudiobookIdentity is identity.Audiobook.
func AudiobookIdentity(ab *catalogv1alpha1.Audiobook) decision.Identity {
	return identity.Audiobook(ab)
}

// IssueIdentity is identity.Issue.
func IssueIdentity(iss *catalogv1alpha1.Issue, comic *catalogv1alpha1.Comic) decision.Identity {
	return identity.Issue(iss, comic)
}

// utcYear is t's year in UTC, 0 when t is unknown (identity.UTCYear).
func utcYear(t *metav1.Time) int { return identity.UTCYear(t) }

// releasedBy reports whether an item dated d is out at now. An unknown date
// counts as released: unlike an unaired episode, whose fakes are common and
// whose air date is always known once it is scheduled, an album, book or
// issue with no date is almost always an old one a provider never dated,
// and Lidarr, Readarr and Mylar all decide a release for one without an
// availability rule.
func releasedBy(d *metav1.Time, now time.Time) bool {
	return d == nil || !d.After(now)
}

// firstCreator is the creator a text query names.
func firstCreator(id decision.Identity) string {
	if len(id.Creators) == 0 {
		return ""
	}
	return id.Creators[0]
}

// firstTitle is the title a text query names.
func firstTitle(id decision.Identity) string {
	if len(id.Titles) == 0 {
		return ""
	}
	return id.Titles[0]
}

// NonVideoItem is what a decision about one album, book, audiobook or comic
// issue reads off the cluster: the profile it ranks under, whether it is
// monitored and out, and what it is (its decision.Identity). The file it
// already has is the manager's item-state input (ADR-0019 §6.6).
type NonVideoItem struct {
	// QualityProfileRef is the item's own override, else its container's
	// (Artist, Author); an Issue always takes its Comic's.
	QualityProfileRef string
	// Monitored is the item's own spec.monitored (default true).
	Monitored bool
	// Available is releasedBy on the item's date.
	Available bool
	// Identity is AlbumIdentity, BookIdentity, AudiobookIdentity or
	// IssueIdentity.
	Identity decision.Identity
	// Owner is the grab owner (ADR-0019 §6.1), keyed as the item path keys
	// it (itemread.Ref: "Album", never the media kind "album", or the
	// intake parks a candidate no grab stage takes): the item itself, or an
	// Issue's Comic. Its schema.BlockScopeOf is the scope a search or an RSS
	// match asks the release index's block state for (§6.14).
	Owner schema.ItemRef
}

// ReadNonVideo reads the album, book, audiobook or issue ref names, with the
// container it belongs to (the Artist, the Author, the Comic) -- where its
// creator's name and, when the item does not override it, its QualityProfile
// live.
//
// It is exported so app/catalog/worker/rssmatcher decides a release for one
// of these items from exactly the input the search worker's snapshot does:
// an RSS decision and a search decision about one item must agree on what it
// is and what it already has. Any other kind is an error. A Get failure is
// wrapped with %w, so a NotFound item or container is still
// apierrors.IsNotFound to the caller.
func ReadNonVideo(ctx context.Context, c client.Reader, ns string, ref commonv1.MediaRef, now time.Time) (NonVideoItem, error) {
	var v NonVideoItem
	key := client.ObjectKey{Namespace: ns, Name: ref.Name}

	switch ref.Kind {
	case commonv1.MediaKindAlbum:
		var a catalogv1alpha1.Album
		if err := c.Get(ctx, key, &a); err != nil {
			return v, fmt.Errorf("get Album %s/%s: %w", ns, ref.Name, err)
		}
		var artist catalogv1alpha1.Artist
		if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: a.Spec.ArtistRef}, &artist); err != nil {
			return v, fmt.Errorf("get Artist %s/%s: %w", ns, a.Spec.ArtistRef, err)
		}
		// An album ranks against its own override, else its artist's.
		v.QualityProfileRef = ptr.Deref(a.Spec.QualityProfileRef, artist.Spec.QualityProfileRef)
		v.Monitored = ptr.Deref(a.Spec.Monitored, true)
		v.Available = a.Status.Metadata == nil || releasedBy(a.Status.Metadata.ReleaseDate, now)
		v.Identity = AlbumIdentity(&a, &artist)
		v.Owner = itemread.Ref(&a)
		return v, nil

	case commonv1.MediaKindBook:
		var b catalogv1alpha1.Book
		if err := c.Get(ctx, key, &b); err != nil {
			return v, fmt.Errorf("get Book %s/%s: %w", ns, ref.Name, err)
		}
		var author *catalogv1alpha1.Author
		profile := ptr.Deref(b.Spec.QualityProfileRef, "")
		if name := ptr.Deref(b.Spec.AuthorRef, ""); name != "" {
			author = &catalogv1alpha1.Author{}
			if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, author); err != nil {
				return v, fmt.Errorf("get Author %s/%s: %w", ns, name, err)
			}
			if profile == "" {
				profile = author.Spec.QualityProfileRef
			}
		}
		v.QualityProfileRef = profile
		v.Monitored = ptr.Deref(b.Spec.Monitored, true)
		v.Available = b.Status.Metadata == nil || releasedBy(b.Status.Metadata.ReleaseDate, now)
		v.Identity = BookIdentity(&b, author)
		v.Owner = itemread.Ref(&b)
		return v, nil

	case commonv1.MediaKindAudiobook:
		var ab catalogv1alpha1.Audiobook
		if err := c.Get(ctx, key, &ab); err != nil {
			return v, fmt.Errorf("get Audiobook %s/%s: %w", ns, ref.Name, err)
		}
		v.QualityProfileRef = ab.Spec.QualityProfileRef
		v.Monitored = ptr.Deref(ab.Spec.Monitored, true)
		v.Available = ab.Status.Metadata == nil || releasedBy(ab.Status.Metadata.ReleaseDate, now)
		v.Identity = AudiobookIdentity(&ab)
		v.Owner = itemread.Ref(&ab)
		return v, nil

	case commonv1.MediaKindIssue:
		var iss catalogv1alpha1.Issue
		if err := c.Get(ctx, key, &iss); err != nil {
			return v, fmt.Errorf("get Issue %s/%s: %w", ns, ref.Name, err)
		}
		var comic catalogv1alpha1.Comic
		if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: iss.Spec.ComicRef}, &comic); err != nil {
			return v, fmt.Errorf("get Comic %s/%s: %w", ns, iss.Spec.ComicRef, err)
		}
		// Issues are ranked against the owning Comic's profile; an Issue
		// carries none of its own.
		v.QualityProfileRef = comic.Spec.QualityProfileRef
		v.Monitored = ptr.Deref(iss.Spec.Monitored, true)
		v.Available = releasedBy(iss.Status.Date, now)
		v.Identity = IssueIdentity(&iss, &comic)
		v.Owner = itemread.Ref(&comic)
		return v, nil
	}
	return v, fmt.Errorf("unsupported media kind %q", ref.Kind)
}

// nonVideoIDs is the request half of a non-video snapshot: the title, the
// creator and the issue number the text query names. No year:
// schema.SearchRequest.Year narrows a movie search only.
func nonVideoIDs(id decision.Identity) TargetIDs {
	return TargetIDs{
		Title:   firstTitle(id),
		Creator: firstCreator(id),
		Issue:   id.Issue,
	}
}
