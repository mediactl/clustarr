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

package controller_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

const (
	ns       = "clustarr-system"
	owner    = int64(13371337)
	friend   = int64(20020001)
	gone     = int64(20020002)
	homeUser = int64(20020003)
	stranger = int64(555)

	plexToken = "the-token"

	// Plex's guids for the library's titles.
	guidArrival      = "plex://movie/aaa1"
	guidAnnihilation = "plex://movie/aaa2"
	guidSeverance    = "plex://show/bbb1"

	idArrival      = "m329865"
	idAnnihilation = "m300668"
	idSeverance    = "s95396"
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

func at(days int) time.Time { return now.Add(-time.Duration(days) * 24 * time.Hour) }

// tables is Plex's two tables as cluster-plex's activity route answers
// them: rows past a cursor, of one account or of all, at most limit of
// each, with what Plex holds of the shows they name. It is served over
// HTTP, so the feed reads it through the real client.
type tables struct {
	mu       sync.Mutex
	views    []plexpush.ActivityView
	settings []settingRow
	shows    map[string][]plexpush.ActivitySeason
	counter  int64
	// pageCap caps the rows of each kind on a page below the request's
	// limit; failFrom fails every request from that one on, counted from 0.
	pageCap  int
	failFrom int
	// asked is each request's query, as the client sent it.
	asked []url.Values
	srv   *httptest.Server
}

// settingOf is a settings row as the route answers it.
type settingOf = plexpush.ActivitySetting

type settingRow struct {
	id int64
	plexpush.ActivitySetting
}

func newTables(t *testing.T) *tables {
	t.Helper()
	p := &tables{shows: map[string][]plexpush.ActivitySeason{}, failFrom: -1}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *tables) client() *plexpush.Client {
	return &plexpush.Client{BaseURL: p.srv.URL, Token: func(context.Context) (string, error) { return plexToken, nil }}
}

func (p *tables) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.Method != http.MethodGet || r.URL.Path != plexpush.ActivityPath {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("X-Plex-Token") != plexToken {
		http.Error(w, "a valid X-Plex-Token is required", http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	n := len(p.asked)
	p.asked = append(p.asked, q)
	if p.failFrom >= 0 && n >= p.failFrom {
		http.Error(w, "the library database is not configured", http.StatusServiceUnavailable)
		return
	}
	var view, setting int64
	changed := int64(-1)
	if a := q.Get("after"); a != "" {
		if _, err := fmt.Sscanf(a, "v%d.s%d.%d", &view, &changed, &setting); err != nil {
			http.Error(w, "after is a cursor a page answered, or empty", http.StatusBadRequest)
			return
		}
	}
	account, _ := strconv.ParseInt(q.Get("account"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 500
	}
	if p.pageCap > 0 {
		limit = min(limit, p.pageCap)
	}
	page := plexpush.ActivityPage{Views: []plexpush.ActivityView{}, Settings: []plexpush.ActivitySetting{}, Shows: []plexpush.ActivityShow{}}
	named := map[string]bool{}
	for _, v := range p.views {
		if v.ID <= view || (account != 0 && v.Account != account) {
			continue
		}
		if len(page.Views) == limit {
			page.More = true
			break
		}
		page.Views = append(page.Views, v)
		view = v.ID
		if v.Show != "" {
			named[v.Show] = true
		}
	}
	rows := slices.Clone(p.settings)
	slices.SortFunc(rows, func(a, b settingRow) int {
		return cmp.Or(cmp.Compare(a.ChangedAt, b.ChangedAt), cmp.Compare(a.id, b.id))
	})
	for _, s := range rows {
		past := s.ChangedAt > changed || (s.ChangedAt == changed && s.id > setting)
		if !past || (account != 0 && s.Account != account) {
			continue
		}
		if len(page.Settings) == limit {
			page.More = true
			break
		}
		page.Settings = append(page.Settings, s.ActivitySetting)
		changed, setting = s.ChangedAt, s.id
		if s.Show != "" {
			named[s.Show] = true
		}
	}
	for _, guid := range slices.Sorted(maps.Keys(named)) {
		if seasons, ok := p.shows[guid]; ok {
			page.Shows = append(page.Shows, plexpush.ActivityShow{GUID: guid, Seasons: seasons})
		}
	}
	page.Cursor = fmt.Sprintf("v%d.s%d.%d", view, changed, setting)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(page)
}

// play is a film played through: its view row, and the settings row Plex
// counts it in.
func (p *tables) play(account int64, guid string, when time.Time) {
	p.view(plexpush.ActivityView{Account: account, GUID: guid, Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1, ViewedAt: when.Unix()})
	p.set(account, guid, plexpush.ActivityTypeMovie, func(s *plexpush.ActivitySetting) {
		s.ViewCount++
		s.ViewOffset, s.LastViewedAt = 0, when.Unix()
	})
}

// mark is a film marked as watched.
func (p *tables) mark(account int64, guid string, when time.Time) {
	p.view(plexpush.ActivityView{Account: account, GUID: guid, Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1, ViewedAt: when.Unix(), Marked: true})
	film, _, _ := strings.Cut(guid, "/edition/")
	p.set(account, film, plexpush.ActivityTypeMovie, func(s *plexpush.ActivitySetting) {
		s.ViewCount, s.LastViewedAt = 1, when.Unix()
	})
}

// episode is an episode played, of a show Plex holds.
func (p *tables) episode(account int64, show string, season, number int32, when time.Time) {
	p.view(plexpush.ActivityView{
		Account: account, GUID: fmt.Sprintf("plex://episode/%s-s%de%d", show[len("plex://show/"):], season, number),
		Type: plexpush.ActivityTypeEpisode, Show: show, Season: season, Episode: number, ViewedAt: when.Unix(),
	})
}

// orphan is an episode's play that names no show: a Live TV airing, or an
// episode Plex no longer holds.
func (p *tables) orphan(account int64, guid string, when time.Time) {
	p.view(plexpush.ActivityView{Account: account, GUID: guid, Type: plexpush.ActivityTypeEpisode, Season: -1, Episode: -1, ViewedAt: when.Unix()})
}

func (p *tables) view(v plexpush.ActivityView) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v.ID = int64(len(p.views) + 1)
	p.views = append(p.views, v)
}

// set changes account's settings row for guid, as Plex does: the row keeps
// its id and takes the next change count.
func (p *tables) set(account int64, guid, typ string, change func(*plexpush.ActivitySetting)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.counter++
	for i := range p.settings {
		if s := &p.settings[i]; s.Account == account && s.GUID == guid {
			change(&s.ActivitySetting)
			s.ChangedAt = p.counter
			return
		}
	}
	row := settingRow{id: int64(len(p.settings) + 1), ActivitySetting: plexpush.ActivitySetting{
		Account: account, GUID: guid, Type: typ, Season: -1, Episode: -1,
	}}
	change(&row.ActivitySetting)
	row.ChangedAt = p.counter
	p.settings = append(p.settings, row)
}

// rate is account's rating of guid, 0 to 10.
func (p *tables) rate(account int64, guid, typ string, rating float64, when time.Time) {
	p.set(account, guid, typ, func(s *plexpush.ActivitySetting) {
		s.Rating, s.RatedAt = &rating, when.Unix()
	})
}

// holds says how many episodes with a file Plex holds of each season of
// show, the first being season 0.
func (p *tables) holds(show string, episodes ...int32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var seasons []plexpush.ActivitySeason
	for season, n := range episodes {
		if n > 0 {
			seasons = append(seasons, plexpush.ActivitySeason{Season: int32(season), Episodes: n})
		}
	}
	p.shows[show] = seasons
}

// arrives says when Plex first held an episode of a season of show that
// holds has named.
func (p *tables) arrives(show string, season int32, when time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.shows[show] {
		if p.shows[show][i].Season == season {
			p.shows[show][i].AddedAt = when.Unix()
		}
	}
}

// paged caps a page at n rows of each kind; failing fails every request
// from the nth on, counted from 0, and none when n is negative.
func (p *tables) paged(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pageCap = n
}

func (p *tables) failing(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failFrom = n
}

func (p *tables) requests() []url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

func movie(name string, uid types.UID, tmdb int64) *catalogv1.Movie {
	m := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid}}
	m.Spec.TmdbID = tmdb
	return m
}

func series(name string, uid types.UID, tvdb int64, tmdb string) *catalogv1.Series {
	s := &catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid}}
	s.Spec.TvdbID = tvdb
	s.Status.Metadata = &catalogv1.SeriesMetadata{ExternalIDs: map[string]string{"tmdb": tmdb, "tvdb": strconv.FormatInt(tvdb, 10)}}
	return s
}

