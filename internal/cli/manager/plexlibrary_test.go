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

package manager

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// postedTo records the files a poster posted.
type postedTo struct {
	mu    sync.Mutex
	files []string
}

func (p *postedTo) PutFile(_ context.Context, id string, _ plexpush.File) (plexpush.FileResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.files = append(p.files, id)
	return plexpush.FileResult{}, nil
}
func (p *postedTo) DeleteFile(context.Context, string) (int, bool, error) { return 0, false, nil }
func (p *postedTo) PutItems(context.Context, []plexpush.Item) (plexpush.ItemsResult, error) {
	return plexpush.ItemsResult{}, nil
}

func (p *postedTo) Sync(context.Context, []plexpush.SyncFile, bool) (plexpush.SyncResult, error) {
	return plexpush.SyncResult{}, nil
}

// The loop tells the poster of a pass that ended well in the loop's own
// names for its keys, after whoever it told before: a pass over a
// MediaFile reaches Plex as that file's post. Built as register builds it,
// so a kind the two packages spelled differently would post nothing here.
func TestTheLoopsPassesReachThePlexPoster(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, k8s.AddToScheme(scheme))
	mf := &catalogv1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "f1", UID: "uid-f1"}}
	mf.Spec.Path = "/data/media/movies/Heat (1995)/Heat.mkv"
	mf.Spec.MediaRef = commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}
	movie := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat", UID: "uid-heat"}}
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(mf, movie)
	for _, fi := range plexlibrary.Indexes() {
		b = b.WithIndex(fi.Object, fi.Name, fi.Extract)
	}
	to := &postedTo{}
	poster := plexlibrary.NewPoster(b.Build(), to, "media", time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = poster.Start(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	var book []remediation.Key
	r := &remediation.Reconciler{OnPassed: func(k remediation.Key, _ time.Time) { book = append(book, k) }}
	tellPlexPoster(r, poster)
	for _, kind := range []remediation.KeyKind{remediation.KindMediaFile, remediation.KindMovie, remediation.KindSeries, remediation.KindEpisode} {
		r.OnPassed(remediation.Key{Kind: kind, Namespace: "media", Name: "f1"}, time.Now())
	}
	require.Len(t, book, 4, "whoever the loop told before is still told")
	require.Eventually(t, func() bool {
		to.mu.Lock()
		defer to.mu.Unlock()
		return len(to.files) == 1 && to.files[0] == "uid-f1"
	}, 5*time.Second, 5*time.Millisecond, "the MediaFile's pass posted the file")
	require.Equal(t, []string{plexlibrary.KindMediaFile, plexlibrary.KindMovie, plexlibrary.KindSeries, plexlibrary.KindEpisode},
		[]string{string(remediation.KindMediaFile), string(remediation.KindMovie), string(remediation.KindSeries), string(remediation.KindEpisode)},
		"the loop's key kinds are the poster's")

	// No poster: the loop tells whoever it told, and no one else.
	bare := &remediation.Reconciler{}
	tellPlexPoster(bare, nil)
	require.Nil(t, bare.OnPassed)
}
