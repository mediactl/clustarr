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

package agent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/source"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// Two films the library lacks that group 0 likes, and one the catalog holds
// with no file, liked as much.
const (
	lacked  = 9002
	poor    = 9003
	waiting = 9004
	// last is the crowd's last lead, whose scaled value is 0.
	last = 9005
)

// leadsFile reads the Films library's leads beside its model.
func (r *engineRig) leadsFile(t *testing.T) (*lead.Leads, train.Meta, error) {
	t.Helper()
	m, _ := r.model(t)
	info, body, err := r.store.Get(t.Context(), train.LeadsObject("Films"))
	if err != nil {
		return nil, train.Meta{}, err
	}
	defer func() { _ = body.Close() }()
	l, err := lead.Load(body, 1<<24, m)
	return l, train.ParseMeta(info.Metadata), err
}

func ids(l *lead.Leads) []int32 {
	var out []int32
	for i := range l.Len() {
		out = append(out, l.ID(i))
	}
	return out
}

func (r *engineRig) putWaiting(t *testing.T, id int64) {
	t.Helper()
	b, err := json.Marshal(recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, id), Kind: recommend.KindMovie, TmdbID: id, Title: "no file yet",
	})
	require.NoError(t, err)
	_, err = r.bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(recommend.KindMovie, id), b)
	require.NoError(t, err)
}

func TestATrainingWithADatasetWritesTheLibrarysLeads(t *testing.T) {
	r := newEngineRig(t)
	r.putWaiting(t, waiting)
	r.putRatings(t, tasteArchive(t, many, true, lacked, poor, waiting))
	outcome, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	require.Equal(t, agent.TrainDone, outcome)

	m, meta := r.model(t)
	assert.Equal(t, groups*groupSize, m.Len(), "the model is the library's titles alone")
	leads, leadsMeta, err := r.leadsFile(t)
	require.NoError(t, err)
	assert.Equal(t, []int32{9001, lacked, poor}, ids(leads), "what the catalog holds with no file is no lead")
	assert.True(t, leadsMeta.Built.Equal(meta.Built))

	// A model with no dataset has no leads, and takes the old file with it.
	r.clock.Advance(time.Hour)
	_, err = r.trainer().Train(t.Context(), filmsTask(""))
	require.NoError(t, err)
	_, err = r.store.Info(t.Context(), train.LeadsObject("Films"))
	assert.ErrorIs(t, err, events.ErrObjectNotFound)
}

func TestASeriesLibraryHasNoLeads(t *testing.T) {
	r := newEngineRig(t)
	b, err := json.Marshal(recommend.Title{
		ID: recommend.TitleID(recommend.KindSeries, 5), Kind: recommend.KindSeries, TmdbID: 5,
		Title: "a series", Section: "TV", OnServer: true,
	})
	require.NoError(t, err)
	_, err = r.bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(recommend.KindSeries, 5), b)
	require.NoError(t, err)
	task := filmsTask("")
	task.Library, task.Kind = "TV", recommend.KindSeries
	_, err = r.trainer().Train(t.Context(), task)
	require.NoError(t, err)
	_, err = r.store.Info(t.Context(), train.LeadsObject("TV"))
	assert.ErrorIs(t, err, events.ErrObjectNotFound)
}

// noLeads refuses the leads file alone.
type noLeads struct{ events.ObjectStore }

func (s noLeads) Put(ctx context.Context, name string, body io.Reader, meta events.ObjectMeta) (events.ObjectInfo, error) {
	if name == train.LeadsObject("Films") {
		return events.ObjectInfo{}, errors.New("no room")
	}
	return s.ObjectStore.Put(ctx, name, body, meta)
}

func TestAFailedLeadsStepLeavesTheModelAndNoLeads(t *testing.T) {
	r := newEngineRig(t)
	r.putRatings(t, tasteArchive(t, many, true, lacked))
	_, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	_, before := r.model(t)

	r.clock.Advance(time.Hour)
	tr := r.trainer()
	tr.Store = noLeads{r.store}
	outcome, err := tr.Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	assert.Equal(t, agent.TrainDone, outcome)
	_, after := r.model(t)
	assert.True(t, after.Built.After(before.Built), "the new model is published")
	_, err = r.store.Info(t.Context(), train.LeadsObject("Films"))
	assert.ErrorIs(t, err, events.ErrObjectNotFound, "the build before's leads do not stay")
}