// known gives a library item the title, year and id Plex knows it by.
func known[T client.Object](obj T, guid, title string, year int32) T {
	switch o := any(obj).(type) {
	case *catalogv1.Movie:
		o.Status.Metadata = &catalogv1.MovieMetadata{
			Title: title, Year: year,
			ExternalIDs: map[string]string{"plex": strings.TrimPrefix(guid, "plex://movie/")},
		}
	case *catalogv1.Series:
		o.Status.Metadata.Title, o.Status.Metadata.Year = title, year
		o.Status.Metadata.ExternalIDs["plex"] = strings.TrimPrefix(guid, "plex://show/")
	}
	return obj
}

// library is the three titles the tests' people watch.
func library() []client.Object {
	return []client.Object{
		known(movie("arrival", "u-arrival", 329865), guidArrival, "Arrival", 2016),
		known(movie("annihilation", "u-annihilation", 300668), guidAnnihilation, "Annihilation", 2018),
		known(series("severance", "u-severance", 371980, "95396"), guidSeverance, "Severance", 2022),
	}
}

// withIndexes is the data service's lookup indexes the recommender reads
// by, as the manager's client has them: External and PlexID.
func withIndexes(b *fake.ClientBuilder) *fake.ClientBuilder {
	for kind, obj := range map[string]client.Object{"Movie": &catalogv1.Movie{}, "Series": &catalogv1.Series{}, "Episode": &catalogv1.Episode{}} {
		for _, index := range []string{lookup.External, lookup.PlexID} {
			if fn := lookup.Extractor(kind, index); fn != nil {
				b = b.WithIndex(obj, index, fn)
			}
		}
	}
	return b
}

