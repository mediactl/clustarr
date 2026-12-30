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

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// The feed's pace (the recommender design, 2026-12-16, §8).
const (
	// FeedEvery is how often Plex is asked what changed, and FeedRepair how
	// often every person's record is rebuilt whether Plex said so or not,
	// which is also how soon a record learns of episodes the library
	// gained.
	FeedEvery  = 30 * time.Second
	FeedRepair = 6 * time.Hour
	// feedFirstAfter is the first read's delay after the lease is won.
	feedFirstAfter = 30 * time.Second
	// feedTimeout bounds one read and its rebuilds.
	feedTimeout = 3 * time.Minute
	// feedMaxPages bounds the pages of one read: 64 of 5000 rows a table.
	feedMaxPages = 64
)

// Activity is what the feed asks the Plex deployment: *plexpush.Client.
type Activity interface {
	Activity(ctx context.Context, after string, account int64, limit int) (plexpush.ActivityPage, error)
}

// Feed keeps clustarr-recommend-signals in step with Plex (§8): every
// FeedEvery it asks cluster-plex for the plays, marks and settings rows
// past its cursor, and for each account one of them names it reads that
// account's whole activity, rebuilds the person's record from it, writes
// the record when it differs and tells Notify what changed. Every
// FeedRepair it does so for everyone. A record is always a whole rebuild,
// never a patch, so a row Plex dropped is gone from it too.
//
// It runs on the lease holder and is the bucket's only writer of records.
type Feed struct {
	Plex Activity
	// Reader is the manager's client: Movies, Series and Episodes by their
	// lookup.PlexID index, PlexSharings and PlexUsers.
	Reader    client.Reader
	Namespace string
	// Signals is clustarr-recommend-signals.
	Signals events.KV
	// Lists is clustarr-importlist, where the ImportList controller keeps
	// every title each list read (importliststate); the feed reads the
	// lists of Plex watchlists from it to learn what each person wants.
	// Nil reads no watchlists.
	Lists events.KV
	// Notify are told what a rebuild found a person did, by their plex.tv
	// account; never with no events.
	Notify []func(ctx context.Context, account int64, evs []signals.Event)
	// Every and Repair override FeedEvery and FeedRepair.
	Every, Repair time.Duration
	Clock         func() time.Time

	// repaired is when everyone was last rebuilt; who the identity each
	// record was last written with, by local account; misses the episodes
	// the library was asked for and does not hold, since the last repair.
	repaired time.Time
	who      map[int64]identity
	misses   map[string]bool
	// wantedWas is the fingerprint of the titles each record was last
	// built with as wanted, by local account; none is "".
	wantedWas map[int64]string
}

// identity is who an account on the Plex server is.
type identity struct {
	account  int64
	username string
	owner    bool
	home     bool
	managed  bool
	access   *signals.Access
	// profile is what they declared about themselves; nil for none. It is
	// never logged.
	profile *recommend.PersonProfile
}

func (a identity) same(b identity) bool {
	return signals.Same(a.record(0), b.record(0))
}

// record is the identity as a record's own fields.
func (a identity) record(local int64) signals.Record {
	return signals.Record{
		Account: a.account, Local: local, Username: a.username,
		Owner: a.owner, Home: a.home, Managed: a.managed, Access: a.access, Profile: a.profile,
	}
}

// Run reads every Every until ctx ends, the first feedFirstAfter after it
// starts. A read that fails is logged and tried again at the next.
func (f *Feed) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.controller")
	every := f.Every
	if every <= 0 {
		every = FeedEvery
	}
	t := time.NewTimer(feedFirstAfter)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if err := f.Once(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: the activity feed was not read", "err", err)
		}
		t.Reset(every)
	}
}

// activity is rows of Plex's, of one account or of all.
type activity struct {
	views    []plexpush.ActivityView
	settings []plexpush.ActivitySetting
	// shows is what Plex holds of each show the rows name, by its guid.
	shows  map[string][]plexpush.ActivitySeason
	cursor string
}

