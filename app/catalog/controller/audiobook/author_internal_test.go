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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/names"
)

// This file is an internal test so it can drive ensureAuthor, which only
// the reconcile calls; the pass that calls it is proven against a real
// store and the gateway's own answer in reconciler_test.go.

const (
	rowlingASIN = "B000AP9A6K"
	rowlingName = "J.K. Rowling"
)

// creditedAudiobook is an Audiobook of the audio root whose metadata
// credits authors, in order.
func creditedAudiobook(name string, authors ...catalogv1alpha1.NamedRef) *catalogv1alpha1.Audiobook {
	m := &catalogv1alpha1.Audiobook{Spec: catalogv1alpha1.AudiobookSpec{
		ASIN: "B0F14RPXHR", Region: catalogv1alpha1.AudiobookRegionUK,
		QualityProfileRef: "audiobook", RootFolderRef: "audio",
	}}
	m.Name, m.Namespace = name, "media"
	if authors != nil {
		m.Status.Metadata = &catalogv1alpha1.AudiobookMetadata{Title: name, Authors: authors}
	}
	return m
}

func rowling() catalogv1alpha1.NamedRef {
	return catalogv1alpha1.NamedRef{Name: rowlingName, ASIN: rowlingASIN}
}

// The author an Audiobook is filed under is the first its metadata credits,
// and only one the provider identified: never when the Audiobook names an
// author already, has no document yet, or the credit carries a name alone.
func TestCreditedAuthor(t *testing.T) {
	linked := creditedAudiobook("linked", rowling())
	linked.Spec.AuthorRef = new("someone")
	emptyRef := creditedAudiobook("empty-ref", rowling())
	emptyRef.Spec.AuthorRef = new("")
	noRoot := creditedAudiobook("no-root", rowling())
	noRoot.Spec.RootFolderRef = ""
	for _, tc := range []struct {
		name string
		m    *catalogv1alpha1.Audiobook
		want string
	}{
		{"the first credited author", creditedAudiobook("a", rowling(), catalogv1alpha1.NamedRef{Name: "Jack Thorne", ASIN: "B01EXAMPLE"}), rowlingASIN},
		{"an empty authorRef still takes it", emptyRef, rowlingASIN},
		{"an author already named is kept", linked, ""},
		{"a first credit without an ASIN names no one, and the second is not taken", creditedAudiobook("b", catalogv1alpha1.NamedRef{Name: "Anonymous"}, rowling()), ""},
		{"no credit", creditedAudiobook("c", []catalogv1alpha1.NamedRef{}...), ""},
		{"no document yet", creditedAudiobook("d"), ""},
		{"no root folder of its own", noRoot, ""},
		{"no Audiobook", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CreditedAuthor(tc.m)
			assert.Equal(t, tc.want != "", ok)
			assert.Equal(t, tc.want, got.ASIN)
		})
	}
}

func authorsOf(t *testing.T, c client.Client) []catalogv1alpha1.Author {
	t.Helper()
	var list catalogv1alpha1.AuthorList
	require.NoError(t, c.List(t.Context(), &list, client.InNamespace("media")))
	return list.Items
}

// The first audiobook of an author under a root folder creates the Author:
// identified by the ASIN alone, in the audiobook's region, under its root
// folder and profile, monitored. The author's next audiobook finds it, and
// so does one whose credit spells the name another way.
func TestEnsureAuthorCreatesTheAuthorOnce(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()
	r := &Reconciler{Client: c}
	want := names.AudibleAuthor(rowlingName, rowlingASIN, "audio")

	ref, ok, err := r.ensureAuthor(t.Context(), creditedAudiobook("stone", rowling()), rowling())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, want, ref)

	authors := authorsOf(t, c)
	require.Len(t, authors, 1)
	au := authors[0]
	assert.Equal(t, want, au.Name)
	assert.Equal(t, catalogv1alpha1.AuthorSpec{
		ASIN: rowlingASIN, Region: catalogv1alpha1.AudiobookRegionUK, Monitored: new(true),
		QualityProfileRef: "audiobook", RootFolderRef: "audio",
	}, au.Spec, "the ASIN is the identity: no Open Library key, nothing else chosen for the person")
	assert.Empty(t, au.OwnerReferences, "the Author outlives the Audiobook that caused it")

	ref, ok, err = r.ensureAuthor(t.Context(), creditedAudiobook("chamber", rowling()), rowling())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, want, ref)

	respelled := catalogv1alpha1.NamedRef{Name: "J. K. Rowling (author)", ASIN: rowlingASIN}
	require.NotEqual(t, want, names.AudibleAuthor(respelled.Name, respelled.ASIN, "audio"), "the spelling names another object")
	ref, ok, err = r.ensureAuthor(t.Context(), creditedAudiobook("azkaban", respelled), respelled)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, want, ref, "found by its ASIN under this root folder")
	assert.Len(t, authorsOf(t, c), 1)
}