// people are the server's accounts as clustarr declares them: the owner
// and a Home member through the PlexSharing, an Active friend whose share
// is the Movies library up to PG-13, and a user whose share was removed.
func people() []client.Object {
	sharing := &catalogv1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "plex"}}
	sharing.Status.OwnerID, sharing.Status.Owner = owner, "owner"
	sharing.Status.Unmanaged = []catalogv1.PlexUnmanagedUser{{ID: homeUser, Username: "violet", Home: true}}
	active := &catalogv1.PlexUser{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "friend"}}
	active.Spec.Share = catalogv1.PlexShare{
		Libraries:    []string{"Movies"},
		Restrictions: &catalogv1.PlexRestrictions{Movies: &catalogv1.PlexContentFilter{AllowRatings: []string{"PG-13", "PG"}}},
	}
	active.Status.State, active.Status.ID, active.Status.Username = catalogv1.PlexUserActive, friend, "friend"
	removed := &catalogv1.PlexUser{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "gone"}}
	removed.Status.State, removed.Status.ID, removed.Status.Username = catalogv1.PlexUserRemoved, gone, "gone"
	return []client.Object{sharing, active, removed}
}

// rig is a feed over a fake Plex, a fake library and an in-memory bus.
type rig struct {
	feed   *controller.Feed
	plex   *tables
	client client.Client
	bus    *membus.Bus
	sig    events.KV
	clock  *clockwork.FakeClock
	// told is what Notify heard, in order.
	told []told
	// episodeLists counts the library's reads of Episodes.
	episodeLists int
}

type told struct {
	account int64
	events  []signals.Event
}

func newRig(t *testing.T, objs ...client.Object) *rig {
	t.Helper()
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	r := &rig{plex: newTables(t), clock: clockwork.NewFakeClockAt(now)}
	b := withIndexes(fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexSharing{}, &catalogv1.PlexUser{}))
	r.client = interceptor.NewClient(b.Build(), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*catalogv1.EpisodeList); ok {
				r.episodeLists++
			}
			return c.List(ctx, list, opts...)
		},
	})
	r.bus = membus.New(r.clock)
	require.NoError(t, r.bus.Ensure(t.Context(), events.Default()))
	r.sig = r.bus.KV(events.BucketRecommendSignals)
	r.feed = &controller.Feed{
		Plex: r.plex.client(), Reader: r.client, Namespace: ns, Signals: r.sig,
		Clock: r.clock.Now,
		Notify: []func(context.Context, int64, []signals.Event){
			func(_ context.Context, account int64, evs []signals.Event) {
				r.told = append(r.told, told{account, evs})
			},
		},
	}
	return r
}

func (r *rig) record(t *testing.T, account int64) signals.Record {
	t.Helper()
	rec, ok, err := signals.Read(t.Context(), r.sig, account)
	require.NoError(t, err)
	require.True(t, ok, "no record of %d", account)
	return rec
}

func (r *rig) revision(t *testing.T, key string) uint64 {
	t.Helper()
	e, err := r.sig.Get(t.Context(), key)
	require.NoError(t, err)
	return e.Revision
}

func (r *rig) cursor(t *testing.T) string {
	t.Helper()
	e, err := r.sig.Get(t.Context(), signals.CursorKey)
	require.NoError(t, err)
	return string(e.Value)
}

// what is the events as "what id" lines.
func what(evs []signals.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.What + " " + e.ID
		if e.What == signals.Rated {
			out[i] += " " + strconv.Itoa(int(e.Rating))
		}
	}
	return out
}

func ids(rec signals.Record) []string {
	out := make([]string, len(rec.Entries))
	for i, e := range rec.Entries {
		out[i] = e.ID
	}
	return out
}

