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

package importliststub

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/mdblist"
	"github.com/mediactl/clustarr/pkg/importlist/plex"
	"github.com/mediactl/clustarr/pkg/importlist/trakt"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

const recordedDir = "../../data/importlist"

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestTraktDeviceFlowPollsThenAuthorizes drives the fixture with the REAL
// pkg/importlist/trakt.DeviceFlow -- the same code import's ImportList
// controller runs -- proving Start, a pending Poll and an authorized Poll
// all parse exactly as that client expects.
func TestTraktDeviceFlowPollsThenAuthorizes(t *testing.T) {
	srv := httptest.NewServer(NewHandler(recordedDir, discardLogger()))
	defer srv.Close()

	flow := trakt.NewDeviceFlow(trakt.Credentials{ClientID: "cid", ClientSecret: "secret"}, trakt.WithBaseURL(srv.URL))

	dc, err := flow.Start(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, dc.DeviceCode)
	require.NotEmpty(t, dc.UserCode)

	for i := 0; i < pendingPollsBeforeAuthorized; i++ {
		status, _, err := flow.Poll(t.Context(), dc)
		require.NoError(t, err)
		require.Equal(t, trakt.PollStatusPending, status, "poll %d", i+1)
	}

	status, tok, err := flow.Poll(t.Context(), dc)
	require.NoError(t, err)
	require.Equal(t, trakt.PollStatusAuthorized, status)
	require.NotEmpty(t, tok.AccessToken)
}

// TestTraktWatchlistRequiresTheAuthorizedToken drives the fixture end to
// end: the device flow to a real token, then trakt.List.Fetch against the
// watchlist route with that token, and a second Fetch with a wrong token
// that must 401.
func TestTraktWatchlistRequiresTheAuthorizedToken(t *testing.T) {
	srv := httptest.NewServer(NewHandler(recordedDir, discardLogger()))
	defer srv.Close()

	flow := trakt.NewDeviceFlow(trakt.Credentials{ClientID: "cid", ClientSecret: "secret"}, trakt.WithBaseURL(srv.URL))
	dc, err := flow.Start(t.Context())
	require.NoError(t, err)
	for i := 0; i <= pendingPollsBeforeAuthorized; i++ {
		_, _, err := flow.Poll(t.Context(), dc)
		require.NoError(t, err)
	}
	_, tok, err := flow.Poll(t.Context(), dc)
	require.NoError(t, err)

	store := importlist.NewMemoryTokenStore()
	require.NoError(t, store.Save(t.Context(), tok))
	cfg := importlist.TraktConfig{ListType: importlist.TraktListTypeWatchlist, Username: "e2e-fixture-user"}
	l, err := trakt.New("trakt-watchlist", commonv1.MediaKindMovie, cfg,
		trakt.Credentials{ClientID: "cid", ClientSecret: "secret"}, store, nil, trakt.WithBaseURL(srv.URL))
	require.NoError(t, err)

	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "Deadpool", items[0].Title)

	// A store holding the wrong token must see a 401 from the fixture --
	// proving handleTraktWatchlist's gate is real, not a pass-through.
	badStore := importlist.NewMemoryTokenStore()
	require.NoError(t, badStore.Save(t.Context(), importlist.Token{AccessToken: "not-the-authorized-token"}))
	l2, err := trakt.New("trakt-watchlist", commonv1.MediaKindMovie, cfg,
		trakt.Credentials{ClientID: "cid", ClientSecret: "secret"}, badStore, nil, trakt.WithBaseURL(srv.URL))
	require.NoError(t, err)
	_, err = l2.Fetch(t.Context())
	require.Error(t, err)
}

// TestPlexWatchlistMoviesAndShows drives the fixture with the real
// pkg/importlist/plex.Watchlist for both kinds.
func TestPlexWatchlistMoviesAndShows(t *testing.T) {
	srv := httptest.NewServer(NewHandler(recordedDir, discardLogger()))
	defer srv.Close()

	movies, err := plex.New("plex-movies", commonv1.MediaKindMovie, "tok", "client-id", plex.WithBaseURL(srv.URL))
	require.NoError(t, err)
	items, err := movies.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 2)

	shows, err := plex.New("plex-shows", commonv1.MediaKindSeries, "tok", "client-id", plex.WithBaseURL(srv.URL))
	require.NoError(t, err)
	items, err = shows.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
}