// Once is one read: what changed since the cursor, or everything when a
// repair is due, and the rebuild of each person it names.
func (f *Feed) Once(ctx context.Context) (err error) {
	ctx, cancel := context.WithTimeout(ctx, feedTimeout)
	defer cancel()
	ctx, span := tracing.Start(ctx, "recommend.feed")
	outcome := "quiet"
	defer func() {
		if err != nil {
			outcome = "failed"
			tracing.RecordError(span, err)
		}
		metrics.RecommendFeedReadsTotal.WithLabelValues(outcome).Inc()
		span.End()
	}()
	now := f.now()
	people, err := f.people(ctx)
	if err != nil {
		return err
	}
	cursor, err := f.cursor(ctx)
	if err != nil {
		return err
	}
	repairEvery := f.Repair
	if repairEvery <= 0 {
		repairEvery = FeedRepair
	}
	repair := cursor == "" || f.repaired.IsZero() || now.Sub(f.repaired) >= repairEvery
	if repair {
		cursor = ""
		f.misses = map[string]bool{}
	}
	read, err := f.read(ctx, cursor, 0)
	if err != nil {
		return err
	}
	res := &resolver{f: f, items: map[string]signals.Item{}, movies: map[string]string{}, shows: map[string]string{}, episodes: map[string]episodeOf{}}
	wanted, err := f.wanted(ctx, people, res)
	if err != nil {
		return err
	}
	// Who to rebuild: the accounts the rows name; anyone whose identity is
	// not what their record was written with; anyone whose watchlists
	// changed; and at a repair everyone.
	due := map[int64]bool{}
	for _, v := range read.views {
		due[v.Account] = true
	}
	for _, s := range read.settings {
		due[s.Account] = true
	}
	for local, id := range people {
		if was, ok := f.who[local]; repair || !ok || !was.same(id) {
			due[local] = true
		}
	}
	for local := range people {
		if f.wantedWas[local] != wantedPrint(wanted[local]) {
			due[local] = true
		}
	}
	if len(due) == 0 {
		return nil
	}
	outcome = "changed"
	if repair {
		outcome = "repaired"
	}
	for _, local := range slices.Sorted(maps.Keys(due)) {
		id, ok := people[local]
		if !ok {
			if local == ownerLocal {
				// The owner's plex.tv account is not known until a
				// PlexSharing has synced; their record is keyed by it.
				continue
			}
			// Someone who played here and whom no share names any more.
			id = identity{account: local}
		}
		own := read.of(local)
		if !repair {
			// The rows past the cursor are what changed, not all there is.
			if own, err = f.read(ctx, "", local); err != nil {
				return err
			}
		}
		if err := f.rebuild(ctx, local, id, own, wanted[local], res, now); err != nil {
			return err
		}
		if f.who == nil {
			f.who = map[int64]identity{}
		}
		f.who[local] = id
		if f.wantedWas == nil {
			f.wantedWas = map[int64]string{}
		}
		f.wantedWas[local] = wantedPrint(wanted[local])
	}
	if repair {
		f.repaired = now
	}
	if read.cursor != cursor {
		if _, err := f.Signals.Put(ctx, signals.CursorKey, []byte(read.cursor)); err != nil {
			return fmt.Errorf("recommend: the feed's cursor: %w", err)
		}
	}
	return nil
}