func TestTheFirstReadBuildsEveryonesRecord(t *testing.T) {
	r := newRig(t, append(library(), people()...)...)
	p := r.plex
	p.holds(guidSeverance, 4, 2, 1)
	// The owner: a film played, another marked in its extended edition,
	// two episodes, three Live TV airings and a film the library lacks.
	p.play(1, guidArrival, at(3))
	p.mark(1, guidAnnihilation+"/edition/Extended", at(1))
	p.episode(1, guidSeverance, 1, 1, at(2))
	p.episode(1, guidSeverance, 1, 2, at(2).Add(time.Hour))
	for i := range 3 {
		p.orphan(1, fmt.Sprintf("plex://episode/live%d", i), at(1))
	}
	p.play(1, "plex://movie/zzz9", at(1))
	// The friend: a film played and rated, another stopped a quarter in.
	p.play(friend, guidArrival, at(6))
	p.rate(friend, guidArrival, plexpush.ActivityTypeMovie, 8, at(5))
	p.set(friend, guidAnnihilation, plexpush.ActivityTypeMovie, func(s *plexpush.ActivitySetting) {
		s.ViewOffset, s.Duration, s.LastViewedAt = 30*60_000, 120*60_000, at(4).Unix()
	})
	// A Home member, a user whose share is gone, and an account no share
	// names.
	p.play(homeUser, guidArrival, at(7))
	p.play(gone, guidArrival, at(8))
	p.play(stranger, guidArrival, at(9))

	require.NoError(t, r.feed.Once(t.Context()))

	reqs := p.requests()
	require.Len(t, reqs, 1, "everything, in one read")
	assert.Empty(t, reqs[0].Get("after"))
	assert.Empty(t, reqs[0].Get("account"))

	mine := r.record(t, owner)
	assert.Equal(t, int64(1), mine.Local, "the owner is 1 on the server, and their record is their plex.tv account's")
	assert.Equal(t, "owner", mine.Username)
	assert.True(t, mine.Owner)
	assert.True(t, mine.Managed)
	assert.Nil(t, mine.Access, "the owner plays everything")
	assert.Equal(t, now, mine.BuiltAt)
	assert.Equal(t, now, mine.ChangedAt)
	assert.Equal(t, []string{idAnnihilation, idSeverance, idArrival}, ids(mine), "most recently touched first; no airing, no film the library lacks")
	marked, _ := mine.Entry(idAnnihilation)
	assert.True(t, marked.Marked, "an edition's mark is the film's")
	assert.Zero(t, marked.Plays)
	assert.Equal(t, "annihilation", marked.Name)
	assert.Equal(t, "Annihilation", marked.Title)
	assert.Equal(t, int32(2018), marked.Year)
	sev, _ := mine.Entry(idSeverance)
	assert.Equal(t, recommend.KindSeries, sev.Kind)
	assert.Equal(t, int64(95396), sev.TmdbID, "a series' TMDB id from its metadata")
	assert.Equal(t, int64(371980), sev.TvdbID)
	assert.Equal(t, int32(2), sev.Episodes)
	assert.Equal(t, int32(3), sev.Held, "what Plex holds, less the specials")
	assert.Equal(t, int32(1), sev.Seasons)
	assert.Equal(t, int32(1), sev.BusiestDays)

	theirs := r.record(t, friend)
	assert.Equal(t, friend, theirs.Local)
	assert.Equal(t, "friend", theirs.Username)
	assert.False(t, theirs.Owner)
	assert.True(t, theirs.Managed, "an Active PlexUser declares them")
	assert.Equal(t, &signals.Access{
		Sections:     []string{"Movies"},
		AllowRatings: map[string][]string{"movie": {"PG", "PG-13"}},
	}, theirs.Access)
	rated, _ := theirs.Entry(idArrival)
	assert.True(t, rated.Rated)
	assert.Equal(t, int32(8), rated.Rating)
	assert.Equal(t, at(5), rated.RatedAt)
	assert.Equal(t, int32(1), rated.Plays)
	stopped, _ := theirs.Entry(idAnnihilation)
	assert.Equal(t, int32(250), stopped.Progress)
	assert.Equal(t, at(4), stopped.ProgressAt)

	violet := r.record(t, homeUser)
	assert.True(t, violet.Home)
	assert.False(t, violet.Managed, "a Home member is known by name and not managed")
	assert.Equal(t, "violet", violet.Username)
	assert.Nil(t, violet.Access)
	left := r.record(t, gone)
	assert.Equal(t, "gone", left.Username)
	assert.False(t, left.Managed, "a share that is gone is nobody clustarr manages")
	unknown := r.record(t, stranger)
	assert.Empty(t, unknown.Username)
	assert.False(t, unknown.Managed)
	assert.Equal(t, []string{idArrival}, ids(unknown))

	heard := map[int64][]string{}
	for _, tl := range r.told {
		heard[tl.account] = what(tl.events)
	}
	assert.Len(t, r.told, 5, "everyone once")
	assert.Equal(t, []string{"finished " + idArrival, "played " + idSeverance, "marked " + idAnnihilation}, heard[owner], "oldest first")
	assert.Equal(t, []string{"finished " + idArrival, "rated " + idArrival + " 8", "stopped " + idAnnihilation}, heard[friend])

	assert.Equal(t, "v12.s9.8", r.cursor(t), "past the last view and the last settings row")
}

