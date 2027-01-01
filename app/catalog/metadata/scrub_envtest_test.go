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

package metadata_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/catalog/controller/itemstatus"
	"github.com/mediactl/clustarr/app/catalog/metadata"
	"github.com/mediactl/clustarr/app/catalog/metadataset"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/tmdb"
)

// requireScrubbed holds the set the manager builds free of the C1 characters
// YAML refuses (U+0085 is read). PatchStatus replaces them too since
// 2026-12-30 (pkg/k8s TestCleanApplyReplacesWhatTheApiserverRefuses), so an
// apply that lands says nothing of the set; the raw legs below hold that one
// lands all the same.
func requireScrubbed(t *testing.T, set itempass.Set) {
	t.Helper()
	raw, err := json.Marshal(set.Fields)
	require.NoError(t, err)
	for _, r := range string(raw) {
		require.Falsef(t, r >= 0x80 && r <= 0x9F && r != 0x85, "the set still carries U+%04X", r)
	}
}

// c1 is U+0086, a C1 control character YAML refuses ("control characters
// are not allowed") and encoding/json leaves raw.
const c1 = "\u0086"

// taskMessage is one MetadataTask for ns/name as the stream delivers it.
func taskMessage(t *testing.T, kind commonv1.MediaKind, ns, name string) testMessage {
	t.Helper()
	env := &events.Envelope{Key: ns + "/" + name, Schema: schema.MetadataTask{}.Schema()}
	var err error
	_, env.Data, err = schema.Encode(schema.MetadataTask{MediaRef: commonv1.MediaRef{Kind: kind, Name: name}})
	require.NoError(t, err)
	return testMessage{env: env}
}

// TestAProvidersC1RuneInAMovieIsScrubbedBeforeTheApply: a TMDB answer whose
// title and overview carry U+0086 lands, through the gateway's real record
// and the manager's real set, as U+FFFD on a CRD kind (the apiserver
// refuses the raw rune), and the set itself is clean.
func TestAProvidersC1RuneInAMovieIsScrubbedBeforeTheApply(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)
	body, err := os.ReadFile("../../../test/data/metadata/tmdb/movie_27205.json")
	require.NoError(t, err)
	body = []byte(strings.Replace(string(body), `"title": "Inception"`, `"title": "Incep`+c1+`tion"`, 1))
	body = []byte(strings.Replace(string(body), `"overview": "Cobb,`, `"overview": "Cobb`+c1+`,`, 1))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	cl, err := tmdb.New("test-key", srv.Client(), srv.URL, pkgmetadata.NewLimiter(1000, 1))
	require.NoError(t, err)

	for _, scrub := range []bool{false, true} {
		name := map[bool]string{false: "movie-unscrubbed", true: "movie-scrubbed"}[scrub]
		m := newMovie(t, ctx, c, "scrubns", name, 27205)
		rh := newRecordHarness(t)
		h := &metadata.Handler{
			Client: c, Reader: c, Cache: noopCache{}, Records: rh.records,
			Registry: &pkgmetadata.Registry{Movies: []pkgmetadata.MovieProvider{cl}},
		}
		require.NoError(t, h.Handle(ctx, taskMessage(t, commonv1.MediaKindMovie, "scrubns", name)))
		rec := rh.answered(t, m)
		require.Contains(t, string(rec.Metadata), c1, "the gateway's answer carries the raw C1 rune")
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(m), m))
		set, owed := metadataset.Build(metadataset.Input{Item: m, Record: rec})
		require.True(t, owed)
		if scrub {
			requireScrubbed(t, set)
		} else {
			set.Fields["metadata"] = rec.Metadata
		}
		_, _, err := itemstatus.ApplySet(ctx, c, m, "", set)
		require.NoError(t, err)
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(m), m))
		require.Equal(t, "Incep�tion", m.Status.Metadata.Title)
		require.True(t, strings.HasPrefix(m.Status.Metadata.Overview, "Cobb�,"), m.Status.Metadata.Overview)
	}
}