// read pages through the rows after the cursor, of account alone when it
// is not 0.
func (f *Feed) read(ctx context.Context, after string, account int64) (activity, error) {
	out := activity{shows: map[string][]plexpush.ActivitySeason{}, cursor: after}
	for range feedMaxPages {
		page, err := f.Plex.Activity(ctx, out.cursor, account, plexpush.ActivityMaxLimit)
		if err != nil {
			return out, fmt.Errorf("recommend: the activity after %q: %w", out.cursor, err)
		}
		out.views = append(out.views, page.Views...)
		out.settings = append(out.settings, page.Settings...)
		for _, s := range page.Shows {
			out.shows[s.GUID] = s.Seasons
		}
		advanced := page.Cursor != "" && page.Cursor != out.cursor
		if page.Cursor != "" {
			out.cursor = page.Cursor
		}
		if !page.More {
			return out, nil
		}
		if !advanced {
			return out, fmt.Errorf("recommend: the activity after %q has more rows and the same cursor", out.cursor)
		}
	}
	return out, fmt.Errorf("recommend: the activity is more than %d pages", feedMaxPages)
}

// of is the rows of one account.
func (a activity) of(account int64) activity {
	out := activity{shows: a.shows, cursor: a.cursor}
	for _, v := range a.views {
		if v.Account == account {
			out.views = append(out.views, v)
		}
	}
	for _, s := range a.settings {
		if s.Account == account {
			out.settings = append(out.settings, s)
		}
	}
	return out
}