// TestPlexHomeMembersWatchlists drives the fixture with the real
// pkg/importlist/plex.Home: the Home's two managed members are switched to
// and read, the film both hold is listed once, and the owner's own
// watchlist and the member with an account of their own are left alone.
func TestPlexHomeMembersWatchlists(t *testing.T) {
	srv := httptest.NewServer(NewHandler(recordedDir, discardLogger()))
	defer srv.Close()
	pins := map[string]string{"Jo": HomeMemberPIN}
	fetch := func(kind commonv1.MediaKind, pins map[string]string, members ...string) ([]importlist.Item, error) {
		t.Helper()
		l, err := plex.NewHome("plex-home", kind, importlist.PlexConfig{Managed: true, Members: members, PINs: pins}, "tok",
			plex.WithBaseURL(srv.URL), plex.WithTVBaseURL(srv.URL))
		require.NoError(t, err)
		return l.Fetch(t.Context())
	}
	home := func(kind commonv1.MediaKind, members ...string) []string {
		t.Helper()
		items, err := fetch(kind, pins, members...)
		require.NoError(t, err)
		var titles []string
		for _, it := range items {
			titles = append(titles, it.Title)
		}
		return titles
	}
	require.Equal(t, []string{"Dune", "Paddington 2", "Coco", "Up"}, home(commonv1.MediaKindMovie))
	require.Equal(t, []string{"Bluey"}, home(commonv1.MediaKindSeries), "a member with no show watchlisted answers none")
	require.Equal(t, []string{"Dune", "Coco"}, home(commonv1.MediaKindMovie, "sam"))

	// Jo is behind a PIN: read with it, refused without it and with
	// another, and each film says whose watchlists hold it.
	items, err := fetch(commonv1.MediaKindMovie, pins)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"Robin", "Sam"}, {"Robin"}, {"Sam", "Jo"}, {"Jo"}},
		[][]string{items[0].RequestedBy, items[1].RequestedBy, items[2].RequestedBy, items[3].RequestedBy})
	_, err = fetch(commonv1.MediaKindMovie, nil)
	require.ErrorIs(t, err, plex.ErrProtected)
	_, err = fetch(commonv1.MediaKindMovie, map[string]string{"Jo": "0000"})
	require.ErrorIs(t, err, plex.ErrPIN)

	l, err := plex.NewHome("plex-home", commonv1.MediaKindMovie, importlist.PlexConfig{Managed: true, Members: []string{"Alex"}}, "tok",
		plex.WithBaseURL(srv.URL), plex.WithTVBaseURL(srv.URL))
	require.NoError(t, err)
	_, err = l.Fetch(t.Context())
	require.ErrorIs(t, err, plex.ErrNotManaged)
}

// TestPlexOwnWatchlistNamesItsAccount drives the fixture with an own
// watchlist that asks whose account the token is (plex.WithOwnName): every
// item names the recorded Home's owner.
func TestPlexOwnWatchlistNamesItsAccount(t *testing.T) {
	srv := httptest.NewServer(NewHandler(recordedDir, discardLogger()))
	defer srv.Close()

	l, err := plex.New("plex-own", commonv1.MediaKindMovie, "tok", "client-id",
		plex.WithBaseURL(srv.URL), plex.WithTVBaseURL(srv.URL), plex.WithOwnName())
	require.NoError(t, err)
	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 2)
	for _, it := range items {
		require.Equal(t, []string{"owner"}, it.RequestedBy, it.Title)
	}
}

// TestPlexPersonalHome drives the fixture with the real plex.Home and the
// personal token: one managed member, named as the Home names it, whose
// watchlist is the fixture family's films; any other token is the recorded
// Home's.
func TestPlexPersonalHome(t *testing.T) {
	srv := httptest.NewServer(NewHandler(recordedDir, discardLogger()))
	defer srv.Close()

	l, err := plex.NewHome("plex-home", commonv1.MediaKindMovie, importlist.PlexConfig{Managed: true}, PersonalToken,
		plex.WithBaseURL(srv.URL), plex.WithTVBaseURL(srv.URL))
	require.NoError(t, err)
	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, len(PersonalWatchlist))
	for i, it := range items {
		require.Equal(t, []string{PersonalMember}, it.RequestedBy)
		require.Equal(t, strconv.FormatInt(PersonalWatchlist[i], 10), it.ExternalIDs.TMDB)
		require.Equal(t, tmdbstub.FamilyTitle(PersonalWatchlist[i]), it.Title)
	}

	other, err := plex.NewHome("plex-home", commonv1.MediaKindMovie, importlist.PlexConfig{Managed: true, PINs: map[string]string{"Jo": HomeMemberPIN}}, "tok",
		plex.WithBaseURL(srv.URL), plex.WithTVBaseURL(srv.URL))
	require.NoError(t, err)
	items, err = other.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 4, "the recorded Home's four films")
}

// TestMdblist drives the fixture with the real pkg/importlist/mdblist.List,
// including its mediatype filter -- proving a movie-kind List sees only
// "The Matrix" and a series-kind List sees only "Breaking Bad" from the
// SAME recorded response.
func TestMdblist(t *testing.T) {
	srv := httptest.NewServer(NewHandler(recordedDir, discardLogger()))
	defer srv.Close()

	movies, err := mdblist.New("mdblist-movies", commonv1.MediaKindMovie,
		importlist.MdblistConfig{URL: srv.URL + "/mdblist/list.json"}, "fixture-key")
	require.NoError(t, err)
	items, err := movies.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "The Matrix", items[0].Title)

	shows, err := mdblist.New("mdblist-shows", commonv1.MediaKindSeries,
		importlist.MdblistConfig{URL: srv.URL + "/mdblist/list.json"}, "fixture-key")
	require.NoError(t, err)
	items, err = shows.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "Breaking Bad", items[0].Title)
}

// TestUnrecognisedRouteLogsAndFourOhFours proves the stub's catch-all
// behaves like every other stub in this tree.
func TestUnrecognisedRouteLogsAndFourOhFours(t *testing.T) {
	srv := httptest.NewServer(NewHandler(recordedDir, discardLogger()))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/nope") //nolint:noctx,gosec // test-local fixture URL
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}
