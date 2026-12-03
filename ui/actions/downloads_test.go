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

package actions_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/lifecycle"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/actions"
)

// TestDownloadActionsAreAskedOfTheDataServiceAndReadByTheLifecycle: the
// download intents (ADR-0019 §6.10, A3.9) are asked of the manager's data
// service (ADR-0028) -- the actions hold no client of the cluster -- and
// what the service writes for each is one annotation on the grab's owner,
// its spec and its other annotations untouched, in the grammar the
// downloads stage parses (app/grab/lifecycle.ParseIntents, read back here
// as the real consumer). A standing intent keeps every other entry; a kind
// that holds no grabs, and an id, a priority, a target or a release the
// grammar cannot carry, are refused and nothing is written.
func TestDownloadActionsAreAskedOfTheDataServiceAndReadByTheLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.UnixMilli(1_760_000_000_123)
	nonce := strconv.FormatInt(now.UnixMilli(), 10)
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1alpha1.AddToScheme(scheme))
	spec := catalogv1alpha1.MovieSpec{TmdbID: 949, QualityProfileRef: "hd", RootFolderRef: "movies", Monitored: new(true)}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "default", Annotations: map[string]string{catalogv1alpha1.AnnotationDownloadPaused: "e0", "keep": "me"}},
			Spec:       spec,
		},
		&catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Name: "andor", Namespace: "default"}},
	).Build()
	a := (*actions.Actions)(nil).WithData(actions.DataOf(datatest.Serve(t, c, datatest.Options{Namespace: "default", Now: func() time.Time { return now }})))
	intents := func(kind, name string) (lifecycle.Intents, map[string]string) {
		t.Helper()
		var annotations map[string]string
		switch kind {
		case "movie":
			var m catalogv1alpha1.Movie
			require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "default", Name: name}, &m))
			require.Equal(t, spec, m.Spec, "an intent never touches spec")
			annotations = m.Annotations
		default:
			var s catalogv1alpha1.Series
			require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "default", Name: name}, &s))
			annotations = s.Annotations
		}
		in := lifecycle.ParseIntents(annotations)
		require.Empty(t, in.Invalid, "the downloads stage must parse what the service writes")
		return in, annotations
	}

	// The standing lists: each request keeps the others' entries.
	require.NoError(t, a.PauseDownload(ctx, "movie", "heat", "e1", true))
	in, got := intents("movie", "heat")
	assert.Equal(t, map[string]bool{"e0": true, "e1": true}, in.Paused)
	assert.Equal(t, "me", got["keep"], "another annotation is left as it was")
	require.NoError(t, a.SetDownloadPriority(ctx, "movie", "heat", "e0", "low"))
	require.NoError(t, a.SetDownloadPriority(ctx, "movie", "heat", "e1", "normal"))
	require.NoError(t, a.SetDownloadPriority(ctx, "movie", "heat", "e1", "high"))
	in, _ = intents("movie", "heat")
	assert.Equal(t, map[string]string{"e0": "low", "e1": "high"}, in.Priority)
	for _, id := range []string{"e0", "e1"} {
		require.NoError(t, a.PauseDownload(ctx, "movie", "heat", id, false))
	}
	_, got = intents("movie", "heat")
	assert.NotContains(t, got, catalogv1alpha1.AnnotationDownloadPaused, "the last unpause removes the annotation")
	assert.Equal(t, "me", got["keep"])

	// The one-shot requests, each under the nonce of when it was asked.
	require.NoError(t, a.RemoveDownload(ctx, "movie", "heat", "e1", true, true))
	require.NoError(t, a.ResumeDownload(ctx, "movie", "heat", "e1"))
	require.NoError(t, a.UnblockRelease(ctx, "movie", "heat", "nzbgeek/guid-1", true))
	in, got = intents("movie", "heat")
	assert.Equal(t, &lifecycle.RemoveIntent{Nonce: nonce, ID: "e1", Data: true, Blocklist: true}, in.Remove)
	assert.Equal(t, &lifecycle.ResumeIntent{Nonce: nonce, ID: "e1"}, in.Resume)
	assert.Equal(t, &lifecycle.UnblockIntent{Nonce: nonce, Indexer: "nzbgeek", GUID: "guid-1", Global: true}, in.Unblock)
	assert.Equal(t, nonce+" e1 data blocklist", got[catalogv1alpha1.AnnotationDownloadRemove])
	require.NoError(t, a.UnblockRelease(ctx, "movie", "heat", "abcdef0123456789", false))
	in, _ = intents("movie", "heat")
	require.NotNil(t, in.Unblock)
	assert.Equal(t, "abcdef0123456789", in.Unblock.InfoHash)
	assert.False(t, in.Unblock.Global)

	// An import retried into one episode of a pack, as a person.
	require.NoError(t, a.RetryImport(ctx, "series", "andor", "e1", "episode", "andor-s01e02", true))
	in, _ = intents("series", "andor")
	require.NotNil(t, in.Import)
	assert.Equal(t, "e1", in.Import.ID)
	assert.True(t, in.Import.Override)
	require.NotNil(t, in.Import.Target)
	assert.Equal(t, "Episode", in.Import.Target.Kind)
	assert.Equal(t, "andor-s01e02", in.Import.Target.Name)

	// What is refused, and writes nothing.
	_, before := intents("movie", "heat")
	for name, do := range map[string]func() error{
		"an episode holds no grabs":          func() error { return a.ResumeDownload(ctx, "episode", "andor-s01e02", "e1") },
		"an issue holds no grabs":            func() error { return a.ResumeDownload(ctx, "issue", "saga-1", "e1") },
		"no kind of item":                    func() error { return a.ResumeDownload(ctx, "film", "heat", "e1") },
		"no owner":                           func() error { return a.ResumeDownload(ctx, "movie", "", "e1") },
		"an empty entry id":                  func() error { return a.RemoveDownload(ctx, "movie", "heat", "", false, false) },
		"an entry id with a comma":           func() error { return a.PauseDownload(ctx, "movie", "heat", "e1,e2", true) },
		"an entry id with a space":           func() error { return a.ResumeDownload(ctx, "movie", "heat", "e1 data") },
		"an entry id with an equals sign":    func() error { return a.SetDownloadPriority(ctx, "movie", "heat", "e1=low", "high") },
		"a priority the stage does not know": func() error { return a.SetDownloadPriority(ctx, "movie", "heat", "e1", "urgent") },
		"a target of no media kind":          func() error { return a.RetryImport(ctx, "movie", "heat", "e1", "film", "x", false) },
		"a target name with a slash":         func() error { return a.RetryImport(ctx, "movie", "heat", "e1", "episode", "a/b", false) },
		"a target with no name":              func() error { return a.RetryImport(ctx, "movie", "heat", "e1", "episode", "", false) },
		"an unblock with a space":            func() error { return a.UnblockRelease(ctx, "movie", "heat", "abc def", false) },
		"an empty unblock":                   func() error { return a.UnblockRelease(ctx, "movie", "heat", "", false) },
	} {
		require.ErrorIs(t, do(), actions.ErrInvalid, name)
	}
	_, after := intents("movie", "heat")
	assert.Equal(t, before, after, "refused, so nothing is written")

	// An owner that is not there, and actions with no data service.
	require.ErrorIs(t, a.PauseDownload(ctx, "movie", "nothing", "e1", true), actions.ErrNotFound)
	require.ErrorIs(t, a.RemoveDownload(ctx, "movie", "nothing", "e1", false, false), actions.ErrNotFound)
	var none *actions.Actions
	require.ErrorIs(t, none.PauseDownload(ctx, "movie", "heat", "e1", true), actions.ErrNoWriter)
	require.ErrorIs(t, actions.New(actions.Data{}).ResumeDownload(ctx, "movie", "heat", "e1"), actions.ErrNoWriter, "no data service of the kind")

	assert.Equal(t, pb.MediaKind_MEDIA_KIND_AUDIOBOOK, actions.MediaKind("audiobook"))
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_UNSPECIFIED, actions.MediaKind("film"))
}
