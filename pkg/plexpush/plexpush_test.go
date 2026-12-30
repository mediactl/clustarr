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

package plexpush_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/plexpush"
)

func token(v string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return v, nil }
}

type call struct{ method, uri, token, body string }

// receiver records each request and answers what it is given.
func receiver(t *testing.T, answer func(call) (int, string)) (*plexpush.Client, *[]call) {
	t.Helper()
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c := call{r.Method, r.URL.RequestURI(), r.Header.Get("X-Plex-Token"), string(b)}
		calls = append(calls, c)
		code, body := answer(c)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &plexpush.Client{BaseURL: srv.URL + "/", Token: token("t0ken")}, &calls
}

// Each call is its route's request, with the token Plex checks, and reads
// the route's answer, the receiver's ask for a sync with it.
func TestTheFourRoutes(t *testing.T) {
	c, calls := receiver(t, func(c call) (int, string) {
		switch c.method + " " + c.uri {
		case "PUT /api/v1/library/files/uid-f1":
			return 200, `{"section":"1","applied":2,"removed":1,"syncWanted":true}`
		case "DELETE /api/v1/library/files/uid-f1":
			return 200, `{"removed":2,"syncWanted":false}`
		case "PUT /api/v1/library/items":
			return 200, `{"ratingRows":3,"refreshes":1,"syncWanted":false}`
		case "POST /api/v1/library/sync?force=true", "POST /api/v1/library/sync":
			return 200, `{"needed":["uid-f2"],"deleted":4,"current":10,"syncWanted":false}`
		}
		return 404, "404 page not found"
	})
	ctx := context.Background()

	doc := plexpush.File{Path: "/data/media/movies/Heat (1995)/Heat.mkv", Items: []plexpush.FileItem{{Chain: []plexpush.Node{
		{Type: plexpush.TypeMovie, ID: "m1", GUID: "plex://movie/5d77", Title: "Heat"},
	}}}}.Stamp()
	file, err := c.PutFile(ctx, "uid-f1", doc)
	require.NoError(t, err)
	require.Equal(t, plexpush.FileResult{Section: "1", Applied: 2, Removed: 1, SyncWanted: true}, file)
	require.Equal(t, "t0ken", (*calls)[0].token)
	require.JSONEq(t, `{"version":"`+doc.Version+`","path":"/data/media/movies/Heat (1995)/Heat.mkv",
		"items":[{"chain":[{"type":"movie","id":"m1","guid":"plex://movie/5d77","title":"Heat"}]}]}`, (*calls)[0].body)

	removed, wanted, err := c.DeleteFile(ctx, "uid-f1")
	require.NoError(t, err)
	require.Equal(t, 2, removed)
	require.False(t, wanted)

	critic, none := plexpush.Rating(87), plexpush.Rating(0)
	items, err := c.PutItems(ctx, []plexpush.Item{
		{Type: plexpush.TypeMovie, GUIDs: []string{"plex://movie/5d77"}, Rating: &critic, AudienceRating: &none, Refresh: true},
		{Type: plexpush.TypeEpisode, GUIDs: []string{"x://episode/e1"}, Refresh: true},
	})
	require.NoError(t, err)
	require.Equal(t, plexpush.ItemsResult{RatingRows: 3, Refreshes: 1}, items)
	require.JSONEq(t, `{"items":[
		{"type":"movie","guids":["plex://movie/5d77"],"rating":8.7,"audienceRating":null,"refresh":true},
		{"type":"episode","guids":["x://episode/e1"],"refresh":true}]}`, (*calls)[2].body)

	sync, err := c.Sync(ctx, []plexpush.SyncFile{{ID: "uid-f1", Version: "v1"}, {ID: "uid-f2", Version: "v2", Keys: []string{"s01e02"}}, {ID: "held"}}, true)
	require.NoError(t, err)
	require.Equal(t, plexpush.SyncResult{Needed: []string{"uid-f2"}, Deleted: 4, Current: 10}, sync)
	require.Equal(t, "POST /api/v1/library/sync?force=true", (*calls)[3].method+" "+(*calls)[3].uri)
	require.JSONEq(t, `{"files":[{"id":"uid-f1","version":"v1"},{"id":"uid-f2","version":"v2","keys":["s01e02"]},{"id":"held","version":""}]}`, (*calls)[3].body)

	// An empty library is still the sync's document.
	_, err = c.Sync(ctx, nil, false)
	require.NoError(t, err)
	require.JSONEq(t, `{"files":[]}`, (*calls)[4].body)
}