// An Author is of one root folder: the same author's audiobook under
// another gets its own, and an author of books of the same name is not it.
func TestEnsureAuthorIsPerRootFolder(t *testing.T) {
	ofBooks := &catalogv1alpha1.Author{Spec: catalogv1alpha1.AuthorSpec{
		OpenLibraryID: "OL23919A", QualityProfileRef: "ebook", RootFolderRef: "books",
	}}
	ofBooks.Name, ofBooks.Namespace = names.Author(rowlingName, "OL23919A"), "media"
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(ofBooks).Build()
	r := &Reconciler{Client: c}

	first, ok, err := r.ensureAuthor(t.Context(), creditedAudiobook("stone", rowling()), rowling())
	require.NoError(t, err)
	require.True(t, ok)
	assert.NotEqual(t, ofBooks.Name, first)

	kids := creditedAudiobook("stone-kids", rowling())
	kids.Spec.RootFolderRef = "audio-kids"
	second, ok, err := r.ensureAuthor(t.Context(), kids, rowling())
	require.NoError(t, err)
	require.True(t, ok)
	assert.NotEqual(t, first, second)
	assert.Len(t, authorsOf(t, c), 3)
}

// An author a person deleted with an exclusion is not filed again by the
// next audiobook of theirs; an audiobook's exclusion of the same value is
// another kind's and excludes no author.
func TestEnsureAuthorHonoursTheAuthorsExclusion(t *testing.T) {
	exclusion := func(name string, kind catalogv1alpha1.ExclusionKind) *catalogv1alpha1.ImportExclusion {
		ex := &catalogv1alpha1.ImportExclusion{Spec: catalogv1alpha1.ImportExclusionSpec{
			Kind: kind, ExternalIDs: map[string]string{catalogv1alpha1.ExclusionIDKeyASIN: rowlingASIN},
		}}
		ex.Name, ex.Namespace = name, "media"
		return ex
	}
	t.Run("the author's", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
			WithObjects(exclusion("rowling", catalogv1alpha1.ExclusionKindAuthor)).Build()
		ref, ok, err := (&Reconciler{Client: c}).ensureAuthor(t.Context(), creditedAudiobook("stone", rowling()), rowling())
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Empty(t, ref)
		assert.Empty(t, authorsOf(t, c))
	})
	t.Run("an audiobook's", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
			WithObjects(exclusion("some-book", catalogv1alpha1.ExclusionKindAudiobook)).Build()
		_, ok, err := (&Reconciler{Client: c}).ensureAuthor(t.Context(), creditedAudiobook("stone", rowling()), rowling())
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Len(t, authorsOf(t, c), 1)
	})
}

// An Author being deleted is not linked, and no second one is made beside
// it; a create that another Audiobook of the same author won is that Author.
func TestEnsureAuthorBesideADeleteAndARace(t *testing.T) {
	name := names.AudibleAuthor(rowlingName, rowlingASIN, "audio")
	t.Run("being deleted", func(t *testing.T) {
		going := &catalogv1alpha1.Author{Spec: catalogv1alpha1.AuthorSpec{ASIN: rowlingASIN, QualityProfileRef: "audiobook", RootFolderRef: "audio"}}
		going.Name, going.Namespace, going.Finalizers = name, "media", []string{"clustarr.io/test"}
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(going).Build()
		require.NoError(t, c.Delete(t.Context(), going))
		_, ok, err := (&Reconciler{Client: c}).ensureAuthor(t.Context(), creditedAudiobook("stone", rowling()), rowling())
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Len(t, authorsOf(t, c), 1)
	})
	t.Run("a create already won", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithInterceptorFuncs(interceptor.Funcs{
			Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				return apierrors.NewAlreadyExists(schema.GroupResource{Group: catalogv1alpha1.GroupVersion.Group, Resource: "authors"}, name)
			},
		}).Build()
		ref, ok, err := (&Reconciler{Client: c}).ensureAuthor(t.Context(), creditedAudiobook("stone", rowling()), rowling())
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, name, ref)
	})
}