func TestALaterReadRebuildsOnlyWhoChanged(t *testing.T) {
	r := newRig(t, append(library(), people()...)...)
	p := r.plex
	p.play(1, guidArrival, at(3))
	p.play(friend, guidArrival, at(6))
	require.NoError(t, r.feed.Once(t.Context()))
	cursor := r.cursor(t)
	mineAt, theirsAt := r.revision(t, signals.Key(owner)), r.revision(t, signals.Key(friend))
	r.told = nil

	// Nothing happened: one question, no answer, nothing written or told.
	r.clock.Advance(30 * time.Second)
	require.NoError(t, r.feed.Once(t.Context()))
	reqs := p.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, cursor, reqs[1].Get("after"))
	assert.Empty(t, r.told)
	assert.Equal(t, cursor, r.cursor(t))
	assert.Equal(t, mineAt, r.revision(t, signals.Key(owner)))

	// The friend watches a film.
	p.play(friend, guidAnnihilation, r.clock.Now())
	r.clock.Advance(30 * time.Second)
	require.NoError(t, r.feed.Once(t.Context()))
	reqs = p.requests()
	require.Len(t, reqs, 4, "what changed, then all of the one account it named")
	assert.Equal(t, cursor, reqs[2].Get("after"))
	assert.Empty(t, reqs[2].Get("account"))
	assert.Empty(t, reqs[3].Get("after"))
	assert.Equal(t, strconv.FormatInt(friend, 10), reqs[3].Get("account"))

	require.Len(t, r.told, 1)
	assert.Equal(t, friend, r.told[0].account)
	assert.Equal(t, []string{"finished " + idAnnihilation}, what(r.told[0].events))
	theirs := r.record(t, friend)
	assert.Equal(t, []string{idAnnihilation, idArrival}, ids(theirs))
	assert.Equal(t, r.clock.Now(), theirs.ChangedAt)
	assert.Greater(t, r.revision(t, signals.Key(friend)), theirsAt)
	assert.Equal(t, mineAt, r.revision(t, signals.Key(owner)), "the owner did nothing, and their record is not written")
	assert.NotEqual(t, cursor, r.cursor(t))

	// The owner rates what they watched: a settings row, no view.
	r.told = nil
	p.rate(1, guidArrival, plexpush.ActivityTypeMovie, 9, r.clock.Now())
	r.clock.Advance(30 * time.Second)
	require.NoError(t, r.feed.Once(t.Context()))
	require.Len(t, r.told, 1)
	assert.Equal(t, owner, r.told[0].account, "Notify is told the plex.tv account, never the server's 1")
	assert.Equal(t, []string{"rated " + idArrival + " 9"}, what(r.told[0].events))
	assert.Equal(t, "1", p.requests()[len(p.requests())-1].Get("account"), "and Plex is asked for the server's 1")
}

func TestARepairRebuildsEveryoneAndTellsNobodyWhatTheyDidNotDo(t *testing.T) {
	r := newRig(t, append(library(), people()...)...)
	p := r.plex
	p.holds(guidSeverance, 0, 2)
	p.episode(1, guidSeverance, 1, 1, at(2))
	p.episode(1, guidSeverance, 1, 2, at(2))
	require.NoError(t, r.feed.Once(t.Context()))
	before := r.record(t, owner)
	sev, _ := before.Entry(idSeverance)
	require.Equal(t, int32(2), sev.Held)
	require.True(t, sev.Watched())
	r.told = nil

	// The library gains a season; nobody does anything.
	p.holds(guidSeverance, 0, 2, 3)
	r.clock.Advance(controller.FeedRepair - time.Minute)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Equal(t, before, r.record(t, owner), "not yet: Plex named nobody")

	r.clock.Advance(time.Minute)
	require.NoError(t, r.feed.Once(t.Context()))
	last := p.requests()[len(p.requests())-1]
	assert.Empty(t, last.Get("after"), "a repair reads everything")
	assert.Empty(t, last.Get("account"))
	after := r.record(t, owner)
	sev, _ = after.Entry(idSeverance)
	assert.Equal(t, int32(5), sev.Held)
	assert.False(t, sev.Watched(), "there is more of it to watch now")
	assert.Equal(t, r.clock.Now(), after.BuiltAt)
	assert.Equal(t, before.ChangedAt, after.ChangedAt, "the person changed nothing")
	assert.Empty(t, r.told)
}

// A new season is the one thing the feed tells a person of that they did
// not do, and nothing in Plex's two tables moves for it: the repair finds it.
func TestARepairTellsOfANewSeasonOfASeriesTheyHadWatchedThrough(t *testing.T) {
	r := newRig(t, append(library(), people()...)...)
	p := r.plex
	p.holds(guidSeverance, 0, 2)
	p.arrives(guidSeverance, 1, at(300))
	p.episode(1, guidSeverance, 1, 1, at(40))
	p.episode(1, guidSeverance, 1, 2, at(39))
	p.episode(friend, guidSeverance, 1, 1, at(40)) // part way through the first season
	require.NoError(t, r.feed.Once(t.Context()))
	mine := r.record(t, owner)
	sev, _ := mine.Entry(idSeverance)
	require.True(t, sev.NewSeasonAt.IsZero())
	r.told = nil

	arrived := r.clock.Now().Add(time.Hour).Truncate(time.Second)
	p.holds(guidSeverance, 0, 2, 3)
	p.arrives(guidSeverance, 1, at(300))
	p.arrives(guidSeverance, 2, arrived)
	r.clock.Advance(controller.FeedRepair)
	require.NoError(t, r.feed.Once(t.Context()))

	mine = r.record(t, owner)
	sev, _ = mine.Entry(idSeverance)
	assert.Equal(t, arrived.UTC(), sev.NewSeasonAt)
	assert.Equal(t, r.clock.Now(), mine.ChangedAt, "an arrival is a change")
	require.Len(t, r.told, 1, "the owner alone: the friend has not finished the first")
	assert.Equal(t, owner, r.told[0].account)
	assert.Equal(t, []string{"arrived " + idSeverance}, what(r.told[0].events))
	theirs := r.record(t, friend)
	sev, _ = theirs.Entry(idSeverance)
	assert.True(t, sev.NewSeasonAt.IsZero())

	// The next repair says nothing more of it.
	r.told = nil
	r.clock.Advance(controller.FeedRepair)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Empty(t, r.told)
}