// What a post ends in tells the caller whether to send it again: a refused
// token, a document the receiver will never apply as it is, a receiver
// that takes no pushed library or refused a sync, or one that may answer
// later.
func TestAPostSaysWhyItFailed(t *testing.T) {
	for name, tc := range map[string]struct {
		code int
		body string
		want error
		says string
	}{
		"a refused token":              {401, "a valid X-Plex-Token is required", plexpush.ErrUnauthorized, ""},
		"an invalid document":          {400, `plexpush: invalid: the file is on no item`, plexpush.ErrRejected, "on no item"},
		"a path no library covers":     {422, "no provisioned library covers the file's path", plexpush.ErrRejected, "no provisioned library"},
		"a receiver that watches":      {409, "this deployment reads clustarr's resources itself", plexpush.ErrNotTaken, "reads clustarr's resources"},
		"a projection not running yet": {503, "the library projection is not running yet", plexpush.ErrUnavailable, "not running"},
		"a receiver without the route": {404, "404 page not found", plexpush.ErrUnavailable, "404"},
		"an answer that is not ours":   {200, "<html>", plexpush.ErrUnavailable, "not the route's"},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := receiver(t, func(call) (int, string) { return tc.code, tc.body })
			_, err := c.PutItems(context.Background(), nil)
			require.ErrorIs(t, err, tc.want)
			require.ErrorContains(t, err, tc.says)
		})
	}
	_, err := (&plexpush.Client{BaseURL: "http://127.0.0.1:1", Token: token("t")}).PutItems(context.Background(), nil)
	require.ErrorIs(t, err, plexpush.ErrUnavailable)
	_, err = (&plexpush.Client{BaseURL: "http://127.0.0.1:1", Token: func(context.Context) (string, error) {
		return "", errors.New("the Secret is not there")
	}}).PutItems(context.Background(), nil)
	require.ErrorIs(t, err, plexpush.ErrUnavailable)
	require.ErrorContains(t, err, "the Secret is not there")
}

// Two documents with one version are the same document, and the version
// is not part of what it is a digest of.
func TestStampIsStable(t *testing.T) {
	f := plexpush.File{Path: "/p", Items: []plexpush.FileItem{{Chain: []plexpush.Node{{Type: "movie", ID: "m", GUID: "x://movie/m", Title: "M"}}}}}
	a := f.Stamp()
	require.Equal(t, a.Version, a.Stamp().Version, "stamped again")
	f.SizeBytes = 1
	require.NotEqual(t, a.Version, f.Stamp().Version)
}

// A dry-run client asks every route with dryRun=true, reads the answers'
// plans, and sends no delete.
func TestADryRunClientAsksEveryRouteForADryRun(t *testing.T) {
	c, calls := receiver(t, func(c call) (int, string) {
		switch c.method + " " + c.uri {
		case "PUT /api/v1/library/files/uid-f1?dryRun=true":
			return 200, `{"dryRun":true,"section":"1","plan":{"b":1,"a":"x"}}`
		case "PUT /api/v1/library/items?dryRun=true":
			return 200, `{"dryRun":true,"ratingRows":1,"refreshes":0,"changes":[{"title":"T","rating":{"from":8.1,"to":null},"audienceRating":{"from":null,"to":7.0}}]}`
		case "POST /api/v1/library/sync?force=true&dryRun=true", "POST /api/v1/library/sync?dryRun=true":
			return 200, `{"needed":["uid-f2"],"deleted":2,"current":10,"dryRun":true,"wouldDelete":["gone-1","gone-2"]}`
		}
		return 404, "404 page not found"
	})
	c.DryRun = true
	ctx := context.Background()

	file, err := c.PutFile(ctx, "uid-f1", plexpush.File{Path: "/p"})
	require.NoError(t, err)
	require.JSONEq(t, `{"a":"x","b":1}`, string(file.Plan))
	items, err := c.PutItems(ctx, []plexpush.Item{{Type: plexpush.TypeMovie, GUIDs: []string{"g"}}})
	require.NoError(t, err)
	require.True(t, items.DryRun)
	require.Len(t, items.Changes, 1)
	require.True(t, items.Changes[0].Rating.Erased())
	require.True(t, items.Changes[0].AudienceRating.Set())
	sync, err := c.Sync(ctx, []plexpush.SyncFile{{ID: "uid-f1", Version: "v"}}, false)
	require.NoError(t, err)
	require.Equal(t, plexpush.SyncResult{Needed: []string{"uid-f2"}, Deleted: 2, Current: 10, DryRun: true, WouldDelete: []string{"gone-1", "gone-2"}}, sync)
	_, err = c.Sync(ctx, nil, true)
	require.NoError(t, err)
	require.Len(t, *calls, 4)

	_, _, err = c.DeleteFile(ctx, "uid-f1")
	require.ErrorIs(t, err, plexpush.ErrDryRunDelete)
	require.Len(t, *calls, 4, "a delete is never sent")
}

// A receiver that does not know the flag answers as a real request: the
// dry-run client says so rather than report it as a plan.
func TestADryRunAnsweredAsARealRequestIsAnError(t *testing.T) {
	c, _ := receiver(t, func(c call) (int, string) {
		return 200, `{"needed":[],"deleted":0,"current":0,"applied":1,"ratingRows":1}`
	})
	c.DryRun = true
	ctx := context.Background()
	_, err := c.PutFile(ctx, "f", plexpush.File{})
	require.ErrorIs(t, err, plexpush.ErrNotDryRun)
	_, err = c.PutItems(ctx, nil)
	require.ErrorIs(t, err, plexpush.ErrNotDryRun)
	_, err = c.Sync(ctx, nil, false)
	require.ErrorIs(t, err, plexpush.ErrNotDryRun)
}

// A refusal carries its status, and still reads as its kind.
func TestAnErrorCarriesTheStatus(t *testing.T) {
	c, _ := receiver(t, func(call) (int, string) { return 409, "removes more than half" })
	_, err := c.Sync(context.Background(), nil, false)
	var se *plexpush.StatusError
	require.ErrorAs(t, err, &se)
	require.Equal(t, 409, se.Status)
	require.ErrorIs(t, err, plexpush.ErrNotTaken)
}
