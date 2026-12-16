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

package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/auth"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/ui/actions"
)

// fakeRecommendations serves each account's picks and records dismissals.
type fakeRecommendations struct {
	picks     map[int64][]*pb.Recommendation
	dismissed map[int64][]string
}

func (f *fakeRecommendations) List(_ context.Context, in *pb.ListRecommendationsRequest, _ ...grpc.CallOption) (*pb.Recommendations, error) {
	items, ok := f.picks[in.GetPlexAccountId()]
	if !ok {
		return &pb.Recommendations{}, nil
	}
	gone := map[string]bool{}
	for _, k := range f.dismissed[in.GetPlexAccountId()] {
		gone[k] = true
	}
	out := &pb.Recommendations{Built: true, Model: "qwen4-35b-a3b", BuiltAt: timestamppb.New(time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC))}
	for _, it := range items {
		if !gone[it.GetKey()] {
			out.Items = append(out.Items, it)
		}
	}
	return out, nil
}

func (f *fakeRecommendations) Dismiss(_ context.Context, in *pb.DismissRecommendationRequest, _ ...grpc.CallOption) (*pb.DismissRecommendationResponse, error) {
	f.dismissed[in.GetPlexAccountId()] = append(f.dismissed[in.GetPlexAccountId()], in.GetKey())
	return &pb.DismissRecommendationResponse{}, nil
}

type sessionOf func(id int64, name string, role auth.Role) *http.Cookie

func recommendedServer(t *testing.T) (http.Handler, *fakeRecommendations, sessionOf) {
	t.Helper()
	rec := &fakeRecommendations{
		picks: map[int64][]*pb.Recommendation{
			2: {
				{
					Key: recommend.Key(recommend.KindMovie, 157336), Kind: "movie", Title: "Interstellar", Year: 2014, Rank: 1,
					Reason: "Vast, serious science fiction.", Because: []string{"Arrival (2016)", "Dune: Part Two (2024)"},
					Poster: "https://image.tmdb.org/t/p/w500/interstellar.jpg",
				},
				{
					Key: recommend.Key(recommend.KindSeries, 70523), Kind: "series", Title: "Dark", Year: 2017, Rank: 1,
					Because: []string{"Severance (2022)"},
				},
				{
					Key: recommend.Key(recommend.KindMovie, 686), Kind: "movie", Title: "Contact", Year: 1997, Rank: 1,
					Reason: "Quiet wonder.", InLibrary: true,
				},
			},
		},
		dismissed: map[int64][]string{},
	}
	s := plexServer(t, "http://unused.invalid", newAccess())
	s.opts.Data.Recommendations = rec
	s.opts.Actions = actions.New(actions.DataOf(s.opts.Data))
	cookie := func(id int64, name string, role auth.Role) *http.Cookie {
		now := time.Now()
		return &http.Cookie{Name: auth.SessionCookie, Value: s.signIn.codec.EncodeSession(
			auth.Session{AccountID: id, Username: name, Role: role, Issued: now, Checked: now}, auth.SessionTTL)}
	}
	return s.Handler(), rec, cookie
}

func TestTheRecommendedPageShowsAReaderTheirOwnPicks(t *testing.T) {
	h, _, cookie := recommendedServer(t)
	r := httptest.NewRequest(http.MethodGet, RecommendedPath, nil)
	r.AddCookie(cookie(2, "bea", auth.RoleReader))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, "Interstellar (2014)")
	assert.Contains(t, body, "Vast, serious science fiction.")
	assert.Contains(t, body, "Because you watched Arrival (2016) and Dune: Part Two (2024)")
	assert.Contains(t, body, `src="/art/search?src=https%3A%2F%2Fimage.tmdb.org%2Ft%2Fp%2Fw500%2Finterstellar.jpg&amp;sig=`,
		"the poster through the ui's own proxy, never the provider's URL")
	assert.Contains(t, body, "data-art-empty", "a title with no poster keeps its place with an empty tile")
	assert.Contains(t, body, `data-recommended-section="series"`)
	assert.Contains(t, body, "ranked by qwen4-35b-a3b")
	assert.NotContains(t, body, `data-action="add-recommendation"`, "a reader adds nothing to the library")
	assert.Contains(t, body, `data-action="dismiss-recommendation"`)
}

func TestTheRecommendedPageLetsAnAdminAdd(t *testing.T) {
	h, rec, cookie := recommendedServer(t)
	rec.picks[1] = rec.picks[2]
	r := httptest.NewRequest(http.MethodGet, RecommendedPath, nil)
	r.AddCookie(cookie(1, "boss", auth.RoleAdmin))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `href="/library/movies/add?q=Interstellar+2014"`)
	assert.Contains(t, body, `href="/library/tv/add?q=Dark+2017"`)
	assert.Equal(t, 2, strings.Count(body, `data-action="add-recommendation"`), "nothing to add for a title the library has")
	_, library, ok := strings.Cut(body, `data-recommended-section="library"`)
	require.True(t, ok)
	assert.Contains(t, library, "Contact (1997)")
	assert.NotContains(t, library, "Interstellar", "the library's own have their section")
}

func TestARecommendationIsDismissedForItsPersonOnly(t *testing.T) {
	h, rec, cookie := recommendedServer(t)
	form := url.Values{"key": {recommend.Key(recommend.KindMovie, 157336)}}
	r := httptest.NewRequest(http.MethodPost, RecommendedPath+"/dismiss", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(cookie(2, "bea", auth.RoleReader))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
	assert.Equal(t, RecommendedPath, w.Header().Get("Location"))
	assert.Equal(t, map[int64][]string{2: {"movie:157336"}}, rec.dismissed)

	r = httptest.NewRequest(http.MethodGet, RecommendedPath, nil)
	r.AddCookie(cookie(2, "bea", auth.RoleReader))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	assert.NotContains(t, w.Body.String(), "Interstellar")
	assert.Contains(t, w.Body.String(), "Dark (2017)")
}

func TestTheRecommendedPageBeforeTheFirstBuild(t *testing.T) {
	h, _, cookie := recommendedServer(t)
	r := httptest.NewRequest(http.MethodGet, RecommendedPath, nil)
	r.AddCookie(cookie(1, "boss", auth.RoleAdmin))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Nothing recommended yet")
}