func TestWhoSomeoneIsFollowsTheirPlexUser(t *testing.T) {
	objs := people()
	sharing := objs[0].(*catalogv1.PlexSharing)
	sharing.Status.Unmanaged = append(sharing.Status.Unmanaged, catalogv1.PlexUnmanagedUser{ID: friend, Username: "friend"})
	r := newRig(t, append(library(), sharing, objs[2])...) // no PlexUser for the friend yet
	r.plex.play(friend, guidArrival, at(6))
	require.NoError(t, r.feed.Once(t.Context()))
	rec := r.record(t, friend)
	require.False(t, rec.Managed, "a share no PlexUser declares")
	require.Equal(t, "friend", rec.Username)
	require.Nil(t, rec.Access)
	r.told = nil

	// The owner declares them; the users controller makes the share Active.
	user := people()[1].(*catalogv1.PlexUser)
	status := user.Status
	require.NoError(t, r.client.Create(t.Context(), user))
	user.Status = status
	require.NoError(t, r.client.Status().Update(t.Context(), user)) //nolint:forbidigo // the users controller's status, seeded on the fake client
	r.clock.Advance(30 * time.Second)
	require.NoError(t, r.feed.Once(t.Context()))

	rec = r.record(t, friend)
	assert.True(t, rec.Managed)
	assert.Equal(t, []string{"Movies"}, rec.Access.Sections)
	assert.Equal(t, []string{idArrival}, ids(rec), "what they watched is what it was")
	assert.Empty(t, r.told, "who they are changed, not what they did")
	reqs := r.plex.requests()
	assert.Equal(t, strconv.FormatInt(friend, 10), reqs[len(reqs)-1].Get("account"))

	// And nothing more is read for them once the record says so.
	n := len(reqs)
	r.clock.Advance(30 * time.Second)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Len(t, r.plex.requests(), n+1, "the one question of what changed")
}

func TestTheOwnerWaitsForThePlexSharing(t *testing.T) {
	sharing := &catalogv1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "plex"}}
	r := newRig(t, append(library(), sharing)...)
	r.plex.play(1, guidArrival, at(3))
	require.NoError(t, r.feed.Once(t.Context()))
	recs, err := signals.All(t.Context(), r.sig)
	require.NoError(t, err)
	assert.Empty(t, recs, "the owner's record is keyed by a plex.tv account nobody has said yet")

	require.NoError(t, r.client.Get(t.Context(), client.ObjectKeyFromObject(sharing), sharing))
	sharing.Status.OwnerID, sharing.Status.Owner = owner, "owner"
	require.NoError(t, r.client.Status().Update(t.Context(), sharing)) //nolint:forbidigo // the users controller's status, seeded on the fake client
	r.clock.Advance(30 * time.Second)
	require.NoError(t, r.feed.Once(t.Context()))
	mine := r.record(t, owner)
	assert.True(t, mine.Owner)
	assert.Equal(t, []string{idArrival}, ids(mine))
	require.Len(t, r.told, 1)
	assert.Equal(t, owner, r.told[0].account)
}

func TestAnEpisodePlexNoLongerHoldsIsFoundInTheLibraryAndAnAiringIsAskedForOnce(t *testing.T) {
	ep := &catalogv1.Episode{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "severance-s01e02"}}
	ep.Spec.SeriesRef, ep.Spec.SeasonNumber, ep.Spec.EpisodeNumber = "severance", 1, 2
	ep.Status.PlexID = "eee2"
	r := newRig(t, append(library(), append(people(), ep)...)...)
	p := r.plex
	p.orphan(1, "plex://episode/eee2", at(2))
	p.orphan(1, "plex://episode/live1", at(1))
	p.orphan(1, "plex://episode/live2", at(1))
	require.NoError(t, r.feed.Once(t.Context()))

	mine := r.record(t, owner)
	require.Equal(t, []string{idSeverance}, ids(mine))
	sev, _ := mine.Entry(idSeverance)
	assert.Equal(t, int32(1), sev.Episodes, "the library knows the episode Plex's id names, and its series")
	assert.Equal(t, int32(1), sev.Plays)
	assert.Equal(t, 3, r.episodeLists)

	// The owner's next play rebuilds their record from all their rows: the
	// airings are not asked for again.
	p.play(1, guidArrival, r.clock.Now())
	r.clock.Advance(30 * time.Second)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Equal(t, 4, r.episodeLists, "the episode again, in a new read; neither airing")
	assert.Equal(t, []string{idArrival, idSeverance}, ids(r.record(t, owner)))

	// A repair asks again: the library may hold them by now.
	r.clock.Advance(controller.FeedRepair)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Equal(t, 7, r.episodeLists)
}

