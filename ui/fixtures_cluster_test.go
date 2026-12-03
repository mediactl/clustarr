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

package ui

import (
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// The tests' cluster: the ui reads only the data service, and a test
// serves the service (pkg/data/datatest) over a fake client holding the
// manager's objects. FixtureScheme maps them, and the field indexes are
// the selections the service lists a parent's children by, registered on
// the fake client as the manager's store answers them.

// FixtureScheme is the scheme the tests' fake clients map the manager's
// objects through.
func FixtureScheme() *runtime.Scheme { return k8s.MustNewScheme() }

// The children's fields the service selects by, spelled as each kind's
// selectable field.
const (
	EpisodeSeriesRefField   = "spec.seriesRef"
	AlbumArtistRefField     = "spec.artistRef"
	BookAuthorRefField      = "spec.authorRef"
	IssueComicRefField      = "spec.comicRef"
	AudiobookAuthorRefField = "spec.authorRef"
)

// IndexEpisodeBySeriesRef is [EpisodeSeriesRefField]'s extractor.
func IndexEpisodeBySeriesRef(o client.Object) []string {
	ep, ok := o.(*catalogv1alpha1.Episode)
	if !ok || ep.Spec.SeriesRef == "" {
		return nil
	}
	return []string{ep.Spec.SeriesRef}
}

// IndexAlbumByArtistRef is [AlbumArtistRefField]'s extractor.
func IndexAlbumByArtistRef(o client.Object) []string {
	a, ok := o.(*catalogv1alpha1.Album)
	if !ok || a.Spec.ArtistRef == "" {
		return nil
	}
	return []string{a.Spec.ArtistRef}
}

// IndexBookByAuthorRef is [BookAuthorRefField]'s extractor; a standalone
// Book (no authorRef) is under no author.
func IndexBookByAuthorRef(o client.Object) []string {
	b, ok := o.(*catalogv1alpha1.Book)
	if !ok || b.Spec.AuthorRef == nil || *b.Spec.AuthorRef == "" {
		return nil
	}
	return []string{*b.Spec.AuthorRef}
}

// IndexIssueByComicRef is [IssueComicRefField]'s extractor.
func IndexIssueByComicRef(o client.Object) []string {
	is, ok := o.(*catalogv1alpha1.Issue)
	if !ok || is.Spec.ComicRef == "" {
		return nil
	}
	return []string{is.Spec.ComicRef}
}

// IndexAudiobookByAuthorRef is [AudiobookAuthorRefField]'s extractor; an
// Audiobook linked to no Author is under none.
func IndexAudiobookByAuthorRef(o client.Object) []string {
	a, ok := o.(*catalogv1alpha1.Audiobook)
	if !ok || a.Spec.AuthorRef == nil || *a.Spec.AuthorRef == "" {
		return nil
	}
	return []string{*a.Spec.AuthorRef}
}
