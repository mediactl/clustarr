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

package ui_test

import (
	"fmt"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui"
)

// The library page is a query of the data service (the stateless ui design,
// 2026-12-03), so its tests hold typed objects in a fake client, written
// as the controllers write them -- spec and status -- and serve them
// through the real data service. What a card shows is what the service
// makes of them.

// libraryClient is a fake client over the catalog scheme holding objs.
func libraryClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(objs...).Build()
}

// libraryOpts are ui options whose data service, and namespace, serve objs.
func libraryOpts(t *testing.T, ns string, objs ...client.Object) ui.Options {
	t.Helper()
	return withData(t, ui.Options{Namespace: ns}, libraryClient(t, objs...), ns)
}

// emptyLibraryOpts are ui options over a data service that holds nothing,
// for a test of a page that only needs the library page to answer.
func emptyLibraryOpts(t *testing.T) ui.Options {
	t.Helper()
	return libraryOpts(t, "default")
}

// libMovie is a Movie as its controllers leave it: the title and year the
// provider gave, set by edit when a test needs more.
func libMovie(ns, name, title string, year int32, edit func(*catalogv1.Movie)) *catalogv1.Movie {
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID(name + "-uid")},
		Spec:       catalogv1.MovieSpec{TmdbID: 1, RootFolderRef: "movies"},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: title, Year: year}},
	}
	if edit != nil {
		edit(m)
	}
	return m
}

// libSeries is a Series as its controllers leave it.
func libSeries(ns, name, title string, year int32, edit func(*catalogv1.Series)) *catalogv1.Series {
	s := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID(name + "-uid")},
		Spec:       catalogv1.SeriesSpec{TvdbID: 1, RootFolderRef: "tv"},
		Status:     catalogv1.SeriesStatus{Metadata: &catalogv1.SeriesMetadata{Title: title, Year: year}},
	}
	if edit != nil {
		edit(s)
	}
	return s
}

// withPoster gives a movie's status a poster of digest.
func withPoster(m *catalogv1.Movie, digest string) {
	m.Status.Artwork = append(m.Status.Artwork, catalogv1.ArtworkEntry{
		Type: catalogv1.ImageTypePoster, Source: catalogv1.ArtworkSourceProvider, SourceURL: "https://image.example/" + digest, Digest: digest, SizeBytes: 1,
	})
}

// letteredMovies are n unmonitored movies whose titles start with A, B, ...
// Z in turn (A000, B001, ...), named m-000 ...: in title order they fall
// into letter groups of four or five.
func letteredMovies(ns string, n int) []client.Object {
	out := make([]client.Object, n)
	for i := range out {
		out[i] = libMovie(ns, fmt.Sprintf("m-%03d", i), fmt.Sprintf("%c%03d", 'A'+i%26, i), 0, func(m *catalogv1.Movie) {
			m.Spec.Monitored = ptr.To(false)
		})
	}
	return out
}

// mixedMovies are five movies in every state the toolbar's presets tell
// apart, named by their lowercased title, in namespace ns.
func mixedMovies(ns string) []client.Object {
	mk := func(title string, monitored, hasFile bool, phase catalogv1.MoviePhase, year int32, profile string) client.Object {
		return libMovie(ns, strings.ToLower(title), title, year, func(m *catalogv1.Movie) {
			m.Spec.Monitored, m.Spec.QualityProfileRef = ptr.To(monitored), profile
			m.Status.Phase, m.Status.HasFile = phase, hasFile
		})
	}
	return []client.Object{
		mk("Alien", false, false, catalogv1.MoviePhaseUnmonitored, 1979, "sd"),
		mk("Arrival", true, true, catalogv1.MoviePhaseImported, 2016, "uhd"),
		mk("Brazil", true, false, catalogv1.MoviePhaseWanted, 1985, "hd"),
		mk("Dune", true, false, catalogv1.MoviePhaseDownloading, 2021, "uhd"),
		mk("Heat", true, true, catalogv1.MoviePhaseCutoffUnmet, 1995, "hd"),
	}
}

// libraryManifestOf is the fingerprint the data service gives each card of
// tab in the default view, by card name.
func libraryManifestOf(t *testing.T, opts ui.Options, tab string) map[string]string {
	t.Helper()
	resp, err := opts.Data.Library.QueryLibrary(t.Context(), &pb.QueryLibraryRequest{Tab: tab, IncludeManifest: true})
	if err != nil {
		t.Fatalf("query the library: %v", err)
	}
	out := map[string]string{}
	for _, e := range resp.GetManifest() {
		out[e.GetName()] = e.GetFingerprint()
	}
	return out
}