func TestAReadThatFailsKeepsTheCursor(t *testing.T) {
	r := newRig(t, append(library(), people()...)...)
	p := r.plex
	p.play(1, guidArrival, at(3))
	require.NoError(t, r.feed.Once(t.Context()))
	cursor := r.cursor(t)
	r.told = nil

	// What changed is answered; the account's own rows are not.
	p.play(1, guidAnnihilation, r.clock.Now())
	p.failing(len(p.requests()) + 1)
	r.clock.Advance(30 * time.Second)
	err := r.feed.Once(t.Context())
	require.ErrorIs(t, err, plexpush.ErrUnavailable)
	assert.Equal(t, cursor, r.cursor(t), "the cursor stays, so the next read finds the same change")
	assert.Empty(t, r.told)
	assert.Equal(t, []string{idArrival}, ids(r.record(t, owner)))

	p.failing(-1)
	r.clock.Advance(30 * time.Second)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Equal(t, []string{idAnnihilation, idArrival}, ids(r.record(t, owner)))
	require.Len(t, r.told, 1)
	assert.Equal(t, []string{"finished " + idAnnihilation}, what(r.told[0].events))
	assert.NotEqual(t, cursor, r.cursor(t))
}

func TestPagesAreReadToTheEnd(t *testing.T) {
	r := newRig(t, append(library(), people()...)...)
	p := r.plex
	p.paged(2)
	p.holds(guidSeverance, 0, 9)
	for i := range 7 {
		p.episode(1, guidSeverance, 1, int32(i+1), at(10-i))
	}
	p.play(1, guidArrival, at(1))
	p.play(friend, guidArrival, at(1))
	require.NoError(t, r.feed.Once(t.Context()))

	assert.Len(t, p.requests(), 5, "nine views, two to a page")
	mine := r.record(t, owner)
	sev, _ := mine.Entry(idSeverance)
	assert.Equal(t, int32(7), sev.Episodes)
	assert.Equal(t, int32(9), sev.Held)
	assert.Equal(t, []string{idArrival}, ids(r.record(t, friend)))
	assert.Equal(t, "v9.s2.2", r.cursor(t))
}

// plexList is an ImportList of Plex watchlists, managed members' or the
// token's own.
func plexList(name string, managed bool) *catalogv1.ImportList {
	il := &catalogv1.ImportList{}
	il.Namespace, il.Name = ns, name
	il.Spec.Plex = &catalogv1.PlexWatchlist{}
	if managed {
		il.Spec.Plex.Accounts = catalogv1.PlexAccountsManaged
	}
	return il
}

// kept stores what an ImportList controller keeps of one list and kind, as
// its diff writes it: each title with the library object it became (or,
// with automaticAdd off, would have) and the names whose lists held it.
func (r *rig) kept(t *testing.T, list, kind string, items ...importliststate.StoredItem) {
	t.Helper()
	kv := r.bus.KV(events.BucketImportList)
	_, rev, err := importliststate.LoadItems(t.Context(), kv, ns, list, kind)
	require.NoError(t, err)
	require.NoError(t, importliststate.SaveItems(t.Context(), kv, ns, list, kind, rev, items))
}

func stored(kind, object string, by ...string) importliststate.StoredItem {
	return importliststate.StoredItem{
		Item: importlist.Item{Title: object, RequestedBy: by}, ObjectKind: kind, ObjectName: object, ListedOnly: true,
	}
}

func wantedOf(rec signals.Record) []string {
	var out []string
	for _, e := range rec.Entries {
		if e.Wanted {
			out = append(out, e.ID)
		}
	}
	slices.Sort(out)
	return out
}

