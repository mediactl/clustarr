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

package plexitems_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/plexitems"
)

func token(v string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return v, nil }
}

// A push is the route's request: PUT, the pusher's source, the token Plex
// checks, and the documents; a rating not told is left out of its
// document, one told as none is null. The answer is read back.
func TestPutSendsTheRoutesRequestAndReadsItsAnswer(t *testing.T) {
	var method, path, query, tok, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		method, path, query, tok, body = r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("X-Plex-Token"), string(b)
		_, _ = w.Write([]byte(`{"source":"clustarr","previous":4,"revision":5,"stored":1,"unchanged":1,"deleted":1,"applied":2}`))
	}))
	defer srv.Close()
	c := &plexitems.Client{BaseURL: srv.URL + "/", Source: "clustarr", Token: token("t0ken")}

	res, err := c.Put(context.Background(), []plexitems.Item{
		{RatingKey: "a", Type: plexitems.TypeMovie, GUIDs: []string{"plex://movie/a"}, Rating: plexitems.Rated(87), AudienceRating: plexitems.Rated(0)},
		{RatingKey: "b", Type: plexitems.TypeShow, GUIDs: []string{"x://show/b"}},
	}, []string{"gone"}, true)
	require.NoError(t, err)
	require.Equal(t, plexitems.Result{Source: "clustarr", Previous: 4, Revision: 5, Stored: 1, Unchanged: 1, Deleted: 1, Applied: 2}, res)
	require.Equal(t, http.MethodPut, method)
	require.Equal(t, "/api/v1/items", path)
	require.Equal(t, "replace=true&source=clustarr", query)
	require.Equal(t, "t0ken", tok)
	require.JSONEq(t, `{"items":[
		{"ratingKey":"a","type":"movie","guids":["plex://movie/a"],"rating":8.7,"audienceRating":null},
		{"ratingKey":"b","type":"show","guids":["x://show/b"]}],"delete":["gone"]}`, body)

	// Nothing to tell and something to forget is still the items document.
	_, err = c.Put(context.Background(), nil, []string{"gone"}, false)
	require.NoError(t, err)
	require.Equal(t, "source=clustarr", query)
	require.JSONEq(t, `{"items":[],"delete":["gone"]}`, body)
}

// What a push ends in tells the caller whether to send it again: a refused
// token, a request the receiver stored nothing of, or a receiver that may
// answer later.
func TestPutSaysWhyItFailed(t *testing.T) {
	for name, tc := range map[string]struct {
		code int
		body string
		want error
		says string
	}{
		"a refused token":     {http.StatusUnauthorized, "a valid X-Plex-Token is required", plexitems.ErrUnauthorized, ""},
		"an invalid item":     {http.StatusBadRequest, `plexextras: invalid: item 0 ("a"): type "episode"`, plexitems.ErrRejected, `type "episode"`},
		"too large":           {http.StatusRequestEntityTooLarge, "send the items in several", plexitems.ErrRejected, "several"},
		"no database":         {http.StatusServiceUnavailable, "no library database", plexitems.ErrUnavailable, "no library database"},
		"an answer not ours":  {http.StatusOK, "<html>", plexitems.ErrUnavailable, "not the route's"},
		"a failing database":  {http.StatusInternalServerError, "store 1 items", plexitems.ErrUnavailable, "store 1 items"},
		"an unprepared route": {http.StatusNotFound, "404 page not found", plexitems.ErrUnavailable, "404"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := (&plexitems.Client{BaseURL: srv.URL, Source: "s", Token: token("t")}).Put(context.Background(), nil, nil, false)
			require.ErrorIs(t, err, tc.want)
			require.ErrorContains(t, err, tc.says)
		})
	}
	// Nothing listening, and a token that cannot be read.
	_, err := (&plexitems.Client{BaseURL: "http://127.0.0.1:1", Source: "s", Token: token("t")}).Put(context.Background(), nil, nil, false)
	require.ErrorIs(t, err, plexitems.ErrUnavailable)
	_, err = (&plexitems.Client{BaseURL: "http://127.0.0.1:1", Source: "s", Token: func(context.Context) (string, error) {
		return "", errors.New("the Secret is not there")
	}}).Put(context.Background(), nil, nil, false)
	require.ErrorIs(t, err, plexitems.ErrUnavailable)
	require.ErrorContains(t, err, "the Secret is not there")
}

// The guids of an item: Plex's own once its id is known, then the
// provider's form.
func TestGUIDs(t *testing.T) {
	require.Equal(t, []string{"plex://show/5d9c086c46115600200aa2fe", "tv.plex.agents.custom.clustarr.tv://show/u1"},
		plexitems.GUIDs(plexitems.TVIdentifier, plexitems.TypeShow, "u1", "5d9c086c46115600200aa2fe"))
	require.Equal(t, []string{"tv.plex.agents.custom.clustarr.movies://movie/u1"},
		plexitems.GUIDs(plexitems.MoviesIdentifier, plexitems.TypeMovie, "u1", ""))
}
