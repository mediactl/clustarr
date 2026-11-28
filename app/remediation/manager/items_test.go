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
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8sevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/mediactl/clustarr/app/catalog/controller/album"
	"github.com/mediactl/clustarr/app/catalog/controller/artist"
	"github.com/mediactl/clustarr/app/catalog/controller/audiobook"
	"github.com/mediactl/clustarr/app/catalog/controller/author"
	"github.com/mediactl/clustarr/app/catalog/controller/book"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/episode"
	"github.com/mediactl/clustarr/app/catalog/controller/folderscan"
	"github.com/mediactl/clustarr/app/catalog/controller/issue"
	"github.com/mediactl/clustarr/app/catalog/controller/movie"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestItemsRunEveryItemKind: the loop's item path covers every item kind --
// the six file-backed kinds, since A3.2 the grab owners Series and Comic,
// and since the 2026-11-10 design (D2) the containers Artist and Author --
// each with its own recorder name (loop spec §3.12), every one on the bus,
// and Album's track sync goes through its cache.
func TestItemsRunEveryItemKind(t *testing.T) {
	var names []string
	recorder := func(name string) k8sevents.EventRecorder {
		names = append(names, name)
		return k8sevents.NewFakeRecorder(1)
	}
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()
	env := &remediation.Env{IO: remediation.NewIOExecutor(1), DataDir: "/data"}
	got := Items(c, k8s.MustNewScheme(), recorder, bus, env, nil)
	assert.ElementsMatch(t, []remediation.KeyKind{
		remediation.KindMovie, remediation.KindEpisode, remediation.KindAlbum,
		remediation.KindBook, remediation.KindAudiobook, remediation.KindIssue, remediation.KindSeries, remediation.KindComic,
		remediation.KindArtist, remediation.KindAuthor,
	},
		slices.Collect(maps.Keys(got)))

	// Every kind is on the bus, and every handle it is given notes its
	// writes in the pass's record: a kind handed a plain client, bus or
	// recorder writes where neither a start's comparison nor the time test
	// can see (the kind awaiting its document, publishing its refresh task
	// on every pass, 2026-11-28).
	for kind, it := range got {
		v := reflect.ValueOf(it).Elem()
		for _, field := range []string{"Client", "Bus", "Recorder"} {
			f := v.FieldByName(field)
			require.True(t, f.IsValid(), "%s has no %s", kind, field)
			assert.True(t, remediation.Noted(f.Interface()), "%s is handed a %s that does not note its writes (%T)", kind, field, f.Interface())
		}
	}

	_, ok := got[remediation.KindMovie].(*movie.Reconciler)
	require.True(t, ok)
	_, ok = got[remediation.KindEpisode].(*episode.Reconciler)
	require.True(t, ok)
	alb, ok := got[remediation.KindAlbum].(*album.Reconciler)
	require.True(t, ok)
	assert.NotNil(t, alb.Releases, "the loop's Album path caches its releases")
	_, ok = got[remediation.KindBook].(*book.Reconciler)
	require.True(t, ok)
	_, ok = got[remediation.KindAudiobook].(*audiobook.Reconciler)
	require.True(t, ok)
	_, ok = got[remediation.KindIssue].(*issue.Reconciler)
	require.True(t, ok)
	ser, ok := got[remediation.KindSeries].(*series.Reconciler)
	require.True(t, ok)
	// The folder scan a series' first episodes ask for (smoke finding O8)
	// reads /data through the loop's own executor.
	assert.Equal(t, folderscan.Probe{IO: env.IO, DataDir: "/data"}, ser.Folders)
	_, ok = got[remediation.KindComic].(*comic.Reconciler)
	require.True(t, ok)
	// The containers of albums and books (2026-11-10 design D2) ask the
	// gateway for their children over the bus and scan their folder once
	// the first are listed, as a Series does.
	art, ok := got[remediation.KindArtist].(*artist.Reconciler)
	require.True(t, ok)
	assert.Equal(t, folderscan.Probe{IO: env.IO, DataDir: "/data"}, art.Folders)
	aut, ok := got[remediation.KindAuthor].(*author.Reconciler)
	require.True(t, ok)
	assert.Equal(t, folderscan.Probe{IO: env.IO, DataDir: "/data"}, aut.Folders)

	assert.ElementsMatch(t, []string{"movie", "episode", "album", "book", "audiobook", "issue", "series", "comic", "artist", "author"}, names)
}
