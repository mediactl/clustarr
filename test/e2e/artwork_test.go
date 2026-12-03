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
	"fmt"
	"image"
	_ "image/jpeg"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// artworkPublicBase is config/e2e's CLUSTARR_S3_PUBLIC_URL
// (manager-artwork-e2e-patch.yaml): config/seaweedfs's S3, which reads
// anonymously.
const artworkPublicBase = "http://seaweedfs-s3.clustarr-system.svc:8333"

// TestArtworkIsStoredAtEverySizeInS3 (ADR-0029 as amended 2026-12-02): a
// Movie's poster, fetched from the TMDB stub through spec.artwork (the
// cluster reaches no image CDN), is stored in S3 at every size -- fitted to
// 500x750 and cut to 185 and 342 wide -- each blob named for its size, and
// status.artwork names every size's URL. Each URL serves its image, at its
// size, cacheable for good; the ui's /art still serves the poster.
func TestArtworkIsStoredAtEverySizeInS3(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()

	rf := newRootFolder(ctx, t, "e2e-art-rf", catalogv1alpha1.RootFolderKindMovie, "movies")
	m := &catalogv1alpha1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-art-movie"), Namespace: Namespace},
		Spec: catalogv1alpha1.MovieSpec{
			TmdbID: fixtureTmdbID, Monitored: new(true), MinimumAvailability: catalogv1alpha1.MinimumAvailabilityAnnounced,
			QualityProfileRef: QualityProfileName, RootFolderRef: rf.Name,
			Artwork: []catalogv1alpha1.ArtworkOverride{{
				Type: catalogv1alpha1.ImageTypePoster,
				URL:  "http://tmdb-stub." + Namespace + ".svc" + tmdbstub.PosterPath,
			}},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, m))
	cleanupUnlessFailed(t, func() { deleteMovieAndWait(t, m) })

	var poster catalogv1alpha1.ArtworkEntry
	waitFor(t, ctx, 4*time.Minute, "the poster stored at every size, its URLs in status", func(ctx context.Context) (bool, error) {
		var live catalogv1alpha1.Movie
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(m), &live); err != nil {
			return false, nil //nolint:nilerr // poll again
		}
		for _, a := range live.Status.Artwork {
			if a.Type == catalogv1alpha1.ImageTypePoster && len(a.Renditions) >= 3 {
				poster = a
				return true, nil
			}
		}
		return false, nil
	}, func() string { return fmt.Sprintf("%+v", poster) })

	assert.Equal(t, catalogv1alpha1.ArtworkSourceCustom, poster.Source)
	want := map[string][2]int32{"original-w185": {185, 278}, "original-w342": {342, 513}, "original": {500, 750}}
	prefix := artworkPublicBase + "/clustarr-artwork/movie/" + string(m.UID) + "/poster/"
	s3Base, _ := portForwardService(ctx, t, "seaweedfs-s3", 8333)
	httpClient := &http.Client{Timeout: 15 * time.Second}
	seen := map[string]bool{}
	for _, r := range poster.Renditions {
		size, ok := want[r.Variant]
		if !ok {
			continue
		}
		seen[r.Variant] = true
		assert.Equal(t, size, [2]int32{r.Width, r.Height}, r.Variant)
		assert.Regexp(t, regexp.MustCompile("^"+regexp.QuoteMeta(prefix+r.Variant+"/")+fmt.Sprintf(`%dx%d-[0-9a-f]{16}\.jpg$`, size[0], size[1])),
			r.URL, "%s's blob is named for its size", r.Variant)

		u, err := url.Parse(r.URL)
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s3Base+u.RequestURI(), nil)
		require.NoError(t, err)
		resp, err := httpClient.Do(req)
		require.NoError(t, err, r.URL)
		cfg, format, decodeErr := image.DecodeConfig(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "GET %s", r.URL)
		require.NoError(t, decodeErr, r.URL)
		assert.Equal(t, "jpeg", format)
		assert.Equal(t, [2]int{int(size[0]), int(size[1])}, [2]int{cfg.Width, cfg.Height}, "%s serves its size", r.Variant)
		assert.True(t, strings.Contains(resp.Header.Get("Cache-Control"), "immutable"), "%s: Cache-Control %q", r.Variant, resp.Header.Get("Cache-Control"))
	}
	assert.Len(t, seen, len(want), "every size is in status: %+v", poster.Renditions)

	// The ui's /art, the fallback, serves the stored poster too.
	uiBase, _ := portForwardService(ctx, t, "ui", uiServicePort)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uiBase+"/art/movie/"+string(m.UID)+"/poster?v="+poster.Digest, nil)
	require.NoError(t, err)
	resp, err := httpClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}