// keptLeads leaves the leads file of the build before where it is.
type keptLeads struct{ events.ObjectStore }

func (s keptLeads) Delete(context.Context, string) error { return nil }

func (s keptLeads) Put(ctx context.Context, name string, body io.Reader, meta events.ObjectMeta) (events.ObjectInfo, error) {
	return noLeads(s).Put(ctx, name, body, meta)
}

// The holders follow the store: the leads stand beside their own model only.
func TestTheLeadsAreHeldBesideTheirModelOnly(t *testing.T) {
	r := newEngineRig(t)
	r.putRatings(t, tasteArchive(t, many, true, lacked))
	_, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	first, err := readObject(t, r.store, train.LeadsObject("Films"))
	require.NoError(t, err)
	// The model written again is named after its leads by a new watch.
	model, meta := r.model(t)
	var again bytes.Buffer
	require.NoError(t, model.Write(&again))
	_, err = r.store.Put(t.Context(), train.ModelObject("Films"), &again,
		events.ObjectMeta{Metadata: meta.Metadata("test")})
	require.NoError(t, err)

	holders := running(t, r.bus)
	require.NoError(t, holders.Wait(t.Context()))
	held := holders.Leads()
	require.Len(t, held, 1, "a start loads them, whichever object the watch names first")
	assert.Equal(t, "Films", held[0].Library)
	assert.Same(t, holders.Model("Films"), held[0].Leads.Model())

	// A new model with no leads of its own drops the old ones.
	r.clock.Advance(time.Hour)
	tr := r.trainer()
	tr.Store = noLeads{r.store}
	_, err = tr.Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(holders.Leads()) == 0 }, 10*time.Second, 5*time.Millisecond)

	// Nor do they stand when nothing took the old file away: a model of
	// another build replaces them.
	r.clock.Advance(time.Hour)
	_, err = r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(holders.Leads()) == 1 }, 10*time.Second, 5*time.Millisecond)
	built := holders.Model("Films").Built()
	r.clock.Advance(time.Hour)
	tr = r.trainer()
	tr.Store = keptLeads{r.store}
	_, err = tr.Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return holders.Model("Films").Built().After(built) }, 10*time.Second, 5*time.Millisecond)
	assert.Empty(t, holders.Leads())

	// And a file of another build, put back, is not used.
	_, err = r.store.Put(t.Context(), train.LeadsObject("Films"), bytes.NewReader(first), events.ObjectMeta{})
	require.NoError(t, err)
	// The watch is in order: once a later object is loaded, that one has been
	// seen to.
	m, meta := r.model(t)
	var after bytes.Buffer
	require.NoError(t, m.Write(&after))
	_, err = r.store.Put(t.Context(), train.ModelObject("Later"), &after,
		events.ObjectMeta{Metadata: meta.Metadata("test")})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return holders.Model("Later") != nil }, 10*time.Second, 5*time.Millisecond)
	assert.Empty(t, holders.Leads())

	r.clock.Advance(time.Hour)
	_, err = r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(holders.Leads()) == 1 }, 10*time.Second, 5*time.Millisecond)
}