// TestAProvidersC1RuneInABookIsScrubbedBeforeTheApply is the same for a
// library-store kind (talos, 2026-12-03: two Tolkien Books failed on every
// retry); the store refuses the apply to match the apiserver.
func TestAProvidersC1RuneInABookIsScrubbedBeforeTheApply(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)
	require.NoError(t, client.IgnoreAlreadyExists(c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "scrubns"}})))

	for _, scrub := range []bool{false, true} {
		name := map[bool]string{false: "book-unscrubbed", true: "book-scrubbed"}[scrub]
		b := &catalogv1alpha1.Book{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "scrubns"},
			Spec:       catalogv1alpha1.BookSpec{WorkID: "OL15181484W", QualityProfileRef: ptr.To("ebook"), RootFolderRef: ptr.To("books")},
		}
		require.NoError(t, c.Create(ctx, b))
		doc := &pkgmetadata.Book{
			IDs:      pkgmetadata.ExternalIDs{pkgmetadata.KeyOpenLibraryWork: "OL15181484W"},
			Title:    "The Hobb" + c1 + "it",
			Overview: "In a hole" + c1 + " in the ground",
			Subjects: []string{"Fant" + c1 + "asy"},
		}
		rh := newRecordHarness(t)
		h := &metadata.Handler{
			Client: c, Reader: c, Cache: noopCache{}, Records: rh.records,
			Registry: &pkgmetadata.Registry{Books: []pkgmetadata.BookProvider{stubBookProvider{book: doc}}},
		}
		require.NoError(t, h.Handle(ctx, taskMessage(t, commonv1.MediaKindBook, "scrubns", name)))
		rec := rh.answered(t, b)
		require.Contains(t, string(rec.Metadata), c1, "the gateway's answer carries the raw C1 rune")
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(b), b))
		set, owed := metadataset.Build(metadataset.Input{Item: b, Record: rec})
		require.True(t, owed)
		if scrub {
			requireScrubbed(t, set)
		} else {
			set.Fields["metadata"] = rec.Metadata
		}
		_, _, err := itemstatus.ApplySet(ctx, c, b, "", set)
		require.NoError(t, err)
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(b), b))
		require.Equal(t, "The Hobb�it", b.Status.Metadata.Title)
		require.Equal(t, "In a hole� in the ground", b.Status.Metadata.Overview)
		require.Equal(t, []string{"Fant�asy"}, b.Status.Metadata.Subjects)
	}
}

// TestAStoredBooksC1RuneIsScrubbedWhenItsMetadataIsRedeclared is talos,
// 2026-12-03 as it was: the Books' stored status.metadata held U+008F and
// U+0097 in an edition's title (from 2026-11-17, before the store refused
// them), no new record was incorporable, and every pass that moved
// status.artwork re-declared the stored document and failed. The rune is
// put on the in-memory item, since the store refuses to hold one now.
func TestAStoredBooksC1RuneIsScrubbedWhenItsMetadataIsRedeclared(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)
	require.NoError(t, client.IgnoreAlreadyExists(c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "scrubns"}})))

	for _, scrub := range []bool{false, true} {
		name := map[bool]string{false: "stored-unscrubbed", true: "stored-scrubbed"}[scrub]
		b := &catalogv1alpha1.Book{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "scrubns"},
			Spec:       catalogv1alpha1.BookSpec{WorkID: "OL1W", QualityProfileRef: ptr.To("ebook"), RootFolderRef: ptr.To("books")},
		}
		require.NoError(t, c.Create(ctx, b))
		b.Status.Metadata = &catalogv1alpha1.BookMetadata{
			Title: "The Hobbit", RefreshedAt: metav1.Now(),
			Editions: []catalogv1alpha1.Edition{{ID: "OL1M", Title: "Ho\u008fbbit"}},
		}
		entries := []catalogv1alpha1.ArtworkEntry{{
			Type: catalogv1alpha1.ImageTypePoster, Source: catalogv1alpha1.ArtworkSourceCustom,
			SourceURL: "http://x/p.jpg", Digest: "d", SizeBytes: 1, UpdatedAt: metav1.Now(),
		}}
		set, owed := metadataset.Build(metadataset.Input{Item: b, Entries: entries, EntriesKnown: true})
		require.True(t, owed, "status.artwork moved")
		if !scrub {
			raw, err := json.Marshal(b.Status.Metadata)
			require.NoError(t, err)
			set.Fields["metadata"] = json.RawMessage(raw)
		} else {
			requireScrubbed(t, set)
		}
		_, _, err := itemstatus.ApplySet(ctx, c, b, "", set)
		require.NoError(t, err)
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(b), b))
		require.Equal(t, "Ho�bbit", b.Status.Metadata.Editions[0].Title)
		require.Len(t, b.Status.Artwork, 1)
	}
}
