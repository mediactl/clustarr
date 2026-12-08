//go:build e2e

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

package e2e

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/names"
)

// TestDeclaredKindsAreRows is ADR-0030's scenario: Movie, Series, Artist,
// Author and Comic are rows in the library store, not custom resources. The
// apiserver holds no CRD for any of the five; a Movie added through the ui is
// a library.movie row whose typed columns follow what the manager's rollup
// writes into its status (the title once the metadata gateway has answered,
// the phase once the availability is known), the row's index rows answer the
// lookup by external id, and the delete annotation removes the row.
func TestDeclaredKindsAreRows(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()

	// No CRD of the five: a person's kubectl cannot reach one, and no
	// controller may need the apiserver for them.
	for _, crd := range []string{"movies", "series", "artists", "authors", "comics"} {
		name := crd + ".catalog.clustarr.io"
		err := k8sClient.Get(ctx, client.ObjectKey{Name: name}, &apiextensionsv1.CustomResourceDefinition{})
		require.True(t, apierrors.IsNotFound(err), "the apiserver must not hold the CRD %s (ADR-0030): %v", name, err)
	}

	// The TMDB stub answers one movie's details: Inception, 27205. Another
	// scenario's Movie for the same id may exist; the name is this one's.
	const (
		tmdbID = fixtureTmdbID
		title  = "Inception"
	)
	db := libraryStore.DB()
	// The ui opens a Movie that exists for an id instead of adding one, so
	// no other Movie may hold it: a scenario that left one behind (a failed
	// one keeps its resources for the diagnostics) is named, not deleted.
	waitFor(t, ctx, 2*time.Minute, "no other Movie for TMDB "+strconv.Itoa(tmdbID), func(ctx context.Context) (bool, error) {
		var n int
		err := db.QueryRowContext(ctx, `select count(*) from library.movie where body->'spec'->>'tmdbID' = $1`, strconv.Itoa(tmdbID)).Scan(&n)
		return err == nil && n == 0, nil
	})

	base, _ := portForwardService(ctx, t, "ui", uiServicePort)
	c := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	rf := newRootFolder(ctx, t, "e2e-rows-rf", catalogv1alpha1.RootFolderKindMovie, "movies")
	form := url.Values{
		"title": {title}, "id": {strconv.Itoa(tmdbID)},
		"rootFolder": {rf.Namespace + "/" + rf.Name}, "qualityProfile": {QualityProfileName},
		"monitored": {"false", "true"}, "monitor": {"movieOnly"}, "minimumAvailability": {"released"},
		"searchOnAdd": {"false"},
	}
	body, status, err := httpPostForm(ctx, c, base+"/library/movies/add", form)
	require.NoError(t, err)
	if skipIfNoWriter(t, status, body) {
		return
	}
	require.Equal(t, http.StatusSeeOther, status, "unexpected add response: %s", body)
	name := names.Movie(title, tmdbID)
	cleanupUnlessFailed(t, func() {
		var m catalogv1alpha1.Movie
		m.Name, m.Namespace = name, rf.Namespace
		_ = k8sClient.Delete(context.Background(), &m)
	})

	// The row, as the ui wrote it: spec only, the typed columns the spec
	// fills.
	var (
		gotTMDB   string
		monitored sql.NullBool
		profile   sql.NullString
	)
	require.NoError(t, db.QueryRowContext(ctx,
		`select body->'spec'->>'tmdbID', monitored, quality_profile_ref from library.movie where name = $1`, name,
	).Scan(&gotTMDB, &monitored, &profile), "the Movie the ui added must be a library.movie row")
	require.Equal(t, strconv.Itoa(tmdbID), gotTMDB)
	require.True(t, monitored.Valid && monitored.Bool, "the typed monitored column follows spec.monitored")
	require.Equal(t, QualityProfileName, profile.String, "the typed quality_profile_ref column follows spec.qualityProfileRef")

	// The rollup: the manager and the metadata gateway answer into status,
	// and the typed columns follow it.
	var live catalogv1alpha1.Movie
	waitFor(t, ctx, 3*time.Minute, "Movie "+name+" settled", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: rf.Namespace, Name: name}, &live); err != nil {
			//nolint:nilerr // keep polling
			return false, nil
		}
		return live.Status.Metadata != nil && live.Status.Phase != "" && live.Status.Phase != catalogv1alpha1.MoviePhasePending, nil
	}, describeMovie(client.ObjectKey{Namespace: rf.Namespace, Name: name}))
	require.Equal(t, title, live.Status.Metadata.Title, "the title comes from the TMDB stub's fixture JSON")

	var rowTitle, rowPhase sql.NullString
	require.NoError(t, db.QueryRowContext(ctx, `select title, phase from library.movie where name = $1`, name).Scan(&rowTitle, &rowPhase))
	require.Equal(t, title, rowTitle.String, "the typed title column follows status.metadata.title")
	require.Equal(t, string(live.Status.Phase), rowPhase.String, "the typed phase column follows status.phase")

	// The lookup: the manager's indexer writes the row's index rows, and the
	// external-id lookup the data service and the agents use finds the Movie
	// by its TMDB id.
	waitFor(t, ctx, time.Minute, "the Movie's external-id index row", func(ctx context.Context) (bool, error) {
		var n int
		err := db.QueryRowContext(ctx,
			`select count(*) from library.movie_ix where name = $1 and ix = 'data.lookup.external' and value = $2`,
			name, "tmdb:"+strconv.Itoa(tmdbID)).Scan(&n)
		return err == nil && n > 0, nil
	})
	var found catalogv1alpha1.MovieList
	require.NoError(t, k8sClient.List(ctx, &found, client.InNamespace(rf.Namespace)))
	var listed bool
	for _, m := range found.Items {
		listed = listed || m.Name == name
	}
	require.True(t, listed, "a List of the namespace's Movies must find the Movie")

	// The delete annotation removes the row, as it removed the custom
	// resource.
	patch := client.MergeFrom(live.DeepCopy())
	if live.Annotations == nil {
		live.Annotations = map[string]string{}
	}
	live.Annotations[catalogv1alpha1.AnnotationDelete] = catalogv1alpha1.DeleteRecords
	require.NoError(t, k8sClient.Patch(ctx, &live, patch))
	waitFor(t, ctx, 3*time.Minute, "the Movie's row to go after the delete annotation", func(ctx context.Context) (bool, error) {
		var n int
		err := db.QueryRowContext(ctx, `select count(*) from library.movie where name = $1`, name).Scan(&n)
		return err == nil && n == 0, nil
	})
}