// settlerOver is a settler over the engine rig's trained libraries and a
// person who loved the films of loved, with a gateway that answers each of
// lacks: rated 8.5, but poor 5 and last 9, and alike nothing they watched.
func settlerOver(t *testing.T, r *engineRig, loved []int, lacks ...int) (*agent.Settler, wants.Store, *leadsOf) {
	t.Helper()
	titles, err := kvCatalog{r.bus.KV(events.BucketRecommendCatalog)}.Titles(t.Context(), r.clock.Now())
	require.NoError(t, err)
	now := r.clock.Now()
	rec := signals.Record{Account: 1, Username: "owner", Managed: true}
	for _, id := range loved {
		rec.Entries = append(rec.Entries, signals.Entry{
			ID: recommend.TitleID(recommend.KindMovie, int64(id)), Kind: recommend.KindMovie,
			TmdbID: int64(id), Rating: 10, RatedAt: now.Add(-time.Hour), LastAt: now.Add(-time.Hour),
			Rated: true, Plays: 1,
		})
	}
	prof := profile.Build(rec, titles, nil, now)
	gateway := &leadsOf{docs: map[string]recommend.Title{}}
	for _, n := range lacks {
		rating := map[int]float64{poor: 5, last: 9}[n]
		if rating == 0 {
			rating = 8.5
		}
		doc := recommend.Title{
			ID: recommend.TitleID(recommend.KindMovie, int64(n)), Kind: recommend.KindMovie, TmdbID: int64(n),
			Title: "a lead", Year: 2001, Rating: rating, Votes: 100_000, Genres: []string{"Opera"},
		}
		gateway.docs[doc.ID] = doc
	}
	bus := r.bus
	store := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	return &agent.Settler{
		Picks: bus.KV(events.BucketRecommend), Memory: memory.Store{KV: bus.KV(events.BucketRecommendMemory)},
		Profiles: settleProfiles{prof}, Clock: r.clock, Wants: store, Catalog: catalogOf(titles),
		Lists: bus.KV(events.BucketRecommendLists), Signals: bus.KV(events.BucketRecommendSignals),
		Models: running(t, bus), Leads: gateway,
	}, store, gateway
}

// crowdRig is settlerOver a trained library that lacks three films group 0
// likes, for a person who loved the first loved films of that group.
func crowdRig(t *testing.T, loved int) (*agent.Settler, wants.Store, *leadsOf) {
	t.Helper()
	r := newEngineRig(t)
	r.putRatings(t, tasteArchive(t, many, true, lacked, poor, last))
	_, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	var films []int
	for i := range loved {
		films = append(films, film(0, i))
	}
	return settlerOver(t, r, films, lacked, poor, last)
}

// One film they loved is one shared title: nothing is looked up on it.
func TestOnePositiveLooksNothingUp(t *testing.T) {
	s, store, gateway := crowdRig(t, 1)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: 1}))
	assert.Empty(t, gateway.asked)
	rec, _, err := store.Read(t.Context(), 1)
	require.NoError(t, err)
	assert.Empty(t, rec.Wants)
}

func TestASettleWantsWhatTheCrowdPutsForward(t *testing.T) {
	s, store, gateway := crowdRig(t, 6)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: 1}))
	rec, ok, err := store.Read(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, ok)

	// 9001 is liked alone by its people, so no title of the library speaks
	// for it; the last lead's value is 0.
	assert.ElementsMatch(t, []string{
		recommend.TitleID(recommend.KindMovie, lacked), recommend.TitleID(recommend.KindMovie, poor),
	}, gateway.asked)
	require.Len(t, rec.Wants, 1, "the poorly rated one is not wanted")
	w := rec.Wants[0]
	assert.Equal(t, int64(lacked), w.TmdbID)
	assert.Equal(t, wants.SourceCrowd, w.Source)
	assert.GreaterOrEqual(t, w.Score, wants.DefaultMinScore)
	require.NotEmpty(t, w.Nearest)
	for _, id := range w.Nearest {
		_, tmdb, ok := recommend.ParseTitleID(id)
		require.True(t, ok)
		assert.Less(t, tmdb, int64(film(0, 6)), "what carries it is what they loved")
	}
}

