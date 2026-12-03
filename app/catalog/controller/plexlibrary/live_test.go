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

package plexlibrary_test

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// TestALivePlexTakesTheLibrary posts to a real cluster-plex with
// plex.clustarr.source: push, with the documents the poster builds and the
// client it posts through. It runs only with CLUSTARR_PLEXPUSH_LIVE_URL (the
// receiver's API) and CLUSTARR_PLEXPUSH_LIVE_TOKEN (a token its Plex
// accepts) set, against a library whose location covers
// /data/media/fixture-movies as Plex maps it (cluster-plex's
// k8s/overlays/kind-clustarr). CLUSTARR_PLEXPUSH_LIVE_STEP picks what it
// does, so what Plex holds can be read between steps:
//
//	post       the file as imported: H.264, two audio tracks, a subtitle
//	transcode  the same file after a transcode: HEVC, one audio track
//	rate       the movie's ratings, and a refresh
//	delete     the file is gone
//
// Each step ends with a sync that must find the library current.
func TestALivePlexTakesTheLibrary(t *testing.T) {
	url, token := os.Getenv("CLUSTARR_PLEXPUSH_LIVE_URL"), os.Getenv("CLUSTARR_PLEXPUSH_LIVE_TOKEN")
	if url == "" || token == "" {
		t.Skip("CLUSTARR_PLEXPUSH_LIVE_URL and CLUSTARR_PLEXPUSH_LIVE_TOKEN are not set")
	}
	ctx := context.Background()
	c := &plexpush.Client{BaseURL: url, Token: func(context.Context) (string, error) { return token, nil }}

	movie := heat("")
	mf := movieFile()
	mf.Spec.Path, mf.Spec.Edition = "/data/media/fixture-movies/Heat (1995)/Heat (1995).mkv", ""
	mf.Status.Sidecars = nil
	imported := func() {
		mf.Status.ProbeHash = "probe-as-imported"
		mf.Status.MediaInfo = &commonv1.MediaInfo{
			Container: "mkv", VideoCodec: "h264", Width: 1920, Height: 1080, RuntimeMillis: 10_200_000,
			Audio: []commonv1.AudioStream{
				{Index: 1, Codec: "dts", Language: "en", Channels: 6, Default: true},
				{Index: 2, Codec: "ac3", Language: "fr", Channels: 6},
			},
			Subtitles: []commonv1.SubtitleStream{{Index: 3, Codec: "subrip", Language: "en"}},
		}
	}
	transcoded := func() {
		mf.Status.ProbeHash = "probe-after-transcode"
		mf.Status.MediaInfo = &commonv1.MediaInfo{
			Container: "mkv", VideoCodec: "hevc", Width: 1920, Height: 1080, RuntimeMillis: 10_200_000,
			Audio: []commonv1.AudioStream{{Index: 1, Codec: "eac3", Language: "en", Channels: 6, Default: true}},
		}
	}
	id := string(mf.UID)
	current := func(doc plexpush.File) {
		t.Helper()
		res, err := c.Sync(ctx, []plexpush.SyncFile{{ID: id, Version: doc.Version}}, true)
		require.NoError(t, err)
		require.Empty(t, res.Needed, "the receiver holds the file at the version just posted")
		require.Equal(t, 1, res.Current)
		other, err := c.Sync(ctx, []plexpush.SyncFile{{ID: id, Version: "another-version"}}, true)
		require.NoError(t, err)
		require.Equal(t, []string{id}, other.Needed, "and asks for it at any other")
	}

	switch step := os.Getenv("CLUSTARR_PLEXPUSH_LIVE_STEP"); step {
	case "post":
		imported()
		doc := plexlibrary.MovieFile(mf, movie, nil)
		res, err := c.PutFile(ctx, id, doc)
		require.NoError(t, err)
		require.Equal(t, 1, res.Applied)
		t.Logf("posted to section %s at version %s", res.Section, doc.Version)
		current(doc)
	case "transcode":
		transcoded()
		doc := plexlibrary.MovieFile(mf, movie, nil)
		res, err := c.PutFile(ctx, id, doc)
		require.NoError(t, err)
		require.Equal(t, 1, res.Applied)
		current(doc)
	case "rate":
		critic, audience := plexpush.Rating(84), plexpush.Rating(83)
		res, err := c.PutItems(ctx, []plexpush.Item{{
			Type: plexpush.TypeMovie, GUIDs: []string{"tv.plex.agents.custom.clustarr.movies://movie/" + string(movie.UID)},
			Rating: &critic, AudienceRating: &audience, Refresh: true,
		}})
		require.NoError(t, err)
		require.EqualValues(t, 1, res.RatingRows, "the movie's row")
		require.Equal(t, 1, res.Refreshes)
	case "delete":
		removed, _, err := c.DeleteFile(ctx, id)
		require.NoError(t, err)
		require.Equal(t, 1, removed)
		res, err := c.Sync(ctx, []plexpush.SyncFile{{ID: id, Version: "any"}}, true)
		require.NoError(t, err)
		require.Equal(t, []string{id}, res.Needed, "nothing is held of it any more")
	default:
		t.Fatalf("CLUSTARR_PLEXPUSH_LIVE_STEP is %q; it is post, transcode, rate or delete", step)
	}
}