// rebuild writes local's record from their whole activity, when it
// differs from the one held, and tells Notify what changed.
func (f *Feed) rebuild(ctx context.Context, local int64, id identity, own activity, wanted map[string]bool, res *resolver, now time.Time) error {
	in, err := res.input(ctx, own)
	if err != nil {
		return err
	}
	old, had, err := signals.Read(ctx, f.Signals, id.account)
	if err != nil {
		// A record that does not read is written again.
		logging.FromContext(ctx).WarnContext(ctx, "recommend: a signals record did not read and is rebuilt", "account", id.account, "err", err)
		old, had = signals.Record{}, false
	}
	// A title wanted already is wanted since it was first seen so; one
	// newly on a list, since now.
	if len(wanted) > 0 {
		in.Wanted = make(map[string]time.Time, len(wanted))
		for tid := range wanted {
			in.Wanted[tid] = now.UTC()
			if e, ok := old.Entry(tid); ok && e.Wanted && !e.WantedAt.IsZero() {
				in.Wanted[tid] = e.WantedAt
			}
		}
	}
	rec := signals.Build(id.record(local), in, now)
	if had && signals.Same(old, rec) {
		return nil
	}
	evs := signals.Diff(old, rec)
	rec.ChangedAt = old.ChangedAt
	if len(evs) > 0 || !had {
		rec.ChangedAt = rec.BuiltAt
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if _, err := f.Signals.Put(ctx, signals.Key(id.account), b); err != nil {
		return fmt.Errorf("recommend: the signals of %d: %w", id.account, err)
	}
	for _, e := range evs {
		metrics.RecommendSignalEventsTotal.WithLabelValues(e.What).Inc()
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: signals written", "account", id.account,
		"entries", len(rec.Entries), "events", len(evs))
	if len(evs) == 0 {
		return nil
	}
	for _, tell := range f.Notify {
		tell(ctx, id.account, evs)
	}
	return nil
}

// cursor is the feed's place in Plex's tables; "" for none yet.
func (f *Feed) cursor(ctx context.Context) (string, error) {
	e, err := f.Signals.Get(ctx, signals.CursorKey)
	if errors.Is(err, events.ErrKeyNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("recommend: the feed's cursor: %w", err)
	}
	return string(e.Value), nil
}

// people is who each account on the Plex server is, by its id there: the
// owner is 1, everyone else their plex.tv id. The owner and every Active
// PlexUser are managed, a member of the owner's Plex Home among them when
// a PlexUser declares it (spec.home); a share no PlexUser declares is
// known by name alone. The name is recommend.PersonName's: a managed Home
// member has no username and is named as the Home names it.
func (f *Feed) people(ctx context.Context) (map[int64]identity, error) {
	out := map[int64]identity{}
	var sharings catalogv1.PlexSharingList
	if err := f.Reader.List(ctx, &sharings, client.InNamespace(f.Namespace)); err != nil {
		return nil, fmt.Errorf("recommend: PlexSharings: %w", err)
	}
	var owner int64
	for _, s := range sharings.Items {
		if s.Status.OwnerID == 0 {
			continue
		}
		owner = s.Status.OwnerID
		out[ownerLocal] = identity{account: owner, username: s.Status.Owner, owner: true, managed: true, profile: profileOf(s.Spec.OwnerProfile)}
		for _, u := range s.Status.Unmanaged {
			if u.ID != 0 && u.ID != owner && u.ID != ownerLocal {
				out[u.ID] = identity{account: u.ID, username: recommend.PersonName(u.Username, u.Title, u.Home), home: u.Home}
			}
		}
		break
	}
	var users catalogv1.PlexUserList
	if err := f.Reader.List(ctx, &users, client.InNamespace(f.Namespace)); err != nil {
		return nil, fmt.Errorf("recommend: PlexUsers: %w", err)
	}
	for i := range users.Items {
		u := &users.Items[i]
		if u.Status.ID == 0 || u.Status.ID == owner || u.Status.ID == ownerLocal {
			continue
		}
		id := identity{account: u.Status.ID, username: recommend.PersonName(u.Status.Username, u.Status.Title, u.Status.Home), home: u.Status.Home}
		if u.Status.State == catalogv1.PlexUserActive {
			id.managed = true
			id.access = accessOf(u)
			id.profile = profileOf(u.Spec.Profile)
		}
		out[u.Status.ID] = id
	}
	return out, nil
}

// profileOf is what a person declared as the recommender reads it: every
// text trimmed, a topic list without blanks; nil when nothing is stated.
func profileOf(p *catalogv1.PlexPersonProfile) *recommend.PersonProfile {
	if p == nil {
		return nil
	}
	trim := func(in []string) []string {
		var out []string
		for _, s := range in {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	out := &recommend.PersonProfile{
		BirthYear: p.BirthYear, Sex: strings.TrimSpace(p.Sex), Region: strings.TrimSpace(p.Region),
		Politics: strings.TrimSpace(p.Politics), Likes: trim(p.Likes), Avoids: trim(p.Avoids),
		Notes: strings.TrimSpace(p.Notes),
	}
	if out.Empty() {
		return nil
	}
	return out
}

// wanted is the titles on each person's Plex watchlists, by local account:
// every ImportList that follows Plex watchlists keeps what it read in
// clustarr-importlist, added to the library or not, and names on each
// title whose watchlist held it (Item.RequestedBy). A name is matched to a
// person by their username; one nobody bears, or two people do, is left
// out. A title the library does not hold is left out: nothing can be
// recommended of it.
func (f *Feed) wanted(ctx context.Context, people map[int64]identity, res *resolver) (map[int64]map[string]bool, error) {
	if f.Lists == nil {
		return nil, nil
	}
	owners := map[string]int64{}
	for local, p := range people {
		name := strings.ToLower(strings.TrimSpace(p.username))
		if name == "" {
			continue
		}
		if _, dup := owners[name]; dup {
			owners[name] = 0
			continue
		}
		owners[name] = local
	}
	var lists catalogv1.ImportListList
	if err := f.Reader.List(ctx, &lists, client.InNamespace(f.Namespace)); err != nil {
		return nil, fmt.Errorf("recommend: ImportLists: %w", err)
	}
	out := map[int64]map[string]bool{}
	for i := range lists.Items {
		il := &lists.Items[i]
		if il.Spec.Plex == nil || !il.DeletionTimestamp.IsZero() {
			continue
		}
		for _, kind := range []string{"movie", "series"} {
			stored, _, err := importliststate.LoadItems(ctx, f.Lists, il.Namespace, il.Name, kind)
			if err != nil {
				return nil, err
			}
			for _, it := range stored {
				var who []int64
				for _, name := range it.Item.RequestedBy {
					if local := owners[strings.ToLower(strings.TrimSpace(name))]; local != 0 && !slices.Contains(who, local) {
						who = append(who, local)
					}
				}
				if len(who) == 0 || it.ObjectName == "" {
					continue
				}
				id, err := res.listed(ctx, it.ObjectKind, it.ObjectName)
				if err != nil {
					return nil, err
				}
				if id == "" {
					continue
				}
				for _, local := range who {
					if out[local] == nil {
						out[local] = map[string]bool{}
					}
					out[local][id] = true
				}
			}
		}
	}
	return out, nil
}

// wantedPrint is a set of wanted titles as one string: "" for none.
func wantedPrint(set map[string]bool) string {
	if len(set) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(slices.Sorted(maps.Keys(set)), ",")))
	return hex.EncodeToString(sum[:8])
}

// accessOf is what an Active PlexUser's share lets them play: the share
// Plex holds when the users controller has observed it, the declared one
// until then.
func accessOf(u *catalogv1.PlexUser) *signals.Access {
	share := u.Spec.Share
	if u.Status.Observed != nil {
		share = *u.Status.Observed
	}
	a := &signals.Access{Sections: slices.Sorted(slices.Values(share.Libraries))}
	if r := share.Restrictions; r != nil {
		for lib, flt := range map[string]*catalogv1.PlexContentFilter{"movie": r.Movies, "show": r.Television} {
			if flt == nil {
				continue
			}
			if len(flt.AllowRatings) > 0 {
				if a.AllowRatings == nil {
					a.AllowRatings = map[string][]string{}
				}
				a.AllowRatings[lib] = slices.Sorted(slices.Values(flt.AllowRatings))
			}
			if len(flt.ExcludeRatings) > 0 {
				if a.ExcludeRatings == nil {
					a.ExcludeRatings = map[string][]string{}
				}
				a.ExcludeRatings[lib] = slices.Sorted(slices.Values(flt.ExcludeRatings))
			}
		}
	}
	return a
}

// resolver finds the library's titles for Plex's guids, once each in a
// read.
type resolver struct {
	f     *Feed
	items map[string]signals.Item
	// movies and shows are a guid's id to its title id, "" for a title the
	// library does not hold; episodes an episode's to its series and
	// numbers.
	movies   map[string]string
	shows    map[string]string
	episodes map[string]episodeOf
	// listing is a title an import list kept, by kind and name.
	listing map[string]string
}

// episodeOf is an episode the library holds, found by Plex's id for it.
type episodeOf struct {
	title           string
	season, episode int32
}

// input is the rows that name a title of the library, as signals.Build
// takes them. Live TV airings, trailers and titles the library does not
// hold name none and are left out.
func (r *resolver) input(ctx context.Context, a activity) (signals.Input, error) {
	in := signals.Input{Items: r.items, Held: map[string]map[int32]int32{}, Arrived: map[string]map[int32]time.Time{}}
	for _, v := range a.views {
		p := signals.Play{At: at(v.ViewedAt), Marked: v.Marked}
		var err error
		switch v.Type {
		case plexpush.ActivityTypeMovie:
			p.ID, err = r.movie(ctx, plexID(v.GUID, plexpush.ActivityTypeMovie))
		case plexpush.ActivityTypeEpisode:
			p.Season, p.Episode = v.Season, v.Episode
			if v.Show != "" {
				p.ID, err = r.show(ctx, plexID(v.Show, plexpush.ActivityTypeShow))
				break
			}
			// Plex no longer holds the episode, or never did: a Live TV
			// airing carries an episode's guid too. The library may.
			var ep episodeOf
			if ep, err = r.episode(ctx, plexID(v.GUID, plexpush.ActivityTypeEpisode)); err == nil && ep.title != "" {
				p.ID, p.Season, p.Episode = ep.title, ep.season, ep.episode
			}
		}
		if err != nil {
			return in, err
		}
		if p.ID != "" {
			in.Plays = append(in.Plays, p)
		}
	}
	for _, s := range a.settings {
		st := signals.Standing{
			Count: s.ViewCount, Offset: s.ViewOffset, Length: s.Duration, LastAt: at(s.LastViewedAt),
		}
		if s.Rating != nil && *s.Rating > 0 {
			st.Rated, st.Rating, st.RatedAt = true, int32(min(10, max(1, math.Round(*s.Rating)))), at(s.RatedAt)
		}
		var err error
		switch s.Type {
		case plexpush.ActivityTypeMovie:
			st.ID, err = r.movie(ctx, plexID(s.GUID, plexpush.ActivityTypeMovie))
		case plexpush.ActivityTypeShow:
			st.ID, err = r.show(ctx, plexID(s.GUID, plexpush.ActivityTypeShow))
		case plexpush.ActivityTypeEpisode:
			// An episode's rating says nothing of its series here.
			st.OfEpisode, st.Season, st.Episode = true, s.Season, s.Episode
			st.Rated, st.Rating, st.RatedAt = false, 0, time.Time{}
			if s.Show != "" {
				st.ID, err = r.show(ctx, plexID(s.Show, plexpush.ActivityTypeShow))
			}
		}
		if err != nil {
			return in, err
		}
		if st.ID != "" {
			in.Standings = append(in.Standings, st)
		}
	}
	for guid, seasons := range a.shows {
		id, err := r.show(ctx, plexID(guid, plexpush.ActivityTypeShow))
		if err != nil {
			return in, err
		}
		if id == "" {
			continue
		}
		held, arrived := map[int32]int32{}, map[int32]time.Time{}
		for _, s := range seasons {
			held[s.Season] = s.Episodes
			if s.AddedAt > 0 {
				arrived[s.Season] = at(s.AddedAt)
			}
		}
		in.Held[id], in.Arrived[id] = held, arrived
	}
	return in, nil
}

// movie is the title id of the library's Movie Plex knows as id; "" for
// none, or one with no TMDB id.
func (r *resolver) movie(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	if t, ok := r.movies[id]; ok {
		return t, nil
	}
	var list catalogv1.MovieList
	if err := r.f.Reader.List(ctx, &list, client.InNamespace(r.f.Namespace), client.MatchingFields{lookup.PlexID: id}); err != nil {
		return "", fmt.Errorf("recommend: the movie Plex knows as %s: %w", id, err)
	}
	title := ""
	if len(list.Items) > 0 {
		title = r.keep(movieItem(&list.Items[0]))
	}
	r.movies[id] = title
	return title, nil
}

// show is the title id of the library's Series Plex knows as id.
func (r *resolver) show(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	if t, ok := r.shows[id]; ok {
		return t, nil
	}
	var list catalogv1.SeriesList
	if err := r.f.Reader.List(ctx, &list, client.InNamespace(r.f.Namespace), client.MatchingFields{lookup.PlexID: id}); err != nil {
		return "", fmt.Errorf("recommend: the series Plex knows as %s: %w", id, err)
	}
	title := ""
	if len(list.Items) > 0 {
		title = r.keep(seriesItem(&list.Items[0]))
	}
	r.shows[id] = title
	return title, nil
}

// listed is the title id of the Movie or Series an import list kept under
// name; "" for one the library does not hold now, or with no TMDB id.
func (r *resolver) listed(ctx context.Context, kind, name string) (string, error) {
	key := kind + "/" + name
	if t, ok := r.listing[key]; ok {
		return t, nil
	}
	title := ""
	var err error
	key2 := client.ObjectKey{Namespace: r.f.Namespace, Name: name}
	switch kind {
	case "movie":
		var m catalogv1.Movie
		if err = r.f.Reader.Get(ctx, key2, &m); err == nil {
			title = r.keep(movieItem(&m))
		}
	case "series":
		var s catalogv1.Series
		if err = r.f.Reader.Get(ctx, key2, &s); err == nil {
			title = r.keep(seriesItem(&s))
		}
	}
	if err != nil && client.IgnoreNotFound(err) != nil {
		return "", fmt.Errorf("recommend: the %s %s an import list kept: %w", kind, name, err)
	}
	if r.listing == nil {
		r.listing = map[string]string{}
	}
	r.listing[key] = title
	return title, nil
}

// episode is the library's Episode Plex knows as id, and its series. An
// id the library does not hold is not asked for again until the next
// repair: most are Live TV airings, and there are hundreds.
func (r *resolver) episode(ctx context.Context, id string) (episodeOf, error) {
	if id == "" || r.f.misses[id] {
		return episodeOf{}, nil
	}
	if ep, ok := r.episodes[id]; ok {
		return ep, nil
	}
	var list catalogv1.EpisodeList
	if err := r.f.Reader.List(ctx, &list, client.InNamespace(r.f.Namespace), client.MatchingFields{lookup.PlexID: id}); err != nil {
		return episodeOf{}, fmt.Errorf("recommend: the episode Plex knows as %s: %w", id, err)
	}
	var out episodeOf
	if len(list.Items) > 0 {
		e := &list.Items[0]
		var s catalogv1.Series
		err := r.f.Reader.Get(ctx, client.ObjectKey{Namespace: r.f.Namespace, Name: e.Spec.SeriesRef}, &s)
		if client.IgnoreNotFound(err) != nil {
			return episodeOf{}, fmt.Errorf("recommend: the series of episode %s: %w", e.Name, err)
		}
		if err == nil {
			out = episodeOf{title: r.keep(seriesItem(&s)), season: e.Spec.SeasonNumber, episode: e.Spec.EpisodeNumber}
		}
	}
	if out.title == "" {
		if r.f.misses == nil {
			r.f.misses = map[string]bool{}
		}
		r.f.misses[id] = true
		return out, nil
	}
	r.episodes[id] = out
	return out, nil
}

// keep remembers it and answers its title id, "" for one with no TMDB id.
func (r *resolver) keep(it signals.Item) string {
	id := it.ID()
	if id != "" {
		r.items[id] = it
	}
	return id
}

// movieItem is m as the signals name it; its TMDB id as the catalog's.
func movieItem(m *catalogv1.Movie) signals.Item {
	it := signals.Item{Kind: recommend.KindMovie, Name: m.Name, TmdbID: m.Spec.TmdbID, Title: m.Name}
	if md := m.Status.Metadata; md != nil {
		if it.TmdbID == 0 {
			it.TmdbID, _ = strconv.ParseInt(md.ExternalIDs["tmdb"], 10, 64)
		}
		it.Title, it.Year = firstOf(md.Title, m.Name), md.Year
	}
	return it
}

// seriesItem is s as the signals name it. A series is keyed by TheTVDB in
// the library; its TMDB id is in status.metadata.
func seriesItem(s *catalogv1.Series) signals.Item {
	it := signals.Item{Kind: recommend.KindSeries, Name: s.Name, TmdbID: seriesTmdb(s), Title: s.Name}
	if md := s.Status.Metadata; md != nil {
		it.TvdbID, _ = strconv.ParseInt(md.ExternalIDs["tvdb"], 10, 64)
		it.Title, it.Year = firstOf(md.Title, s.Name), md.Year
	}
	return it
}

// plexID is the id in one of Plex's guids of typ, "plex://movie/<id>" with
// a film's edition after it or not; "" for anything else.
func plexID(guid, typ string) string {
	rest, ok := strings.CutPrefix(guid, "plex://"+typ+"/")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return id
}

// at is seconds since the epoch as a time; the zero time for none.
func at(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

func (f *Feed) now() time.Time {
	if f.Clock != nil {
		return f.Clock()
	}
	return time.Now()
}