func readObject(t *testing.T, s events.ObjectStore, name string) ([]byte, error) {
	t.Helper()
	_, body, err := s.Get(t.Context(), name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	return io.ReadAll(body)
}

// cancelAtLeads is a pod stopped in the leads step: the context ends as the
// leads are put.
type cancelAtLeads struct {
	events.ObjectStore
	stop context.CancelFunc
}

func (s cancelAtLeads) Put(ctx context.Context, name string, body io.Reader, meta events.ObjectMeta) (events.ObjectInfo, error) {
	if name == train.LeadsObject("Films") {
		s.stop()
		return events.ObjectInfo{}, context.Canceled
	}
	return s.ObjectStore.Put(ctx, name, body, meta)
}

func TestATrainingCutOffInTheLeadsStepIsNotAcknowledged(t *testing.T) {
	r := newEngineRig(t)
	r.putRatings(t, tasteArchive(t, many, true, lacked))
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	tr := r.trainer()
	tr.Store = cancelAtLeads{ObjectStore: r.store, stop: stop}
	_, err := tr.Train(ctx, filmsTask(ratings.MovieLens32MName))
	require.ErrorIs(t, err, context.Canceled)
}

// A library that lacks nothing of the dataset has an empty leads file, which
// is loaded and puts nothing forward.
func TestALibraryThatLacksNothingHasAnEmptyLeadsFile(t *testing.T) {
	r := newEngineRig(t)
	r.putWaiting(t, 9001)
	r.putRatings(t, tasteArchive(t, many, true))
	_, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
	require.NoError(t, err)
	leads, _, err := r.leadsFile(t)
	require.NoError(t, err)
	assert.Zero(t, leads.Len())
	holders := running(t, r.bus)
	require.NoError(t, holders.Wait(t.Context()))
	require.Len(t, holders.Leads(), 1)
	assert.Empty(t, holders.Leads()[0].Leads.Score(source.DefaultOptions(), source.Person{Positives: []int{0, 1}}))
}

// A film the catalog holds since the leads were made keeps its place among
// them and is not looked up or wanted.
func TestAFilmTheCatalogNowHoldsIsNotWanted(t *testing.T) {
	s, store, gateway := crowdRig(t, 6)
	s.Catalog = append(s.Catalog.(catalogOf), recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, lacked), Kind: recommend.KindMovie, TmdbID: lacked,
		Title: "arrived", Rating: 9, Votes: 100_000,
	})
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: 1}))
	assert.Equal(t, []string{recommend.TitleID(recommend.KindMovie, poor)}, gateway.asked)
	rec, _, err := store.Read(t.Context(), 1)
	require.NoError(t, err)
	for _, w := range rec.Wants {
		assert.NotEqual(t, wants.SourceCrowd, w.Source)
	}
}

// With the models not loaded the lists' wants go on and the crowd's stand as
// they were.
func TestWithNoModelsTheCrowdsWantsStandAsTheyWere(t *testing.T) {
	s, store, _ := crowdRig(t, 6)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: 1}))
	before, _, err := store.Read(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, before.Wants, 1)

	// A film with no file like what they loved: the lists' to want.
	listed := recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, 8001), Kind: recommend.KindMovie, TmdbID: 8001, Title: "like them",
		Year: 2000, Rating: 9, Votes: 1_000_000, Genres: []string{"genre0"}, Keywords: []string{"keyword0"},
	}
	s.Catalog = append(s.Catalog.(catalogOf), listed)
	prof, err := s.Profiles.Load(t.Context(), 1, rt.Now)
	require.NoError(t, err)
	s.Profiles = settleProfiles{profile.Build(prof.Record(), s.Catalog.(catalogOf), nil, prof.Now())}
	// Never run, so never synced.
	s.Models = &agent.Holders{Store: s.Models.Store}
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: 1}))

	after, _, err := store.Read(t.Context(), 1)
	require.NoError(t, err)
	by := map[int64]wants.Want{}
	for _, w := range after.Wants {
		by[w.TmdbID] = w
	}
	require.Contains(t, by, int64(8001))
	assert.Equal(t, wants.SourceLists, by[8001].Source)
	require.Contains(t, by, int64(lacked))
	assert.True(t, before.Wants[0].At.Equal(by[lacked].At))
	assert.Equal(t, before.Wants[0].Nearest, by[lacked].Nearest)
	assert.InDelta(t, before.Wants[0].Score, by[lacked].Score, 1e-9)
	assert.Len(t, after.CrowdNew, 1)
}

