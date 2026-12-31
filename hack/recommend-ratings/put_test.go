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

package main

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

func TestPutStoresTheCompactObjectAsTheAgentNamesIt(t *testing.T) {
	ds := ratings.MovieLens32M()
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.zip")
	f, err := os.Create(archive)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for name, body := range map[string]string{
		ds.RatingsFile: "userId,movieId,rating,timestamp\n1,1,5.0,1000000\n2,1,4.0,1000000\n",
		ds.LinksFile:   "movieId,imdbId,tmdbId\n1,1,7\n",
	} {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = io.WriteString(w, body)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
	out := filepath.Join(dir, "out.ratings")
	sum, err := write(t.Context(), ds, archive, out)
	require.NoError(t, err)

	bus := membus.New(clockwork.NewFakeClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	store := bus.ObjectStore(events.BucketRecommendModels)
	for _, tc := range []struct {
		name     string
		verified bool
		version  string
	}{
		{name: "hash checked", verified: true, version: ds.SHA256},
		{name: "-skip-hash"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, put(t.Context(), store, ds, sum, tc.verified, out))
			info, err := store.Info(t.Context(), train.RatingsObject(ds.Name))
			require.NoError(t, err)
			assert.Equal(t, tc.version, info.Metadata[train.MetaDatasetVersion])
			assert.Equal(t, "2", info.Metadata[train.MetaPeople])
			assert.Equal(t, ds.Acknowledgement, info.Metadata[train.MetaAcknowledged])
		})
	}
}