func TestWhatPeopleWantIsWhatTheirWatchlistsHoldOfTheLibrary(t *testing.T) {
	objs := people()
	// A second account the server knows as "Friend": two people bear it.
	twin := &catalogv1.PlexUser{}
	twin.Namespace, twin.Name = ns, "twin"
	twin.Status.State, twin.Status.ID, twin.Status.Username = catalogv1.PlexUserRemoved, 20020009, "FRIEND"
	other := &catalogv1.ImportList{}
	other.Namespace, other.Name = ns, "trakt"
	r := newRig(t, append(append(library(), objs...), twin, plexList("plex-owner", false), plexList("plex-home", true),
		other)...)
	r.feed.Lists = r.bus.KV(events.BucketImportList)
	r.plex.play(1, guidArrival, at(3))
	// The owner's own list: a film they played and a series, a title the
	// library does not hold, and a name nobody bears. The Home's: a film
	// of the member's, and two names that are no one's alone.
	r.kept(t, "plex-owner", "movie", stored("movie", "arrival", "owner"), stored("movie", "ghost", "owner"),
		stored("movie", "annihilation", "nobody"))
	r.kept(t, "plex-owner", "series", stored("series", "severance", " Owner "))
	r.kept(t, "plex-home", "movie", stored("movie", "annihilation", "violet"), stored("movie", "arrival", "friend"))
	// Another kind of list names nobody's wants.
	r.kept(t, "trakt", "movie", stored("movie", "annihilation", "owner"))

	require.NoError(t, r.feed.Once(t.Context()))

	mine := r.record(t, owner)
	assert.Equal(t, []string{idArrival, idSeverance}, wantedOf(mine), "held titles of their own list, whatever the case of the name")
	played, _ := mine.Entry(idArrival)
	assert.Equal(t, int32(1), played.Plays, "a title they played and want is both")
	only, _ := mine.Entry(idSeverance)
	assert.False(t, only.Touched())
	assert.Equal(t, now, only.WantedAt)
	assert.Equal(t, "Severance", only.Title)

	assert.Equal(t, []string{idAnnihilation}, wantedOf(r.record(t, homeUser)), "a Home member's title, by the name the Home gives")
	assert.Empty(t, wantedOf(r.record(t, friend)), "a name two people bear is ignored")
	assert.Empty(t, wantedOf(r.record(t, gone)))
	for _, evs := range r.told {
		if evs.account == owner {
			assert.Contains(t, what(evs.events), "wanted "+idSeverance)
		}
	}

	// Later: one title stays, one leaves the list and another is put on
	// it. Nothing was played, so no row of Plex's named anyone: the lists
	// alone make them due.
	r.clock.Advance(time.Hour)
	r.told = nil
	r.kept(t, "plex-owner", "series", stored("series", "severance", "owner"))
	r.kept(t, "plex-owner", "movie", stored("movie", "annihilation", "owner"))
	require.NoError(t, r.feed.Once(t.Context()))
	mine = r.record(t, owner)
	assert.Equal(t, []string{idAnnihilation, idSeverance}, wantedOf(mine))
	assert.NotContains(t, ids(mine), "m-ghost")
	kept, _ := mine.Entry(idSeverance)
	assert.Equal(t, now, kept.WantedAt, "wanted since it was first seen on the list")
	added, _ := mine.Entry(idAnnihilation)
	assert.Equal(t, now.Add(time.Hour), added.WantedAt)
	require.Len(t, r.told, 1)
	assert.Equal(t, []string{"wanted " + idAnnihilation}, what(r.told[0].events))
	arrival, ok := mine.Entry(idArrival)
	require.True(t, ok)
	assert.False(t, arrival.Wanted, "a title leaving the list clears the flag; the play stays")
	assert.Equal(t, int32(1), arrival.Plays)

	// Nothing changed: nothing is written.
	rev := r.revision(t, signals.Key(owner))
	r.clock.Advance(time.Minute)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Equal(t, rev, r.revision(t, signals.Key(owner)))

	// The list emptied: the owner's wants are gone, though nothing was
	// played.
	r.kept(t, "plex-owner", "series")
	r.kept(t, "plex-owner", "movie")
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Empty(t, wantedOf(r.record(t, owner)))
	assert.Equal(t, []string{idArrival}, ids(r.record(t, owner)))
}

func TestAPeoplesProfileIsOnTheirRecordWhileTheyAreManaged(t *testing.T) {
	objs := people()
	objs[0].(*catalogv1.PlexSharing).Spec.OwnerProfile = &catalogv1.PlexPersonProfile{
		BirthYear: 1980, Likes: []string{" Westerns ", ""}, Avoids: []string{"Horror"}, Notes: " likes slow films ",
	}
	objs[1].(*catalogv1.PlexUser).Spec.Profile = &catalogv1.PlexPersonProfile{Region: "Norway"}
	objs[2].(*catalogv1.PlexUser).Spec.Profile = &catalogv1.PlexPersonProfile{Region: "Elsewhere"}
	r := newRig(t, append(library(), objs...)...)
	require.NoError(t, r.feed.Once(t.Context()))

	assert.Equal(t, &recommend.PersonProfile{
		BirthYear: 1980, Likes: []string{"Westerns"}, Avoids: []string{"Horror"}, Notes: "likes slow films",
	}, r.record(t, owner).Profile, "the owner's, trimmed, from the PlexSharing")
	assert.Equal(t, &recommend.PersonProfile{Region: "Norway"}, r.record(t, friend).Profile, "an Active PlexUser's")
	assert.Nil(t, r.record(t, gone).Profile, "a PlexUser that is not Active has none read")
	assert.Nil(t, r.record(t, homeUser).Profile)

	// An edit rewrites the record and tells nobody anything.
	before := r.record(t, friend)
	r.told = nil
	var u catalogv1.PlexUser
	require.NoError(t, r.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "friend"}, &u))
	u.Spec.Profile.Avoids = []string{"Musicals"}
	require.NoError(t, r.client.Update(t.Context(), &u))
	r.clock.Advance(time.Minute)
	require.NoError(t, r.feed.Once(t.Context()))
	after := r.record(t, friend)
	assert.Equal(t, []string{"Musicals"}, after.Profile.Avoids)
	assert.Empty(t, r.told, "what they declared is no event")
	assert.Equal(t, before.ChangedAt, after.ChangedAt)

	// Removing it clears it.
	u.Spec.Profile = nil
	require.NoError(t, r.client.Update(t.Context(), &u))
	r.clock.Advance(time.Minute)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Nil(t, r.record(t, friend).Profile)
}