// Two film libraries' leads are one ranking.
func TestTheLeadsOfTwoLibrariesAreWanted(t *testing.T) {
	r := newEngineRig(t)
	for i := range groupSize {
		r.putFilm(t, int64(film(1, i)), 1, int64(1000-i), "More")
	}
	const other = 9100
	r.putRatings(t, tasteArchive(t, many, true, lacked, other))
	for _, library := range []string{"Films", "More"} {
		task := filmsTask(ratings.MovieLens32MName)
		task.Library = library
		_, err := r.trainer().Train(t.Context(), task)
		require.NoError(t, err)
	}
	s, store, gateway := settlerOver(t, r, []int{film(0, 0), film(0, 1), film(1, 0), film(1, 1)}, lacked, other)
	require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: 1}))
	assert.Contains(t, gateway.asked, recommend.TitleID(recommend.KindMovie, lacked))
	assert.Contains(t, gateway.asked, recommend.TitleID(recommend.KindMovie, other))
	rec, _, err := store.Read(t.Context(), 1)
	require.NoError(t, err)
	var got []int64
	for _, w := range rec.Wants {
		got = append(got, w.TmdbID)
	}
	assert.ElementsMatch(t, []int64{lacked, other}, got)
}

// kvCatalog is the catalog as the trainer reads it, so that a download is seen
// by both.
type kvCatalog struct{ kv events.KV }

func (c kvCatalog) Titles(ctx context.Context, _ time.Time) ([]recommend.Title, error) {
	entries, err := c.kv.Entries(ctx)
	if err != nil {
		return nil, err
	}
	var out []recommend.Title
	for _, e := range entries {
		var title recommend.Title
		if err := json.Unmarshal(e.Value, &title); err != nil {
			return nil, err
		}
		out = append(out, title)
	}
	slices.SortFunc(out, func(a, b recommend.Title) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// Nobody plays anything for a week: what is wanted is downloaded at once, the
// person is settled every half hour and the library trained daily. The crowd
// adds five films and stops.
func TestAWeekOfDownloadsWithNoPlaysWantsFiveFilms(t *testing.T) {
	r := newEngineRig(t)
	var lacks []int
	for i := range 40 {
		lacks = append(lacks, 9002+i)
	}
	r.putRatings(t, tasteArchive(t, many, true, lacks...))
	task := filmsTask(ratings.MovieLens32MName)
	_, err := r.trainer().Train(t.Context(), task)
	require.NoError(t, err)
	s, store, gateway := settlerOver(t, r, []int{film(0, 0), film(0, 1), film(0, 2), film(0, 3), film(0, 4), film(0, 5)}, lacks...)
	s.Catalog = kvCatalog{r.bus.KV(events.BucketRecommendCatalog)}

	downloaded := map[int64]bool{}
	for d := range 7 {
		if d > 0 {
			_, err := r.trainer().Train(t.Context(), task)
			require.NoError(t, err)
		}
		_, meta := r.model(t)
		require.Eventually(t, func() bool {
			held := s.Models.Leads()
			return len(held) == 1 && held[0].Model.Built().Equal(meta.Built)
		}, 10*time.Second, 5*time.Millisecond)
		for range 48 {
			require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: 1}))
			rec, _, err := store.Read(t.Context(), 1)
			require.NoError(t, err)
			for _, w := range rec.Wants {
				if w.Source == wants.SourceCrowd && !downloaded[w.TmdbID] {
					downloaded[w.TmdbID] = true
					r.putFilm(t, w.TmdbID, 0, 1, "Films")
				}
			}
			r.clock.Advance(30 * time.Minute)
		}
	}
	assert.Len(t, downloaded, wants.MaxNewCrowd)
	assert.NotEmpty(t, gateway.asked)
}

// retrain makes the library's next model and waits for s to hold it.
func retrain(t *testing.T, r *engineRig, s *agent.Settler, store events.ObjectStore, dataset string) {
	t.Helper()
	r.clock.Advance(time.Hour)
	tr := r.trainer()
	tr.Store = store
	_, err := tr.Train(t.Context(), filmsTask(dataset))
	require.NoError(t, err)
	_, meta := r.model(t)
	require.Eventually(t, func() bool { return s.Models.Model("Films").Built().Equal(meta.Built) },
		10*time.Second, 5*time.Millisecond)
}

