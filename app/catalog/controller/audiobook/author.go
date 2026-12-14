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

package audiobook

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/names"
)

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=importexclusions,verbs=get;list;watch

// CreditedAuthor is the author an Audiobook that names none is filed under
// (owner, 2026-12-13: "Our audio book library should include author images
// and metadata like the music library for artist"): the first author its
// metadata credits, when the provider gave that author's ASIN. The first
// one alone, as the audiobook's folder and its album.nfo's album artist
// have one author; a credit without an ASIN identifies no one (the scanner
// never guesses, and neither does this: a name is not an identity), and an
// Audiobook whose document has not landed has no credit yet. An authorRef
// a person, Add New or the Book link set is never replaced.
func CreditedAuthor(m *catalogv1alpha1.Audiobook) (catalogv1alpha1.NamedRef, bool) {
	if m == nil || m.Status.Metadata == nil || len(m.Status.Metadata.Authors) == 0 {
		return catalogv1alpha1.NamedRef{}, false
	}
	if m.Spec.AuthorRef != nil && *m.Spec.AuthorRef != "" {
		return catalogv1alpha1.NamedRef{}, false
	}
	first := m.Status.Metadata.Authors[0]
	if first.ASIN == "" || m.Spec.RootFolderRef == "" || m.Spec.QualityProfileRef == "" {
		return catalogv1alpha1.NamedRef{}, false
	}
	return first, true
}

// ensureAuthor is the Author credit names under m's root folder, created
// when there is none: the Author whose spec.asin is the credit's and whose
// root folder is m's, since an Author has one folder and its artist.nfo
// and photo are written there, beside m's own folder. The Author is found
// by the name it would be created under, then by its ASIN among the
// namespace's Authors (one whose credit was spelled another way when it
// was created), and only then created -- identified by the ASIN alone,
// with m's region, root folder and quality profile, monitored (an Author
// that is not would hold its Audiobooks back, itemread.Monitored), and
// owned by no one: it outlives the Audiobook that caused it, as an Author
// a person added does. A create another Audiobook of the same author won
// is that Author.
//
// ok is false, and nothing is created or to be linked, when an
// ImportExclusion names the author's ASIN -- an author a person deleted
// with "add an exclusion" is not filed again by the next audiobook of
// theirs -- and while the Author of that name is being deleted.
func (r *Reconciler) ensureAuthor(ctx context.Context, m *catalogv1alpha1.Audiobook, credit catalogv1alpha1.NamedRef) (ref string, ok bool, err error) {
	name := names.AudibleAuthor(credit.Name, credit.ASIN, m.Spec.RootFolderRef)
	var au catalogv1alpha1.Author
	switch err := r.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: name}, &au); {
	case err == nil:
		return name, au.DeletionTimestamp.IsZero(), nil
	case !apierrors.IsNotFound(err):
		return "", false, fmt.Errorf("get author %s: %w", name, err)
	}
	var authors catalogv1alpha1.AuthorList
	if err := r.List(ctx, &authors, client.InNamespace(m.Namespace)); err != nil {
		return "", false, fmt.Errorf("list authors: %w", err)
	}
	for i := range authors.Items {
		if a := &authors.Items[i]; a.Spec.ASIN == credit.ASIN && a.Spec.RootFolderRef == m.Spec.RootFolderRef {
			return a.Name, a.DeletionTimestamp.IsZero(), nil
		}
	}
	var exclusions catalogv1alpha1.ImportExclusionList
	if err := r.List(ctx, &exclusions, client.InNamespace(m.Namespace)); err != nil {
		return "", false, fmt.Errorf("list import exclusions: %w", err)
	}
	for i := range exclusions.Items {
		spec := exclusions.Items[i].Spec
		if spec.Kind == catalogv1alpha1.ExclusionKindAuthor && spec.ExternalIDs[catalogv1alpha1.ExclusionIDKeyASIN] == credit.ASIN {
			return "", false, nil
		}
	}
	au = catalogv1alpha1.Author{Spec: catalogv1alpha1.AuthorSpec{
		ASIN:              credit.ASIN,
		Region:            m.Spec.Region,
		Monitored:         new(true),
		QualityProfileRef: m.Spec.QualityProfileRef,
		RootFolderRef:     m.Spec.RootFolderRef,
	}}
	au.Name, au.Namespace = name, m.Namespace
	if err := r.Create(ctx, &au); err != nil && !apierrors.IsAlreadyExists(err) {
		return "", false, fmt.Errorf("create author %s: %w", name, err)
	}
	return name, true, nil
}