// A film library with a crowd and no leads file, between the two publishes or
// after a leads step that failed, keeps the standing crowd wants. An empty
// leads file says there are none, and a library with no crowd has none.
func TestStandingCrowdWantsStayWhileTheLeadsAreLacking(t *testing.T) {
	crowdWants := func(t *testing.T, s *agent.Settler, store wants.Store) []wants.Want {
		t.Helper()
		require.NoError(t, s.Settle(t.Context(), recommend.Settle{Account: 1}))
		rec, _, err := store.Read(t.Context(), 1)
		require.NoError(t, err)
		return slices.DeleteFunc(rec.Wants, func(w wants.Want) bool { return w.Source != wants.SourceCrowd })
	}
	for name, tc := range map[string]struct {
		then  func(t *testing.T, r *engineRig, s *agent.Settler, gateway *leadsOf)
		stays bool
	}{
		"no leads file": {stays: true, then: func(t *testing.T, r *engineRig, s *agent.Settler, _ *leadsOf) {
			t.Helper()
			retrain(t, r, s, noLeads{r.store}, ratings.MovieLens32MName)
		}},
		"no leads file and a busy gateway": {stays: true, then: func(t *testing.T, r *engineRig, s *agent.Settler, gateway *leadsOf) {
			t.Helper()
			retrain(t, r, s, noLeads{r.store}, ratings.MovieLens32MName)
			gateway.busy = true
		}},
		"an empty leads file": {then: func(t *testing.T, r *engineRig, s *agent.Settler, _ *leadsOf) {
			t.Helper()
			retrain(t, r, s, noLeads{r.store}, ratings.MovieLens32MName)
			m, meta := r.model(t)
			empty, err := lead.New(m, nil, nil)
			require.NoError(t, err)
			var b bytes.Buffer
			require.NoError(t, empty.Write(&b))
			_, err = r.store.Put(t.Context(), train.LeadsObject("Films"), &b,
				events.ObjectMeta{Metadata: train.LeadsMetadata("Films", meta.Built, "test")})
			require.NoError(t, err)
			require.Eventually(t, func() bool { return len(s.Models.Leads()) == 1 }, 10*time.Second, 5*time.Millisecond)
		}},
		"a library with no crowd": {then: func(t *testing.T, r *engineRig, s *agent.Settler, _ *leadsOf) {
			t.Helper()
			retrain(t, r, s, r.store, "")
		}},
		"it came into the catalog": {then: func(t *testing.T, r *engineRig, s *agent.Settler, _ *leadsOf) {
			t.Helper()
			retrain(t, r, s, noLeads{r.store}, ratings.MovieLens32MName)
			s.Catalog = append(s.Catalog.(catalogOf), recommend.Title{
				ID: recommend.TitleID(recommend.KindMovie, lacked), Kind: recommend.KindMovie, TmdbID: lacked,
			})
		}},
		"they touched it": {then: func(t *testing.T, r *engineRig, s *agent.Settler, _ *leadsOf) {
			t.Helper()
			retrain(t, r, s, noLeads{r.store}, ratings.MovieLens32MName)
			prof, err := s.Profiles.Load(t.Context(), 1, rt.Now)
			require.NoError(t, err)
			rec := prof.Record()
			rec.Entries = append(slices.Clone(rec.Entries), signals.Entry{
				ID: recommend.TitleID(recommend.KindMovie, lacked), Kind: recommend.KindMovie, TmdbID: lacked,
				Wanted: true,
			})
			s.Profiles = settleProfiles{profile.Build(rec, s.Catalog.(catalogOf), nil, prof.Now())}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newEngineRig(t)
			r.putRatings(t, tasteArchive(t, many, true, lacked, poor, last))
			_, err := r.trainer().Train(t.Context(), filmsTask(ratings.MovieLens32MName))
			require.NoError(t, err)
			var films []int
			for i := range 6 {
				films = append(films, film(0, i))
			}
			s, store, gateway := settlerOver(t, r, films, lacked, poor, last)
			before := crowdWants(t, s, store)
			require.Len(t, before, 1)

			tc.then(t, r, s, gateway)
			gateway.asked = nil
			after := crowdWants(t, s, store)
			if !tc.stays {
				assert.Empty(t, after)
				return
			}
			require.Len(t, after, 1)
			assert.Contains(t, gateway.asked, after[0].ID, "looked up, to be judged")
			assert.True(t, before[0].At.Equal(after[0].At))
			assert.InDelta(t, before[0].Score, after[0].Score, 1e-9)
		})
	}
}
